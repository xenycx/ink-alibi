package auth

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const tok = "0123456789abcdef0123456789abcdef"

func TestCheckToken(t *testing.T) {
	a := New(tok)
	if !a.CheckToken(tok) {
		t.Fatal("valid token rejected")
	}
	for _, bad := range []string{"", tok + "x", tok[:len(tok)-1], strings.ToUpper(tok)} {
		if a.CheckToken(bad) {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func issue(a *Auth, secure bool) *http.Cookie {
	rec := httptest.NewRecorder()
	a.Issue(rec, secure)
	cs := rec.Result().Cookies()
	if len(cs) != 1 {
		panic("expected one cookie")
	}
	return cs[0]
}

func reqWith(c *http.Cookie) *http.Request {
	r := httptest.NewRequest("GET", "/", nil)
	if c != nil {
		r.AddCookie(c)
	}
	return r
}

func TestIssueVerify(t *testing.T) {
	a := New(tok)
	c := issue(a, true)
	if c.Name != CookieName || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.MaxAge != 12*3600 {
		t.Fatalf("cookie attrs = %+v", c)
	}
	exp, _, ok := strings.Cut(c.Value, ".")
	if !ok {
		t.Fatalf("cookie value %q", c.Value)
	}
	if n, _ := strconv.ParseInt(exp, 10, 64); n < time.Now().Add(11*time.Hour).Unix() {
		t.Fatalf("expiry %d too soon", n)
	}
	if !a.Verify(reqWith(c)) {
		t.Fatal("fresh cookie rejected")
	}
	if c2 := issue(a, false); c2.Secure {
		t.Fatal("secure=false ignored")
	}
	if a.Verify(reqWith(nil)) {
		t.Fatal("no cookie accepted")
	}
	// other token's key
	if New(tok + "zz").Verify(reqWith(c)) {
		t.Fatal("cookie verified with a different key")
	}
	// tampered expiry
	_, mac, _ := strings.Cut(c.Value, ".")
	far := strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10)
	if a.Verify(reqWith(&http.Cookie{Name: CookieName, Value: far + "." + mac})) {
		t.Fatal("tampered expiry accepted")
	}
	for _, v := range []string{"", ".", "abc", "123.", "x.y", c.Value + "x"} {
		if a.Verify(reqWith(&http.Cookie{Name: CookieName, Value: v})) {
			t.Fatalf("accepted %q", v)
		}
	}
}

func TestVerifyExpired(t *testing.T) {
	a := New(tok)
	now := time.Now()
	a.now = func() time.Time { return now }
	c := issue(a, true)
	a.now = func() time.Time { return now.Add(12*time.Hour + time.Second) }
	if a.Verify(reqWith(c)) {
		t.Fatal("expired cookie accepted")
	}
	// A correctly signed cookie with an absurd expiry is rejected too.
	a.now = func() time.Time { return now }
	exp := strconv.FormatInt(now.Add(30*24*time.Hour).Unix(), 10)
	if a.Verify(reqWith(&http.Cookie{Name: CookieName, Value: exp + "." + a.sign(exp)})) {
		t.Fatal("overlong session accepted")
	}
}

func TestClear(t *testing.T) {
	rec := httptest.NewRecorder()
	New(tok).Clear(rec)
	c := rec.Result().Cookies()[0]
	if c.Name != CookieName || c.MaxAge >= 0 || c.Value != "" {
		t.Fatalf("clear cookie = %+v", c)
	}
}

func TestLoadOrCreateToken(t *testing.T) {
	dir := t.TempDir()
	// env wins
	got, gen, err := LoadOrCreateToken(tok, dir)
	if err != nil || got != tok || gen {
		t.Fatalf("env: %q %v %v", got, gen, err)
	}
	// short env token
	if _, _, err := LoadOrCreateToken("short", dir); err == nil {
		t.Fatal("short env token accepted")
	} else if strings.Contains(err.Error(), "short") {
		t.Fatal("error leaks the token")
	}
	// generate
	sub := filepath.Join(dir, "d")
	got, gen, err = LoadOrCreateToken("", sub)
	if err != nil || !gen || len(got) != 64 {
		t.Fatalf("generate: %q %v %v", got, gen, err)
	}
	st, err := os.Stat(filepath.Join(sub, TokenFile))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("token file: %v %v", st, err)
	}
	// read back
	got2, gen2, err := LoadOrCreateToken("", sub)
	if err != nil || gen2 || got2 != got {
		t.Fatalf("reload: %q %v %v", got2, gen2, err)
	}
	// corrupt (short) file
	os.WriteFile(filepath.Join(dir, TokenFile), []byte("abc\n"), 0o600)
	if _, _, err := LoadOrCreateToken("", dir); err == nil {
		t.Fatal("short file token accepted")
	}
}

func TestClientIP(t *testing.T) {
	cases := []struct {
		name   string
		header string
		hdr    map[string]string
		remote string
		want   string
	}{
		{"remote", "", nil, "10.0.0.1:5555", "10.0.0.1"},
		{"remote v6", "", nil, "[2001:db8::1]:443", "2001:db8::1"},
		{"no header configured ignores spoofed headers", "", map[string]string{"CF-Connecting-IP": "203.0.113.9", "X-Forwarded-For": "1.1.1.1", "X-Real-IP": "2.2.2.2"}, "10.0.0.1:1", "10.0.0.1"},
		{"x-real-ip trusted", "x-real-ip", map[string]string{"X-Real-IP": "198.51.100.8", "CF-Connecting-IP": "203.0.113.9"}, "10.0.0.1:1", "198.51.100.8"},
		{"cf not consulted when x-real-ip configured", "X-Real-IP", map[string]string{"CF-Connecting-IP": "203.0.113.9"}, "10.0.0.1:1", "10.0.0.1"},
		{"xff last entry", "X-Forwarded-For", map[string]string{"X-Forwarded-For": "6.6.6.6, 198.51.100.7"}, "10.0.0.1:1", "198.51.100.7"},
		{"invalid falls back", "X-Real-IP", map[string]string{"X-Real-IP": "not-an-ip"}, "10.0.0.1:1", "10.0.0.1"},
		{"remote no port", "", nil, "10.0.0.3", "10.0.0.3"},
	}
	defer SetClientIPHeader("")
	for _, c := range cases {
		SetClientIPHeader(c.header)
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.remote
		for k, v := range c.hdr {
			r.Header.Set(k, v)
		}
		if got := ClientIP(r); got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}
