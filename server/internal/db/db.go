// Package db owns the SQLite storage: the local library index, watch
// history, skip markers, and key/value settings (theme overrides live here).
package db

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

type DB struct {
	*sql.DB
}

// Open creates (or opens) the SQLite database under the data directory.
func Open(dataDir string) (*DB, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, err
	}
	sqlDB, err := sql.Open("sqlite", filepath.Join(dataDir, "delta.db"))
	if err != nil {
		return nil, err
	}
	sqlDB.SetMaxOpenConns(1) // sqlite: one writer at a time
	d := &DB{sqlDB}
	if err := d.migrate(); err != nil {
		return nil, err
	}
	return d, nil
}

func (d *DB) migrate() error {
	schema := `
CREATE TABLE IF NOT EXISTS library (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	path        TEXT NOT NULL UNIQUE,
	title       TEXT NOT NULL,
	year        INTEGER,
	media_type  TEXT NOT NULL DEFAULT 'movie',
	season      INTEGER,
	episode     INTEGER,
	quality     TEXT,
	size        INTEGER,
	added_at    TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS history (
	media_key   TEXT PRIMARY KEY,
	position    REAL NOT NULL DEFAULT 0,
	duration    REAL NOT NULL DEFAULT 0,
	completed   INTEGER NOT NULL DEFAULT 0,
	updated_at  TEXT NOT NULL,
	src_hash    TEXT,
	src_idx     INTEGER
);
CREATE TABLE IF NOT EXISTS skips (
	media_key   TEXT PRIMARY KEY,
	intro_start REAL,
	intro_end   REAL
);
CREATE TABLE IF NOT EXISTS settings (
	key         TEXT PRIMARY KEY,
	value       TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS mylist (
	id          TEXT NOT NULL,
	media_type  TEXT NOT NULL,
	title       TEXT NOT NULL,
	year        INTEGER,
	poster      TEXT,
	added_at    TEXT NOT NULL,
	PRIMARY KEY (media_type, id)
);`
	if _, err := d.Exec(schema); err != nil {
		return err
	}
	// Additive migrations for databases created before a column existed.
	d.Exec(`ALTER TABLE history ADD COLUMN src_hash TEXT`)   // ignore: exists
	d.Exec(`ALTER TABLE history ADD COLUMN src_idx INTEGER`) // ignore: exists
	return nil
}

// ---- library ----

type LibraryItem struct {
	ID        int64   `json:"id"`
	Path      string  `json:"path"`
	Title     string  `json:"title"`
	Year      int     `json:"year,omitempty"`
	MediaType string  `json:"media_type"`
	Season    int     `json:"season,omitempty"`
	Episode   int     `json:"episode,omitempty"`
	Quality   string  `json:"quality,omitempty"`
	Size      int64   `json:"size,omitempty"`
	AddedAt   string  `json:"added_at"`
	Watched   float64 `json:"watched,omitempty"` // 0..1 progress from history
}

func (d *DB) UpsertLibraryItem(it LibraryItem) error {
	_, err := d.Exec(`INSERT INTO library (path,title,year,media_type,season,episode,quality,size,added_at)
		VALUES (?,?,?,?,?,?,?,?,?)
		ON CONFLICT(path) DO UPDATE SET title=excluded.title, year=excluded.year,
			media_type=excluded.media_type, season=excluded.season, episode=excluded.episode,
			quality=excluded.quality, size=excluded.size`,
		it.Path, it.Title, nullableInt(it.Year), it.MediaType, nullableInt(it.Season),
		nullableInt(it.Episode), it.Quality, it.Size, it.AddedAt)
	return err
}

func (d *DB) DeleteLibraryItem(id int64) error {
	_, err := d.Exec(`DELETE FROM library WHERE id=?`, id)
	return err
}

func (d *DB) DeleteLibraryItemByPath(path string) error {
	_, err := d.Exec(`DELETE FROM library WHERE path=?`, path)
	return err
}

