package auth

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// PBKDF2Iterations is the work factor for new password hashes (OWASP 2023+: ≥ 600 000 for SHA-256).
	PBKDF2Iterations = 600_000
	// MinPasswordRunes / MaxPasswordRunes bound an admin password.
	MinPasswordRunes = 12
	MaxPasswordRunes = 200
	// SessionSecretBytes is the size of the random cookie HMAC key.
	SessionSecretBytes = 32

	hashScheme = "pbkdf2-sha256"
	saltBytes  = 16
	keyBytes   = 32
	// Bounds accepted when parsing a stored hash (defends against a tampered file
	// turning every login into a CPU sink, or into a trivially weak hash).
	minParseIterations = 100_000
	maxParseIterations = 10_000_000
)

// ErrWeakPassword / ErrLongPassword are returned by ValidatePassword.
var (
	ErrWeakPassword = fmt.Errorf("auth: password must be at least %d characters", MinPasswordRunes)
	ErrLongPassword = fmt.Errorf("auth: password must be at most %d characters", MaxPasswordRunes)
)

// ValidatePassword enforces the admin password length rule (12..200 characters).
func ValidatePassword(pw string) error {
	if !utf8.ValidString(pw) {
		return ErrWeakPassword
	}
	n := utf8.RuneCountInString(pw)
	switch {
	case n < MinPasswordRunes || strings.TrimSpace(pw) == "":
		return ErrWeakPassword
	case n > MaxPasswordRunes:
		return ErrLongPassword
	}
	return nil
}

// HashPassword returns "pbkdf2-sha256$<iterations>$<b64 salt>$<b64 key>" using a
// fresh 16-byte random salt and PBKDF2Iterations rounds of HMAC-SHA-256.
func HashPassword(pw string) (string, error) {
	salt := make([]byte, saltBytes)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("auth: salt: %w", err)
	}
	dk, err := pbkdf2.Key(sha256.New, pw, salt, PBKDF2Iterations, keyBytes)
	if err != nil {
		return "", fmt.Errorf("auth: pbkdf2: %w", err)
	}
	enc := base64.RawStdEncoding
	return hashScheme + "$" + strconv.Itoa(PBKDF2Iterations) + "$" + enc.EncodeToString(salt) + "$" + enc.EncodeToString(dk), nil
}

type parsedHash struct {
	iter int
	salt []byte
	key  []byte
}

func parseHash(encoded string) (parsedHash, error) {
	bad := errors.New("auth: malformed password hash")
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != hashScheme {
		return parsedHash{}, bad
	}
	iter, err := strconv.Atoi(parts[1])
	if err != nil || iter < minParseIterations || iter > maxParseIterations {
		return parsedHash{}, bad
	}
	enc := base64.RawStdEncoding
	salt, err := enc.DecodeString(parts[2])
	if err != nil || len(salt) < 8 {
		return parsedHash{}, bad
	}
	key, err := enc.DecodeString(parts[3])
	if err != nil || len(key) < 16 || len(key) > 64 {
		return parsedHash{}, bad
	}
	return parsedHash{iter: iter, salt: salt, key: key}, nil
}

// VerifyPassword reports whether pw matches the encoded hash. The derived key is
// compared with subtle.ConstantTimeCompare. Malformed hashes never match.
func VerifyPassword(encoded, pw string) bool {
	p, err := parseHash(encoded)
	if err != nil {
		return false
	}
	dk, err := pbkdf2.Key(sha256.New, pw, p.salt, p.iter, len(p.key))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(dk, p.key) == 1
}

// NewSessionSecret returns 32 random bytes, hex encoded (the cookie HMAC key in password mode).
func NewSessionSecret() (string, error) {
	b := make([]byte, SessionSecretBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("auth: session secret: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// RemoveTokenFile deletes dataDir/admin-token.txt (the used-up setup code).
// A missing file is not an error.
func RemoveTokenFile(dataDir string) error {
	err := os.Remove(filepath.Join(dataDir, TokenFile))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("auth: remove %s: %w", TokenFile, err)
	}
	return nil
}
