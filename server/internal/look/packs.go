package look

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Limits.
const (
	MaxFile      = 512 << 10 // one sound file
	MaxZip       = 8 << 20   // zip upload body
	MaxZipTotal  = 10 << 20  // uncompressed bytes taken from one zip
	MaxPackBytes = 10 << 20  // one pack on disk (14 events × 512 KiB stay below it; kept as a backstop)
	MaxPacks     = 20
	MaxIDLen     = 32
	MaxNameRunes = 40
	maxSkipped   = 50 // skipped zip entry names reported back

	manifestFile = "manifest.json"
	dirPerm      = 0o700
	filePerm     = 0o600
)

// Error is a pack operation failure carrying an HTTP status and an API code.
type Error struct {
	Status int
	Code   string
}

func (e *Error) Error() string { return "look: " + e.Code }

// Pack operation errors.
var (
	ErrNoPack      = &Error{http.StatusNotFound, "not_found"}
	ErrNoFile      = &Error{http.StatusNotFound, "not_found"}
	ErrBadEvent    = &Error{http.StatusBadRequest, "bad_event"}
	ErrBadAudio    = &Error{http.StatusBadRequest, "bad_audio"}
	ErrTooLarge    = &Error{http.StatusRequestEntityTooLarge, "too_large"}
	ErrPackFull    = &Error{http.StatusRequestEntityTooLarge, "pack_full"}
	ErrTooMany     = &Error{http.StatusConflict, "too_many_packs"}
	ErrBadName     = &Error{http.StatusBadRequest, "bad_name"}
	ErrBadZip      = &Error{http.StatusBadRequest, "bad_zip"}
	ErrNoSounds    = &Error{http.StatusBadRequest, "no_sounds"}
	ErrDuplicate   = &Error{http.StatusBadRequest, "duplicate_event"}
	ErrBadStyle    = &Error{http.StatusBadRequest, "bad_avatar_style"}
	ErrBadAnim     = &Error{http.StatusBadRequest, "bad_animation"}
	ErrUnknownPack = &Error{http.StatusBadRequest, "bad_sound_pack"}
	ErrNoStorage   = &Error{http.StatusServiceUnavailable, "sounds_unavailable"}
)

// Audio file extensions and their exact Content-Types.
var audioTypes = map[string]string{"mp3": "audio/mpeg", "ogg": "audio/ogg", "wav": "audio/wav"}

// Sniff identifies an audio file by its magic bytes: "mp3" (ID3 tag or an
// MPEG audio frame sync 0xFFE with a valid layer), "ogg" ("OggS") or "wav"
// ("RIFF"…"WAVE"). ok is false for anything else.
func Sniff(b []byte) (ext string, ok bool) {
	switch {
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WAVE":
		return "wav", true
	case len(b) >= 4 && string(b[:4]) == "OggS":
		return "ogg", true
	case len(b) >= 4 && string(b[:3]) == "ID3":
		return "mp3", true
	case len(b) >= 4 && b[0] == 0xFF && b[1]&0xE0 == 0xE0 && (b[1]>>1)&3 != 0:
		return "mp3", true // MPEG audio frame (layer bits 00 = reserved / AAC ADTS: rejected)
	}
	return "", false
}

type fileRec struct {
	Ext   string `json:"ext"`
	Bytes int64  `json:"bytes"`
}

type packRec struct {
	ID      string             `json:"id"`
	Name    string             `json:"name"`
	Created int64              `json:"created"`
	Files   map[string]fileRec `json:"files"`
}

func (p *packRec) bytes() int64 {
	var n int64
	for _, f := range p.Files {
		n += f.Bytes
	}
	return n
}

type manifest struct {
	Version int64     `json:"version"`
	Packs   []packRec `json:"packs"`
}

// Packs stores custom sound packs under dir:
//
//	dir/manifest.json            {version, packs:[{id,name,created,files:{event:{ext,bytes}}}]}
//	dir/<id>/<event>.<ext>       audio files
//
// Every file path is built from validated ids, events and extensions only;
// request paths are never joined. Goroutine-safe.
type Packs struct {
	dir      string
	now      func() time.Time
	maxBytes int64 // per pack (MaxPackBytes; lowered in tests)

	mu sync.RWMutex
	m  manifest
}

