package look

import (
	"archive/zip"
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"inkalibi/internal/store"
)

// Minimal valid-looking audio payloads (magic bytes + padding).
var (
	mp3ID3   = append([]byte("ID3\x04\x00\x00\x00\x00\x00\x00"), make([]byte, 64)...)
	mp3Frame = append([]byte{0xFF, 0xFB, 0x90, 0x64}, make([]byte, 64)...)
	oggData  = append([]byte("OggS\x00\x02"), make([]byte, 64)...)
	wavData  = append([]byte("RIFF\x24\x00\x00\x00WAVEfmt "), make([]byte, 64)...)
)

func TestSniff(t *testing.T) {
	cases := []struct {
		name string
		b    []byte
		ext  string
	}{
		{"id3", mp3ID3, "mp3"},
		{"mpeg frame", mp3Frame, "mp3"},
		{"mpeg2 layer3", []byte{0xFF, 0xF3, 0x00, 0x00}, "mp3"},
		{"adts aac rejected", []byte{0xFF, 0xF1, 0x50, 0x80}, ""},
		{"ogg", oggData, "ogg"},
		{"wav", wavData, "wav"},
		{"riff not wave", []byte("RIFF\x00\x00\x00\x00AVI LIST"), ""},
		{"html", []byte("<html><script>alert(1)</script>"), ""},
		{"svg", []byte("<svg xmlns='http://www.w3.org/2000/svg'/>"), ""},
		{"empty", nil, ""},
		{"short", []byte("ID"), ""},
		{"0xff alone", []byte{0xFF, 0x00, 0x00, 0x00}, ""},
	}
	for _, c := range cases {
		ext, ok := Sniff(c.b)
		if ext != c.ext || ok != (c.ext != "") {
			t.Errorf("%s: Sniff = %q %v, want %q", c.name, ext, ok, c.ext)
		}
	}
}

func TestValidSeed(t *testing.T) {
	good := []string{"a", "abc_DEF-123", strings.Repeat("x", 32), "a1b2c3d4"}
	bad := []string{"", strings.Repeat("x", 33), "a b", "ü", "a/b", "<x>", "a.b", "a\x00"}
	for _, s := range good {
		if !ValidSeed(s) {
			t.Errorf("ValidSeed(%q) = false", s)
		}
	}
	for _, s := range bad {
		if ValidSeed(s) {
			t.Errorf("ValidSeed(%q) = true", s)
		}
	}
}

func TestNormalizeAndView(t *testing.T) {
	l := Normalize(store.Look{AvatarStyle: "nope", Animation: "wild", SoundPack: "missing"}, nil)
	if l != store.DefaultLook() {
		t.Fatalf("Normalize = %+v", l)
	}
	if !ValidStyle(store.DefaultLook().AvatarStyle) {
		t.Fatal("default style not in AvatarStyles")
	}
	v := BuildView(store.Look{AvatarStyle: "lorelei", Animation: "off", SoundPack: "builtin"}, nil)
	if v.AvatarStyle != "lorelei" || v.Animation != "off" || v.Sounds.Pack != "builtin" || v.Sounds.Files == nil {
		t.Fatalf("view %+v", v)
	}
	a := BuildAdmin(store.DefaultLook(), nil)
	if a.Packs == nil || len(a.AvatarStyles) != len(AvatarStyles) {
		t.Fatalf("admin %+v", a)
	}
}

func TestSlug(t *testing.T) {
	cases := map[string]string{
		"Retro Arcade!":           "retro-arcade",
		"  --Spooky__Night--  ":   "spooky-night",
		"ქართული":                 "pack",
		"ÀBC":                     "bc",
		strings.Repeat("ab ", 40): "ab-ab-ab-ab-ab-ab-ab-ab-ab-ab-ab",
	}
	for in, want := range cases {
		if got := Slug(in); got != want {
			t.Errorf("Slug(%q) = %q, want %q", in, got, want)
		}
		if !validID(Slug(in)) {
			t.Errorf("Slug(%q) invalid id", in)
		}
	}
}

