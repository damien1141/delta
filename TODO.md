# Delta — media webapp (torrentio + Preact + Go)

Architecture: Go backend streams torrents via anacrolix/torrent over HTTP range
requests; browser <video> plays it. Metadata from Cinemeta, search via
TMDB/Wikidata chain. ffmpeg for remux/subtitle extraction. Design language
ported from ~/Documents/Code/a1/web (paper/seal palette, CSS-var themes).

- [x] Scaffold repo (server/ Go module, web/ Preact+Vite+Tailwind)
- [x] Go backend: config, SQLite schema, torrent engine + range streaming
  - [x] torrentio + cinemeta + search-chain clients
  - [x] library scanner, watch history, skip markers, theme API
  - [x] ffprobe track listing, remux + srt/vtt extraction endpoints
  - [x] verified end-to-end against live torrentio/cinemeta/wikidata
- [x] Frontend: shell, router, design tokens port
  - [x] Home / Search / Detail pages + stream picker
  - [x] Player: subtitles, audio tracks, intro skip, history resume
  - [x] Settings: library paths, addon URLs, custom theme editor
- [x] README + final gates (go vet, tsc, build, endpoint sweep all green)
- [x] Delta-triangle branding (header + favicon)
- [x] Password gate + at-rest encryption (countnumbas model): PBKDF2
      credentials, HMAC sessions, login throttling, AES-256-GCM/Argon2id
      database sealing, locked-mode startup, login screen
- [x] Continue Watching rework: episodes grouped per series (latest wins),
      history records the torrent source, Continue/Browse-streams card
      buttons, resume replays the exact torrent
- [x] PGS color fix (exact ffmpeg fixed-point YUV conversion) + cache
      versioning (pgs2) + no-cache image headers
- [x] PGS image subtitles: own decoder (ffprobe raw packets → segment
      parse → RLE → full-frame PNGs), timed-overlay player, cache
- [x] My List (streaming watchlist): DB + API + Detail bookmark + Home row
- [x] Subtitle loading via fetch→blob with visible errors + loading chip;
      image-based subs (PGS/DVD/VobSub) greyed out in the menu
- [x] Library scanner: season/episode context from folder structure, anime
      and bare-episode naming, show-name fallback from parent folders
- [ ] Visual pass in a real browser (demo server is up at :8091 — open it)
- [x] Second improvement round: session keyed by hash+fileIdx (player's
      /api/files call was pinning the wrong file), sliding download window
      (just-in-time piece priority — no whole-torrent downloads), index.html
      no-cache + immutable assets (stale-cache blank pages), #app full
      height (player layout), single selected subtitle track rendered
- [x] Improvement round: episode-id escaping fix, seeder count parsed from
      release titles, stream filters (resolution/tag/min-seeders), keyless
      IMDb search provider + Cinemeta artwork enrichment, graceful card
      fallbacks, disk-free streaming (per-torrent dirs, drop-delete,
      startup sweep), player download-progress display
## Future (planned, not now)

- [ ] Music support (library, playlists, streaming)
- [ ] Ebooks support (library, reading/cover handling)
- [ ] Intro skip is currently borked — fix the skip-marker flow
- [ ] TLS/reverse-proxy guidance for untrusted networks (cookie is
      HttpOnly/SameSite; traffic itself is plain HTTP)
