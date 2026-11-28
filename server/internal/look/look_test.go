package look

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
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
	// pack byte limit (lowered: 14 events × 10 MiB never reach 160 MiB)
	file := append(append([]byte{}, mp3ID3...), make([]byte, 64<<10-len(mp3ID3))...)
	p.maxBytes = 3 * int64(len(file))
	var err error
	for _, ev := range SoundEvents {
		if err = p.Put("p", ev, file); err != nil {
			break
		}
	}
	if !errors.Is(err, ErrPackFull) {
		t.Fatalf("pack limit: %v", err)
	}
	if b := p.List()[0].Bytes; b != 3*int64(len(file)) {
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
	res, err := putZip(p, id, z)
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
	}
	for _, c := range errCases {
		if _, err := putZip(p, id, c.zip); !errors.Is(err, c.want) {
			t.Errorf("%s: err %v want %v", c.name, err, c.want)
		}
		assertNoTemp(t, dir)
	}
	if _, err := p.PutZip(id, bytes.NewReader(nil), MaxZip+1); !errors.Is(err, ErrTooLarge) {
		t.Errorf("body too large: %v", err)
	}
	if after := p.List()[0]; after.Bytes != before.Bytes || len(after.Files) != len(before.Files) {
		t.Fatalf("failed uploads changed the pack: %+v → %+v", before, after)
	}
	if _, err := putZip(p, "nope", z); !errors.Is(err, ErrNoPack) {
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
	if _, err := putZip(p, id, patched); err == nil {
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

func putZip(p *Packs, id string, z []byte) (ZipResult, error) {
	return p.PutZip(id, bytes.NewReader(z), int64(len(z)))
}

// assertNoTemp fails if an upload temp file or staging dir was left behind.
func assertNoTemp(t *testing.T, dir string) {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), uploadPrefix) || strings.HasPrefix(e.Name(), stagingPrefix) {
			t.Fatalf("leftover %s", e.Name())
		}
	}
}

