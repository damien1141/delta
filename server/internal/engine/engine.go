// Package engine runs the torrent session: it turns an infoHash into a
// running torrent (anacrolix/torrent), selects the requested file, and
// serves its bytes over HTTP with seek-aware piece priority — the head of
// the file downloads first so playback starts immediately.
package engine

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"delta/internal/remux"
)

// Engine owns one torrent.Client and the set of live torrents.
type Engine struct {
	client  *torrent.Client
	dataDir string

	mu       sync.Mutex
	sessions map[string]*session // keyed by info hash (hex)
	trackers []string
}

type session struct {
	torrent *torrent.Torrent
	file    *torrent.File
	name    string
	size    int64
	dir     string // per-torrent storage dir, removed on drop

	refcount int
	lastUse  time.Time
}

type Options struct {
	DataDir    string
	Trackers   []string
	ListenPort int
}

func New(opts Options) (*Engine, error) {
	// Nothing persists between runs: each torrent gets its own directory
	// under DataDir (so drops can delete it cleanly), and the startup sweep
	// below removes whatever a previous run left behind. Streaming needs
	// only the pieces currently in flight — the disk stays lean.
	sweep(opts.DataDir)

	newClient := func(listenAddr string) (*torrent.Client, error) {
		cfg := torrent.NewDefaultClientConfig()
		cfg.DataDir = opts.DataDir
		cfg.DefaultStorage = storage.NewFileOpts(storage.NewFileClientOpts{
			ClientBaseDir: opts.DataDir,
			TorrentDirMaker: func(baseDir string, _ *metainfo.Info, infoHash metainfo.Hash) string {
				return filepath.Join(baseDir, infoHash.HexString())
			},
		})
		cfg.Seed = false // we stream; the janitor drops torrents when idle
		cfg.NoDHT = false
		if listenAddr != "" {
			cfg.SetListenAddr(listenAddr)
		}
		return torrent.NewClient(cfg)
	}
	listen := fmt.Sprintf(":%d", opts.ListenPort)
	c, err := newClient(listen)
	if err != nil {
		// Port taken (another Delta instance, or something else): fall back
		// to a random port — incoming peer connections are not essential
		// for a streaming client.
		if !strings.Contains(err.Error(), "address already in use") {
			return nil, fmt.Errorf("torrent client: %w", err)
		}
		log.Printf("delta: torrent port %s in use — falling back to a random port", listen)
		c, err = newClient(":0")
		if err != nil {
			return nil, fmt.Errorf("torrent client: %w", err)
		}
	}
	e := &Engine{client: c, dataDir: opts.DataDir, sessions: map[string]*session{}, trackers: opts.Trackers}
	go e.janitor()
	return e, nil
}

func (e *Engine) Close() { e.client.Close() }

// Magnet builds a magnet URI for an info hash, appending the configured
// public trackers so metadata and peers are found quickly.
func (e *Engine) Magnet(hash, name string) string {
	var b strings.Builder
	b.WriteString("magnet:?xt=urn:btih:")
	b.WriteString(hash)
	if name != "" {
		b.WriteString("&dn=")
		b.WriteString(url.QueryEscape(name))
	}
	for _, tr := range e.trackers {
		b.WriteString("&tr=")
		b.WriteString(url.QueryEscape(tr))
	}
	return b.String()
}

// sessionKey identifies a (torrent, file) pair: the same infohash can be
// streamed from different files concurrently, and each needs its own
// session (the file — not just the torrent — is what gets served).
func sessionKey(hash string, fileIdx int) string {
	return hash + ":" + strconv.Itoa(fileIdx)
}

