// Package crypto encrypts Delta's database at rest, following the
// countnumbas design: AES-256-GCM with an Argon2id key derived from the
// user's password. The login password *is* the encryption key — logging in
// is what unlocks the data.
//
// File layout (all integers big-endian):
//
//	magic "DELTADC1" (8 bytes)
//	kdf params: time (4), memoryKiB (4), threads (4)
//	salt (16 bytes)
//	nonce (12 bytes, GCM)
//	ciphertext (GCM-tagged; the header above is authenticated as AAD)
package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"

	"golang.org/x/crypto/argon2"
)

var magic = [8]byte{'D', 'E', 'L', 'T', 'A', 'D', 'C', '1'}

// OWASP-recommended Argon2id parameters (raised from countnumbas's desktop
// defaults would be fine too; these are the current recommendation).
const (
	kdfTime    = 2
	kdfMemory  = 19 * 1024 // KiB
	kdfThreads = 1
	kdfKeyLen  = 32
	saltLen    = 16
	nonceLen   = 12
	headerLen  = 8 + 4 + 4 + 4 + saltLen + nonceLen
)

// ErrWrongPassword is returned when decryption fails — wrong password, or
// the file was modified/truncated.
var ErrWrongPassword = errors.New("incorrect password, or the file has been modified")

// DeriveKey turns a password into the 256-bit file key.
func DeriveKey(password string, salt []byte) []byte {
	return argon2.IDKey([]byte(password), salt, kdfTime, kdfMemory, kdfThreads, kdfKeyLen)
}

// EncryptFile encrypts src into dst (dst is written atomically via a temp
// file + rename). A fresh random salt and nonce are used per call.
func EncryptFile(src, dst, password string) error {
	plain, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	key := DeriveKey(password, salt)
	aead, err := newAEAD(key)
	if err != nil {
		return err
	}
	nonce := make([]byte, nonceLen)
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	header := makeHeader(salt, nonce)
	ciphertext := aead.Seal(nil, nonce, plain, header)

	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := out.Write(header); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if _, err := out.Write(ciphertext); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

// DecryptFile decrypts src into dst. It returns ErrWrongPassword when the
// password doesn't match or the file was tampered with.
func DecryptFile(src, dst, password string) error {
	raw, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if len(raw) < headerLen {
		return fmt.Errorf("encrypted file too short")
	}
	header := raw[:headerLen]
	if string(header[:8]) != string(magic[:]) {
		return fmt.Errorf("not a delta encrypted file")
	}
	salt := header[8+12 : 8+12+saltLen]
	nonce := header[8+12+saltLen:]
	key := DeriveKey(password, salt)
	aead, err := newAEAD(key)
	if err != nil {
		return err
	}
	plain, err := aead.Open(nil, nonce, raw[headerLen:], header)
	if err != nil {
		return ErrWrongPassword
	}
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, plain, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

func newAEAD(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func makeHeader(salt, nonce []byte) []byte {
	h := make([]byte, 0, headerLen)
	h = append(h, magic[:]...)
	h = appendU32(h, kdfTime)
	h = appendU32(h, kdfMemory)
	h = appendU32(h, kdfThreads)
	h = append(h, salt...)
	h = append(h, nonce...)
	return h
}

func appendU32(h []byte, v uint32) []byte {
	return append(h, byte(v>>24), byte(v>>16), byte(v>>8), byte(v))
}

// SealOrKeep is the shutdown routine: if an encrypted database exists (or
// encryption is requested), encrypt the plaintext DB over it and remove the
// plaintext. If encryption isn't configured, keep the plaintext as-is.
//
// password == "" means "not unlocked" — nothing is sealed (the DB was never
// open in that case anyway).
func SealOrKeep(plainPath, encPath, password string) error {
	if password == "" {
		return nil
	}
	if err := EncryptFile(plainPath, encPath, password); err != nil {
		return err
	}
	return os.Remove(plainPath)
}

// unused io import guard
var _ = io.Discard
