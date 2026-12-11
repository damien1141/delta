<p align="center">
  <img src="assets/delta-icon.svg" width="72" alt="Delta"><br>
  <h1 align="center">Delta</h1>
  <em align="center">A self-hosted media webapp for movies and shows</em>
</p>

Library indexing, rich metadata, torrent streaming, image and text
subtitles, audio-track selection, watch history, and custom themes — in the
warm paper/seal design language of the a1 web UI.

<p align="center">
  <img src="assets/gui.png" alt="Delta — library, search and streaming" width="900">
</p>

## Architecture

```
web/    Preact + Vite + Tailwind SPA (design tokens ported from a1/web)
server/ Go backend, single binary:
        - torrent engine (anacrolix/torrent) streams files over HTTP range
          requests with seek-aware piece priority — the head of the file
          downloads first so playback starts immediately
        - Cinemeta for title metadata (posters, ratings, cast, episodes)
        - search chain: TMDB (if an API key is set) → Wikidata (keyless)
        - Torrentio addon for torrent results (infoHash + file index)
        - ffmpeg/ffprobe: track listing, audio-track remux (fMP4),
          subtitle extraction (WebVTT)
        - SQLite: library index, watch history, themes
```

The browser never talks to torrent peers: the server is the only client, so
your IP stays yours, and one HTTP endpoint feeds the `<video>` element with
resume, subtitles, and track selection.

## Running

```sh
make        # build frontend + server binary
make run    # build, then serve on http://localhost:9003
```

Or by hand:

```sh
cd web && bun install && bun run build   # frontend
cd server && go build -o ../bin/delta . && ../bin/delta
```

Development: `make dev-server` (backend with startup scan) in one terminal,
`make dev` (vite with HMR, proxies `/api` to `:9003`) in another.
`make test` runs the full gate (go vet + tsc + build).

### Security

Optional password protection, in the spirit of `countnumbas` in the same
stack:

- **Password gate** — Settings → *Password & encryption*. Once set, every
  API route requires an HMAC-signed session cookie (PBKDF2-SHA256
  credentials, per-IP login throttling, 30-day sessions). A login screen
  replaces the app until you sign in.
- **Encryption at rest** — the login password *is* the database key:
  AES-256-GCM with an Argon2id-derived key (OWASP parameters). On startup
  the server begins in *locked mode* — only the login page works until the
  correct password decrypts `delta.db.enc`. A clean shutdown re-seals the
  database and removes the plaintext. Password changes re-encrypt
  immediately (consistent `VACUUM INTO` snapshot).
- Note: traffic itself is plain HTTP — for untrusted networks put Delta
  behind a TLS reverse proxy (the session cookie is HttpOnly + SameSite).

### Configuration

`~/.config/delta/config.json` (override with `DELTA_CONFIG`):

```json
{
  "port": 9003,
  "data_dir": "~/.local/share/delta",
  "library_paths": ["/mnt/media/movies"],
  "torrentio_url": "https://torrentio.strem.fun",
  "cinemeta_url": "https://v3-cinemeta.strem.io",
  "tmdb_api_key": "",
  "torrent_port": 42069
}
```

- `torrent_port` — the BitTorrent listen port (default 42069). If it's
  taken, Delta logs a warning and falls back to a random port automatically;
  set it explicitly if you need a fixed inbound peer port.

- `library_paths` — folders scanned for video files (Settings → Library →
  Scan). Title/year/season/quality are parsed from filenames.
- `torrentio_url` — any Torrentio addon instance. The public one works for
  many titles; a self-hosted instance (or debrid keys) is faster and finds
  more. `docker run -d -p 7000:7000 ghcr.io/thebeastlt/torrentio-scraper/addon`
  or see the addon README.
- `tmdb_api_key` — optional; free at themoviedb.org. Without it, search uses
  Wikidata (works, fewer results).

`ffmpeg` and `ffprobe` must be on PATH for audio-track selection and
subtitle extraction; everything else works without them.

## Features

- **Library** — scan local folders, filename parsing, watch progress.
- **Browse** — search movies/shows (IMDb typeahead, keyless; TMDB when a
  key is configured; Wikidata as last resort), enriched with Cinemeta
  artwork; detail pages with poster, backdrop, IMDb rating, genres,
  runtime, cast, episode lists.
- **Stream filters** — exclude resolutions (2160p…480p) and tags (CAM,
  x265, upscaled…) in Settings; results sort by the seeder count embedded
  in the release title (Torrentio's own seeders field is often stale).
- **Streaming** — Torrentio results (episode ids included); the server
  downloads and serves the torrent on demand. Nothing persists: each
  torrent gets its own directory, deleted when the torrent is evicted
  (10-minute idle) and swept at startup — the disk only ever holds what
  is being streamed right now.
- **Player** — custom controls, resume from where you left off (5s
  heartbeat + keepalive on exit), keyboard shortcuts (space/k, ←/→, f, m).
- **Subtitles** — embedded text tracks extracted to WebVTT on demand, plus
  `.srt`/`.vtt` files shipped inside the torrent (SRT converted on the fly).
- **Audio tracks** — pick any audio track; the server remuxes it (video
  stream-copied) to fragmented MP4, with an AAC transcode fallback for
  containers MP4 can't hold (DTS/TrueHD).
- **Watch history** — continue-watching row on the home page; entries over
  90% count as completed.
- **Themes** — light/dark plus per-variable accent overrides (seal,
  cinnabar, moss), persisted server-side so every browser gets them.

## API sketch

```
GET  /api/library            POST /api/library/scan
GET  /api/search/{type}/{q}  GET  /api/meta/{type}/{id}
GET  /api/streams/{type}/{id}
GET  /api/stream/{hash}/{idx}          (range-aware video)
GET  /api/tracks/{hash}/{idx}          (ffprobe: audio/subtitle lists)
GET  /api/remux/{hash}/{idx}?audio=N   (fMP4 remux)
GET  /api/subs/{hash}/{idx}?track=N    (WebVTT extraction)
PUT  /api/history            GET /api/history/continue
GET/PUT /api/theme
```