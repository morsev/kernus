package store

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type SecretBox struct {
	key []byte
}

// LoadOrCreateSecretBox loads a 32-byte key from KERNUS_SECRET_KEY or persists a generated key
// alongside the SQLite database (with 0600 permissions).
func LoadOrCreateSecretBox(dbPath string) (*SecretBox, error) {
	if envKey := strings.TrimSpace(os.Getenv("KERNUS_SECRET_KEY")); envKey != "" {
		sum := sha256.Sum256([]byte(envKey))
		return &SecretBox{key: sum[:]}, nil
	}

	dir := filepath.Dir(dbPath)
	if dir == "" || dir == "." {
		dir = "."
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	keyPath := filepath.Join(dir, ".secret")
	if raw, err := os.ReadFile(keyPath); err == nil && len(raw) >= 32 {
		sum := sha256.Sum256(raw)
		return &SecretBox{key: sum[:]}, nil
	}

	key := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, fmt.Errorf("generate secret key: %w", err)
	}
	encoded := base64.StdEncoding.EncodeToString(key)
	if err := os.WriteFile(keyPath, []byte(encoded), 0o600); err != nil {
		return nil, fmt.Errorf("write secret key: %w", err)
	}
	sum := sha256.Sum256([]byte(encoded))
	return &SecretBox{key: sum[:]}, nil
}

func (s *SecretBox) Key() []byte {
	out := make([]byte, len(s.key))
	copy(out, s.key)
	return out
}

func (s *SecretBox) Encrypt(plaintext []byte) (string, error) {
	block, err := aes.NewCipher(s.key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	ciphertext := gcm.Seal(nonce, nonce, plaintext, nil)
	return base64.StdEncoding.EncodeToString(ciphertext), nil
}

func (s *SecretBox) Decrypt(encoded string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(s.key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonceSize := gcm.NonceSize()
	if len(raw) < nonceSize {
		return nil, fmt.Errorf("ciphertext too short")
	}
	nonce, ciphertext := raw[:nonceSize], raw[nonceSize:]
	return gcm.Open(nil, nonce, ciphertext, nil)
}
