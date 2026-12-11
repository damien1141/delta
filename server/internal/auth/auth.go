// Package auth implements Delta's single-password gate, ported from the
// countnumbas pattern: PBKDF2-SHA256 credentials on disk, HMAC-signed
// session cookies, and a small per-IP login throttle. Stdlib-only.
//
// The same password also derives the at-rest encryption key for the
// database (see internal/crypto) — logging in is what unlocks the data.
package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

const (
	pbkdf2Iterations = 210_000
	saltLen          = 16
	keyLen           = 32
	sessionTTL       = 30 * 24 * time.Hour
	CookieName       = "delta_session"

	// Throttle: after maxFails failures an IP is locked out for lockout.
	maxFails = 5
	lockout  = 60 * time.Second
)

// ErrBadPassword is returned when the presented password does not match.
var ErrBadPassword = errors.New("incorrect password")

// ErrLockedOut is returned when an IP has failed too many times.
var ErrLockedOut = errors.New("too many failed attempts, try again later")

// Credentials is the on-disk password record.
type Credentials struct {
	Salt       string    `json:"salt"`
	Hash       string    `json:"hash"`
	Iterations int       `json:"iterations"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

// Manager owns the credentials file, the session signing secret, and the
// login throttle. All state lives in one JSON file in the data dir.
type Manager struct {
	mu   sync.Mutex
	path string
	// store is the persisted state (nil until a password is set).
	store *persisted

	attempts map[string]*attempt // per-IP failure tracking
	now      func() time.Time
}

type persisted struct {
	Creds  Credentials `json:"creds"`
	Secret string      `json:"secret"` // base64 HMAC signing secret
}

type attempt struct {
	fails       int
	lockedUntil time.Time
}

// New returns a Manager backed by the file at path.
func New(path string) *Manager {
	return &Manager{path: path, attempts: map[string]*attempt{}, now: time.Now}
}

// Enabled reports whether a password has been set.
func (m *Manager) Enabled() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.loadLocked()
	return m.store != nil
}

// loadLocked reads the credentials file if not already loaded. Callers hold
// m.mu.
func (m *Manager) loadLocked() {
	if m.store != nil {
		return
	}
	b, err := os.ReadFile(m.path)
	if err != nil {
		return
	}
	var p persisted
	if json.Unmarshal(b, &p) != nil || p.Creds.Hash == "" {
		return
	}
	m.store = &p
}

// CheckPassword verifies a password and records throttling state.
func (m *Manager) CheckPassword(ip, password string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.loadLocked()
	if m.store == nil {
		return errors.New("no password set")
	}
	a := m.attempts[ip]
	if a != nil && m.now().Before(a.lockedUntil) {
		return ErrLockedOut
	}
	ok, err := verifyPBKDF2(password, m.store.Creds)
	if err != nil {
		return err
	}
	if !ok {
		if a == nil {
			a = &attempt{}
			m.attempts[ip] = a
		}
		a.fails++
		if a.fails >= maxFails {
			a.lockedUntil = m.now().Add(lockout)
			a.fails = 0
		}
		return ErrBadPassword
	}
	delete(m.attempts, ip)
	return nil
}

// SetPassword writes (or replaces) the credentials file. It also rotates the
// session secret, invalidating every existing session — including the one of
// the caller, who must log in again (the API handler issues a fresh cookie
// after a successful change).
func (m *Manager) SetPassword(password string) error {
	if len(password) < 4 {
		return errors.New("password must be at least 4 characters")
	}
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	hash, err := derivePBKDF2(password, salt, pbkdf2Iterations)
	if err != nil {
		return err
	}
	secret := make([]byte, keyLen)
	if _, err := rand.Read(secret); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p := persisted{
		Creds: Credentials{
			Salt:       base64.StdEncoding.EncodeToString(salt),
			Hash:       base64.StdEncoding.EncodeToString(hash),
			Iterations: pbkdf2Iterations,
			UpdatedAt:  m.now(),
		},
		Secret: base64.StdEncoding.EncodeToString(secret),
	}
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(m.path), 0o755); err != nil {
		return err
	}
	// 0600: the file holds the password hash and the session secret.
	if err := os.WriteFile(m.path, b, 0o600); err != nil {
		return err
	}
	m.store = &p
	m.attempts = map[string]*attempt{}
	return nil
}

// NewSession issues an HMAC-signed session token valid for sessionTTL.
func (m *Manager) NewSession() (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.loadLocked()
	if m.store == nil {
		return "", errors.New("no password set")
	}
	secret, err := base64.StdEncoding.DecodeString(m.store.Secret)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, 24)
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	exp := m.now().Add(sessionTTL).Unix()
	var expBuf [8]byte
	binary.BigEndian.PutUint64(expBuf[:], uint64(exp))
	payload := append(nonce, expBuf[:]...)
	mac := hmac.New(sha256.New, secret)
	mac.Write(payload)
	token := base64.RawURLEncoding.EncodeToString(payload) + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return token, nil
}

// ValidSession reports whether the token is well-signed and unexpired.
func (m *Manager) ValidSession(token string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.loadLocked()
	if m.store == nil {
		return false
	}
	secret, err := base64.StdEncoding.DecodeString(m.store.Secret)
	if err != nil {
		return false
	}
	parts := split2(token, ".")
	if parts == nil {
		return false
	}
	payload, err1 := base64.RawURLEncoding.DecodeString(parts[0])
	sig, err2 := base64.RawURLEncoding.DecodeString(parts[1])
	if err1 != nil || err2 != nil || len(payload) < 8 {
		return false
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(payload)
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return false
	}
	exp := int64(binary.BigEndian.Uint64(payload[len(payload)-8:]))
	return m.now().Unix() < exp
}

func split2(s, sep string) []string {
	i := indexOf(s, sep)
	if i < 0 {
		return nil
	}
	return []string{s[:i], s[i+len(sep):]}
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

// derivePBKDF2 / verifyPBKDF2: stdlib PBKDF2-SHA256.
func derivePBKDF2(password string, salt []byte, iterations int) ([]byte, error) {
	// crypto/pbkdf2 is not in the stdlib; implement with hmac+sha256.
	return pbkdf2SHA256([]byte(password), salt, iterations, keyLen)
}

func verifyPBKDF2(password string, c Credentials) (bool, error) {
	salt, err := base64.StdEncoding.DecodeString(c.Salt)
	if err != nil {
		return false, err
	}
	want, err := base64.StdEncoding.DecodeString(c.Hash)
	if err != nil {
		return false, err
	}
	it := c.Iterations
	if it <= 0 {
		it = pbkdf2Iterations
	}
	got, err := pbkdf2SHA256([]byte(password), salt, it, len(want))
	if err != nil {
		return false, err
	}
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

// pbkdf2SHA256 is the RFC 2898 key derivation, spelled out to stay
// dependency-free (mirrors countnumbas's approach).
func pbkdf2SHA256(password, salt []byte, iter, keyLen int) ([]byte, error) {
	if iter < 1 {
		return nil, fmt.Errorf("invalid iteration count")
	}
	hLen := sha256.Size
	prf := hmac.New(sha256.New, password)
	out := make([]byte, 0, keyLen)
	block := make([]byte, 4)
	for counter := 1; len(out) < keyLen; counter++ {
		binary.BigEndian.PutUint32(block, uint32(counter))
		prf.Reset()
		prf.Write(salt)
		prf.Write(block)
		u := prf.Sum(nil)
		t := make([]byte, hLen)
		copy(t, u)
		for i := 1; i < iter; i++ {
			prf.Reset()
			prf.Write(u)
			u = prf.Sum(nil)
			for j := range t {
				t[j] ^= u[j]
			}
		}
		out = append(out, t...)
	}
	return out[:keyLen], nil
}

// ClientIP extracts the request IP for throttling (proxy-aware enough for
// LAN use: prefers X-Forwarded-For's first hop, else RemoteAddr host).
func ClientIP(remoteAddr, xff string) string {
	if xff != "" {
		for i := 0; i < len(xff); i++ {
			if xff[i] == ',' {
				return trimSpace(xff[:i])
			}
		}
		return trimSpace(xff)
	}
	for i := 0; i < len(remoteAddr); i++ {
		if remoteAddr[i] == ':' {
			return remoteAddr[:i]
		}
	}
	return remoteAddr
}

func trimSpace(s string) string {
	start, end := 0, len(s)
	for start < end && (s[start] == ' ' || s[start] == '\t') {
		start++
	}
	for end > start && (s[end-1] == ' ' || s[end-1] == '\t') {
		end--
	}
	return s[start:end]
}

// unused-but-kept-for-clarity: strconv is used by callers formatting ages.
var _ = strconv.Itoa