// get returns a live session for the hash+file, adding the torrent if
// needed. fileIdx selects which file inside the torrent (Torrentio's
// fileIdx).
func (e *Engine) get(ctx context.Context, hash string, fileIdx int, name string) (*session, error) {
	key := sessionKey(hash, fileIdx)
	e.mu.Lock()
	if s, ok := e.sessions[key]; ok {
		s.refcount++
		s.lastUse = time.Now()
		e.mu.Unlock()
		return s, nil
	}
	e.mu.Unlock()

	t, err := e.client.AddMagnet(e.Magnet(hash, name))
	if err != nil {
		return nil, fmt.Errorf("add magnet: %w", err)
	}
	select {
	case <-t.GotInfo():
	case <-ctx.Done():
		t.Drop()
		return nil, ctx.Err()
	case <-time.After(90 * time.Second):
		t.Drop()
		return nil, fmt.Errorf("timed out fetching torrent metadata for %s", shortHash(hash))
	}

	files := t.Files()
	if fileIdx < 0 || fileIdx >= len(files) {
		t.Drop()
		return nil, fmt.Errorf("file index %d out of range (torrent has %d files)", fileIdx, len(files))
	}
	f := files[fileIdx]
	// NOTE: no f.Download() here — piece priority is managed per-stream by
	// the window pump in ServeFile, so only what playback needs (plus a
	// bounded readahead) is fetched, in file order.

	s := &session{
		torrent:  t,
		file:     f,
		name:     filepath.Base(f.DisplayPath()),
		size:     f.Length(),
		dir:      filepath.Join(e.dataDir, hash),
		refcount: 1,
		lastUse:  time.Now(),
	}
	e.mu.Lock()
	e.sessions[key] = s
	e.mu.Unlock()
	return s, nil
}

func (e *Engine) release(hash string, fileIdx int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if s, ok := e.sessions[sessionKey(hash, fileIdx)]; ok {
		s.refcount--
		s.lastUse = time.Now()
	}
}

// Drop removes all sessions for a hash (stops seeding/download) and
// deletes the torrent's data from disk.
func (e *Engine) Drop(hash string) {
	e.mu.Lock()
	var dropped []*session
	for key, s := range e.sessions {
		if strings.HasPrefix(key, hash+":") {
			dropped = append(dropped, s)
			delete(e.sessions, key)
		}
	}
	e.mu.Unlock()
	for _, s := range dropped {
		if s.refcount <= 0 {
			e.dropIfUnreferenced(s)
		}
	}
}

// dropSessionIn janitor path: detach + delete when nothing else uses it.
func (e *Engine) dropIfUnreferenced(s *session) {
	e.mu.Lock()
	for _, other := range e.sessions {
		if other != s && other.torrent == s.torrent {
			e.mu.Unlock()
			return
		}
	}
	e.mu.Unlock()
	s.torrent.Drop()
	if s.dir != "" {
		if err := os.RemoveAll(s.dir); err != nil {
			log.Printf("delta: cleanup %s: %v", s.dir, err)
		}
	}
}

// sweep deletes everything under the torrents dir except the piece-completion
// database — streamed data never outlives a run.
func sweep(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), ".torrent.db") {
			continue
		}
		if err := os.RemoveAll(filepath.Join(dir, ent.Name())); err != nil {
			log.Printf("delta: startup sweep %s: %v", ent.Name(), err)
		}
	}
}

// janitor drops torrents that have been idle for a while and aren't being
// streamed, so the session doesn't grow without bound.
func (e *Engine) janitor() {
	for {
		time.Sleep(time.Minute)
		e.mu.Lock()
		var dead []string
		for key, s := range e.sessions {
			if s.refcount <= 0 && time.Since(s.lastUse) > 10*time.Minute {
				dead = append(dead, key)
				delete(e.sessions, key)
				e.dropIfUnreferenced(s)
			}
		}
		e.mu.Unlock()
		for _, h := range dead {
			log.Printf("delta: dropped idle session %s", h)
		}
	}
}

// FileList describes the files inside a loaded torrent.
type FileList struct {
	Files []FileInfo `json:"files"`
}

type FileInfo struct {
	Index int    `json:"index"`
	Path  string `json:"path"`
	Size  int64  `json:"size"`
}

