package hub

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"strings"
)

// codeAlphabet is the room code alphabet (no I, O).
const codeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ"

const codeLen = 4

var errNoCode = errors.New("hub: no free room code")

// randUint32 returns a crypto-random uint32.
func randUint32() uint32 {
	var b [4]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never fails (Go ≥ 1.24)
	return binary.LittleEndian.Uint32(b[:])
}

// randomCode returns a uniformly random room code.
func randomCode() string {
	var b [codeLen]byte
	n := uint32(len(codeAlphabet))
	for i := range b {
		// Rejection sampling to avoid modulo bias.
		limit := ^uint32(0) - (^uint32(0) % n)
		for {
			v := randUint32()
			if v < limit {
				b[i] = codeAlphabet[v%n]
				break
			}
		}
	}
	return string(b[:])
}

// newCode returns a random code for which taken returns false.
func newCode(taken func(string) bool) (string, error) {
	for range 200 {
		c := randomCode()
		if !taken(c) {
			return c, nil
		}
	}
	return "", errNoCode
}

// normalizeCode upper-cases user input and validates it as a room code.
func normalizeCode(s string) (string, bool) {
	s = strings.ToUpper(strings.TrimSpace(s))
	if len(s) != codeLen {
		return "", false
	}
	for i := 0; i < len(s); i++ {
		if strings.IndexByte(codeAlphabet, s[i]) < 0 {
			return "", false
		}
	}
	return s, true
}

func randHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// newPlayerID returns 8 lowercase hex chars.
func newPlayerID() string { return randHex(4) }

// newToken returns a 128-bit session token as 32 hex chars.
func newToken() string { return randHex(16) }

// validToken reports whether s looks like a session token.
func validToken(s string) bool {
	if len(s) != 32 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}
