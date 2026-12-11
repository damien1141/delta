// Package probe lists the audio/subtitle tracks inside a stream by pointing
// ffprobe at the server's own streaming endpoint (the engine serves the file
// over HTTP with range support, so ffprobe can read its header and stream
// listing without a local copy). Results are cached per hash+file.
package probe

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Track struct {
	Index    int    `json:"index"`
	Codec    string `json:"codec,omitempty"`
	Lang     string `json:"lang,omitempty"`
	Title    string `json:"title,omitempty"`
	Channels int    `json:"channels,omitempty"`
	Kind     string `json:"kind,omitempty"` // "audio" or "subtitle"
}

type Info struct {
	Duration float64 `json:"duration,omitempty"`
	Audio    []Track `json:"audio"`
	Subs     []Track `json:"subs"`
}

type ffprobeStream struct {
	Index     int    `json:"index"`
	CodecName string `json:"codec_name"`
	CodecType string `json:"codec_type"`
	Channels  int    `json:"channels"`
	Tags      struct {
		Language string `json:"language"`
		Title    string `json:"title"`
	} `json:"tags"`
}

type ffprobeOut struct {
	Format struct {
		Duration string `json:"duration"`
	} `json:"format"`
	Streams []ffprobeStream `json:"streams"`
}

type Cache struct {
	mu      sync.Mutex
	entries map[string]cacheEntry
	baseURL string
}

type cacheEntry struct {
	info Info
	at   time.Time
}

const cacheTTL = 15 * time.Minute

func NewCache(baseURL string) *Cache {
	return &Cache{entries: map[string]cacheEntry{}, baseURL: baseURL}
}

// Tracks returns the audio/subtitle tracks of a streamed file. streamURL is
// the full URL ffprobe should read (the server's own /api/stream endpoint).
func (c *Cache) Tracks(ctx context.Context, streamURL string) (Info, error) {
	c.mu.Lock()
	if e, ok := c.entries[streamURL]; ok && time.Since(e.at) < cacheTTL {
		c.mu.Unlock()
		return e.info, nil
	}
	c.mu.Unlock()

	if _, err := exec.LookPath("ffprobe"); err != nil {
		return Info{}, fmt.Errorf("ffprobe not installed")
	}
	ctx, cancel := context.WithTimeout(ctx, 300*time.Second)
	defer cancel()

	out, err := exec.CommandContext(ctx, "ffprobe",
		"-v", "error",
		"-print_format", "json",
		"-show_format", "-show_streams",
		streamURL).Output()
	if err != nil {
		return Info{}, fmt.Errorf("ffprobe: %w", err)
	}
	var fp ffprobeOut
	if err := json.Unmarshal(out, &fp); err != nil {
		return Info{}, err
	}

	info := Info{Audio: []Track{}, Subs: []Track{}}
	if d, err := strconv.ParseFloat(fp.Format.Duration, 64); err == nil {
		info.Duration = d
	}
	for _, s := range fp.Streams {
		t := Track{Index: s.Index, Codec: s.CodecName, Lang: s.Tags.Language, Title: s.Tags.Title}
		switch s.CodecType {
		case "audio":
			t.Kind = "audio"
			t.Channels = s.Channels
			info.Audio = append(info.Audio, t)
		case "subtitle":
			t.Kind = "subtitle"
			info.Subs = append(info.Subs, t)
		}
	}

	c.mu.Lock()
	c.entries[streamURL] = cacheEntry{info: info, at: time.Now()}
	c.mu.Unlock()
	return info, nil
}

// StreamURLFor builds the URL of the server's own stream endpoint, used as
// ffprobe/ffmpeg input.
func StreamURLFor(baseURL, hash string, fileIdx int) string {
	return fmt.Sprintf("%s/api/stream/%s/%d", strings.TrimRight(baseURL, "/"), hash, fileIdx)
}