func (d *DB) ListLibrary() ([]LibraryItem, error) {
	rows, err := d.Query(`SELECT id,path,title,year,media_type,season,episode,quality,size,added_at
		FROM library ORDER BY title COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LibraryItem
	for rows.Next() {
		var it LibraryItem
		var year, season, episode sql.NullInt64
		if err := rows.Scan(&it.ID, &it.Path, &it.Title, &year, &it.MediaType, &season, &episode,
			&it.Quality, &it.Size, &it.AddedAt); err != nil {
			return nil, err
		}
		it.Year = int(year.Int64)
		it.Season = int(season.Int64)
		it.Episode = int(episode.Int64)
		out = append(out, it)
	}
	return out, rows.Err()
}

func nullableInt(v int) any {
	if v == 0 {
		return nil
	}
	return v
}

// ---- watch history ----

type HistoryEntry struct {
	MediaKey  string  `json:"media_key"`
	Position  float64 `json:"position"`
	Duration  float64 `json:"duration"`
	Completed int     `json:"completed"`
	Updated   string  `json:"updated_at"`
	SrcHash   string  `json:"src_hash,omitempty"`
	SrcIdx    int     `json:"src_idx,omitempty"`
}

func (d *DB) SetHistory(key string, position, duration float64, srcHash string, srcIdx int) error {
	completed := 0
	if duration > 0 && position/duration >= 0.9 {
		completed = 1
	}
	var hash any
	var idx any
	if srcHash != "" {
		hash, idx = srcHash, srcIdx
	}
	_, err := d.Exec(`INSERT INTO history (media_key,position,duration,completed,updated_at,src_hash,src_idx)
		VALUES (?,?,?,?,?,?,?)
		ON CONFLICT(media_key) DO UPDATE SET position=excluded.position,
			duration=excluded.duration, completed=excluded.completed, updated_at=excluded.updated_at,
			src_hash=COALESCE(excluded.src_hash, src_hash), src_idx=COALESCE(excluded.src_idx, src_idx)`,
		key, position, duration, completed, time.Now().UTC().Format(time.RFC3339), hash, idx)
	return err
}

func (d *DB) GetHistory(key string) (HistoryEntry, bool, error) {
	var h HistoryEntry
	var srcHash sql.NullString
	var srcIdx sql.NullInt64
	err := d.QueryRow(`SELECT media_key,position,duration,completed,updated_at,src_hash,src_idx FROM history WHERE media_key=?`, key).
		Scan(&h.MediaKey, &h.Position, &h.Duration, &h.Completed, &h.Updated, &srcHash, &srcIdx)
	if err == sql.ErrNoRows {
		return h, false, nil
	}
	if err == nil {
		h.SrcHash, h.SrcIdx = srcHash.String, int(srcIdx.Int64)
	}
	return h, err == nil, err
}

// ContinueWatching returns in-flight history entries (started, not finished),
// newest first.
func (d *DB) ContinueWatching(limit int) ([]HistoryEntry, error) {
	rows, err := d.Query(`SELECT media_key,position,duration,completed,updated_at,src_hash,src_idx FROM history
		WHERE completed=0 AND position>5 ORDER BY updated_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HistoryEntry
	for rows.Next() {
		var h HistoryEntry
		var srcHash sql.NullString
		var srcIdx sql.NullInt64
		if err := rows.Scan(&h.MediaKey, &h.Position, &h.Duration, &h.Completed, &h.Updated, &srcHash, &srcIdx); err != nil {
			return nil, err
		}
		h.SrcHash, h.SrcIdx = srcHash.String, int(srcIdx.Int64)
		out = append(out, h)
	}
	return out, rows.Err()
}

func (d *DB) DeleteHistory(key string) error {
	_, err := d.Exec(`DELETE FROM history WHERE media_key=?`, key)
	return err
}

// ---- skip markers ----

type Skips struct {
	MediaKey   string   `json:"media_key"`
	IntroStart *float64 `json:"intro_start"`
	IntroEnd   *float64 `json:"intro_end"`
}

func (d *DB) GetSkips(key string) (Skips, error) {
	s := Skips{MediaKey: key}
	var start, end sql.NullFloat64
	err := d.QueryRow(`SELECT intro_start,intro_end FROM skips WHERE media_key=?`, key).
		Scan(&start, &end)
	if err != nil && err != sql.ErrNoRows {
		return s, err
	}
	if start.Valid {
		s.IntroStart = &start.Float64
	}
	if end.Valid {
		s.IntroEnd = &end.Float64
	}
	return s, nil
}

func (d *DB) SetSkips(key string, start, end *float64) error {
	_, err := d.Exec(`INSERT INTO skips (media_key,intro_start,intro_end) VALUES (?,?,?)
		ON CONFLICT(media_key) DO UPDATE SET intro_start=excluded.intro_start, intro_end=excluded.intro_end`,
		key, start, end)
	return err
}

// ---- settings (theme, etc.) ----

func (d *DB) GetSetting(key string) (string, bool, error) {
	var v string
	err := d.QueryRow(`SELECT value FROM settings WHERE key=?`, key).Scan(&v)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	return v, err == nil, err
}

func (d *DB) SetSetting(key, value string) error {
	_, err := d.Exec(`INSERT INTO settings (key,value) VALUES (?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

var _ = fmt.Sprintf

// ---- my list (streaming watchlist) ----

type MyListItem struct {
	ID        string `json:"id"`
	MediaType string `json:"media_type"`
	Title     string `json:"title"`
	Year      int    `json:"year,omitempty"`
	Poster    string `json:"poster,omitempty"`
	AddedAt   string `json:"added_at"`
}

func (d *DB) AddMyListItem(it MyListItem) error {
	_, err := d.Exec(
		`INSERT INTO mylist (id, media_type, title, year, poster, added_at)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(media_type, id) DO UPDATE SET title=excluded.title, year=excluded.year, poster=excluded.poster`,
		it.ID, it.MediaType, it.Title, it.Year, it.Poster, it.AddedAt)
	return err
}

func (d *DB) ListMyList() ([]MyListItem, error) {
	rows, err := d.Query(`SELECT id, media_type, title, year, poster, added_at FROM mylist ORDER BY added_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MyListItem
	for rows.Next() {
		var it MyListItem
		if err := rows.Scan(&it.ID, &it.MediaType, &it.Title, &it.Year, &it.Poster, &it.AddedAt); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func (d *DB) RemoveMyListItem(mediaType, id string) error {
	_, err := d.Exec(`DELETE FROM mylist WHERE media_type=? AND id=?`, mediaType, id)
	return err
}

// HistoryForPrefix returns all history entries whose key starts with the
// given prefix — used to mark watched episodes of a series (keys look like
// "stream:series:tt…:1:2").
func (d *DB) HistoryForPrefix(prefix string) ([]HistoryEntry, error) {
	rows, err := d.Query(
		`SELECT media_key,position,duration,completed,updated_at,src_hash,src_idx FROM history WHERE media_key LIKE ? ORDER BY updated_at DESC`,
		prefix+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HistoryEntry
	for rows.Next() {
		var h HistoryEntry
		var srcHash sql.NullString
		var srcIdx sql.NullInt64
		if err := rows.Scan(&h.MediaKey, &h.Position, &h.Duration, &h.Completed, &h.Updated, &srcHash, &srcIdx); err != nil {
			return nil, err
		}
		h.SrcHash, h.SrcIdx = srcHash.String, int(srcIdx.Int64)
		out = append(out, h)
	}
	return out, rows.Err()
}