// OpenPacks opens (creating if needed) the pack directory. Manifest entries
// whose file is missing are dropped.
func OpenPacks(dir string) (*Packs, error) {
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return nil, fmt.Errorf("look: sounds dir: %w", err)
	}
	p := &Packs{dir: dir, now: time.Now, maxBytes: MaxPackBytes}
	b, err := os.ReadFile(filepath.Join(dir, manifestFile))
	switch {
	case err == nil:
		if err := json.Unmarshal(b, &p.m); err != nil {
			return nil, fmt.Errorf("look: corrupt %s: %w", manifestFile, err)
		}
	case errors.Is(err, os.ErrNotExist):
	default:
		return nil, fmt.Errorf("look: read manifest: %w", err)
	}
	// Keep only well-formed records whose files exist.
	keep := p.m.Packs[:0]
	for _, pr := range p.m.Packs {
		if !validID(pr.ID) || pr.ID == Builtin || slices.ContainsFunc(keep, func(k packRec) bool { return k.ID == pr.ID }) {
			continue
		}
		files := map[string]fileRec{}
		for ev, f := range pr.Files {
			if !ValidEvent(ev) || audioTypes[f.Ext] == "" {
				continue
			}
			if st, err := os.Stat(filepath.Join(dir, pr.ID, ev+"."+f.Ext)); err == nil && st.Mode().IsRegular() {
				files[ev] = fileRec{Ext: f.Ext, Bytes: st.Size()}
			}
		}
		pr.Files = files
		keep = append(keep, pr)
	}
	p.m.Packs = keep
	if p.m.Version <= 0 {
		// Start from the clock so URLs of a re-created data dir never collide
		// with immutable copies cached from an older one.
		p.m.Version = p.now().Unix()
	}
	return p, nil
}

func validID(id string) bool {
	if len(id) == 0 || len(id) > MaxIDLen {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// ValidID reports whether id is a syntactically valid pack id ([a-z0-9-]{1,32}).
func ValidID(id string) bool { return validID(id) }

func (p *Packs) find(id string) *packRec {
	for i := range p.m.Packs {
		if p.m.Packs[i].ID == id {
			return &p.m.Packs[i]
		}
	}
	return nil
}

// Has reports whether a custom pack with this id exists.
func (p *Packs) Has(id string) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.find(id) != nil
}

// Version is the pack version counter (bumps on every change).
func (p *Packs) Version() int64 {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.m.Version
}

// urls returns the version and event → URL map of pack id (empty for builtin
// or an unknown pack).
func (p *Packs) urls(id string) (int64, map[string]string) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := map[string]string{}
	if pr := p.find(id); pr != nil {
		v := strconv.FormatInt(p.m.Version, 10)
		for ev, f := range pr.Files {
			out[ev] = "/sounds/" + pr.ID + "/" + ev + "." + f.Ext + "?v=" + v
		}
	}
	return p.m.Version, out
}

// List returns every pack in creation order.
func (p *Packs) List() []PackInfo {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]PackInfo, 0, len(p.m.Packs))
	v := strconv.FormatInt(p.m.Version, 10)
	for i := range p.m.Packs {
		pr := &p.m.Packs[i]
		pi := PackInfo{ID: pr.ID, Name: pr.Name, Files: []string{}, Bytes: pr.bytes(), URLs: map[string]string{}}
		for _, ev := range SoundEvents {
			if f, ok := pr.Files[ev]; ok {
				pi.Files = append(pi.Files, ev)
				pi.URLs[ev] = "/sounds/" + pr.ID + "/" + ev + "." + f.Ext + "?v=" + v
			}
		}
		out = append(out, pi)
	}
	return out
}

// cleanName trims and strips control/format characters.
func cleanName(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == utf8.RuneError:
			return -1
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// Slug turns a pack name into an id base: lowercase ASCII letters and
// digits, every other run of characters becomes one "-", at most 32 chars;
// "pack" when nothing is left.
func Slug(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
			if b.Len() >= MaxIDLen {
				break
			}
			continue
		}
		dash = true
	}
	s := strings.Trim(b.String(), "-")
	if len(s) > MaxIDLen {
		s = strings.Trim(s[:MaxIDLen], "-")
	}
	if s == "" {
		s = "pack"
	}
	return s
}

// Create adds an empty pack named name and returns its id (unique slug of
// the name; "builtin" is reserved).
func (p *Packs) Create(name string) (string, error) {
	name = cleanName(name)
	if name == "" || utf8.RuneCountInString(name) > MaxNameRunes {
		return "", ErrBadName
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.m.Packs) >= MaxPacks {
		return "", ErrTooMany
	}
	base := Slug(name)
	id := base
	for n := 2; id == Builtin || p.find(id) != nil; n++ {
		suf := "-" + strconv.Itoa(n)
		b := base
		if len(b)+len(suf) > MaxIDLen {
			b = strings.TrimRight(b[:MaxIDLen-len(suf)], "-")
		}
		id = b + suf
	}
	if err := os.MkdirAll(filepath.Join(p.dir, id), dirPerm); err != nil {
		return "", fmt.Errorf("look: create pack dir: %w", err)
	}
	next := p.clone()
	next.Packs = append(next.Packs, packRec{ID: id, Name: name, Created: p.now().UnixMilli(), Files: map[string]fileRec{}})
	if err := p.commit(next); err != nil {
		return "", err
	}
	return id, nil
}

