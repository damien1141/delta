// Auth wiring for the API: the password gate, the login/unlock flow, and
// the at-rest sealing of the database.
//
// The model follows countnumbas: the login password *is* the encryption
// key. When a password is set, the database lives on disk as
// delta.db.enc (AES-256-GCM, Argon2id key); starting the server puts it in
// "locked mode" — only the login page works until someone signs in with the
// right password, which decrypts the database and unlocks the session. On
// clean shutdown the database is re-sealed and the plaintext removed.

package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"delta/internal/auth"
	cryptox "delta/internal/crypto"
	"delta/internal/db"
)

// AuthOpts configures the password gate at construction time.
type AuthOpts struct {
	Manager *auth.Manager
	DBPath  string // plaintext delta.db path
	EncPath string // delta.db.enc path
	DataDir string
	// Sealed reports that encryption is active for this run (the database
	// is encrypted at rest or will be sealed on shutdown).
	Sealed bool
}

// withAuth wraps the mux: when a password is set, every /api/* route except
// the login surface requires a valid session cookie. The SPA itself is
// served unconditionally — it renders the login screen client-side.
func (s *Server) withAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.authMgr == nil || !s.authMgr.Enabled() {
			next.ServeHTTP(w, r)
			return
		}
		p := r.URL.Path
		if !strings.HasPrefix(p, "/api/") ||
			p == "/api/login" || p == "/api/logout" ||
			p == "/api/auth/status" || p == "/api/health" {
			next.ServeHTTP(w, r)
			return
		}
		if c, err := r.Cookie(auth.CookieName); err == nil && s.authMgr.ValidSession(c.Value) {
			next.ServeHTTP(w, r)
			return
		}
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "authentication required"})
	})
}

