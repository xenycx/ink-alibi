// Package auth implements the admin token, the signed admin session cookie
// and the client IP rule shared by the hub and the admin API.
package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// CookieName is the admin session cookie.
	CookieName = "ia_admin"
	// SessionTTL is the lifetime of an admin session.
	SessionTTL = 12 * time.Hour
	// MinTokenLen is the minimum accepted admin token length.
	MinTokenLen = 24
	// TokenFile is the name of the generated token file inside the data dir.
	TokenFile = "admin-token.txt"
)

// Auth checks the admin secret and issues/verifies session cookies.
//
// It has two modes:
//   - token mode (New): the admin token — ADMIN_TOKEN, or the generated
//     one-time setup code in admin-token.txt — is the login secret and the
//     cookie HMAC key is sha256("inkalibi-admin:" + token);
//   - password mode (UsePassword, after first-run setup): a PBKDF2 password
//     hash is the login secret, the cookie HMAC key is the stored random
//     session secret, and the token/setup code is no longer accepted.
//
// All methods are safe for concurrent use; the mode and key can change at
// runtime (setup, password change) and Verify always uses the current key.
type Auth struct {
	mu       sync.RWMutex
	tokenSum [32]byte
	tokenOK  bool   // a non-empty token is configured and still accepted
	pwHash   string // encoded PBKDF2 hash; "" = token mode
	key      []byte
	now      func() time.Time
}

// New derives the HMAC key from the admin token: sha256("inkalibi-admin:" + token).
// An empty token disables token login (CheckToken always false).
func New(token string) *Auth {
	k := sha256.Sum256([]byte("inkalibi-admin:" + token))
	return &Auth{tokenSum: sha256.Sum256([]byte(token)), tokenOK: token != "", key: k[:], now: time.Now}
}

// UsePassword switches a to password mode: encodedHash (from HashPassword) becomes
// the login secret and the hex session secret (from NewSessionSecret, >= 32 bytes)
// the cookie HMAC key. The token / setup code stops being accepted and every
// cookie signed with a previous key becomes invalid.
func (a *Auth) UsePassword(encodedHash, sessionSecretHex string) error {
	if _, err := parseHash(encodedHash); err != nil {
		return err
	}
	key, err := hex.DecodeString(sessionSecretHex)
	if err != nil || len(key) < SessionSecretBytes {
		return errors.New("auth: session secret must be at least 32 hex-encoded bytes")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.pwHash = encodedHash
	a.key = key
	a.tokenOK = false
	a.tokenSum = [32]byte{}
	return nil
}

// HasPassword reports whether a is in password mode.
func (a *Auth) HasPassword() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.pwHash != ""
}

// CheckPassword verifies pw against the configured password hash (PBKDF2, constant-time
// compare). Always false in token mode.
func (a *Auth) CheckPassword(pw string) bool {
	a.mu.RLock()
	h := a.pwHash
	a.mu.RUnlock()
	if h == "" {
		return false
	}
	return VerifyPassword(h, pw)
}

// CheckLogin checks an admin login secret: the password in password mode,
// otherwise the admin token (ADMIN_TOKEN or the setup code).
func (a *Auth) CheckLogin(secret string) bool {
	if a.HasPassword() {
		return a.CheckPassword(secret)
	}
	return a.CheckToken(secret)
}

// LoadOrCreateToken returns the admin token: envToken if set (must be >= 24 chars),
// else the contents of dataDir/admin-token.txt, else a newly generated 64-hex-char
// token written to that file with mode 0600 (generated = true).
func LoadOrCreateToken(envToken, dataDir string) (token string, generated bool, err error) {
	if envToken = strings.TrimSpace(envToken); envToken != "" {
		if len(envToken) < MinTokenLen {
			return "", false, fmt.Errorf("auth: ADMIN_TOKEN must be at least %d characters", MinTokenLen)
		}
		return envToken, false, nil
	}
	path := filepath.Join(dataDir, TokenFile)
	b, err := os.ReadFile(path)
	if err == nil {
		t := strings.TrimSpace(string(b))
		if len(t) < MinTokenLen {
			return "", false, fmt.Errorf("auth: token in %s is shorter than %d characters", path, MinTokenLen)
		}
		return t, false, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", false, fmt.Errorf("auth: read %s: %w", path, err)
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", false, fmt.Errorf("auth: generate token: %w", err)
	}
	t := hex.EncodeToString(raw[:])
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return "", false, fmt.Errorf("auth: create %s: %w", dataDir, err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", false, fmt.Errorf("auth: create %s: %w", path, err)
	}
	_, werr := f.WriteString(t + "\n")
	serr := f.Sync()
	cerr := f.Close()
	if err := errors.Join(werr, serr, cerr); err != nil {
		os.Remove(path)
		return "", false, fmt.Errorf("auth: write %s: %w", path, err)
	}
	return t, true, nil
}