// upload is one validated sound file.
type upload struct {
	event, ext string
	data       []byte
}

// validate checks one sound file (size + magic bytes).
func validate(event string, data []byte) (upload, error) {
	if !ValidEvent(event) {
		return upload{}, ErrBadEvent
	}
	if len(data) > MaxFile {
		return upload{}, ErrTooLarge
	}
	ext, ok := Sniff(data)
	if !ok {
		return upload{}, ErrBadAudio
	}
	return upload{event: event, ext: ext, data: data}, nil
}

// Put stores (or replaces) the file for one event of pack id.
func (p *Packs) Put(id, event string, data []byte) error {
	u, err := validate(event, data)
	if err != nil {
		return err
	}
	return p.write(id, []upload{u})
}

// ZipResult reports what a zip upload stored and ignored.
type ZipResult struct {
	Added   []string `json:"added"`   // events stored
	Skipped []string `json:"skipped"` // entry names ignored (unknown names, paths, directories), capped
}

// PutZip stores every `<event>.<mp3|ogg|wav>` entry of a zip archive in pack
// id. Entries with a path, directories and other names are skipped. The
// upload is all-or-nothing: any matching entry that is too large, not the
// audio type its extension names, duplicated or unreadable fails the whole
// upload and nothing is written. Each entry is read through a 512 KiB limit
// and at most 10 MiB are decompressed in total (zip-bomb guard).
func (p *Packs) PutZip(id string, data []byte) (ZipResult, error) {
	res := ZipResult{Added: []string{}, Skipped: []string{}}
	if len(data) > MaxZip {
		return res, ErrTooLarge
	}
	if !p.Has(id) {
		return res, ErrNoPack
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return res, ErrBadZip
	}
	skip := func(name string) {
		if len(res.Skipped) < maxSkipped {
			if len(name) > 80 {
				name = name[:80]
			}
			res.Skipped = append(res.Skipped, strings.ToValidUTF8(name, "?"))
		}
	}
	var ups []upload
	seen := map[string]bool{}
	var total int64
	for _, f := range zr.File {
		name := f.Name
		if f.FileInfo().IsDir() || strings.ContainsAny(name, "/\\:") || strings.Contains(name, "..") {
			skip(name)
			continue
		}
		dot := strings.LastIndexByte(name, '.')
		if dot <= 0 {
			skip(name)
			continue
		}
		ext := strings.ToLower(name[dot+1:])
		event := canonicalEvent(name[:dot])
		if audioTypes[ext] == "" || event == "" {
			skip(name)
			continue
		}
		if seen[event] {
			return res, ErrDuplicate
		}
		seen[event] = true
		if f.UncompressedSize64 > MaxFile {
			return res, ErrTooLarge
		}
		rc, err := f.Open()
		if err != nil {
			return res, ErrBadZip
		}
		b, err := io.ReadAll(io.LimitReader(rc, MaxFile+1))
		rc.Close()
		if err != nil {
			return res, ErrBadZip
		}
		if len(b) > MaxFile {
			return res, ErrTooLarge
		}
		if total += int64(len(b)); total > MaxZipTotal {
			return res, ErrTooLarge
		}
		u, err := validate(event, b)
		if err != nil {
			return res, err
		}
		if u.ext != ext {
			return res, ErrBadAudio // content does not match the entry's extension
		}
		ups = append(ups, u)
	}
	if len(ups) == 0 {
		return res, ErrNoSounds
	}
	if err := p.write(id, ups); err != nil {
		return res, err
	}
	for _, ev := range SoundEvents {
		if seen[ev] {
			res.Added = append(res.Added, ev)
		}
	}
	return res, nil
}

// canonicalEvent maps a (case-insensitive) event name to its canonical id, or "".
func canonicalEvent(s string) string {
	for _, ev := range SoundEvents {
		if strings.EqualFold(ev, s) {
			return ev
		}
	}
	return ""
}

