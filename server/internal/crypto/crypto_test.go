package crypto

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestEncryptDecryptRoundTrip(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "plain.bin")
	enc := filepath.Join(dir, "enc.bin")
	dst := filepath.Join(dir, "out.bin")
	plain := bytes.Repeat([]byte("delta media data "), 1000)
	if err := os.WriteFile(src, plain, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := EncryptFile(src, enc, "correct horse"); err != nil {
		t.Fatal(err)
	}
	// ciphertext must not contain the plaintext
	ct, _ := os.ReadFile(enc)
	if bytes.Contains(ct, plain[:50]) {
		t.Fatal("plaintext visible in ciphertext")
	}
	if err := DecryptFile(enc, dst, "correct horse"); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(dst)
	if !bytes.Equal(got, plain) {
		t.Fatal("round trip mismatch")
	}
}

func TestWrongPassword(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "p.bin")
	enc := filepath.Join(dir, "e.bin")
	dst := filepath.Join(dir, "o.bin")
	os.WriteFile(src, []byte("secret data"), 0o600)
	if err := EncryptFile(src, enc, "pw-one"); err != nil {
		t.Fatal(err)
	}
	if err := DecryptFile(enc, dst, "pw-two"); err != ErrWrongPassword {
		t.Fatalf("expected ErrWrongPassword, got %v", err)
	}
}

func TestTamperDetection(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "p.bin")
	enc := filepath.Join(dir, "e.bin")
	dst := filepath.Join(dir, "o.bin")
	os.WriteFile(src, bytes.Repeat([]byte("X"), 500), 0o600)
	if err := EncryptFile(src, enc, "pw"); err != nil {
		t.Fatal(err)
	}
	// flip a ciphertext byte
	b, _ := os.ReadFile(enc)
	b[len(b)-1] ^= 0xFF
	os.WriteFile(enc, b, 0o600)
	if err := DecryptFile(enc, dst, "pw"); err != ErrWrongPassword {
		t.Fatalf("tamper not detected: %v", err)
	}
	// header tamper (salt flip) must also fail
	b[8+12] ^= 0x01
	os.WriteFile(enc, b, 0o600)
	if err := DecryptFile(enc, dst, "pw"); err != ErrWrongPassword {
		t.Fatalf("header tamper not detected: %v", err)
	}
}
