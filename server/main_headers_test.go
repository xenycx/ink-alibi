package main

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"inkalibi/internal/hub"
	"inkalibi/internal/look"
	"inkalibi/internal/prompts"
	"inkalibi/internal/store"
)

func TestSecurityHeaders(t *testing.T) {
	ok := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	for _, hsts := range []bool{true, false} {
		rec := httptest.NewRecorder()
		securityHeaders(ok, hsts).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
		h := rec.Header()
		if h.Get("Cross-Origin-Opener-Policy") != "same-origin" || h.Get("Cross-Origin-Resource-Policy") != "same-origin" {
			t.Fatalf("COOP/CORP missing: %v", h)
		}
		if got := h.Get("Strict-Transport-Security"); (got == "max-age=31536000") != hsts {
			t.Fatalf("hsts=%v: Strict-Transport-Security %q", hsts, got)
		}
	}
}

func TestCSPAllowsSelfMedia(t *testing.T) {
	// The only external origin is the Discord CDN, for linked players' pictures (img-src only).
	rest := strings.Replace(csp, " https://cdn.discordapp.com;", ";", 1)
	if !strings.Contains(csp, "img-src 'self' data: blob: https://cdn.discordapp.com;") ||
		!strings.Contains(csp, "media-src 'self'") || strings.Contains(rest, "http") {
		t.Fatalf("csp = %q", csp)
	}
}

func TestLookAndSoundRoutes(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	packs, err := look.OpenPacks(filepath.Join(st.Dir(), "sounds"))
	if err != nil {
		t.Fatal(err)
	}
	lib, err := prompts.Load()
	if err != nil {
		t.Fatal(err)
	}
	h := hub.New(hub.Config{Lib: lib, Store: st, Sounds: packs, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	t.Cleanup(func() { _ = h.Shutdown(t.Context()) })
	id, err := h.CreateSoundPack("Party")
	if err != nil {
		t.Fatal(err)
	}
	wav := append([]byte("RIFF\x24\x00\x00\x00WAVEfmt "), make([]byte, 32)...)
	if err := h.PutSound(id, "win", wav); err != nil {
		t.Fatal(err)
	}
	if err := h.SetLook(nil, nil, &id); err != nil {
		t.Fatal(err)
	}
	static := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("static")) })
	srv := httptest.NewServer(securityHeaders(newMux(h, http.NotFoundHandler(), packs, static, nil), false))
	defer srv.Close()

	get := func(p string) (*http.Response, []byte) {
		t.Helper()
		req, _ := http.NewRequest("GET", srv.URL+p, nil)
		// Don't follow ServeMux's clean-path redirects: a redirect is not content.
		resp, err := (&http.Transport{}).RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp, b
	}
	resp, body := get("/api/look")
	var v look.View
	if resp.StatusCode != 200 || resp.Header.Get("Cache-Control") != "no-cache" || json.Unmarshal(body, &v) != nil {
		t.Fatalf("/api/look %d %v %s", resp.StatusCode, resp.Header, body)
	}
	url := v.Sounds.Files["win"]
	if v.Sounds.Pack != "party" || !strings.HasPrefix(url, "/sounds/party/win.wav?v=") {
		t.Fatalf("look %+v", v)
	}
	resp, body = get(url)
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "audio/wav" || !strings.Contains(resp.Header.Get("Cache-Control"), "immutable") ||
		resp.Header.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "media-src 'self'") || len(body) != len(wav) {
		t.Fatalf("sound %d %v", resp.StatusCode, resp.Header)
	}
	if resp, _ := get("/api/nope"); resp.StatusCode != 404 {
		t.Fatalf("/api/nope %d", resp.StatusCode)
	}
	for _, p := range []string{
		"/sounds/party/../../config.json", "/sounds/..%2f..%2fconfig.json", "/sounds/party/..%2fmanifest.json",
		"/sounds/party/%2e%2e/manifest.json", "/sounds/manifest.json", "/sounds/party/win.wav%00.mp3",
		"/sounds/party//win.wav", "/sounds/%2e%2e/secrets.json", "/sounds/party/win.wav/",
	} {
		resp, body := get(p)
		if resp.StatusCode == 200 || strings.Contains(string(body), "sessionSecret") || strings.Contains(string(body), "version") {
			t.Errorf("%s: %d %q", p, resp.StatusCode, body)
		}
	}
}
