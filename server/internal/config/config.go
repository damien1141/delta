// Package config loads and saves the Delta server configuration.
//
// The config lives as JSON at ~/.config/delta/config.json (overridable with
// DELTA_CONFIG). Everything the server needs to run — library paths, addon
// endpoints, the data directory for torrent storage — is here.
package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	DefaultTorrentio   = "https://torrentio.strem.fun"
	DefaultCinemeta    = "https://v3-cinemeta.strem.io"
	DefaultPort        = 9003
	DefaultTorrentPort = 42069 // BitTorrent listen port
)

// Config is the whole server configuration.
type Config struct {
	Port         int      `json:"port"`
	DataDir      string   `json:"data_dir"`
	LibraryPaths []string `json:"library_paths"`

	TorrentioURL string `json:"torrentio_url"`
	CinemetaURL  string `json:"cinemeta_url"`
	TmdbAPIKey   string `json:"tmdb_api_key"` // optional: enables TMDB search

	TorrentPort int `json:"torrent_port"` // BitTorrent listen port (0 = random)

	Trackers []string `json:"trackers"`

	StreamFilter StreamFilter `json:"stream_filter"`

	path string `json:"-"`
}

// StreamFilter narrows Torrentio results before they reach the UI.
type StreamFilter struct {
	// ExcludeResolutions: titles containing one of these are dropped
	// ("2160p", "1080p", "720p", "480p", "4k"...).
	ExcludeResolutions []string `json:"exclude_resolutions"`
	// ExcludeTags: word-boundary, case-insensitive matches against the
	// release title ("cam", "ts", "hdtv", "x265", "hevc", "upscaled"...).
	ExcludeTags []string `json:"exclude_tags"`
	// MinSeeders drops results below this seeder count (0 = no filtering).
	MinSeeders int `json:"min_seeders"`
}

var saveMu sync.Mutex

var defaults = Config{
	Port:         DefaultPort,
	DataDir:      "~/.local/share/delta",
	TorrentioURL: DefaultTorrentio,
	CinemetaURL:  DefaultCinemeta,
	StreamFilter: StreamFilter{MinSeeders: 1},
	Trackers: []string{
		"udp://tracker.opentrackr.org:1337/announce",
		"udp://open.stealth.si:80/announce",
		"udp://tracker.torrent.eu.org:451/announce",
		"udp://exodus.desync.com:6969/announce",
		"udp://tracker.openbittorrent.com:6969/announce",
		"udp://tracker.dler.org:6969/announce",
	},
}

func ConfigPath() string {
	if p := os.Getenv("DELTA_CONFIG"); p != "" {
		return p
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "delta", "config.json")
}

// Load reads the config file, filling gaps with defaults. A missing file is
// not an error: the defaults are usable out of the box.
func Load() (*Config, error) {
	path := ConfigPath()
	c := defaults
	data, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(data, &c); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if c.Port == 0 {
		c.Port = DefaultPort
	}
	if c.TorrentioURL == "" {
		c.TorrentioURL = DefaultTorrentio
	}
	if c.CinemetaURL == "" {
		c.CinemetaURL = DefaultCinemeta
	}
	if len(c.Trackers) == 0 {
		c.Trackers = defaults.Trackers
	}
	if c.TorrentPort == 0 {
		c.TorrentPort = DefaultTorrentPort
	}
	c.Normalize()
	c.path = path
	return &c, nil
}

// Normalize fills nil slices with empty ones so the JSON surface never
// contains nulls (which would crash consumers that call .includes/.map).
func (c *Config) Normalize() {
	if c.StreamFilter.ExcludeResolutions == nil {
		c.StreamFilter.ExcludeResolutions = []string{}
	}
	if c.StreamFilter.ExcludeTags == nil {
		c.StreamFilter.ExcludeTags = []string{}
	}
}

// Save writes the config back to its file (creating parent dirs).
func (c *Config) Save() error {
	saveMu.Lock()
	defer saveMu.Unlock()
	if c.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(c.path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(c.path, data, 0o600)
}

// ResolvedDataDir expands ~ in the configured data directory.
func (c *Config) ResolvedDataDir() string {
	d := c.DataDir
	if d == "" {
		d = defaults.DataDir
	}
	if strings.HasPrefix(d, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			d = filepath.Join(home, d[2:])
		}
	}
	return d
}
