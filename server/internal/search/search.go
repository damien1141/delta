// Package search finds titles by name. Cinemeta has no search resource, so
// this implements a provider chain:
//
//  1. TMDB (if an API key is configured) — full-text search, best results.
//  2. Wikidata (no key) — entity search, then resolves the IMDb id (P345),
//     poster (P18) and publication date (P577/P5734) from claims.
//
// Results are normalized to the Cinemeta Meta shape so the frontend's
// detail page (which reads Cinemeta by id) works unchanged: TMDB results
// carry "tmdb:<id>" ids, Wikidata results carry "tt…" IMDb ids.
package search

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"delta/internal/cinemeta"
)

type Provider interface {
	Search(ctx context.Context, mediaType, query string) ([]cinemeta.Meta, error)
}

// Chain tries providers in order; the first one that returns results (or a
// hard error with no fallback) wins. Results are then enriched with
// Cinemeta metadata (posters, years) so search cards look right.
type Chain struct {
	providers []Provider
	cine      *cinemeta.Client
	cache     *metaCache
}

func NewChain(tmdbKey, cinemetaURL string) *Chain {
	var providers []Provider
	if tmdbKey != "" {
		providers = append(providers, NewTMDB(tmdbKey))
	}
	providers = append(providers, NewIMDb())
	providers = append(providers, NewWikidata())
	return &Chain{
		providers: providers,
		cine:      cinemeta.NewClient(cinemetaURL),
		cache:     newMetaCache(),
	}
}

func (c *Chain) Search(ctx context.Context, mediaType, query string) ([]cinemeta.Meta, error) {
	var lastErr error
	var results []cinemeta.Meta
	for _, p := range c.providers {
		res, err := p.Search(ctx, mediaType, query)
		if err != nil {
			lastErr = err
			continue
		}
		if len(res) > 0 {
			results = res
			break
		}
	}
	if lastErr != nil && results == nil {
		return nil, lastErr
	}
	if len(results) == 0 {
		return nil, nil
	}
	return c.enrich(ctx, mediaType, results), nil
}

// enrich fills in posters/years from Cinemeta, best-effort and in parallel.
// Search providers give ids; Cinemeta turns them into real artwork.
func (c *Chain) enrich(ctx context.Context, mediaType string, results []cinemeta.Meta) []cinemeta.Meta {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for i := range results {
		r := results[i]
		if r.ID == "" {
			continue
		}
		wg.Add(1)
		go func(i int, r cinemeta.Meta) {
			defer wg.Done()
			m, err := c.cachedMeta(ctx, mediaType, r.ID)
			if err != nil || m == nil {
				return
			}
			// Cinemeta artwork wins even when the provider supplied a
			// poster URL: Commons images 404 often, metahub images don't.
			if m.Poster != "" {
				results[i].Poster = m.Poster
			}
			if m.Background != "" {
				results[i].Background = m.Background
			}
			if results[i].Year == nil && m.Year != nil {
				results[i].Year = m.Year
			}
			if results[i].IMDbRating == 0 {
				results[i].IMDbRating = m.IMDbRating
			}
			if results[i].Name == "" && m.Name != "" {
				results[i].Name = m.Name
			}
		}(i, r)
	}
	wg.Wait()
	return results
}

func (c *Chain) cachedMeta(ctx context.Context, mediaType, id string) (*cinemeta.Meta, error) {
	key := mediaType + ":" + id
	if m, ok := c.cache.get(key); ok {
		return m, nil
	}
	m, err := c.cine.Meta(mediaType, id)
	if err != nil {
		return nil, err
	}
	c.cache.set(key, m)
	return m, nil
}

// metaCache is a small TTL cache of Cinemeta meta objects, so repeated
// searches for the same title don't refetch artwork.
type metaCache struct {
	mu      sync.Mutex
	entries map[string]metaCacheEntry
}

type metaCacheEntry struct {
	meta *cinemeta.Meta
	at   time.Time
}

const metaCacheTTL = 30 * time.Minute

func newMetaCache() *metaCache {
	return &metaCache{entries: map[string]metaCacheEntry{}}
}

func (c *metaCache) get(key string) (*cinemeta.Meta, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.entries[key]; ok && time.Since(e.at) < metaCacheTTL {
		return e.meta, true
	}
	return nil, false
}

func (c *metaCache) set(key string, m *cinemeta.Meta) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[key] = metaCacheEntry{meta: m, at: time.Now()}
}

var httpCLI = &http.Client{Timeout: 15 * time.Second}