// Files lists the files of a torrent, loading it if necessary.
func (e *Engine) Files(ctx context.Context, hash string) (*FileList, error) {
	e.mu.Lock()
	// Any session for this hash has the torrent loaded; the file listing
	// doesn't depend on which file is selected.
	var s *session
	for _, cand := range e.sessions {
		if cand.torrent.InfoHash().HexString() == hash {
			s = cand
			break
		}
	}
	e.mu.Unlock()
	if s == nil {
		var err error
		s, err = e.get(ctx, hash, 0, "")
		if err != nil {
			return nil, err
		}
		defer e.release(hash, 0)
	}
	out := &FileList{}
	for i, f := range s.torrent.Files() {
		out.Files = append(out.Files, FileInfo{Index: i, Path: f.DisplayPath(), Size: f.Length()})
	}
	return out, nil
}

// ServeFile streams one file of a torrent over HTTP, honoring Range
// requests. Piece priority follows the requested range so seeking is
// responsive: pieces covering the range download "now", the rest keep
// whatever priority the file already has.
func (e *Engine) ServeFile(w http.ResponseWriter, r *http.Request, hash string, fileIdx int) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()

	s, err := e.get(ctx, hash, fileIdx, "")
	if err != nil {
		http.Error(w, err.Error(), http.StatusGatewayTimeout)
		return
	}
	defer e.release(hash, fileIdx)

	size := s.size
	reader := s.file.NewReader()
	defer reader.Close()
	reader.SetReadahead(8 << 20) // 8 MiB readahead for smooth playback

	// Parse the Range header ourselves so the window pump can start from
	// the requested offset.
	start, end := int64(0), size-1
	status := http.StatusOK
	if rg := r.Header.Get("Range"); rg != "" {
		if s2, e2, ok := parseRange(rg, size); ok {
			start, end, status = s2, e2, http.StatusPartialContent
		}
	}

	length := end - start + 1
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Type", contentType(s.name))
	w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
	if status == http.StatusPartialContent {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, size))
	}
	w.WriteHeader(status)

	if _, err := reader.Seek(start, io.SeekStart); err != nil {
		log.Printf("delta: seek failed for %s: %v", shortHash(hash), err)
		return
	}

	// Stream with a sliding download window: pieces around the read head
	// download "now", a bounded readahead follows, everything else stays
	// untouched. The torrent is fetched in file order, just-in-time —
	// playback starts after a few MB, not after the whole file.
	pump := newWindowPump(s, start)
	cw := &countingWriter{w: w}
	stop := make(chan struct{})
	defer close(stop)
	go pump.run(cw, stop)
	io.CopyN(cw, reader, length)
}

// ---- sliding download window ----

const (
	// Pieces within this many bytes of the read head download "now".
	streamNowWindow = 24 << 20
	// Readahead band beyond the now-window.
	streamAheadWindow = 48 << 20
	// How often the pump re-syncs priorities.
	streamPumpInterval = 300 * time.Millisecond
)

// windowPump raises piece priority in file order around the current read
// position. Frontiers only move forward (reads are sequential), so each
// tick touches only the new frontier — no per-piece sweeps.
type windowPump struct {
	t         *torrent.Torrent
	fileBegin int64
	fileEnd   int64
	fileOff   int64
	pieceLen  int64

	nowFrontier   int64 // absolute piece index up to which Now is set
	aheadFrontier int64 // absolute piece index up to which Readahead is set
}

func newWindowPump(s *session, start int64) *windowPump {
	t := s.torrent
	p := &windowPump{
		t:         t,
		fileBegin: int64(s.file.BeginPieceIndex()),
		fileEnd:   int64(s.file.EndPieceIndex()),
		fileOff:   s.file.Offset(),
		pieceLen:  int64(t.Info().PieceLength),
	}
	if p.pieceLen <= 0 {
		p.pieceLen = 1 << 20
	}
	// Seed the frontiers at the read position so the pump starts pulling
	// immediately, before the first read completes.
	p.sync(s.file.Offset()+start, true)
	return p
}

