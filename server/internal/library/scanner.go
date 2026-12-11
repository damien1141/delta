// Package library scans configured directories for video files and indexes
// them into the database. Filenames are parsed for title, year, season/episode
// and quality (Radarr/Sonarr-style naming).
package library

import (
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"delta/internal/db"
)

var videoExts = map[string]bool{
	".mp4": true, ".mkv": true, ".avi": true, ".mov": true, ".ts": true,
	".webm": true, ".m2ts": true, ".wmv": true, ".flv": true, ".m4v": true,
	".mpg": true, ".mpeg": true, ".ogm": true, ".rm": true, ".rmvb": true,
}

// ParseName extracts what it can from a video filename. ancestors are the
// directory names between the scan root and the file (innermost last); they
// provide series context — a "Season 3" folder implies the season, and a
// show folder gives the title for episode-only filenames (anime-style
// "[Group] Show - 05 [1080p].mkv").
func ParseName(name string, ancestors []string) (title string, year int, season, episode int, quality string) {
	stem := strings.TrimSuffix(name, filepath.Ext(name))
	// quality tag
	if q := regexp.MustCompile(`(?i)\b(2160p|1080p|720p|480p|4k|uhd)\b`).FindString(stem); q != "" {
		quality = strings.ToUpper(q)
		if quality == "4K" || quality == "UHD" {
			quality = "2160p"
		}
	}
	// season/episode — explicit patterns first
	if m := regexp.MustCompile(`(?i)\bS(\d{1,2})\s*[.\-_]?\s*E(\d{1,3})\b`).FindStringSubmatch(stem); m != nil {
		season, _ = strconv.Atoi(m[1])
		episode, _ = strconv.Atoi(m[2])
	} else if m := regexp.MustCompile(`(?i)\b(\d{1,2})x(\d{2,3})\b`).FindStringSubmatch(stem); m != nil {
		season, _ = strconv.Atoi(m[1])
		episode, _ = strconv.Atoi(m[2])
	} else if m := regexp.MustCompile(`(?i)\bseason\s*\.?\s*(\d{1,2})\s*(?:episode|ep\.?|\b)\s*\.?\s*(\d{1,3})\b`).FindStringSubmatch(stem); m != nil {
		season, _ = strconv.Atoi(m[1])
		episode, _ = strconv.Atoi(m[2])
	}

	// Season context from ancestor folders ("Show/Season 3/…", "Show/S03/…").
	seasonRe := regexp.MustCompile(`(?i)^(?:season|saga)\s*\.?\s*(\d{1,2})$|^S(\d{1,2})$`)
	if season == 0 {
		for i := len(ancestors) - 1; i >= 0; i-- {
			if m := seasonRe.FindStringSubmatch(strings.TrimSpace(ancestors[i])); m != nil {
				v := m[1]
				if v == "" {
					v = m[2]
				}
				season, _ = strconv.Atoi(v)
				break
			}
		}
	}

	// Episode-only filenames ("Show - 05", "05", "Show 105"): only treat
	// them as episodes when folder context says this is a series.
	if episode == 0 && (season > 0 || hasSeriesAncestor(ancestors)) {
		if m := regexp.MustCompile(`(?i)-\s*(\d{1,3})\b`).FindStringSubmatch(stem); m != nil {
			episode, _ = strconv.Atoi(m[1])
			stem = strings.Replace(stem, m[0], " ", 1)
		} else if m := regexp.MustCompile(`^(\d{1,3})\b`).FindStringSubmatch(strings.TrimSpace(stem)); m != nil {
			// bare "05.mkv" / "Show.105.mkv"
			episode, _ = strconv.Atoi(m[1])
			stem = strings.Replace(stem, m[0], " ", 1)
		}
	}
	// year
	if m := regexp.MustCompile(`\b(19\d{2}|20\d{2})\b`).FindString(stem); m != "" {
		year, _ = strconv.Atoi(m)
	}
	// title: strip known noise
	t := stem
	t = regexp.MustCompile(`(?i)\b(2160p|1080p|720p|480p|4k|uhd|bluray|blu-ray|web-?dl|webrip|hdtv|remux|proper|repack|extended|remastered|x264|x265|h264|h265|xvid|ddp?5?\.?1|atmos|dts.*|aac|multi|dual audio)\b`).ReplaceAllString(t, " ")
	t = regexp.MustCompile(`(?i)\bS\d{1,2}\s*[.\-_]?\s*E\d{1,3}\b|\b\d{1,2}x\d{2,3}\b`).ReplaceAllString(t, " ")
	t = regexp.MustCompile(`[\[\(][^\]\)]*[\]\)]`).ReplaceAllString(t, " ")
	t = strings.NewReplacer(".", " ", "_", " ", "-", " ").Replace(t)
	t = strings.Join(strings.Fields(t), " ")
	title = strings.TrimSpace(t)
	if title == "" || regexp.MustCompile(`^\d+$`).MatchString(title) {
		// episode-only file: the show name lives in a parent folder
		title = ""
		for i := len(ancestors) - 1; i >= 0; i-- {
			a := strings.TrimSpace(ancestors[i])
			if a == "" || seasonRe.MatchString(a) {
				continue
			}
			title = a
			break
		}
	}
	if title == "" {
		title = stem
	}
	return title, year, season, episode, quality
}