func getJSON(ctx context.Context, u string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "delta/1.0 (media webapp)")
	res, err := httpCLI.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", u, res.Status)
	}
	return json.NewDecoder(res.Body).Decode(out)
}

// ---- TMDB ----

type TMDB struct{ key string }

func NewTMDB(key string) *TMDB { return &TMDB{key: key} }

func (t *TMDB) Search(ctx context.Context, mediaType, query string) ([]cinemeta.Meta, error) {
	// TMDB uses "movie"/"tv"; Cinemeta uses "movie"/"series".
	tmdbType := "movie"
	if mediaType == "series" {
		tmdbType = "tv"
	}
	u := fmt.Sprintf(
		"https://api.themoviedb.org/3/search/%s?api_key=%s&query=%s&language=en-US",
		tmdbType, url.QueryEscape(t.key), url.QueryEscape(query),
	)
	var resp struct {
		Results []struct {
			ID           int    `json:"id"`
			Name         string `json:"name"`
			Title        string `json:"title"`
			MediaType    string `json:"media_type"`
			PosterPath   string `json:"poster_path"`
			ReleaseDate  string `json:"release_date"`
			FirstAirDate string `json:"first_air_date"`
		} `json:"results"`
	}
	if err := getJSON(ctx, u, &resp); err != nil {
		return nil, err
	}
	var out []cinemeta.Meta
	for _, r := range resp.Results {
		name := r.Name
		if name == "" {
			name = r.Title
		}
		if name == "" {
			continue
		}
		year := 0
		date := r.ReleaseDate
		if date == "" {
			date = r.FirstAirDate
		}
		if len(date) >= 4 {
			year, _ = strconv.Atoi(date[:4])
		}
		poster := ""
		if r.PosterPath != "" {
			poster = "https://image.tmdb.org/t/p/w342" + r.PosterPath
		}
		out = append(out, cinemeta.Meta{
			ID:     fmt.Sprintf("tmdb:%d", r.ID),
			Type:   mediaType,
			Name:   name,
			Year:   year,
			Poster: poster,
		})
	}
	return out, nil
}

// ---- Wikidata (keyless fallback) ----

type Wikidata struct{}

func NewWikidata() *Wikidata { return &Wikidata{} }

type wdSearchResp struct {
	Search []struct {
		ID    string `json:"id"`
		Label string `json:"label"`
	} `json:"search"`
}

type wdClaimsResp struct {
	Entities map[string]struct {
		Claims map[string][]struct {
			Mainsnak struct {
				Datavalue struct {
					Value json.RawMessage `json:"value"`
				} `json:"datavalue"`
			} `json:"mainsnak"`
		} `json:"claims"`
	} `json:"entities"`
}

