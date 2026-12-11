package auth

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func tempMgr(t *testing.T) *Manager {
	t.Helper()
	dir := t.TempDir()
	m := New(filepath.Join(dir, "auth.json"))
	// fast KDF for tests
	return m
}

func TestSetAndCheckPassword(t *testing.T) {
	m := tempMgr(t)
	if m.Enabled() {
		t.Fatal("fresh manager should not be enabled")
	}
	if err := m.SetPassword("hunter2"); err != nil {
		t.Fatal(err)
	}
	if !m.Enabled() {
		t.Fatal("enabled after SetPassword")
	}
	if err := m.CheckPassword("127.0.0.1", "hunter2"); err != nil {
		t.Fatalf("correct password rejected: %v", err)
	}
	if err := m.CheckPassword("127.0.0.1", "wrong"); !errors.Is(err, ErrBadPassword) {
		t.Fatalf("wrong password accepted: %v", err)
	}
	// file perms
	b, err := os.ReadFile(m.path)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) == 0 {
		t.Fatal("empty credentials file")
	}
}

func TestSessions(t *testing.T) {
	m := tempMgr(t)
	if err := m.SetPassword("pw1234"); err != nil {
		t.Fatal(err)
	}
	tok, err := m.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	if !m.ValidSession(tok) {
		t.Fatal("fresh session invalid")
	}
	if m.ValidSession(tok + "x") {
		t.Fatal("tampered session accepted")
	}
	if m.ValidSession("garbage") {
		t.Fatal("garbage session accepted")
	}
	// expiry: rewind now()
	m.mu.Lock()
	base := m.now()
	m.now = func() time.Time { return base.Add(31 * 24 * time.Hour) }
	m.mu.Unlock()
	if m.ValidSession(tok) {
		t.Fatal("expired session accepted")
	}
}

func TestThrottle(t *testing.T) {
	m := tempMgr(t)
	if err := m.SetPassword("pw1234"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		_ = m.CheckPassword("1.2.3.4", "nope")
	}
	if err := m.CheckPassword("1.2.3.4", "pw1234"); !errors.Is(err, ErrLockedOut) {
		t.Fatalf("expected lockout after 5 fails, got %v", err)
	}
	// other IPs unaffected
	if err := m.CheckPassword("9.9.9.9", "pw1234"); err != nil {
		t.Fatalf("other IP locked out: %v", err)
	}
}

func TestClientIP(t *testing.T) {
	if got := ClientIP("10.0.0.1:5555", ""); got != "10.0.0.1" {
		t.Fatalf("got %q", got)
	}
	if got := ClientIP("10.0.0.1:5555", "203.0.113.7, 10.0.0.1"); got != "203.0.113.7" {
		t.Fatalf("got %q", got)
	}
}