// write stores validated uploads into pack id, enforcing the pack size limit.
func (p *Packs) write(id string, ups []upload) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	pr := p.find(id)
	if pr == nil {
		return ErrNoPack
	}
	size := pr.bytes()
	for _, u := range ups {
		size += int64(len(u.data)) - pr.Files[u.event].Bytes
	}
	if size > p.maxBytes {
		return ErrPackFull
	}
	dir := filepath.Join(p.dir, id)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return fmt.Errorf("look: pack dir: %w", err)
	}
	next := p.clone()
	npr := findIn(&next, id)
	var stale []string
	for _, u := range ups {
		if err := writeAtomic(dir, u.event+"."+u.ext, u.data); err != nil {
			return fmt.Errorf("look: write sound: %w", err)
		}
		if old, ok := npr.Files[u.event]; ok && old.Ext != u.ext {
			stale = append(stale, filepath.Join(dir, u.event+"."+old.Ext))
		}
		npr.Files[u.event] = fileRec{Ext: u.ext, Bytes: int64(len(u.data))}
	}
	if err := p.commit(next); err != nil {
		return err
	}
	for _, s := range stale {
		_ = os.Remove(s)
	}
	return nil
}

// Delete removes one event file of pack id, or the whole pack when event is "".
func (p *Packs) Delete(id, event string) error {
	if event != "" && !ValidEvent(event) {
		return ErrBadEvent
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.find(id) == nil {
		return ErrNoPack
	}
	next := p.clone()
	if event == "" {
		next.Packs = slices.DeleteFunc(next.Packs, func(r packRec) bool { return r.ID == id })
		if err := p.commit(next); err != nil {
			return err
		}
		_ = os.RemoveAll(filepath.Join(p.dir, id))
		return nil
	}
	npr := findIn(&next, id)
	f, ok := npr.Files[event]
	if !ok {
		return ErrNoFile
	}
	delete(npr.Files, event)
	if err := p.commit(next); err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(p.dir, id, event+"."+f.Ext))
	return nil
}

func findIn(m *manifest, id string) *packRec {
	for i := range m.Packs {
		if m.Packs[i].ID == id {
			return &m.Packs[i]
		}
	}
	return nil
}

// clone deep-copies the manifest (caller holds mu).
func (p *Packs) clone() manifest {
	m := manifest{Version: p.m.Version, Packs: make([]packRec, len(p.m.Packs))}
	for i, pr := range p.m.Packs {
		pr.Files = maps(pr.Files)
		m.Packs[i] = pr
	}
	return m
}

func maps(in map[string]fileRec) map[string]fileRec {
	out := make(map[string]fileRec, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// commit bumps the version, persists next and makes it current (caller holds mu).
func (p *Packs) commit(next manifest) error {
	next.Version = p.m.Version + 1
	b, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return fmt.Errorf("look: encode manifest: %w", err)
	}
	if err := writeAtomic(p.dir, manifestFile, append(b, '\n')); err != nil {
		return fmt.Errorf("look: save manifest: %w", err)
	}
	p.m = next
	return nil
}

// writeAtomic writes dir/name via temp file + fsync + rename.
func writeAtomic(dir, name string, data []byte) (err error) {
	f, err := os.CreateTemp(dir, "."+name+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() {
		if err != nil {
			f.Close()
			os.Remove(tmp)
		}
	}()
	if err = f.Chmod(filePerm); err != nil {
		return err
	}
	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, name))
}

// ServeHTTP serves GET/HEAD /sounds/<id>/<event>.<ext>. The id, event and
// extension are checked against the stored manifest before a path is built
// from them; anything else is a 404.
func (p *Packs) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rest, ok := strings.CutPrefix(r.URL.Path, "/sounds/")
	if !ok || strings.Contains(r.URL.RawPath, "%") {
		http.NotFound(w, r)
		return
	}
	id, file, ok := strings.Cut(rest, "/")
	dot := strings.LastIndexByte(file, '.')
	if !ok || !validID(id) || dot <= 0 {
		http.NotFound(w, r)
		return
	}
	event, ext := file[:dot], file[dot+1:]
	ctype := audioTypes[ext]
	if !ValidEvent(event) || ctype == "" {
		http.NotFound(w, r)
		return
	}
	p.mu.RLock()
	pr := p.find(id)
	found := pr != nil && pr.Files[event].Ext == ext
	p.mu.RUnlock()
	if !found {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(filepath.Join(p.dir, id, event+"."+ext))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	hd := w.Header()
	hd.Set("Content-Type", ctype)
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Cache-Control", "public, max-age=31536000, immutable")
	http.ServeContent(w, r, "", st.ModTime(), f)
}
