package admin

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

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
	// declared over the cap: refused before a byte is read
	expect(t, e.raw(t, "POST", p+"/zip", "application/zip", []byte("PK"), declared(look.MaxZip+1)), 413, "too_large")
	expect(t, e.raw(t, "PUT", p+"/win", "audio/mpeg", tMP3, declared(look.MaxFile+1)), 413, "too_large")
	assertNoTemp(t, e.ops.packsDir)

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

// declared sets the request's Content-Length (the body itself stays small).
func declared(n int64) opt { return func(r *http.Request) { r.ContentLength = n } }

// assertNoTemp fails if a spooled upload or staging dir was left in the packs dir.
func assertNoTemp(t *testing.T, dir string) {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".upload-") || strings.HasPrefix(e.Name(), ".staging-") {
			t.Fatalf("leftover %s", e.Name())
		}
	}
}

// A zip over the old 8 MiB limit streams through the handler and is stored;
// temp files are gone after success and after failure.
func TestLargeZipUpload(t *testing.T) {
	e := setup(t, false)
	expect(t, e.do(t, "POST", "/admin/api/sounds/packs", `{"name":"Big"}`), 200, "")
	big := make([]byte, 9<<20) // incompressible, stored: zip > 9 MiB
	x := uint32(2463534242)
	for i := range big {
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		big[i] = byte(x)
	}
	copy(big, tMP3)
	path := t.TempDir() + "/big.zip"
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, _ := zw.CreateHeader(&zip.FileHeader{Name: "join.mp3", Method: zip.Store})
	w.Write(big)
	w, _ = zw.Create("win.ogg")
	w.Write(tOGG)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
	body, err := os.ReadFile(path)
	if err != nil || len(body) <= 8<<20 {
		t.Fatalf("zip %d bytes, %v", len(body), err)
	}
	rec := e.raw(t, "POST", "/admin/api/sounds/packs/big/zip", "application/zip", body)
	expect(t, rec, 200, "")
	var zr look.ZipResult
	json.Unmarshal(rec.Body.Bytes(), &zr)
	if strings.Join(zr.Added, ",") != "join,win" {
		t.Fatalf("zip result %+v", zr)
	}
	if got, err := os.ReadFile(e.ops.packsDir + "/big/join.mp3"); err != nil || !bytes.Equal(got, big) {
		t.Fatalf("stored join.mp3 differs (%v)", err)
	}
	assertNoTemp(t, e.ops.packsDir)

	// unknown length (chunked) works too; a corrupt one fails and leaves nothing
	r := httptest.NewRequest("POST", "http://game.example/admin/api/sounds/packs/big/zip", io.MultiReader(bytes.NewReader(body[:len(body)/2])))
	r.ContentLength = -1
	r.AddCookie(e.cookie)
	r.Header.Set("X-Admin", "1")
	r.Header.Set("Origin", "http://game.example")
	r.Header.Set("Content-Type", "application/zip")
	rr := httptest.NewRecorder()
	e.h.ServeHTTP(rr, r)
	expect(t, rr, 400, "bad_zip")
	assertNoTemp(t, e.ops.packsDir)
}

func TestLookErrorCodes(t *testing.T) {
	for _, c := range []struct {
		err    error
		status int
		code   string
	}{
		{look.ErrStorageFull, 409, "storage_full"},
		{look.ErrPackFull, 409, "pack_full"},
		{look.ErrTooLarge, 413, "too_large"},
		{look.ErrBadZip, 400, "bad_zip"},
	} {
		rec := httptest.NewRecorder()
		(&handler{}).writeLookErr(rec, c.err)
		expect(t, rec, c.status, c.code)
	}
}

// A slow upload outlives the server-wide ReadTimeout: the handler lifts the
// read deadline once the admin session is checked.
func TestSlowUploadOutlivesReadTimeout(t *testing.T) {
	e := setup(t, false)
	expect(t, e.do(t, "POST", "/admin/api/sounds/packs", `{"name":"Slow"}`), 200, "")
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("join.mp3")
	w.Write(tMP3)
	zw.Close()
	zipBytes := buf.Bytes()

	srv := httptest.NewUnstartedServer(e.h)
	srv.Config.ReadTimeout = 300 * time.Millisecond
	srv.Config.ReadHeaderTimeout = 300 * time.Millisecond
	srv.Start()
	defer srv.Close()

	pr, pw := io.Pipe()
	go func() {
		for i := 0; i < len(zipBytes); i += len(zipBytes)/4 + 1 {
			time.Sleep(250 * time.Millisecond) // ~1 s in total
			pw.Write(zipBytes[i:min(i+len(zipBytes)/4+1, len(zipBytes))])
		}
		pw.Close()
	}()
	req, _ := http.NewRequest("POST", srv.URL+"/admin/api/sounds/packs/slow/zip", pr)
	req.AddCookie(e.cookie)
	req.Header.Set("X-Admin", "1")
	req.Header.Set("Origin", srv.URL)
	req.Header.Set("Content-Type", "application/zip")
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("slow upload: %d %s", res.StatusCode, b)
	}
	assertNoTemp(t, e.ops.packsDir)
}
