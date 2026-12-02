package security

import (
	"crypto/sha256"
	"encoding/base64"
	"testing"

	"golang.org/x/crypto/pbkdf2"
)

func TestHashPasswordUsesDefaultIterations(t *testing.T) {
	const (
		password = "correct-horse-battery-staple"
		salt     = "0123456789abcdef0123456789abcdef"
	)
	expected := base64.URLEncoding.EncodeToString(
		pbkdf2.Key([]byte(password), []byte(salt), DefaultPasswordHashIterations, 32, sha256.New),
	)
	got := HashPassword(password, salt)
	if got != expected {
		t.Fatalf("HashPassword digest mismatch: got %q want %q", got, expected)
	}
	if !VerifyPassword(password, salt, got) {
		t.Fatal("VerifyPassword rejected valid password")
	}
	if VerifyPassword("wrong-password", salt, got) {
		t.Fatal("VerifyPassword accepted invalid password")
	}
}
