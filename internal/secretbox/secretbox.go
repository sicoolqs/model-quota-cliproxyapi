// Package secretbox provides a small AES-256-GCM envelope for plugin secrets.
// The key is injected through a generic CPA plugin environment variable so
// plugin configuration files can contain ciphertext only.
package secretbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

const (
	// EnvKey is the generic environment variable used by CPA plugins to derive
	// their encryption key.
	EnvKey = "CPA_PLUGIN_SECRET_KEY"
	// Prefix marks a versioned encrypted value in plugin configuration.
	Prefix = "enc:v1:"
)

// KeyFromEnv returns the configured key material and whether it exists.
func KeyFromEnv() (string, error) {
	key := strings.TrimSpace(os.Getenv(EnvKey))
	if key == "" {
		return "", fmt.Errorf("%s is not set", EnvKey)
	}
	return key, nil
}

// IsEncrypted reports whether value uses the secretbox envelope.
func IsEncrypted(value string) bool {
	return strings.HasPrefix(strings.TrimSpace(value), Prefix)
}

// Encrypt returns an enc:v1 value. The key may be any high-entropy string; it
// is hashed with SHA-256 to produce the AES-256 key.
func Encrypt(plaintext, key string) (string, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return "", fmt.Errorf("encryption key is empty")
	}
	block, err := aes.NewCipher(deriveKey(key))
	if err != nil {
		return "", fmt.Errorf("create cipher")
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("create gcm")
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("generate nonce")
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return Prefix + base64.RawURLEncoding.EncodeToString(sealed), nil
}

// Decrypt opens an enc:v1 value with the same key material used by Encrypt.
func Decrypt(value, key string) (string, error) {
	value = strings.TrimSpace(value)
	if !IsEncrypted(value) {
		return "", fmt.Errorf("value is not encrypted")
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return "", fmt.Errorf("encryption key is empty")
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(value, Prefix))
	if err != nil {
		return "", fmt.Errorf("invalid encrypted value")
	}
	block, err := aes.NewCipher(deriveKey(key))
	if err != nil {
		return "", fmt.Errorf("create cipher")
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("create gcm")
	}
	if len(payload) < gcm.NonceSize()+gcm.Overhead() {
		return "", fmt.Errorf("invalid encrypted value")
	}
	nonce, ciphertext := payload[:gcm.NonceSize()], payload[gcm.NonceSize():]
	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", errors.New("cannot decrypt value")
	}
	return string(plaintext), nil
}

func deriveKey(key string) []byte {
	sum := sha256.Sum256([]byte(key))
	return sum[:]
}
