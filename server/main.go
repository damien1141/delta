// Delta — a self-hosted media webapp for movies and shows.
//
// The Go server indexes a local library, fetches metadata from Cinemeta,
// finds torrents through a Torrentio addon, and streams them to the browser
// over HTTP range requests. See internal/ for the pieces.
//
// Security model (countnumbas-style): an optional single password gates the
// whole app, and the same password encrypts the database at rest
// (AES-256-GCM / Argon2id). When encryption is active the server starts in
// "locked mode" — only the login page works until the correct password
// decrypts the database — and a clean shutdown re-seals it.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"delta/internal/api"
	"delta/internal/auth"
	"delta/internal/config"
	"delta/internal/db"
	"delta/internal/engine"
	"delta/internal/library"
)

func main() {
	var (
		staticDir = flag.String("static", "", "directory with the built frontend (default: ../web/dist relative to the binary, then ./web/dist)")
		scan      = flag.Bool("scan", false, "run a library scan on startup")
	)
	flag.Parse()

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("delta: config: %v", err)
	}
	dataDir := cfg.ResolvedDataDir()
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		log.Fatalf("delta: data dir: %v", err)
	}

	// ---- password gate + at-rest encryption state ----
	authMgr := auth.New(filepath.Join(dataDir, "auth.json"))
	dbPath := filepath.Join(dataDir, "delta.db")
	encPath := filepath.Join(dataDir, "delta.db.enc")

	var d *db.DB
	sealed := false
	switch {
	case !authMgr.Enabled():
		// No password: open the database as-is, no encryption.
		d, err = db.Open(dataDir)
		if err != nil {
			log.Fatalf("delta: database: %v", err)
		}
	case fileExists(dbPath):
		// Password set but a plaintext database is present: either the
		// password was set mid-session, or the previous run crashed before
		// sealing. Use it; shutdown will re-seal.
		d, err = db.Open(dataDir)
		if err != nil {
			log.Fatalf("delta: database: %v", err)
		}
		sealed = true
		log.Printf("delta: encryption active — database will be sealed on shutdown")
	default:
		// Locked mode: only the encrypted database exists. The server
		// serves the login page until the right password unlocks it.
		sealed = true
		log.Printf("delta: database is encrypted — waiting for login to unlock")
	}

	eng, err := engine.New(engine.Options{
		DataDir:    filepath.Join(dataDir, "torrents"),
		Trackers:   cfg.Trackers,
		ListenPort: cfg.TorrentPort,
	})
	if err != nil {
		log.Fatalf("delta: engine: %v", err)
	}
	defer eng.Close()

	static := *staticDir
	if static == "" {
		for _, cand := range []string{"../web/dist", "./web/dist", "../dist"} {
			if fi, err := os.Stat(filepath.Join(cand, "index.html")); err == nil && !fi.IsDir() {
				abs, _ := filepath.Abs(cand)
				static = abs
				break
			}
		}
	}

	srv := api.New(cfg, d, eng, static, &api.AuthOpts{
		Manager: authMgr,
		DBPath:  dbPath,
		EncPath: encPath,
		DataDir: dataDir,
		Sealed:  sealed,
	})
	addr := fmt.Sprintf(":%d", cfg.Port)
	log.Printf("delta: listening on http://localhost%s", addr)
	log.Printf("delta: data dir %s", dataDir)
	if authMgr.Enabled() {
		log.Printf("delta: password protection enabled")
	}
	if len(cfg.LibraryPaths) == 0 {
		log.Printf("delta: no library paths configured — add them in Settings")
	}

	if *scan && len(cfg.LibraryPaths) > 0 && d != nil {
		go func() {
			n, err := library.Scan(d, cfg.LibraryPaths)
			if err != nil {
				log.Printf("delta: startup scan: %v", err)
				return
			}
			log.Printf("delta: startup scan indexed %d files", n)
		}()
	}

	// ---- graceful shutdown: seal the database on the way out ----
	httpSrv := &http.Server{Addr: addr, Handler: srv.Handler()}
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		log.Printf("delta: shutting down…")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(ctx)
		srv.SealOnShutdown()
		os.Exit(0)
	}()

	if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("delta: server: %v", err)
	}
	srv.SealOnShutdown()
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
