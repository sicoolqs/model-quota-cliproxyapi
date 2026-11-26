package secretbox

import (
	"strings"
	"testing"
)

func TestEncryptDecryptRoundTrip(t *testing.T) {
	encrypted, err := Encrypt("console-password", "test-key")
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if !IsEncrypted(encrypted) {
		t.Fatalf("encrypted value lacks prefix: %q", encrypted)
	}
	if strings.Contains(encrypted, "console-password") {
		t.Fatal("ciphertext leaked plaintext")
	}
	decrypted, err := Decrypt(encrypted, "test-key")
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if decrypted != "console-password" {
		t.Fatalf("decrypted = %q", decrypted)
	}
}

func TestDecryptRejectsWrongKey(t *testing.T) {
	encrypted, err := Encrypt("secret", "key-a")
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if _, err := Decrypt(encrypted, "key-b"); err == nil {
		t.Fatal("expected wrong-key failure")
	}
}

func TestDecryptRejectsMalformedValue(t *testing.T) {
	if _, err := Decrypt("enc:v1:not-base64", "key"); err == nil {
		t.Fatal("expected malformed-value failure")
	}
	if _, err := Decrypt("plaintext", "key"); err == nil {
		t.Fatal("expected non-ciphertext failure")
	}
}
