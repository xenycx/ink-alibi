package admin

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"inkalibi/internal/look"
)

var (
	tMP3 = append([]byte("ID3\x04\x00\x00\x00\x00\x00\x00"), make([]byte, 32)...)
	tOGG = append([]byte("OggS\x00\x02"), make([]byte, 32)...)
)

// raw sends a binary body with the given Content-Type.
func (e *env) raw(t *testing.T, method, path, ctype string, body []byte, opts ...opt) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, "http://game.example"+path, bytes.NewReader(body))
	r.AddCookie(e.cookie)
	r.Header.Set("X-Admin", "1")
	r.Header.Set("Origin", "http://game.example")
	if ctype != "" {
		r.Header.Set("Content-Type", ctype)
	}
	for _, o := range opts {
		o(r)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, r)
	return rec
}

func adminLook(t *testing.T, rec *httptest.ResponseRecorder) look.Admin {
	t.Helper()
	var a look.Admin
	if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil {
		t.Fatalf("decode %s: %v", rec.Body, err)
	}
	return a
}

func TestLookAuthAndCSRF(t *testing.T) {
	e := setup(t, false)
	mutating := []struct{ method, path, body string }{
		{"POST", "/admin/api/look", `{"animation":"off"}`},
		{"POST", "/admin/api/sounds/packs", `{"name":"x"}`},
		{"PUT", "/admin/api/sounds/packs/x/join", string(tMP3)},
		{"POST", "/admin/api/sounds/packs/x/zip", "PK"},
		{"DELETE", "/admin/api/sounds/packs/x", ""},
		{"DELETE", "/admin/api/sounds/packs/x/join", ""},
	}
	for _, m := range mutating {
		expect(t, e.do(t, m.method, m.path, m.body, noCookie), 401, "unauthorized")
		expect(t, e.do(t, m.method, m.path, m.body, noXAdmin), 403, "forbidden")
		expect(t, e.do(t, m.method, m.path, m.body, origin("https://evil.example")), 403, "forbidden")
	}
	expect(t, e.do(t, "GET", "/admin/api/look", "", noCookie), 401, "unauthorized")
	if len(e.ops.packs.List()) != 0 || e.ops.lk.Animation != "subtle" {
		t.Fatal("refused requests changed state")
	}
}

func TestLookSettings(t *testing.T) {
	e := setup(t, false)
	rec := e.do(t, "GET", "/admin/api/look", "")
	expect(t, rec, 200, "")
	a := adminLook(t, rec)
	if a.Look.AvatarStyle != "thumbs" || a.Look.Animation != "subtle" || a.Look.Sounds.Pack != "builtin" ||
		len(a.AvatarStyles) != len(look.AvatarStyles) || a.Packs == nil || a.Look.Sounds.Files == nil {
		t.Fatalf("look %+v", a)
	}
	rec = e.do(t, "POST", "/admin/api/look", `{"avatarStyle":"pixel-art","animation":"lively"}`)
	expect(t, rec, 200, "")
	if a := adminLook(t, rec); a.Look.AvatarStyle != "pixel-art" || a.Look.Animation != "lively" {
		t.Fatalf("after set %+v", a.Look)
	}
	expect(t, e.do(t, "POST", "/admin/api/look", `{"avatarStyle":"bottts"}`), 400, "bad_avatar_style")
	expect(t, e.do(t, "POST", "/admin/api/look", `{"animation":"crazy"}`), 400, "bad_animation")
	expect(t, e.do(t, "POST", "/admin/api/look", `{"soundPack":"nope"}`), 400, "bad_sound_pack")
	expect(t, e.do(t, "POST", "/admin/api/look", `{"soundPack":`), 400, "bad_request")
	expect(t, e.do(t, "POST", "/admin/api/look", `{"soundPack":"builtin"}`), 200, "")
}

