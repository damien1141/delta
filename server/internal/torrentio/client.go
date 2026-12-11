// Package torrentio is a client for a Torrentio Stremio addon instance:
// given a title id, it returns the torrent streams (infoHash + file index)
// available for it.
package torrentio

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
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
		http: &http.Client{Timeout: 30 * time.Second},
	}
}

// Stream is one torrent result from Torrentio.
type Stream struct {
	Name     string `json:"name"`
	Title    string `json:"title"`
	InfoHash string `json:"infoHash"`
	FileIdx  int    `json:"fileIdx"`
	Size     int64  `json:"size"`
	Seeders  int    `json:"seeders"`
	URL      string `json:"url,omitempty"` // debrid/https streams
}

// Streams queries the addon for a title. mediaType is "movie" or "series";
// id is the Cinemeta id (e.g. "tt1375666" or "tt0944947:1:5" for an episode).
func (c *Client) Streams(mediaType, id string) ([]Stream, error) {
	// Episode ids look like "tt0903747:1:1". ':' is a valid path character
	// and torrentio decodes it, so escape the id as-is — pre-encoding ':'
	// to %3A would then be double-escaped by PathEscape into %253A and
	// match nothing.
	u := fmt.Sprintf("%s/stream/%s/%s.json", c.base,
		url.PathEscape(mediaType), url.PathEscape(id))
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "delta/1.0")
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 512))
		return nil, fmt.Errorf("torrentio %s: %s: %s", u, res.Status, strings.TrimSpace(string(body)))
	}
	var resp struct {
		Streams []Stream `json:"streams"`
	}
	if err := json.NewDecoder(res.Body).Decode(&resp); err != nil {
		return nil, err
	}
	return resp.Streams, nil
}