func openPacks(t *testing.T) (*Packs, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "sounds")
	p, err := OpenPacks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return p, dir
}

func TestPackLifecycle(t *testing.T) {
	p, dir := openPacks(t)
	v0 := p.Version()
	id, err := p.Create("Retro Arcade")
	if err != nil || id != "retro-arcade" {
		t.Fatalf("Create = %q %v", id, err)
	}
	if id2, _ := p.Create("retro arcade"); id2 != "retro-arcade-2" {
		t.Fatalf("unique id = %q", id2)
	}
	if id3, _ := p.Create("Builtin"); id3 != "builtin-2" {
		t.Fatalf("reserved id = %q", id3)
	}
	if _, err := p.Create("   "); !errors.Is(err, ErrBadName) {
		t.Fatalf("empty name err %v", err)
	}
	if _, err := p.Create(strings.Repeat("n", 41)); !errors.Is(err, ErrBadName) {
		t.Fatalf("long name err %v", err)
	}
	if p.Version() <= v0 {
		t.Fatal("version must bump")
	}

	if err := p.Put(id, "join", mp3ID3); err != nil {
		t.Fatal(err)
	}
	if err := p.Put(id, "nope", mp3ID3); !errors.Is(err, ErrBadEvent) {
		t.Fatalf("bad event: %v", err)
	}
	if err := p.Put(id, "win", []byte("<html>")); !errors.Is(err, ErrBadAudio) {
		t.Fatalf("bad audio: %v", err)
	}
	big := append(append([]byte{}, mp3ID3...), make([]byte, MaxFile)...)
	if err := p.Put(id, "win", big); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("too large: %v", err)
	}
	if err := p.Put("ghost", "win", mp3ID3); !errors.Is(err, ErrNoPack) {
		t.Fatalf("no pack: %v", err)
	}
	// replace join with an ogg: the old mp3 must go
	v1 := p.Version()
	if err := p.Put(id, "join", oggData); err != nil {
		t.Fatal(err)
	}
	if p.Version() <= v1 {
		t.Fatal("version must bump on put")
	}
	if _, err := os.Stat(filepath.Join(dir, id, "join.mp3")); !os.IsNotExist(err) {
		t.Fatal("stale join.mp3 left behind")
	}
	ver, urls := p.urls(id)
	if urls["join"] != "/sounds/retro-arcade/join.ogg?v="+itoa(ver) {
		t.Fatalf("urls %v", urls)
	}
	list := p.List()
	if len(list) != 3 || list[0].ID != id || len(list[0].Files) != 1 || list[0].Bytes != int64(len(oggData)) || list[0].URLs["join"] != urls["join"] {
		t.Fatalf("list %+v", list)
	}

	// reopen: persisted
	p2, err := OpenPacks(dir)
	if err != nil {
		t.Fatal(err)
	}
	if p2.Version() != p.Version() || len(p2.List()) != 3 || !p2.Has(id) {
		t.Fatalf("reopen %+v", p2.List())
	}

	if err := p.Delete(id, "join"); err != nil {
		t.Fatal(err)
	}
	if err := p.Delete(id, "join"); !errors.Is(err, ErrNoFile) {
		t.Fatalf("delete twice %v", err)
	}
	if err := p.Delete(id, ""); err != nil {
		t.Fatal(err)
	}
	if p.Has(id) {
		t.Fatal("pack still there")
	}
	if _, err := os.Stat(filepath.Join(dir, id)); !os.IsNotExist(err) {
		t.Fatal("pack dir left")
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestPackLimits(t *testing.T) {
	p, _ := openPacks(t)
	for i := 0; i < MaxPacks; i++ {
		if _, err := p.Create("p"); err != nil {
			t.Fatalf("create %d: %v", i, err)
		}
	}
	if _, err := p.Create("one more"); !errors.Is(err, ErrTooMany) {
		t.Fatalf("21st pack: %v", err)
	}
	// pack byte limit (lowered: 14 events × 512 KiB never reach 10 MiB)
	p.maxBytes = 3 * MaxFile
	file := append(append([]byte{}, mp3ID3...), make([]byte, MaxFile-len(mp3ID3))...)
	var err error
	for _, ev := range SoundEvents {
		if err = p.Put("p", ev, file); err != nil {
			break
		}
	}
	if !errors.Is(err, ErrPackFull) {
		t.Fatalf("pack limit: %v", err)
	}
	if b := p.List()[0].Bytes; b != 3*MaxFile {
		t.Fatalf("pack bytes %d", b)
	}
}

type zentry struct {
	name   string
	data   []byte
	method uint16
}

func mkZip(t *testing.T, entries ...zentry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		m := e.method
		if m == 0 {
			m = zip.Deflate
		}
		w, err := zw.CreateHeader(&zip.FileHeader{Name: e.name, Method: m})
		if err != nil {
			t.Fatal(err)
		}
		w.Write(e.data)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestPutZip(t *testing.T) {
	p, dir := openPacks(t)
	id, _ := p.Create("Zip")
	z := mkZip(t,
		zentry{name: "join.mp3", data: mp3Frame},
		zentry{name: "DRAWEND.ogg", data: oggData},
		zentry{name: "win.wav", data: wavData},
		zentry{name: "readme.txt", data: []byte("hi")},
		zentry{name: "sub/lose.mp3", data: mp3ID3},
		zentry{name: "../../etc/tick.mp3", data: mp3ID3},
		zentry{name: "__MACOSX/", data: nil},
	)
	res, err := p.PutZip(id, z)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(res.Added, ",") != "join,drawEnd,win" {
		t.Fatalf("added %v", res.Added)
	}
	if len(res.Skipped) != 4 {
		t.Fatalf("skipped %v", res.Skipped)
	}
	for _, f := range []string{"join.mp3", "drawEnd.ogg", "win.wav"} {
		if _, err := os.Stat(filepath.Join(dir, id, f)); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
	// nothing escaped the pack dir
	if _, err := os.Stat(filepath.Join(dir, id, "lose.mp3")); !os.IsNotExist(err) {
		t.Fatal("path entry was extracted")
	}
	before := p.List()[0]

	bomb := bytes.Repeat([]byte{0}, 20<<20) // 20 MiB of zeros compresses to ~20 KiB
	copy(bomb, mp3ID3)
	errCases := []struct {
		name string
		zip  []byte
		want error
	}{
		{"not a zip", []byte("PK\x03\x04garbage"), ErrBadZip},
		{"no sounds", mkZip(t, zentry{name: "x.txt", data: []byte("x")}), ErrNoSounds},
		{"wrong magic", mkZip(t, zentry{name: "tick.mp3", data: []byte("<script>")}), ErrBadAudio},
		{"ext mismatch", mkZip(t, zentry{name: "tick.mp3", data: oggData}), ErrBadAudio},
		{"duplicate", mkZip(t, zentry{name: "tick.mp3", data: mp3ID3}, zentry{name: "tick.ogg", data: oggData}), ErrDuplicate},
		{"zip bomb entry", mkZip(t, zentry{name: "tick.mp3", data: bomb}), ErrTooLarge},
		{"oversize stored entry", mkZip(t, zentry{name: "tick.mp3", data: append(append([]byte{}, mp3ID3...), make([]byte, MaxFile)...), method: zip.Store}), ErrTooLarge},
		{"body too large", make([]byte, MaxZip+1), ErrTooLarge},
	}
	for _, c := range errCases {
		if _, err := p.PutZip(id, c.zip); !errors.Is(err, c.want) {
			t.Errorf("%s: err %v want %v", c.name, err, c.want)
		}
	}
	if after := p.List()[0]; after.Bytes != before.Bytes || len(after.Files) != len(before.Files) {
		t.Fatalf("failed uploads changed the pack: %+v → %+v", before, after)
	}
	if _, err := p.PutZip("nope", z); !errors.Is(err, ErrNoPack) {
		t.Fatalf("unknown pack %v", err)
	}
}

// A lying header (small declared size, huge stream) is still cut off by the LimitReader.
func TestPutZipLyingSize(t *testing.T) {
	p, _ := openPacks(t)
	id, _ := p.Create("Liar")
	big := bytes.Repeat([]byte{0}, 4<<20)
	copy(big, mp3ID3)
	z := mkZip(t, zentry{name: "tick.mp3", data: big})
	// Patch the declared uncompressed size (central directory + local header) to 100 bytes.
	patched := bytes.ReplaceAll(z, le32(uint32(len(big))), le32(100))
	if _, err := p.PutZip(id, patched); err == nil {
		t.Fatal("lying zip accepted")
	}
	if len(p.List()[0].Files) != 0 {
		t.Fatal("lying zip stored a file")
	}
}

func le32(v uint32) []byte { return []byte{byte(v), byte(v >> 8), byte(v >> 16), byte(v >> 24)} }

func TestServe(t *testing.T) {
	p, dir := openPacks(t)
	id, _ := p.Create("Serve")
	if err := p.Put(id, "join", wavData); err != nil {
		t.Fatal(err)
	}
	// a stray file in the pack dir that is not in the manifest
	os.WriteFile(filepath.Join(dir, id, "secret.wav"), wavData, 0o600)
	os.WriteFile(filepath.Join(dir, "manifest.json.bak"), []byte("x"), 0o600)

	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "http://x/", nil)
		req.URL.Path = path
		if i := strings.IndexByte(path, '?'); i >= 0 {
			req.URL.Path, req.URL.RawQuery = path[:i], path[i+1:]
		}
		rec := httptest.NewRecorder()
		p.ServeHTTP(rec, req)
		return rec
	}
	rec := get("/sounds/serve/join.wav?v=3")
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "audio/wav" ||
		rec.Header().Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(rec.Header().Get("Cache-Control"), "immutable") || !bytes.Equal(rec.Body.Bytes(), wavData) {
		t.Fatalf("serve: %d %v", rec.Code, rec.Header())
	}
	for _, bad := range []string{
		"/sounds/serve/join.mp3",           // wrong ext for the stored file
		"/sounds/serve/secret.wav",         // not an event
		"/sounds/serve/win.wav",            // no file
		"/sounds/serve/../manifest.json",   // traversal
		"/sounds/../sounds/serve/join.wav", // traversal
		"/sounds/serve/..%2fmanifest.json",
		"/sounds/Serve/join.wav",
		"/sounds/serve/join.wav/x",
		"/sounds/serve",
		"/sounds/",
		"/sounds/serve/.wav",
		"/sounds/serve/join.WAV",
		"/sounds/serve/join",
		"/sounds/builtin/join.wav",
		"/sounds/" + strings.Repeat("a", 40) + "/join.wav",
	} {
		if rec := get(bad); rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d", bad, rec.Code)
		}
	}
	// encoded slash in the raw path
	req := httptest.NewRequest(http.MethodGet, "/sounds/serve%2fjoin.wav", nil)
	rec = httptest.NewRecorder()
	p.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("encoded slash: %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodPost, "/sounds/serve/join.wav", nil)
	rec = httptest.NewRecorder()
	p.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d", rec.Code)
	}
}

func TestOpenPacksDropsMissingFiles(t *testing.T) {
	p, dir := openPacks(t)
	id, _ := p.Create("Gone")
	p.Put(id, "join", mp3ID3)
	p.Put(id, "win", mp3ID3)
	os.Remove(filepath.Join(dir, id, "win.mp3"))
	p2, err := OpenPacks(dir)
	if err != nil {
		t.Fatal(err)
	}
	if fs := p2.List()[0].Files; len(fs) != 1 || fs[0] != "join" {
		t.Fatalf("files %v", fs)
	}
	os.WriteFile(filepath.Join(dir, "manifest.json"), []byte("{bad"), 0o600)
	if _, err := OpenPacks(dir); err == nil {
		t.Fatal("corrupt manifest must fail")
	}
}