func (s *Server) registerAuthRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/auth/status", func(w http.ResponseWriter, r *http.Request) {
		enabled := s.authMgr != nil && s.authMgr.Enabled()
		authed := false
		if enabled {
			if c, err := r.Cookie(auth.CookieName); err == nil {
				authed = s.authMgr.ValidSession(c.Value)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"enabled": enabled, "authenticated": authed})
	})

	mux.HandleFunc("POST /api/login", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Password string `json:"password"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			httpError(w, http.StatusBadRequest, fmt.Errorf("invalid request"))
			return
		}
		ip := auth.ClientIP(r.RemoteAddr, r.Header.Get("X-Forwarded-For"))
		if err := s.authMgr.CheckPassword(ip, body.Password); err != nil {
			code := http.StatusUnauthorized
			if errors.Is(err, auth.ErrLockedOut) {
				code = http.StatusTooManyRequests
			}
			httpError(w, code, err)
			return
		}

		s.dbMu.Lock()
		if s.db == nil {
			// Locked mode: the password decrypts the database.
			if err := s.unlockDatabase(body.Password); err != nil {
				s.dbMu.Unlock()
				httpError(w, http.StatusUnauthorized, fmt.Errorf("could not unlock database — wrong password?"))
				return
			}
		}
		// Remembered (in memory only) so shutdown can re-seal.
		s.unlockPassword = body.Password
		s.dbMu.Unlock()

		token, err := s.authMgr.NewSession()
		if err != nil {
			httpError(w, http.StatusInternalServerError, err)
			return
		}
		setSessionCookie(w, token)
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
	})

	mux.HandleFunc("POST /api/logout", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{
			Name: auth.CookieName, Value: "", Path: "/",
			HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: -1,
		})
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
	})

	mux.HandleFunc("POST /api/auth/password", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Current  string `json:"current"`
			Password string `json:"password"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			httpError(w, http.StatusBadRequest, fmt.Errorf("invalid request"))
			return
		}
		if len(body.Password) < 4 {
			httpError(w, http.StatusBadRequest, errors.New("password must be at least 4 characters"))
			return
		}
		// Changing an existing password requires proving the current one.
		if s.authMgr.Enabled() {
			if body.Current == "" {
				httpError(w, http.StatusBadRequest, errors.New("current password required"))
				return
			}
			ip := auth.ClientIP(r.RemoteAddr, r.Header.Get("X-Forwarded-For"))
			if err := s.authMgr.CheckPassword(ip, body.Current); err != nil {
				code := http.StatusUnauthorized
				if errors.Is(err, auth.ErrLockedOut) {
					code = http.StatusTooManyRequests
				}
				httpError(w, code, err)
				return
			}
		}
		if err := s.authMgr.SetPassword(body.Password); err != nil {
			httpError(w, http.StatusBadRequest, err)
			return
		}

		// Re-encrypt the database under the new key. VACUUM INTO gives a
		// consistent snapshot even while SQLite holds the file open; a raw
		// copy is the fallback.
		s.dbMu.Lock()
		if s.db != nil && s.sealed {
			snap := s.dbPath + ".vacuum"
			quoted := strings.ReplaceAll(snap, "'", "''")
			if _, err := s.db.Exec("VACUUM INTO '" + quoted + "'"); err != nil {
				log.Printf("delta: vacuum snapshot for re-encryption: %v (falling back to raw copy)", err)
				if cpErr := copyFile(s.dbPath, snap); cpErr != nil {
					log.Printf("delta: snapshot copy failed: %v", cpErr)
				}
			}
			if _, err := os.Stat(snap); err == nil {
				if err := cryptox.EncryptFile(snap, s.encPath, body.Password); err != nil {
					log.Printf("delta: re-encrypt database: %v", err)
				}
				os.Remove(snap)
			}
		} else if s.db != nil {
			// Password set mid-session: encryption becomes active now.
			// Take a consistent snapshot (VACUUM INTO) and encrypt it right
			// away, so the data is protected even if the process dies before
			// the next clean shutdown.
			snap := s.dbPath + ".vacuum"
			quoted := strings.ReplaceAll(snap, "'", "''")
			if _, err := s.db.Exec("VACUUM INTO '" + quoted + "'"); err != nil {
				if cpErr := copyFile(s.dbPath, snap); cpErr != nil {
					log.Printf("delta: snapshot for initial encrypt failed: %v", cpErr)
				}
			}
			if _, err := os.Stat(snap); err == nil {
				if err := cryptox.EncryptFile(snap, s.encPath, body.Password); err != nil {
					log.Printf("delta: initial encrypt: %v", err)
				} else {
					s.sealed = true
				}
				os.Remove(snap)
			}
		}
		s.unlockPassword = body.Password
		s.dbMu.Unlock()

		// The session secret rotated — hand the caller a fresh session.
		token, err := s.authMgr.NewSession()
		if err != nil {
			httpError(w, http.StatusInternalServerError, err)
			return
		}
		setSessionCookie(w, token)
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
	})
}

// unlockDatabase decrypts the encrypted database and opens it.
func (s *Server) unlockDatabase(password string) error {
	if err := cryptox.DecryptFile(s.encPath, s.dbPath, password); err != nil {
		return err
	}
	d, err := db.Open(s.dataDir)
	if err != nil {
		return err
	}
	s.db = d
	return nil
}

// SealOnShutdown is the graceful-exit routine: close the database and, when
// encryption is active and the password is known, re-encrypt it and remove
// the plaintext. Safe to call more than once.
func (s *Server) SealOnShutdown() {
	s.dbMu.Lock()
	defer s.dbMu.Unlock()
	if s.db == nil {
		return
	}
	pw := s.unlockPassword
	s.db.Close()
	s.db = nil
	if pw != "" && s.sealed {
		if err := cryptox.SealOrKeep(s.dbPath, s.encPath, pw); err != nil {
			log.Printf("delta: seal database: %v", err)
		}
	}
}

func setSessionCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name: auth.CookieName, Value: token, Path: "/",
		HttpOnly: true, SameSite: http.SameSiteLaxMode,
		MaxAge: int((30 * 24 * time.Hour).Seconds()),
	})
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = out.ReadFrom(in)
	return err
}
