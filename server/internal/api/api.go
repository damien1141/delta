// Package api wires the HTTP surface: REST endpoints for library, search,
// streams, history, skips and themes; the torrent streaming endpoints; and
// the built frontend as static files with an SPA fallback.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"delta/internal/auth"
	"delta/internal/cinemeta"
	"delta/internal/config"
	"delta/internal/db"
	"delta/internal/engine"
	"delta/internal/library"
	"delta/internal/pgs"
	"delta/internal/probe"
	"delta/internal/remux"
	"delta/internal/search"
	"delta/internal/torrentio"
)

type Server struct {
	cfg       *config.Config
	db        *db.DB
	engine    *engine.Engine
	cine      *cinemeta.Client
	search    *search.Chain
	tor       *torrentio.Client
	probe     *probe.Cache
	staticDir string

	// auth / encryption state (see auth.go)
	authMgr        *auth.Manager
	dbMu           sync.Mutex // guards db swap + unlockPassword
	unlockPassword string     // in-memory only; lets shutdown re-seal
	dbPath         string
	encPath        string
	dataDir        string
	sealed         bool
	baseURL        string // how the server reaches itself (for ffprobe/ffmpeg input)
}

func New(cfg *config.Config, d *db.DB, eng *engine.Engine, staticDir string, ao *AuthOpts) *Server {
	base := fmt.Sprintf("http://127.0.0.1:%d", cfg.Port)
	s := &Server{
		cfg:       cfg,
		db:        d,
		engine:    eng,
		cine:      cinemeta.NewClient(cfg.CinemetaURL),
		search:    search.NewChain(cfg.TmdbAPIKey, cfg.CinemetaURL),
		tor:       torrentio.NewClient(cfg.TorrentioURL),
		probe:     probe.NewCache(base),
		staticDir: staticDir,
		baseURL:   base,
	}
	if ao != nil {
		s.authMgr = ao.Manager
		s.dbPath = ao.DBPath
		s.encPath = ao.EncPath
		s.dataDir = ao.DataDir
		s.sealed = ao.Sealed
	}
	return s
}

// Handler returns the root handler with all routes registered.
func (s *Server) Handler() http.Handler {
	return s.withAuth(s.buildMux())
}