func TestSoundPackEndpoints(t *testing.T) {
	e := setup(t, false)
	rec := e.do(t, "POST", "/admin/api/sounds/packs", `{"name":"Retro Arcade"}`)
	expect(t, rec, 200, "")
	if strings.TrimSpace(rec.Body.String()) != `{"id":"retro-arcade"}` {
		t.Fatalf("create = %s", rec.Body)
	}
	expect(t, e.do(t, "POST", "/admin/api/sounds/packs", `{"name":""}`), 400, "bad_name")
	expect(t, e.do(t, "POST", "/admin/api/sounds/packs", `{}`), 400, "bad_name")

	p := "/admin/api/sounds/packs/retro-arcade"
	rec = e.raw(t, "PUT", p+"/join", "audio/mpeg", tMP3)
	expect(t, rec, 200, "")
	if a := adminLook(t, rec); len(a.Packs) != 1 || strings.Join(a.Packs[0].Files, ",") != "join" {
		t.Fatalf("after put %+v", a.Packs)
	}
	// browsers label files variously; the magic bytes decide
	expect(t, e.raw(t, "PUT", p+"/win", "application/octet-stream", tOGG), 200, "")
	expect(t, e.raw(t, "PUT", p+"/win", "", tOGG), 200, "")
	expect(t, e.raw(t, "PUT", p+"/win", "text/html", tOGG), 415, "unsupported_type")
	expect(t, e.raw(t, "PUT", p+"/win", "audio/mpeg", []byte("<html><script>")), 400, "bad_audio")
	expect(t, e.raw(t, "PUT", p+"/win", "audio/mpeg", nil), 400, "bad_request")
	expect(t, e.raw(t, "PUT", p+"/nope", "audio/mpeg", tMP3), 400, "bad_event")
	expect(t, e.raw(t, "PUT", "/admin/api/sounds/packs/ghost/join", "audio/mpeg", tMP3), 404, "not_found")
	expect(t, e.raw(t, "PUT", "/admin/api/sounds/packs/builtin/join", "audio/mpeg", tMP3), 404, "not_found")
	expect(t, e.raw(t, "PUT", "/admin/api/sounds/packs/..%2f..%2fx/join", "audio/mpeg", tMP3), 404, "not_found")
	big := append(append([]byte{}, tMP3...), make([]byte, look.MaxFile)...)
	expect(t, e.raw(t, "PUT", p+"/win", "audio/mpeg", big), 413, "too_large")

	// zip
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range map[string][]byte{"tick.mp3": tMP3, "chat.ogg": tOGG, "notes.txt": []byte("x"), "dir/lose.mp3": tMP3} {
		w, _ := zw.Create(name)
		w.Write(data)
	}
	zw.Close()
	rec = e.raw(t, "POST", p+"/zip", "application/zip", buf.Bytes())
	expect(t, rec, 200, "")
	var zr look.ZipResult
	json.Unmarshal(rec.Body.Bytes(), &zr)
	if strings.Join(zr.Added, ",") != "tick,chat" || len(zr.Skipped) != 2 {
		t.Fatalf("zip result %+v", zr)
	}
	expect(t, e.raw(t, "POST", p+"/zip", "application/zip", []byte("not a zip")), 400, "bad_zip")
	expect(t, e.raw(t, "POST", p+"/zip", "text/plain", buf.Bytes()), 415, "unsupported_type")
	expect(t, e.raw(t, "POST", p+"/zip", "application/zip", make([]byte, look.MaxZip+1)), 413, "too_large")

	// activate the pack, then delete pieces
	expect(t, e.do(t, "POST", "/admin/api/look", `{"soundPack":"retro-arcade"}`), 200, "")
	rec = e.do(t, "DELETE", p+"/tick", "")
	expect(t, rec, 200, "")
	if a := adminLook(t, rec); strings.Contains(strings.Join(a.Packs[0].Files, ","), "tick") || a.Look.Sounds.Files["join"] == "" {
		t.Fatalf("after delete event %+v", a)
	}
	expect(t, e.do(t, "DELETE", p+"/tick", ""), 404, "not_found")
	expect(t, e.do(t, "DELETE", p+"/bogus", ""), 400, "bad_event")
	expect(t, e.do(t, "DELETE", p, ""), 200, "")
	expect(t, e.do(t, "DELETE", p, ""), 404, "not_found")
}

func TestSoundsWithoutStorage(t *testing.T) {
	e := setup(t, false)
	e.ops.packs = nil
	expect(t, e.do(t, "POST", "/admin/api/sounds/packs", `{"name":"x"}`), 503, "sounds_unavailable")
	if a := adminLook(t, e.do(t, "GET", "/admin/api/look", "")); a.Packs == nil {
		t.Fatal("packs must be [] not null")
	}
}

// The body limit for ordinary admin JSON stays 64 KiB even under /sounds paths.
func TestBodyLimits(t *testing.T) {
	for _, c := range []struct {
		method, path string
		want         int64
	}{
		{http.MethodPut, "/admin/api/sounds/packs/a/join", look.MaxFile},
		{http.MethodPost, "/admin/api/sounds/packs/a/zip", look.MaxZip},
		{http.MethodPost, "/admin/api/sounds/packs", maxBody},
		{http.MethodPost, "/admin/api/look", maxBody},
		{http.MethodPost, "/admin/api/announce", maxBody},
	} {
		r := httptest.NewRequest(c.method, c.path, nil)
		if got := bodyLimit(r); got != c.want {
			t.Errorf("%s %s: %d want %d", c.method, c.path, got, c.want)
		}
	}
}