func (w *Wikidata) Search(ctx context.Context, mediaType, query string) ([]cinemeta.Meta, error) {
	// Filter instance-of (P31) to films (Q11424) / TV series (Q5398426|Q1559044 etc.)
	// via the search API's instanceOf filter is not supported; filter client-side
	// by fetching claims for the top candidates.
	u := fmt.Sprintf(
		"https://www.wikidata.org/w/api.php?action=wbsearchentities&search=%s&language=en&format=json&type=item&limit=12",
		url.QueryEscape(query),
	)
	var srch wdSearchResp
	if err := getJSON(ctx, u, &srch); err != nil {
		return nil, err
	}
	if len(srch.Search) == 0 {
		return nil, nil
	}

	// Batch-fetch claims for the candidates.
	ids := make([]string, 0, len(srch.Search))
	for _, s := range srch.Search {
		ids = append(ids, s.ID)
	}
	cu := fmt.Sprintf(
		"https://www.wikidata.org/w/api.php?action=wbgetentities&ids=%s&props=claims&format=json",
		url.QueryEscape(strings.Join(ids, "|")),
	)
	var claims wdClaimsResp
	if err := getJSON(ctx, cu, &claims); err != nil {
		return nil, err
	}

	wanted := map[string]bool{}
	if mediaType == "series" {
		// TV series, TV film, web series, miniseries…
		for _, q := range []string{"Q5398426", "Q1559044", "Q21191270", "Q1058933", "Q6035583"} {
			wanted[q] = true
		}
	} else {
		wanted["Q11424"] = true // film
	}

	var out []cinemeta.Meta
	for _, s := range srch.Search {
		ent, ok := claims.Entities[s.ID]
		if !ok {
			continue
		}
		// Must be the right kind of thing.
		isFilm := false
		for _, cl := range ent.Claims["P31"] {
			// P31 datavalue is an entity reference: {"entity-type":"items","id":"Q11424"}
			var ref struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(cl.Mainsnak.Datavalue.Value, &ref); err == nil && wanted[ref.ID] {
				isFilm = true
				break
			}
		}
		if !isFilm {
			continue
		}
		m := cinemeta.Meta{Type: mediaType, Name: s.Label}
		// IMDb id (P345) — prefer it: Cinemeta/torrentio speak IMDb natively.
		for _, cl := range ent.Claims["P345"] {
			var imdb string
			if err := json.Unmarshal(cl.Mainsnak.Datavalue.Value, &imdb); err == nil && strings.HasPrefix(imdb, "tt") {
				m.ID = imdb
				break
			}
		}
		if m.ID == "" {
			// Fall back to the TMDB id (P4947 movies / P6394 TV) or the Q-id.
			for _, pid := range []string{"P4947", "P6394", "P345"} {
				for _, cl := range ent.Claims[pid] {
					var v string
					if err := json.Unmarshal(cl.Mainsnak.Datavalue.Value, &v); err == nil && v != "" {
						m.ID = fmt.Sprintf("tmdb:%s", v)
						break
					}
				}
				if m.ID != "" {
					break
				}
			}
		}
		if m.ID == "" {
			m.ID = s.ID
		}
		// Poster (P18 → commons Special:FilePath).
		for _, cl := range ent.Claims["P18"] {
			var file string
			if err := json.Unmarshal(cl.Mainsnak.Datavalue.Value, &file); err == nil && file != "" {
				m.Poster = "https://commons.wikimedia.org/wiki/Special:FilePath/" +
					url.PathEscape(file) + "?width=342"
				break
			}
		}
		// Year: publication date (P577) or date of first publication (P5734).
		for _, pid := range []string{"P577", "P5734"} {
			for _, cl := range ent.Claims[pid] {
				var dt struct {
					Time string `json:"time"`
				}
				if err := json.Unmarshal(cl.Mainsnak.Datavalue.Value, &dt); err == nil && len(dt.Time) >= 5 {
					if y, err := strconv.Atoi(dt.Time[1:5]); err == nil {
						m.Year = y
						break
					}
				}
			}
			if m.Year != nil {
				break
			}
		}
		out = append(out, m)
		if len(out) >= 10 {
			break
		}
	}
	return out, nil
}

// ---- IMDb suggestions (keyless) ----
//
// IMDb's own typeahead endpoint — the same one its search bar uses. It's
// the strongest keyless source: full-text title matching (including anime
// and cartoons), posters, and ids we can feed straight to Cinemeta and
// Torrentio.

type IMDb struct{}

func NewIMDb() *IMDb { return &IMDb{} }

type imdbSuggestResp struct {
	D []struct {
		ID  string `json:"id"`
		L   string `json:"l"`
		Q   string `json:"q"`   // "feature", "TVSeries", ...
		QID string `json:"qid"` // "movie", "tv", "tvMini", ...
		Y   int    `json:"y"`
		I   struct {
			ImageURL string `json:"imageUrl"`
		} `json:"i"`
	} `json:"d"`
}

func (m *IMDb) Search(ctx context.Context, mediaType, query string) ([]cinemeta.Meta, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, nil
	}
	// The endpoint buckets queries by their first alphanumeric character.
	bucket := byte('0')
	for _, r := range strings.ToLower(q) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			bucket = byte(r)
			break
		}
	}
	u := fmt.Sprintf("https://v2.sg.media-imdb.com/suggestion/%c/%s.json", bucket, url.PathEscape(q))
	var resp imdbSuggestResp
	if err := getJSON(ctx, u, &resp); err != nil {
		return nil, err
	}

	var out []cinemeta.Meta
	for _, d := range resp.D {
		if !strings.HasPrefix(d.ID, "tt") || d.L == "" {
			continue
		}
		isSeries := strings.HasPrefix(d.QID, "tv") || strings.Contains(d.Q, "TV")
		if mediaType == "series" && !isSeries {
			continue
		}
		if mediaType == "movie" && isSeries {
			continue
		}
		meta := cinemeta.Meta{
			ID:   d.ID,
			Type: mediaType,
			Name: d.L,
		}
		if d.Y > 0 {
			meta.Year = d.Y
		}
		if d.I.ImageURL != "" {
			meta.Poster = d.I.ImageURL
		}
		out = append(out, meta)
		if len(out) >= 12 {
			break
		}
	}
	return out, nil
}