// CheckToken compares t with the admin token in constant time
// (hashing first so the length is not leaked either). It is always false once
// a password is configured (the setup code is single-use) or when the token is empty.
func (a *Auth) CheckToken(t string) bool {
	sum := sha256.Sum256([]byte(t))
	a.mu.RLock()
	want, ok := a.tokenSum, a.tokenOK
	a.mu.RUnlock()
	eq := subtle.ConstantTimeCompare(sum[:], want[:]) == 1
	return ok && eq
}

func (a *Auth) sign(exp string) string {
	a.mu.RLock()
	key := a.key
	a.mu.RUnlock()
	m := hmac.New(sha256.New, key)
	m.Write([]byte(exp))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// Issue sets the ia_admin session cookie ("<expiryUnix>.<base64url HMAC(expiry)>"), valid 12 h.
func (a *Auth) Issue(w http.ResponseWriter, secure bool) {
	exp := strconv.FormatInt(a.now().Add(SessionTTL).Unix(), 10)
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    exp + "." + a.sign(exp),
		Path:     "/",
		MaxAge:   int(SessionTTL / time.Second),
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
	})
}

// Clear removes the session cookie.
func (a *Auth) Clear(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
}

// Verify reports whether r carries a valid, unexpired admin session cookie.
func (a *Auth) Verify(r *http.Request) bool {
	if a == nil {
		return false
	}
	c, err := r.Cookie(CookieName)
	if err != nil {
		return false
	}
	exp, mac, ok := strings.Cut(c.Value, ".")
	if !ok || exp == "" || len(exp) > 20 {
		return false
	}
	ts, err := strconv.ParseInt(exp, 10, 64)
	if err != nil || ts <= a.now().Unix() {
		return false
	}
	// Reject sessions claiming to live longer than a fresh one (defence in depth).
	if ts > a.now().Add(SessionTTL+time.Minute).Unix() {
		return false
	}
	got, err := base64.RawURLEncoding.DecodeString(mac)
	if err != nil {
		return false
	}
	want, _ := base64.RawURLEncoding.DecodeString(a.sign(exp))
	return hmac.Equal(got, want)
}

// clientIPHeader names the ONE request header trusted to carry the visitor's
// address, set by the reverse proxy in front of the app (RivetPanel sets
// X-Real-IP to the address it verified and passes visitor-supplied
// CF-Connecting-IP / X-Forwarded-For through untouched, so those must never be
// trusted). Empty = use the connection's RemoteAddr (local runs, tests).
// Configured once from env CLIENT_IP_HEADER; SetClientIPHeader overrides it.
var clientIPHeader atomic.Value // string

func init() {
	clientIPHeader.Store(http.CanonicalHeaderKey(strings.TrimSpace(os.Getenv("CLIENT_IP_HEADER"))))
}

// SetClientIPHeader sets the single trusted client-IP header ("" = RemoteAddr only).
func SetClientIPHeader(name string) {
	clientIPHeader.Store(http.CanonicalHeaderKey(strings.TrimSpace(name)))
}

// ClientIPHeader is the trusted client-IP header name ("" = RemoteAddr only).
func ClientIPHeader() string { h, _ := clientIPHeader.Load().(string); return h }

// ClientIP returns the client IP from the configured trusted header (its last
// comma-separated entry, i.e. the one the trusted proxy added), else the
// RemoteAddr host. Values that are not valid IPs fall back to RemoteAddr.
// No other forwarding header is ever consulted, so visitors cannot spoof it.
func ClientIP(r *http.Request) string {
	if h, _ := clientIPHeader.Load().(string); h != "" {
		if v := r.Header.Values(h); len(v) > 0 {
			parts := strings.Split(v[len(v)-1], ",")
			if ip := net.ParseIP(strings.TrimSpace(parts[len(parts)-1])); ip != nil {
				return ip.String()
			}
		}
	}
	return remoteHost(r.RemoteAddr)
}

func remoteHost(addr string) string {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.String()
	}
	return host
}