// writeZip builds a zip into a file under t.TempDir and returns it opened.
func writeZip(t *testing.T, entries ...zentry) *os.File {
	t.Helper()
	f, err := os.Create(filepath.Join(t.TempDir(), "up.zip"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	zw := zip.NewWriter(f)
	for _, e := range entries {
		m := e.method
		if m == 0 {
			m = zip.Deflate
		}
		w, err := zw.CreateHeader(&zip.FileHeader{Name: e.name, Method: m})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(e.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	return f
}

// audio returns n bytes starting with magic, filled with pseudo-random
// (incompressible) or zero (highly compressible) bytes.
func audio(magic []byte, n int, random bool) []byte {
	b := make([]byte, n)
	if random {
		x := uint64(0x9E3779B97F4A7C15)
		for i := range b {
			x ^= x << 13
			x ^= x >> 7
			x ^= x << 17
			b[i] = byte(x)
		}
	}
	copy(b, magic)
	return b
}

// A zip bigger than the old 8 MiB limit is streamed from the body to disk and stored.
func TestPutZipFromLarge(t *testing.T) {
	p, dir := openPacks(t)
	id, _ := p.Create("Big")
	join := audio(mp3ID3, 9<<20, true) // stored: the zip itself is > 9 MiB
	win := audio(oggData, 9<<20, true)
	f := writeZip(t, zentry{name: "join.mp3", data: join, method: zip.Store}, zentry{name: "win.ogg", data: win})
	if st, _ := f.Stat(); st.Size() <= 8<<20 {
		t.Fatalf("test zip only %d bytes", st.Size())
	}
	res, err := p.PutZipFrom(id, f)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(res.Added, ",") != "join,win" {
		t.Fatalf("added %v", res.Added)
	}
	got, err := os.ReadFile(filepath.Join(dir, id, "join.mp3"))
	if err != nil || !bytes.Equal(got, join) {
		t.Fatalf("join.mp3 differs (%v)", err)
	}
	if b := p.List()[0].Bytes; b != int64(len(join)+len(win)) {
		t.Fatalf("pack bytes %d", b)
	}
	assertNoTemp(t, dir)
	// stored files survive a reopen with their real sizes
	p2, err := OpenPacks(dir)
	if err != nil || p2.List()[0].Bytes != int64(len(join)+len(win)) {
		t.Fatalf("reopen: %v %+v", err, p2.List())
	}
}

func TestPutZipLimits(t *testing.T) {
	p, dir := openPacks(t)
	id, _ := p.Create("Limits")
	if err := p.Put(id, "click", mp3ID3); err != nil {
		t.Fatal(err)
	}
	before := p.List()[0]

	// one entry over MaxFile (zeros: the zip stays tiny)
	f := writeZip(t, zentry{name: "join.mp3", data: mp3ID3}, zentry{name: "tick.mp3", data: audio(mp3ID3, MaxFile+1, false)})
	if _, err := p.PutZipFrom(id, f); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("entry > MaxFile: %v", err)
	}
	assertNoTemp(t, dir)

	// uncompressed total over the per-zip cap (lowered; 14 × 10 MiB never reach 150 MiB)
	p.maxZipTotal = 1 << 20
	f = writeZip(t, zentry{name: "join.mp3", data: audio(mp3ID3, 600<<10, false)}, zentry{name: "win.mp3", data: audio(mp3ID3, 600<<10, false)})
	if _, err := p.PutZipFrom(id, f); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("zip total: %v", err)
	}
	assertNoTemp(t, dir)
	p.maxZipTotal = MaxZipTotal

	// body over the zip cap (lowered), plain and through http.MaxBytesReader
	p.maxZip = 4 << 10
	if _, err := p.PutZipFrom(id, io.LimitReader(zeros{}, 4<<10+1)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("body > maxZip: %v", err)
	}
	rec := httptest.NewRecorder()
	mbr := http.MaxBytesReader(rec, io.NopCloser(io.LimitReader(zeros{}, 8<<10)), 2<<10)
	if _, err := p.PutZipFrom(id, mbr); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("MaxBytesReader: %v", err)
	}
	p.maxZip = MaxZip
	if _, err := p.PutZipFrom(id, errReader{}); !errors.Is(err, ErrBadUpload) {
		t.Fatalf("broken body: %v", err)
	}
	if _, err := p.PutZipFrom(id, bytes.NewReader(nil)); !errors.Is(err, ErrBadUpload) {
		t.Fatalf("empty body: %v", err)
	}
	assertNoTemp(t, dir)

	// a central directory too big to load (many tiny entries) is refused unread
	var many []zentry
	pad := strings.Repeat("x", 250)
	for i := range 5000 {
		many = append(many, zentry{name: pad + strconv.Itoa(i), method: zip.Store})
	}
	if _, err := p.PutZipFrom(id, writeZip(t, many...)); !errors.Is(err, ErrBadZip) {
		t.Fatalf("huge directory: %v", err)
	}
	assertNoTemp(t, dir)

	if after := p.List()[0]; after.Bytes != before.Bytes || len(after.Files) != len(before.Files) {
		t.Fatalf("failed uploads changed the pack: %+v → %+v", before, after)
	}
}

// The cap for all packs together (lowered from 1 GiB).
func TestStorageFull(t *testing.T) {
	p, dir := openPacks(t)
	a, _ := p.Create("A")
	b, _ := p.Create("B")
	p.maxTotal = 300 << 10
	if err := p.Put(a, "join", audio(mp3ID3, 200<<10, false)); err != nil {
		t.Fatal(err)
	}
	f := writeZip(t, zentry{name: "join.mp3", data: audio(mp3ID3, 60<<10, false)}, zentry{name: "win.ogg", data: audio(oggData, 60<<10, false)})
	_, err := p.PutZipFrom(b, f)
	if !errors.Is(err, ErrStorageFull) {
		t.Fatalf("zip over global cap: %v", err)
	}
	var le *Error
	if !errors.As(err, &le) || le.Status != http.StatusConflict || le.Code != "storage_full" {
		t.Fatalf("error %#v", err)
	}
	if err := p.Put(b, "win", audio(mp3ID3, 120<<10, false)); !errors.Is(err, ErrStorageFull) {
		t.Fatalf("put over global cap: %v", err)
	}
	// replacing a file only counts the difference
	if err := p.Put(a, "join", audio(mp3ID3, 250<<10, false)); err != nil {
		t.Fatalf("replace within cap: %v", err)
	}
	if len(p.List()[1].Files) != 0 {
		t.Fatal("refused uploads stored files")
	}
	assertNoTemp(t, dir)
}

func TestOpenPacksRemovesLeftovers(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sounds")
	os.MkdirAll(filepath.Join(dir, ".staging-123"), 0o700)
	os.WriteFile(filepath.Join(dir, ".staging-123", "join.mp3"), mp3ID3, 0o600)
	os.WriteFile(filepath.Join(dir, ".upload-456.zip"), []byte("PK"), 0o600)
	if _, err := OpenPacks(dir); err != nil {
		t.Fatal(err)
	}
	assertNoTemp(t, dir)
}

type zeros struct{}

func (zeros) Read(b []byte) (int, error) {
	clear(b)
	return len(b), nil
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("connection reset") }