func (s *Server) buildMux() *http.ServeMux {
	mux := http.NewServeMux()

	// auth / encryption routes
	s.registerAuthRoutes(mux)

	// ---- meta ----
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
	mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"ffmpeg":  remux.HaveFFmpeg(),
			"version": "1.0.0",
		})
	})

	// ---- config ----
	mux.HandleFunc("GET /api/config", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, s.cfg)
	})
	mux.HandleFunc("PUT /api/config", func(w http.ResponseWriter, r *http.Request) {
		var patch struct {
			LibraryPaths *[]string `json:"library_paths"`
			TorrentioURL *string   `json:"torrentio_url"`
			CinemetaURL  *string   `json:"cinemeta_url"`
			TmdbAPIKey   *string   `json:"tmdb_api_key"`
			Port         *int      `json:"port"`

			StreamFilter *config.StreamFilter `json:"stream_filter"`
		}
		if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
			httpError(w, http.StatusBadRequest, err)
			return
		}
		if patch.LibraryPaths != nil {
			s.cfg.LibraryPaths = *patch.LibraryPaths
		}
		if patch.TorrentioURL != nil && *patch.TorrentioURL != "" {
			s.cfg.TorrentioURL = *patch.TorrentioURL
			// clients hold the base URL; rebuild them on change
			s.tor = torrentio.NewClient(*patch.TorrentioURL)
		}
		if patch.CinemetaURL != nil && *patch.CinemetaURL != "" {
			s.cfg.CinemetaURL = *patch.CinemetaURL
			s.cine = cinemeta.NewClient(*patch.CinemetaURL)
		}
		if patch.TmdbAPIKey != nil {
			s.cfg.TmdbAPIKey = *patch.TmdbAPIKey
			s.search = search.NewChain(*patch.TmdbAPIKey, s.cfg.CinemetaURL)
		}
		if patch.StreamFilter != nil {
			s.cfg.StreamFilter = *patch.StreamFilter
			s.cfg.Normalize()
		}
		if err := s.cfg.Save(); err != nil {
			httpError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, s.cfg)
	})

	// ---- library ----
	mux.HandleFunc("GET /api/library", func(w http.ResponseWriter, r *http.Request) {
		items, err := s.db.ListLibrary()
		if err != nil {
			httpError(w, http.StatusInternalServerError, err)
			return
		}
		if items == nil {
			items = []db.LibraryItem{}
		}
		for i := range items {
			if h, ok, _ := s.db.GetHistory("local:" + strconv.FormatInt(items[i].ID, 10)); ok && h.Duration > 0 {
				items[i].Watched = h.Position / h.Duration
			}
		}
		writeJSON(w, http.StatusOK, items)
	})
	// Watched status for a title: for series, every episode history key
	// matching the id; for movies, the single key. Powers the watched
	// indicators on the episode list.
	mux.HandleFunc("GET /api/watched/{type}/{id}", func(w http.ResponseWriter, r *http.Request) {
		mediaType := r.PathValue("type")
		id := r.PathValue("id")
		if mediaType != "movie" && mediaType != "series" {
			httpError(w, http.StatusBadRequest, fmt.Errorf("type must be movie or series"))
			return
		}
		entries, err := s.db.HistoryForPrefix("stream:" + mediaType + ":" + id)
		if err != nil {
			httpError(w, http.StatusInternalServerError, err)
			return
		}
		if entries == nil {
			entries = []db.HistoryEntry{}
		}
		writeJSON(w, http.StatusOK, entries)
	})

	// ---- my list (streaming watchlist) ----
	mux.HandleFunc("GET /api/mylist", func(w http.ResponseWriter, r *http.Request) {
		items, err := s.db.ListMyList()
		if err != nil {
			httpError(w, http.StatusInternalServerError, err)
			return
		}
		if items == nil {
			items = []db.MyListItem{}
		}
		writeJSON(w, http.StatusOK, items)
	})

	mux.HandleFunc("POST /api/mylist", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Type   string `json:"type"`
			ID     string `json:"id"`
			Title  string `json:"title"`
			Year   int    `json:"year"`
			Poster string `json:"poster"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			httpError(w, http.StatusBadRequest, err)
			return
		}
		if body.Type != "movie" && body.Type != "series" {
			httpError(w, http.StatusBadRequest, fmt.Errorf("type must be movie or series"))
			return
		}
		if body.ID == "" || body.Title == "" {
			httpError(w, http.StatusBadRequest, fmt.Errorf("id and title required"))
			return
		}
		err := s.db.AddMyListItem(db.MyListItem{
			ID: body.ID, MediaType: body.Type, Title: body.Title,
			Year: body.Year, Poster: body.Poster,
			AddedAt: time.Now().UTC().Format(time.RFC3339),
		})
		if err != nil {
			httpError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "added"})
	})

	mux.HandleFunc("DELETE /api/mylist/{type}/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := s.db.RemoveMyListItem(r.PathValue("type"), r.PathValue("id")); err != nil {
			httpError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "removed"})
	})

	mux.HandleFunc("POST /api/library/scan", func(w http.ResponseWriter, r *http.Request) {
		n, err := library.Scan(s.db, s.cfg.LibraryPaths)
		if err != nil {
			httpError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"indexed": n})
	})
	mux.HandleFunc("DELETE /api/library/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			httpError(w, http.StatusBadRequest, err)
			return
		}
		if err := s.db.DeleteLibraryItem(id); err != nil {
			httpError(w, http.StatusInternalServerError, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	// Local file playback (http.ServeFile handles Range requests natively).
	mux.HandleFunc("GET /api/local/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			httpError(w, http.StatusBadRequest, err)
			return
		}
		items, err := s.db.ListLibrary()
		if err != nil {
			httpError(w, http.StatusInternalServerError, err)
			return
		}
		for _, it := range items {
			if it.ID == id {
				if _, err := os.Stat(it.Path); err != nil {
					httpError(w, http.StatusNotFound, fmt.Errorf("file missing: %s", it.Path))
					return
				}
				http.ServeFile(w, r, it.Path)
				return
			}
		}
		httpError(w, http.StatusNotFound, fmt.Errorf("library item %d", id))
	})

	// ---- metadata (Cinemeta) ----
	mux.HandleFunc("GET /api/search/{type}/{query...}", func(w http.ResponseWriter, r *http.Request) {
		metas, err := s.search.Search(r.Context(), r.PathValue("type"), r.PathValue("query"))
		if err != nil {
			httpError(w, http.StatusBadGateway, err)
			return
		}
		if metas == nil {
			metas = []cinemeta.Meta{}
		}
		writeJSON(w, http.StatusOK, metas)
	})
	mux.HandleFunc("GET /api/meta/{type}/{id}", func(w http.ResponseWriter, r *http.Request) {
		meta, err := s.cine.Meta(r.PathValue("type"), r.PathValue("id"))
		if err != nil {
			httpError(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, http.StatusOK, meta)
	})

	// ---- streams (Torrentio) ----
	mux.HandleFunc("GET /api/streams/{type}/{id}", func(w http.ResponseWriter, r *http.Request) {
		streams, err := s.tor.Streams(r.PathValue("type"), r.PathValue("id"))
		if err != nil {
			httpError(w, http.StatusBadGateway, err)
			return
		}
		streams = filterStreams(streams, s.cfg.StreamFilter)
		writeJSON(w, http.StatusOK, streams)
	})

	// ---- torrent streaming ----
	mux.HandleFunc("GET /api/stream/{hash}/{idx}", func(w http.ResponseWriter, r *http.Request) {
		idx, err := strconv.Atoi(r.PathValue("idx"))
		if err != nil {
			httpError(w, http.StatusBadRequest, err)
			return
		}
		s.engine.ServeFile(w, r, r.PathValue("hash"), idx)
	})
	mux.HandleFunc("GET /api/files/{hash}", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		fl, err := s.engine.Files(ctx, r.PathValue("hash"))
		if err != nil {
			httpError(w, http.StatusGatewayTimeout, err)
			return
		}
		writeJSON(w, http.StatusOK, fl)
	})
	// Subtitle files that ship inside the torrent (srt/vtt/ass). SRT is
	// converted to WebVTT on the fly for the <track> element.
	mux.HandleFunc("GET /api/subfile/{hash}/{idx}", func(w http.ResponseWriter, r *http.Request) {
		idx, err := strconv.Atoi(r.PathValue("idx"))
		if err != nil {
			httpError(w, http.StatusBadRequest, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		fl, err := s.engine.Files(ctx, r.PathValue("hash"))
		if err != nil {
			httpError(w, http.StatusGatewayTimeout, err)
			return
		}
		if idx < 0 || idx >= len(fl.Files) {
			httpError(w, http.StatusNotFound, fmt.Errorf("file %d", idx))
			return
		}
		name := strings.ToLower(fl.Files[idx].Path)
		if !strings.HasSuffix(name, ".srt") && !strings.HasSuffix(name, ".vtt") && !strings.HasSuffix(name, ".ass") {
			httpError(w, http.StatusBadRequest, fmt.Errorf("file is not a subtitle"))
			return
		}
		w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		s.engine.ServeSubFile(w, r, r.PathValue("hash"), idx)
	})

	// Download progress for a loaded torrent (player status display).
	mux.HandleFunc("GET /api/progress/{hash}/{idx}", func(w http.ResponseWriter, r *http.Request) {
		idx, err := strconv.Atoi(r.PathValue("idx"))
		if err != nil {
			httpError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, s.engine.Progress(r.PathValue("hash"), idx))
	})

	// ---- track probing / remux / subtitle extraction ----
	mux.HandleFunc("GET /api/tracks/{hash}/{idx}", func(w http.ResponseWriter, r *http.Request) {
		idx, err := strconv.Atoi(r.PathValue("idx"))
		if err != nil {
			httpError(w, http.StatusBadRequest, err)
			return
		}
		hash := r.PathValue("hash")
		streamURL := probe.StreamURLFor(s.baseURL, hash, idx)
		info, err := s.probe.Tracks(r.Context(), streamURL)
		if err != nil {
			httpError(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, http.StatusOK, info)
	})
	mux.HandleFunc("GET /api/remux/{hash}/{idx}", func(w http.ResponseWriter, r *http.Request) {
		idx, err := strconv.Atoi(r.PathValue("idx"))
		if err != nil {
			httpError(w, http.StatusBadRequest, err)
			return
		}
		audioIdx, _ := strconv.Atoi(r.URL.Query().Get("audio"))
		hash := r.PathValue("hash")
		inputURL := probe.StreamURLFor(s.baseURL, hash, idx)
		info, err := s.probe.Tracks(r.Context(), inputURL)
		if err != nil {
			httpError(w, http.StatusBadGateway, err)
			return
		}
		ord := perTypeOrdinal(info.Audio, audioIdx)
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		// Stop ffmpeg when the client goes away.
		go func() {
			<-r.Context().Done()
			cancel()
		}()
		wrote, err := remux.StreamAudio(ctx, w, inputURL, ord)
		if err != nil {
			log.Printf("delta: remux %s/%d: %v", hash, idx, err)
			if !wrote {
				httpError(w, http.StatusBadGateway, err)
			}
		}
	})
	mux.HandleFunc("GET /api/subs/{hash}/{idx}", func(w http.ResponseWriter, r *http.Request) {
		idx, err := strconv.Atoi(r.PathValue("idx"))
		if err != nil {
			httpError(w, http.StatusBadRequest, err)
			return
		}
		subIdx, err := strconv.Atoi(r.URL.Query().Get("track"))
		if err != nil {
			httpError(w, http.StatusBadRequest, fmt.Errorf("track query param required"))
			return
		}
		hash := r.PathValue("hash")
		inputURL := probe.StreamURLFor(s.baseURL, hash, idx)
		info, err := s.probe.Tracks(r.Context(), inputURL)
		if err != nil {
			httpError(w, http.StatusBadGateway, err)
			return
		}
		ord := perTypeOrdinal(info.Subs, subIdx)
		cacheDir := s.cfg.ResolvedDataDir()
		path, ct, err := remux.ExtractSubs(r.Context(), cacheDir, hash, idx, ord, inputURL)
		if err != nil {
			httpError(w, http.StatusBadGateway, err)
			return
		}
		w.Header().Set("Content-Type", ct)
		http.ServeFile(w, r, path)
	})

	// ---- PGS (image-based) subtitles ----
	// ffmpeg can't convert bitmap subs to text, so Delta decodes the
	// display sets itself (internal/pgs) and serves them as timed PNGs the
	// player overlays on the video.
	mux.HandleFunc("GET /api/subs/{hash}/{idx}/pgs", func(w http.ResponseWriter, r *http.Request) {
		idx, err := strconv.Atoi(r.PathValue("idx"))
		if err != nil {
			httpError(w, http.StatusBadRequest, err)
			return
		}
		subIdx, err := strconv.Atoi(r.URL.Query().Get("track"))
		if err != nil {
			httpError(w, http.StatusBadRequest, fmt.Errorf("track query param required"))
			return
		}
		hash := r.PathValue("hash")
		inputURL := probe.StreamURLFor(s.baseURL, hash, idx)
		info, err := s.probe.Tracks(r.Context(), inputURL)
		if err != nil {
			httpError(w, http.StatusBadGateway, err)
			return
		}
		ord := perTypeOrdinal(info.Subs, subIdx)
		cues, err := s.pgsCues(r.Context(), hash, idx, ord, inputURL)
		if err != nil {
			httpError(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"format": "pgs", "ord": ord, "cues": cues})
	})

	mux.HandleFunc("GET /api/subs/{hash}/{idx}/pgs/{ord}/{name}", func(w http.ResponseWriter, r *http.Request) {
		idx, err := strconv.Atoi(r.PathValue("idx"))
		if err != nil {
			httpError(w, http.StatusBadRequest, err)
			return
		}
		ord, err := strconv.Atoi(r.PathValue("ord"))
		if err != nil {
			httpError(w, http.StatusBadRequest, err)
			return
		}
		hash := r.PathValue("hash")
		name := r.PathValue("name")
		// Only decode artifacts we produced: NNNN.png.
		if !safeArtifactName(name) {
			httpError(w, http.StatusBadRequest, fmt.Errorf("bad image name"))
			return
		}
		dir := s.pgsDir(hash, idx, ord)
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFile(w, r, filepath.Join(dir, name))
	})

	// ---- local-file variants of tracks / remux / subtitle extraction ----
	// Local files get the same treatment as torrents: ffprobe lists their
	// tracks, ffmpeg remuxes a chosen audio track, and embedded text
	// subtitles are extracted as WebVTT.
	mux.HandleFunc("GET /api/tracks/local/{id}", func(w http.ResponseWriter, r *http.Request) {
		path, err := s.localPath(r)
		if err != nil {
			httpError(w, http.StatusNotFound, err)
			return
		}
		info, err := s.probe.Tracks(r.Context(), s.baseURL+path)
		if err != nil {
			httpError(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, http.StatusOK, info)
	})
	mux.HandleFunc("GET /api/remux/local/{id}", func(w http.ResponseWriter, r *http.Request) {
		path, err := s.localPath(r)
		if err != nil {
			httpError(w, http.StatusNotFound, err)
			return
		}
		audioIdx, _ := strconv.Atoi(r.URL.Query().Get("audio"))
		info, err := s.probe.Tracks(r.Context(), s.baseURL+path)
		if err != nil {
			httpError(w, http.StatusBadGateway, err)
			return
		}
		ord := perTypeOrdinal(info.Audio, audioIdx)
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		go func() {
			<-r.Context().Done()
			cancel()
		}()
		wrote, err := remux.StreamAudio(ctx, w, s.baseURL+path, ord)
		if err != nil {
			log.Printf("delta: remux local %s: %v", path, err)
			if !wrote {
				httpError(w, http.StatusBadGateway, err)
			}
		}
	})
	mux.HandleFunc("GET /api/subs/local/{id}", func(w http.ResponseWriter, r *http.Request) {
		path, err := s.localPath(r)
		if err != nil {
			httpError(w, http.StatusNotFound, err)
			return
		}
		subIdx, err := strconv.Atoi(r.URL.Query().Get("track"))
		if err != nil {
			httpError(w, http.StatusBadRequest, fmt.Errorf("track query param required"))
			return
		}
		info, err := s.probe.Tracks(r.Context(), s.baseURL+path)
		if err != nil {
			httpError(w, http.StatusBadGateway, err)
			return
		}
		ord := perTypeOrdinal(info.Subs, subIdx)
		outPath, ct, err := remux.ExtractSubs(r.Context(), s.cfg.ResolvedDataDir(),
			"local"+filepath.Base(path), 0, ord, s.baseURL+path)
		if err != nil {
			httpError(w, http.StatusBadGateway, err)
			return
		}
		w.Header().Set("Content-Type", ct)
		http.ServeFile(w, r, outPath)
	})

	// PGS (image-based) subtitles for local files.
	mux.HandleFunc("GET /api/subs/local/{id}/pgs", func(w http.ResponseWriter, r *http.Request) {
		path, err := s.localPath(r)
		if err != nil {
			httpError(w, http.StatusNotFound, err)
			return
		}
		subIdx, err := strconv.Atoi(r.URL.Query().Get("track"))
		if err != nil {
			httpError(w, http.StatusBadRequest, fmt.Errorf("track query param required"))
			return
		}
		info, err := s.probe.Tracks(r.Context(), s.baseURL+path)
		if err != nil {
			httpError(w, http.StatusBadGateway, err)
			return
		}
		ord := perTypeOrdinal(info.Subs, subIdx)
		cues, err := s.pgsCues(r.Context(), "local"+filepath.Base(path), 0, ord, s.baseURL+path)
		if err != nil {
			httpError(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"format": "pgs", "ord": ord, "cues": cues})
	})

	mux.HandleFunc("GET /api/subs/local/{id}/pgs/{ord}/{name}", func(w http.ResponseWriter, r *http.Request) {
		path, err := s.localPath(r)
		if err != nil {
			httpError(w, http.StatusNotFound, err)
			return
		}
		ord, err := strconv.Atoi(r.PathValue("ord"))
		if err != nil {
			httpError(w, http.StatusBadRequest, err)
			return
		}
		name := r.PathValue("name")
		if !safeArtifactName(name) {
			httpError(w, http.StatusBadRequest, fmt.Errorf("bad image name"))
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFile(w, r, filepath.Join(s.pgsDir("local"+filepath.Base(path), 0, ord), name))
	})
	// ---- watch history ----
	mux.HandleFunc("GET /api/history/continue", func(w http.ResponseWriter, r *http.Request) {
		entries, err := s.db.ContinueWatching(20)
		if err != nil {
			httpError(w, http.StatusInternalServerError, err)
			return
		}
		if entries == nil {
			entries = []db.HistoryEntry{}
		}
		writeJSON(w, http.StatusOK, entries)
	})
	mux.HandleFunc("GET /api/history/{key...}", func(w http.ResponseWriter, r *http.Request) {
		h, ok, err := s.db.GetHistory(r.PathValue("key"))
		if err != nil {
			httpError(w, http.StatusInternalServerError, err)
			return
		}
		if !ok {
			writeJSON(w, http.StatusOK, db.HistoryEntry{MediaKey: r.PathValue("key")})
			return
		}
		writeJSON(w, http.StatusOK, h)
	})
	mux.HandleFunc("PUT /api/history", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			MediaKey string  `json:"media_key"`
			Position float64 `json:"position"`
			Duration float64 `json:"duration"`
			SrcHash  string  `json:"src_hash"`
			SrcIdx   int     `json:"src_idx"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.MediaKey == "" {
			httpError(w, http.StatusBadRequest, fmt.Errorf("media_key required"))
			return
		}
		if err := s.db.SetHistory(body.MediaKey, body.Position, body.Duration, body.SrcHash, body.SrcIdx); err != nil {
			httpError(w, http.StatusInternalServerError, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("DELETE /api/history/{key...}", func(w http.ResponseWriter, r *http.Request) {
		if err := s.db.DeleteHistory(r.PathValue("key")); err != nil {
			httpError(w, http.StatusInternalServerError, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	// ---- skip markers (intro skip) ----
	mux.HandleFunc("GET /api/skips/{key...}", func(w http.ResponseWriter, r *http.Request) {
		key := r.PathValue("key")
		sk, err := s.db.GetSkips(key)
		if err != nil {
			httpError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, sk)
	})
	mux.HandleFunc("PUT /api/skips/{key...}", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			IntroStart *float64 `json:"intro_start"`
			IntroEnd   *float64 `json:"intro_end"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			httpError(w, http.StatusBadRequest, err)
			return
		}
		if err := s.db.SetSkips(r.PathValue("key"), body.IntroStart, body.IntroEnd); err != nil {
			httpError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	// ---- theme ----
	mux.HandleFunc("GET /api/theme", func(w http.ResponseWriter, r *http.Request) {
		v, ok, err := s.db.GetSetting("theme")
		if err != nil {
			httpError(w, http.StatusInternalServerError, err)
			return
		}
		if !ok {
			writeJSON(w, http.StatusOK, map[string]any{})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, v)
	})
	mux.HandleFunc("PUT /api/theme", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 64*1024))
		if err != nil {
			httpError(w, http.StatusBadRequest, err)
			return
		}
		// Validate it's JSON before storing.
		var v any
		if err := json.Unmarshal(body, &v); err != nil {
			httpError(w, http.StatusBadRequest, fmt.Errorf("body must be a JSON object"))
			return
		}
		if err := s.db.SetSetting("theme", string(body)); err != nil {
			httpError(w, http.StatusInternalServerError, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	// ---- frontend (built SPA) ----
	mux.HandleFunc("/", s.serveStatic)

	return mux
}

// serveStatic serves the built frontend, falling back to index.html for
// client-side routes.
func (s *Server) serveStatic(w http.ResponseWriter, r *http.Request) {
	upath := filepath.Clean(r.URL.Path)
	if strings.Contains(upath, "..") {
		http.Error(w, "bad path", http.StatusBadRequest)
		return
	}
	full := filepath.Join(s.staticDir, upath)
	if fi, err := os.Stat(full); err == nil && !fi.IsDir() {
		// Hashed asset filenames can be cached hard; everything else
		// (notably index.html, which references them) must revalidate,
		// or a deploy leaves browsers pointing at dead asset hashes.
		if strings.HasPrefix(upath, "/assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		http.ServeFile(w, r, full)
		return
	}
	index := filepath.Join(s.staticDir, "index.html")
	if _, err := os.Stat(index); err != nil {
		http.Error(w, "frontend not built (run: cd web && bun run build)", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFile(w, r, index)
}

// perTypeOrdinal converts a global ffprobe stream index to the per-type
// ordinal ffmpeg's map syntax needs (0:a:N / 0:s:N count streams of that
// type only). Falls back to the index itself when the track is unknown.
func perTypeOrdinal(tracks []probe.Track, globalIdx int) int {
	for i, t := range tracks {
		if t.Index == globalIdx {
			return i
		}
	}
	return globalIdx
}

// localPath resolves a library item id to its /api/local/... URL path.
func (s *Server) localPath(r *http.Request) (string, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return "", fmt.Errorf("bad id")
	}
	items, err := s.db.ListLibrary()
	if err != nil {
		return "", err
	}
	for _, it := range items {
		if it.ID == id {
			if _, err := os.Stat(it.Path); err != nil {
				return "", fmt.Errorf("file missing")
			}
			return "/api/local/" + strconv.FormatInt(id, 10), nil
		}
	}
	return "", fmt.Errorf("library item %d", id)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("delta: json encode: %v", err)
	}
}

func httpError(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]any{"error": err.Error()})
}

var _ = exec.LookPath

// filterStreams applies the configured exclusions and sorts the survivors
// by seeders (most alive first) so playback is most likely to succeed.
func filterStreams(streams []torrentio.Stream, f config.StreamFilter) []torrentio.Stream {
	out := streams[:0:0]
	for _, s := range streams {
		title := s.Title
		// Torrentio's seeders field is frequently stale (0); the real
		// count rides in the release title ("… 👤 42 💾 3.76 GB …").
		// Prefer the title number, fall back to the field.
		seeders := s.Seeders
		if m := titleSeedersRe.FindStringSubmatch(title); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil {
				seeders = n
			}
		}
		if seeders < f.MinSeeders {
			continue
		}
		if resolutionExcluded(title, f.ExcludeResolutions) {
			continue
		}
		if tagsExcluded(title, f.ExcludeTags) {
			continue
		}
		out = append(out, s)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return titleSeeders(out[i].Title) > titleSeeders(out[j].Title)
	})
	return out
}

var titleSeedersRe = regexp.MustCompile(`👤\s*(\d+)`)

// titleSeeders extracts the seeder count embedded in a release title;
// 0 when the title carries no count.
func titleSeeders(title string) int {
	if m := titleSeedersRe.FindStringSubmatch(title); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil {
			return n
		}
	}
	return 0
}

var resolutionRe = regexp.MustCompile(`(?i)\b(2160p|1440p|1080p|720p|480p|4k|uhd)\b`)

func resolutionExcluded(title string, excluded []string) bool {
	if len(excluded) == 0 {
		return false
	}
	m := resolutionRe.FindString(title)
	if m == "" {
		return false
	}
	res := strings.ToLower(m)
	if res == "4k" || res == "uhd" {
		res = "2160p"
	}
	for _, e := range excluded {
		e = strings.ToLower(strings.TrimSpace(e))
		if e == "" {
			continue
		}
		if e == "4k" || e == "uhd" {
			e = "2160p"
		}
		if e == res {
			return true
		}
	}
	return false
}

func tagsExcluded(title string, tags []string) bool {
	for _, tag := range tags {
		tag = strings.TrimSpace(tag)
		if tag == "" {
			continue
		}
		re, err := regexp.Compile(`(?i)\b` + regexp.QuoteMeta(tag) + `\b`)
		if err != nil {
			continue
		}
		if re.MatchString(title) {
			return true
		}
	}
	return false
}

// ---- PGS helpers ----

// pgsDir is the cache directory for a decoded PGS track.
func (s *Server) pgsDir(hash string, idx, ord int) string {
	// pgs2: bumped when the decoder's output changed (color fix), so stale
	// caches from older versions are ignored rather than served.
	return filepath.Join(s.cfg.ResolvedDataDir(), "subs", "pgs2", hash, fmt.Sprintf("%d_%d", idx, ord))
}

// pgsCues returns the decoded cue list for a PGS track, extracting (and
// caching) it on first use.
func (s *Server) pgsCues(ctx context.Context, hash string, idx, ord int, inputURL string) ([]pgsCueJSON, error) {
	dir := s.pgsDir(hash, idx, ord)
	manifest := filepath.Join(dir, "cues.json")
	if b, err := os.ReadFile(manifest); err == nil {
		var cues []pgsCueJSON
		if json.Unmarshal(b, &cues) == nil && len(cues) > 0 {
			return cues, nil
		}
	}

	packets, err := pgs.FetchPackets(ctx, inputURL, ord)
	if err != nil {
		return nil, err
	}
	cues, err := pgs.Decode(packets)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	out := make([]pgsCueJSON, 0, len(cues))
	for i, c := range cues {
		file := fmt.Sprintf("%05d.png", i)
		if c.PNG != nil {
			if err := os.WriteFile(filepath.Join(dir, file), c.PNG, 0o644); err != nil {
				return nil, err
			}
			out = append(out, pgsCueJSON{Start: c.Start, File: file})
		}
		// Blank cues are timing boundaries only; they need no file.
	}
	manifestBytes, _ := json.Marshal(out)
	_ = os.WriteFile(manifest, manifestBytes, 0o644)
	return out, nil
}

type pgsCueJSON struct {
	Start float64 `json:"t"`
	File  string  `json:"file"`
}

func safeArtifactName(name string) bool {
	if name == "" || len(name) > 32 {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || c == '.') {
			return false
		}
	}
	return !strings.Contains(name, "..")
}
