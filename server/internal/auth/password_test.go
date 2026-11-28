package auth

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestHashAndVerifyPassword(t *testing.T) {
	const pw = "correct horse battery"
	h1, err := HashPassword(pw)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(h1, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2-sha256" {
		t.Fatalf("encoding = %q", h1)
	}
	if n, _ := strconv.Atoi(parts[1]); n < 600000 {
		t.Fatalf("iterations = %d", n)
	}
	p, err := parseHash(h1)
	if err != nil || len(p.salt) != 16 || len(p.key) != 32 {
		t.Fatalf("parsed = %+v, %v", p, err)
	}
	if strings.Contains(h1, pw) {
		t.Fatal("hash contains the password")
	}
	if !VerifyPassword(h1, pw) {
		t.Fatal("correct password rejected")
	}
	for _, bad := range []string{"", pw + " ", "Correct horse battery", pw[:len(pw)-1]} {
		if VerifyPassword(h1, bad) {
			t.Fatalf("accepted %q", bad)
		}
	}
	h2, _ := HashPassword(pw)
	if h1 == h2 {
		t.Fatal("same salt twice")
	}
	for _, bad := range []string{"", "x", "pbkdf2-sha256$600000$$", "pbkdf2-sha256$10$" + parts[2] + "$" + parts[3],
		"pbkdf2-sha1$600000$" + parts[2] + "$" + parts[3], "pbkdf2-sha256$99999999$" + parts[2] + "$" + parts[3],
		"pbkdf2-sha256$600000$!!$" + parts[3]} {
		if VerifyPassword(bad, pw) {
			t.Fatalf("malformed hash %q verified", bad)
		}
	}
}

func TestValidatePassword(t *testing.T) {
	for pw, want := range map[string]error{
		"short":        ErrWeakPassword,
		"            ": ErrWeakPassword,
		"elevenchars":  ErrWeakPassword,
		"twelve chars": nil,
		"ქართული პაროლი":          nil,
		strings.Repeat("a", 200):  nil,
		strings.Repeat("a", 201):  ErrLongPassword,
		strings.Repeat("ა", 200):  nil,
		"bad utf8 \xff\xfe long!": ErrWeakPassword,
	} {
		if got := ValidatePassword(pw); got != want {
			t.Errorf("ValidatePassword(%q) = %v, want %v", pw, got, want)
		}
	}
}

func TestNewSessionSecret(t *testing.T) {
	a, err := NewSessionSecret()
	if err != nil || len(a) != 64 {
		t.Fatalf("%q %v", a, err)
	}
	b, _ := NewSessionSecret()
	if a == b {
		t.Fatal("not random")
	}
}

func TestUsePasswordModeAndRotation(t *testing.T) {
	a := New(tok)
	tokenCookie := issue(a, true)
	if !a.Verify(reqWith(tokenCookie)) || a.HasPassword() || !a.CheckLogin(tok) {
		t.Fatal("token mode broken")
	}
	if err := a.UsePassword("garbage", strings.Repeat("ab", 32)); err == nil {
		t.Fatal("bad hash accepted")
	}
	hash, _ := HashPassword("first password!")
	if err := a.UsePassword(hash, "abcd"); err == nil {
		t.Fatal("short secret accepted")
	}
	s1, _ := NewSessionSecret()
	if err := a.UsePassword(hash, s1); err != nil {
		t.Fatal(err)
	}
	if !a.HasPassword() {
		t.Fatal("not in password mode")
	}
	if a.Verify(reqWith(tokenCookie)) {
		t.Fatal("token-key cookie still valid after setup")
	}
	if a.CheckToken(tok) || a.CheckLogin(tok) {
		t.Fatal("setup code still accepted after setup")
	}
	if !a.CheckLogin("first password!") || a.CheckLogin("wrong password") {
		t.Fatal("password login broken")
	}
	c1 := issue(a, true)
	if !a.Verify(reqWith(c1)) {
		t.Fatal("password-mode cookie rejected")
	}
	// rotation
	hash2, _ := HashPassword("second password!")
	s2, _ := NewSessionSecret()
	if err := a.UsePassword(hash2, s2); err != nil {
		t.Fatal(err)
	}
	if a.Verify(reqWith(c1)) {
		t.Fatal("old session survived rotation")
	}
	if a.CheckLogin("first password!") || !a.CheckLogin("second password!") {
		t.Fatal("password not replaced")
	}
	if !a.Verify(reqWith(issue(a, true))) {
		t.Fatal("new cookie rejected")
	}
}

func TestEmptyTokenNeverMatches(t *testing.T) {
	a := New("")
	if a.CheckToken("") || a.CheckLogin("") || a.CheckPassword("") {
		t.Fatal("empty secret accepted")
	}
}

func TestRemoveTokenFile(t *testing.T) {
	dir := t.TempDir()
	if err := RemoveTokenFile(dir); err != nil {
		t.Fatal("missing file:", err)
	}
	if _, _, err := LoadOrCreateToken("", dir); err != nil {
		t.Fatal(err)
	}
	if err := RemoveTokenFile(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, TokenFile)); !os.IsNotExist(err) {
		t.Fatal("file still there")
	}
}