// hasSeriesAncestor reports whether any ancestor folder looks like a show
// folder (i.e. the file is not at the scan root's top level and siblings
// are episodes) — cheap heuristic: a non-hidden, non-season folder name
// that isn't a movie-style name. We keep it simple: any ancestor that is
// not a season marker counts, since the caller only reaches here when the
// filename itself carries an episode-ish number.
func hasSeriesAncestor(ancestors []string) bool {
	for _, a := range ancestors {
		a = strings.TrimSpace(a)
		if a != "" && !strings.HasPrefix(a, ".") {
			return true
		}
	}
	return false
}

// Scan walks every configured root, indexes video files, and removes entries
// whose files vanished. It returns the number of files indexed.
func Scan(d *db.DB, roots []string) (int, error) {
	indexed := 0
	live := map[string]bool{}
	for _, root := range roots {
		root = strings.TrimSpace(root)
		if root == "" {
			continue
		}
		abs, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		err = filepath.WalkDir(abs, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return nil // unreadable dir: skip, don't abort the scan
			}
			if entry.IsDir() {
				// skip hidden dirs and sample dirs
				base := entry.Name()
				if path != abs && (strings.HasPrefix(base, ".") || base == "sample" || base == "Sample") {
					return fs.SkipDir
				}
				return nil
			}
			if !videoExts[strings.ToLower(filepath.Ext(path))] {
				return nil
			}
			info, err := entry.Info()
			if err != nil {
				return nil
			}
			title, year, season, episode, quality := ParseName(entry.Name(), ancestorsOf(abs, path))
			mediaType := "movie"
			if season > 0 || episode > 0 {
				mediaType = "series"
			}
			item := db.LibraryItem{
				Path:      path,
				Title:     title,
				Year:      year,
				MediaType: mediaType,
				Season:    season,
				Episode:   episode,
				Quality:   quality,
				Size:      info.Size(),
				AddedAt:   time.Now().UTC().Format(time.RFC3339),
			}
			if err := d.UpsertLibraryItem(item); err != nil {
				log.Printf("delta: library upsert %s: %v", path, err)
			} else {
				live[path] = true
				indexed++
			}
			return nil
		})
		if err != nil {
			log.Printf("delta: scan %s: %v", root, err)
		}
	}
	// prune entries whose files are gone
	items, err := d.ListLibrary()
	if err != nil {
		return indexed, err
	}
	for _, it := range items {
		if !live[it.Path] {
			if _, err := os.Stat(it.Path); os.IsNotExist(err) {
				_ = d.DeleteLibraryItemByPath(it.Path)
			}
		}
	}
	return indexed, nil
}

// d2Upsuppresses the shadowing of db.DB by the fs.DirEntry param above.
func d2Upsert(d *db.DB, it db.LibraryItem) error { return d.UpsertLibraryItem(it) }

// ancestorsOf returns the directory names between root (exclusive) and the
// file's parent directory (inclusive), outermost first.
func ancestorsOf(root, path string) []string {
	rel, err := filepath.Rel(root, filepath.Dir(path))
	if err != nil {
		return nil
	}
	if rel == "." {
		return nil
	}
	parts := strings.Split(rel, string(filepath.Separator))
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" && p != "." {
			out = append(out, p)
		}
	}
	return out
}