func (p *windowPump) sync(absPos int64, initial bool) {
	if p.pieceLen <= 0 {
		return
	}
	targetNow := absPos/p.pieceLen + int64(streamNowWindow)/p.pieceLen
	targetAhead := targetNow + int64(streamAheadWindow)/p.pieceLen
	if targetNow > p.fileEnd {
		targetNow = p.fileEnd
	}
	if targetAhead > p.fileEnd {
		targetAhead = p.fileEnd
	}
	if targetNow > p.nowFrontier {
		from := p.nowFrontier
		if initial {
			from = p.fileBegin
		}
		for i := from; i < targetNow; i++ {
			p.t.Piece(int(i)).SetPriority(torrent.PiecePriorityNow)
		}
		p.nowFrontier = targetNow
	}
	if targetAhead > p.aheadFrontier {
		from := p.aheadFrontier
		if initial {
			from = p.nowFrontier
		}
		for i := from; i < targetAhead; i++ {
			p.t.Piece(int(i)).SetPriority(torrent.PiecePriorityReadahead)
		}
		p.aheadFrontier = targetAhead
	}
}

// run pumps priorities until stop is closed.
func (p *windowPump) run(cw *countingWriter, stop <-chan struct{}) {
	ticker := time.NewTicker(streamPumpInterval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			p.sync(p.fileOff+atomic.LoadInt64(&cw.n), false)
		}
	}
}

// countingWriter tracks how many bytes have been written downstream, so the
// pump knows the read head.
type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	atomic.AddInt64(&c.n, int64(n))
	return n, err
}

// parseRange parses a single "bytes=a-b" or "bytes=a-" Range header.
func parseRange(h string, size int64) (start, end int64, ok bool) {
	if !strings.HasPrefix(h, "bytes=") {
		return 0, 0, false
	}
	spec := strings.TrimPrefix(h, "bytes=")
	if strings.Contains(spec, ",") {
		return 0, 0, false // multipart ranges: not worth it for video
	}
	dash := strings.Index(spec, "-")
	if dash < 0 {
		return 0, 0, false
	}
	a, errA := strconv.ParseInt(strings.TrimSpace(spec[:dash]), 10, 64)
	bStr := strings.TrimSpace(spec[dash+1:])
	if errA != nil || a < 0 || a >= size {
		return 0, 0, false
	}
	if bStr == "" {
		return a, size - 1, true
	}
	b, errB := strconv.ParseInt(bStr, 10, 64)
	if errB != nil || b < a {
		return 0, 0, false
	}
	if b >= size {
		b = size - 1
	}
	return a, b, true
}

func contentType(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".mkv":
		return "video/x-matroska"
	case ".webm":
		return "video/webm"
	case ".mov":
		return "video/quicktime"
	case ".ts", ".m2ts":
		return "video/mp2t"
	case ".srt":
		return "text/plain; charset=utf-8"
	case ".vtt":
		return "text/vtt"
	case ".ass", ".ssa":
		return "text/plain; charset=utf-8"
	default:
		return "application/octet-stream"
	}
}

// shortHash renders an info hash safely for log/error messages.
func shortHash(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

// ServeSubFile streams a subtitle file out of the torrent. SRT content is
// converted to WebVTT on the fly so the browser's <track> element can use
// it; VTT/ASS pass through unchanged.
func (e *Engine) ServeSubFile(w http.ResponseWriter, r *http.Request, hash string, fileIdx int) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	s, err := e.get(ctx, hash, fileIdx, "")
	if err != nil {
		http.Error(w, err.Error(), http.StatusGatewayTimeout)
		return
	}
	defer e.release(hash, fileIdx)
	reader := s.file.NewReader()
	defer reader.Close()
	data, err := io.ReadAll(reader)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if strings.HasSuffix(strings.ToLower(s.name), ".srt") {
		data = []byte(remux.SRTToVTT(string(data)))
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Write(data)
}

// Progress reports download state for a loaded torrent, for the player's
// status display. Found is false when the torrent isn't loaded (or hasn't
// finished fetching its metadata yet).
type Progress struct {
	Found     bool  `json:"found"`
	Completed int64 `json:"completed"`
	Total     int64 `json:"total"`
}

func (e *Engine) Progress(hash string, fileIdx int) Progress {
	e.mu.Lock()
	s, ok := e.sessions[sessionKey(hash, fileIdx)]
	e.mu.Unlock()
	if !ok || s.file == nil {
		return Progress{}
	}
	return Progress{Found: true, Completed: s.file.BytesCompleted(), Total: s.size}
}
