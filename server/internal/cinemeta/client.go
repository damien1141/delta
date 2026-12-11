// Package cinemeta is a thin client for the Cinemeta Stremio metadata addon
// (https://v3-cinemeta.strem.io): title metadata (posters, ratings, cast,
// episode lists) — no API key required. (Search lives in internal/search:
// Cinemeta has no search resource.)
package cinemeta

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type Client struct {
	base string
	http *http.Client
}

func NewClient(baseURL string) *Client {
	return &Client{
		base: strings.TrimRight(baseURL, "/"),
		http: &http.Client{Timeout: 20 * time.Second},
	}
}

// Meta is the Stremio meta object shape (fields we care about; anything else
// Cinemeta returns is ignored).
type Meta struct {
	ID          string       `json:"id"`
	Type        string       `json:"type"`
	Name        string       `json:"name"`
	Year        any          `json:"year,omitempty"`
	Poster      string       `json:"poster,omitempty"`
	Background  string       `json:"background,omitempty"`
	Logo        string       `json:"logo,omitempty"`
	IMDbRating  Rating       `json:"imdbRating,omitempty"`
	Genres      []string     `json:"genres,omitempty"`
	Runtime     string       `json:"runtime,omitempty"`
	Description string       `json:"description,omitempty"`
	Cast        []CastMember `json:"cast,omitempty"`
	Videos      []Video      `json:"videos,omitempty"`
}

// Rating is the IMDb rating, which Cinemeta sends as either a JSON number
// or a string ("7.1") depending on the title.
type Rating float64

func (r *Rating) UnmarshalJSON(data []byte) error {
	var f float64
	if err := json.Unmarshal(data, &f); err == nil {
		*r = Rating(f)
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	f, _ = strconv.ParseFloat(s, 64)
	*r = Rating(f)
	return nil
}

type CastMember struct {
	Name  string `json:"name"`
	Role  string `json:"role,omitempty"`
	Photo string `json:"photo,omitempty"`
}

// UnmarshalJSON accepts both shapes Cinemeta uses for cast entries: a bare
// name string, or an object with name/role/photo.
func (c *CastMember) UnmarshalJSON(data []byte) error {
	var name string
	if err := json.Unmarshal(data, &name); err == nil {
		c.Name = name
		return nil
	}
	var obj struct {
		Name  string `json:"name"`
		Role  string `json:"role"`
		Photo string `json:"photo"`
	}
	if err := json.Unmarshal(data, &obj); err != nil {
		return err
	}
	c.Name, c.Role, c.Photo = obj.Name, obj.Role, obj.Photo
	return nil
}

type Video struct {
	ID       string `json:"id"`
	Title    string `json:"title,omitempty"`
	Season   int    `json:"season,omitempty"`
	Episode  int    `json:"episode,omitempty"`
	Thumb    string `json:"thumbnail,omitempty"`
	Overview string `json:"overview,omitempty"`
	Released string `json:"released,omitempty"`
}

// Meta fetches one title's full metadata, including the episode list for
// series.
func (c *Client) Meta(mediaType, id string) (*Meta, error) {
	u := fmt.Sprintf("%s/meta/%s/%s.json", c.base, url.PathEscape(mediaType), url.PathEscape(id))
	var resp struct {
		Meta Meta `json:"meta"`
	}
	if err := c.get(u, &resp); err != nil {
		return nil, err
	}
	return &resp.Meta, nil
}

func (c *Client) get(u string, out any) error {
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "delta/1.0")
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 512))
		return fmt.Errorf("cinemeta %s: %s: %s", u, res.Status, strings.TrimSpace(string(body)))
	}
	return json.NewDecoder(res.Body).Decode(out)
}
