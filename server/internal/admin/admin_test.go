package admin

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"inkalibi/internal/auth"
	"inkalibi/internal/game"
	"inkalibi/internal/hub"
	"inkalibi/internal/look"
	"inkalibi/internal/store"
)

const token = "test-admin-token-0123456789abcdef"

// fakeOps implements hub.AdminOps. Only type names (not field names) of the hub
// structs are used so the test does not depend on their exact Go field naming.
type fakeOps struct {
	mu        sync.Mutex
	actions   []string // JSON of received AdminActions
	actErr    error
	created   []*game.Settings
	locked    bool
	bans      []store.Ban
	banArgs   []string
	announced []string
	cfg       [2]*bool
	packs     *look.Packs // nil: no sound storage
	packsDir  string
	lk        store.Look
	econ      store.Economy
	profiles  map[string][]string // room code -> profile ids
	feats     *store.AIFeatures   // nil = defaults
}

func (f *fakeOps) EconomySettings() store.Economy {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.econ
}

func (f *fakeOps) SetEconomy(enabled *bool, multiplier *float64, dailyCap *int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if enabled != nil {
		f.econ.Enabled = *enabled
	}
	if multiplier != nil {
		f.econ.Multiplier = *multiplier
	}
	if dailyCap != nil {
		f.econ.DailyCap = *dailyCap
	}
}

func (f *fakeOps) RoomProfiles(code string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ids, ok := f.profiles[code]
	if !ok {
		return nil, hub.ErrNoRoom
	}
	return ids, nil
}

func (f *fakeOps) LookAdmin() look.Admin {
	f.mu.Lock()
	defer f.mu.Unlock()
	return look.BuildAdmin(f.lk, f.packs)
}
func (f *fakeOps) SetLook(style, anim, pack *string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if style != nil && !look.ValidStyle(*style) {
		return look.ErrBadStyle
	}
	if anim != nil && !look.ValidAnimation(*anim) {
		return look.ErrBadAnim
	}
	if pack != nil && *pack != look.Builtin && (f.packs == nil || !f.packs.Has(*pack)) {
		return look.ErrUnknownPack
	}
	if style != nil {
		f.lk.AvatarStyle = *style
	}
	if anim != nil {
		f.lk.Animation = *anim
	}
	if pack != nil {
		f.lk.SoundPack = *pack
	}
	return nil
}
func (f *fakeOps) CreateSoundPack(name string) (string, error) {
	if f.packs == nil {
		return "", look.ErrNoStorage
	}
	return f.packs.Create(name)
}
func (f *fakeOps) PutSound(pack, event string, data []byte) error {
	if f.packs == nil {
		return look.ErrNoStorage
	}
	return f.packs.Put(pack, event, data)
}
func (f *fakeOps) PutSoundZip(pack string, body io.Reader) (look.ZipResult, error) {
	if f.packs == nil {
		return look.ZipResult{}, look.ErrNoStorage
	}
	return f.packs.PutZipFrom(pack, body)
}
func (f *fakeOps) DeleteSound(pack, event string) error {
	if f.packs == nil {
		return look.ErrNoStorage
	}
	return f.packs.Delete(pack, event)
}

var _ hub.AdminOps = (*fakeOps)(nil)

func (f *fakeOps) Stats() hub.Stats         { return hub.Stats{} }
func (f *fakeOps) Rooms() []hub.RoomSummary { return nil }
func (f *fakeOps) Room(code string) (hub.RoomDetail, bool) {
	return hub.RoomDetail{}, code == "ABCD"
}
func (f *fakeOps) CreateRoom(s *game.Settings, locked bool) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.created = append(f.created, s)
	f.locked = locked
	return "WXYZ", nil
}
func (f *fakeOps) Act(code string, a hub.AdminAction) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if code != "ABCD" {
		return fmt.Errorf("room %s: %w", code, hub.ErrNoRoom)
	}
	b, _ := json.Marshal(a)
	f.actions = append(f.actions, string(b))
	return f.actErr
}
func (f *fakeOps) Bans() []store.Ban { return f.bans }
func (f *fakeOps) AddBan(ip, name string, minutes int, reason string) store.Ban {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.banArgs = append(f.banArgs, fmt.Sprintf("%s|%s|%d|%s", ip, name, minutes, reason))
	return store.Ban{ID: "b1", IP: ip, Name: name, Reason: reason, CreatedAt: 1, ExpiresAt: 2}
}
func (f *fakeOps) RemoveBan(id string) bool { return id == "b1" }
func (f *fakeOps) Announce(text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.announced = append(f.announced, text)
}
func (f *fakeOps) AIFeatures() store.AIFeatures {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.feats == nil {
		d := store.DefaultAIFeatures()
		f.feats = &d
	}
	return *f.feats
}
func (f *fakeOps) SetAIFeatures(x store.AIFeatures) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.feats = &x
}
func (f *fakeOps) EventPacks() []store.EventPack { return nil }
func (f *fakeOps) GenerateEventPack(context.Context, string) (hub.EventPackDraft, error) {
	return hub.EventPackDraft{}, errors.New("not in the fake")
}
func (f *fakeOps) SaveEventPack(p store.EventPack) (store.EventPack, error) { return p, nil }
func (f *fakeOps) DeleteEventPack(string) error                             { return nil }
func (f *fakeOps) SetConfig(creationOpen, aiEnabled *bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cfg = [2]*bool{creationOpen, aiEnabled}
}

type env struct {
	h      http.Handler
	ops    *fakeOps
	auth   *auth.Auth
	st     *store.Store
	cookie *http.Cookie
}

func setup(t *testing.T, dev bool) *env {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := auth.New(token)
	packsDir := t.TempDir()
	packs, err := look.OpenPacks(packsDir)
	if err != nil {
		t.Fatal(err)
	}
	ops := &fakeOps{packs: packs, packsDir: packsDir, lk: store.DefaultLook()}
	rec := httptest.NewRecorder()
	a.Issue(rec, false)
	return &env{h: New(ops, a, st, dev), ops: ops, auth: a, st: st, cookie: rec.Result().Cookies()[0]}
}

type opt func(*http.Request)

func noCookie(r *http.Request) { r.Header.Del("Cookie") }
func noXAdmin(r *http.Request) { r.Header.Del("X-Admin") }
func origin(o string) opt      { return func(r *http.Request) { r.Header.Set("Origin", o) } }
func ip(s string) opt          { return func(r *http.Request) { r.RemoteAddr = s + ":1234" } }

func (e *env) do(t *testing.T, method, path, body string, opts ...opt) *httptest.ResponseRecorder {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	r := httptest.NewRequest(method, "http://game.example"+path, rd)
	r.AddCookie(e.cookie)
	if method != http.MethodGet {
		r.Header.Set("X-Admin", "1")
		r.Header.Set("Origin", "http://game.example")
	}
	for _, o := range opts {
		o(r)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, r)
	return rec
}

func errOf(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var v struct{ Error string }
	json.Unmarshal(rec.Body.Bytes(), &v)
	return v.Error
}

func expect(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d want %d body=%s", rec.Code, status, rec.Body)
	}
	if code != "" && errOf(t, rec) != code {
		t.Fatalf("error = %q want %q", errOf(t, rec), code)
	}
}

func TestLogin(t *testing.T) {
	e := setup(t, false)
	rec := e.do(t, "POST", "/admin/api/login", `{"token":"wrong"}`, noCookie, ip("9.9.9.1"))
	expect(t, rec, 401, "bad_token")

	rec = e.do(t, "POST", "/admin/api/login", `{"token":"`+token+`"}`, noCookie, ip("9.9.9.1"))
	expect(t, rec, 200, "")
	cs := rec.Result().Cookies()
	if len(cs) != 1 || cs[0].Name != auth.CookieName || !cs[0].Secure || !cs[0].HttpOnly {
		t.Fatalf("cookies = %+v", cs)
	}
	if rec.Header().Get("Cache-Control") != "no-store" || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("headers = %v", rec.Header())
	}
	// cookie works
	r := httptest.NewRequest("GET", "/admin/api/me", nil)
	r.AddCookie(cs[0])
	rec = httptest.NewRecorder()
	e.h.ServeHTTP(rec, r)
	expect(t, rec, 200, "")

	// login also needs X-Admin
	expect(t, e.do(t, "POST", "/admin/api/login", `{"token":"`+token+`"}`, noCookie, noXAdmin, ip("9.9.9.2")), 403, "forbidden")
}

func TestLoginDevCookieNotSecure(t *testing.T) {
	e := setup(t, true)
	rec := e.do(t, "POST", "/admin/api/login", `{"token":"`+token+`"}`, noCookie, origin("http://localhost:5173"))
	expect(t, rec, 200, "")
	if rec.Result().Cookies()[0].Secure {
		t.Fatal("dev cookie should not be Secure")
	}
}

func TestLoginRateLimit(t *testing.T) {
	e := setup(t, false)
	now := time.Now()
	e.h.(*handler).login.now = func() time.Time { return now }
	for i := 0; i < 5; i++ {
		expect(t, e.do(t, "POST", "/admin/api/login", `{"token":"x"}`, noCookie, ip("8.8.8.8")), 401, "bad_token")
	}
	rec := e.do(t, "POST", "/admin/api/login", `{"token":"`+token+`"}`, noCookie, ip("8.8.8.8"))
	expect(t, rec, 429, "rate_limited")
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("no Retry-After")
	}
	// another IP is unaffected
	expect(t, e.do(t, "POST", "/admin/api/login", `{"token":"`+token+`"}`, noCookie, ip("8.8.4.4")), 200, "")
	// window passes
	now = now.Add(61 * time.Second)
	expect(t, e.do(t, "POST", "/admin/api/login", `{"token":"`+token+`"}`, noCookie, ip("8.8.8.8")), 200, "")
}

func TestAuthAndCSRF(t *testing.T) {
	e := setup(t, false)
	for _, p := range []string{"/admin/api/look", "/admin/api/stats", "/admin/api/rooms", "/admin/api/bans", "/admin/api/history", "/admin/api/history.csv", "/admin/api/rooms/ABCD"} {
		expect(t, e.do(t, "GET", p, "", noCookie), 401, "unauthorized")
	}
	expect(t, e.do(t, "POST", "/admin/api/logout", "", noCookie), 401, "unauthorized")
	// /me is public: it reports the session state instead of failing.
	rec := e.do(t, "GET", "/admin/api/me", "", noCookie)
	expect(t, rec, 200, "")
	if strings.TrimSpace(rec.Body.String()) != `{"admin":false}` {
		t.Fatalf("signed-out me = %s", rec.Body)
	}
	expect(t, e.do(t, "POST", "/admin/api/announce", `{"text":"hi"}`, noXAdmin), 403, "forbidden")
	expect(t, e.do(t, "POST", "/admin/api/announce", `{"text":"hi"}`, origin("https://evil.example")), 403, "forbidden")
	expect(t, e.do(t, "POST", "/admin/api/announce", `{"text":"hi"}`, origin("http://localhost:5173")), 403, "forbidden")
	expect(t, e.do(t, "POST", "/admin/api/announce", `{"text":"hi"}`, origin("null")), 403, "forbidden")
	expect(t, e.do(t, "DELETE", "/admin/api/bans/b1", "", noXAdmin), 403, "forbidden")
	// no Origin header at all is allowed (same-origin non-CORS clients)
	expect(t, e.do(t, "POST", "/admin/api/announce", `{"text":"hi"}`, func(r *http.Request) { r.Header.Del("Origin") }), 200, "")

	d := setup(t, true)
	expect(t, d.do(t, "POST", "/admin/api/announce", `{"text":"hi"}`, origin("http://localhost:5173")), 200, "")
	expect(t, d.do(t, "POST", "/admin/api/announce", `{"text":"hi"}`, origin("https://evil.example")), 403, "forbidden")

	// tampered cookie
	e.cookie = &http.Cookie{Name: auth.CookieName, Value: "99999999999.AAAA"}
	expect(t, e.do(t, "GET", "/admin/api/stats", ""), 401, "unauthorized")
	if rec := e.do(t, "GET", "/admin/api/me", ""); rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != `{"admin":false}` {
		t.Fatalf("tampered me = %d %s", rec.Code, rec.Body)
	}
}

func TestBasicGets(t *testing.T) {
	e := setup(t, false)
	rec := e.do(t, "GET", "/admin/api/me", "")
	expect(t, rec, 200, "")
	if strings.TrimSpace(rec.Body.String()) != `{"admin":true}` {
		t.Fatalf("me = %s", rec.Body)
	}
	expect(t, e.do(t, "GET", "/admin/api/stats", ""), 200, "")
	rec = e.do(t, "GET", "/admin/api/rooms", "")
	if strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("rooms = %s", rec.Body)
	}
	expect(t, e.do(t, "GET", "/admin/api/rooms/abcd", ""), 200, "")
	expect(t, e.do(t, "GET", "/admin/api/rooms/QQQQ", ""), 404, "room_not_found")
	expect(t, e.do(t, "GET", "/admin/api/rooms/AB1D", ""), 404, "room_not_found")
	expect(t, e.do(t, "GET", "/admin/api/nope", ""), 404, "not_found")
	rec = e.do(t, "POST", "/admin/api/logout", "")
	expect(t, rec, 200, "")
	if c := rec.Result().Cookies(); len(c) != 1 || c[0].MaxAge >= 0 {
		t.Fatalf("logout cookie = %+v", c)
	}
}

func TestCreateRoom(t *testing.T) {
	e := setup(t, false)
	rec := e.do(t, "POST", "/admin/api/rooms", "")
	expect(t, rec, 200, "")
	if strings.TrimSpace(rec.Body.String()) != `{"code":"WXYZ"}` || e.ops.created[0] != nil {
		t.Fatalf("body=%s created=%v", rec.Body, e.ops.created)
	}
	rec = e.do(t, "POST", "/admin/api/rooms", `{"settings":{"mode":"twins","drawSec":90},"locked":true}`)
	expect(t, rec, 200, "")
	if s := e.ops.created[1]; s == nil || s.Mode != "twins" || s.DrawSec != 90 || !e.ops.locked {
		t.Fatalf("created = %+v locked=%v", s, e.ops.locked)
	}
	expect(t, e.do(t, "POST", "/admin/api/rooms", `{"settings":`), 400, "bad_request")
}

func TestActions(t *testing.T) {
	e := setup(t, false)
	expect(t, e.do(t, "POST", "/admin/api/rooms/ABCD/action", `{"type":"lock"}`), 200, "")
	expect(t, e.do(t, "POST", "/admin/api/rooms/abcd/action", `{"type":"notice","text":"  Giveaway\nnow!  "}`), 200, "")
	expect(t, e.do(t, "POST", "/admin/api/rooms/ABCD/action", `{"type":"ban","player":"0a1b2c3d","minutes":0}`), 200, "")
	expect(t, e.do(t, "POST", "/admin/api/rooms/ABCD/action", `{"type":"ban","player":"0a1b2c3d","minutes":60}`), 200, "")
	expect(t, e.do(t, "POST", "/admin/api/rooms/ABCD/action", `{"type":"settings","settings":{"mode":"onecanvas"}}`), 200, "")
	acts := e.ops.actions
	if len(acts) != 5 {
		t.Fatalf("actions = %v", acts)
	}
	var a1 map[string]any
	json.Unmarshal([]byte(acts[1]), &a1)
	if a1["type"] != "notice" || a1["text"] != "Giveaway now!" {
		t.Fatalf("notice = %s", acts[1])
	}
	var a2, a3 map[string]any
	json.Unmarshal([]byte(acts[2]), &a2)
	json.Unmarshal([]byte(acts[3]), &a3)
	if a2["minutes"] != float64(permanentMinutes) || a3["minutes"] != float64(60) || a2["player"] != "0a1b2c3d" {
		t.Fatalf("ban = %s / %s", acts[2], acts[3])
	}
	var a4 struct {
		Settings *game.Settings `json:"settings"`
	}
	json.Unmarshal([]byte(acts[4]), &a4)
	if a4.Settings == nil || a4.Settings.Mode != "onecanvas" {
		t.Fatalf("settings action = %s", acts[4])
	}

	expect(t, e.do(t, "POST", "/admin/api/rooms/QQQQ/action", `{"type":"lock"}`), 404, "room_not_found")
	expect(t, e.do(t, "POST", "/admin/api/rooms/ABCD/action", `{"type":"explode"}`), 400, "bad_action")
	expect(t, e.do(t, "POST", "/admin/api/rooms/ABCD/action", `{"type":"kick"}`), 400, "bad_target")
	expect(t, e.do(t, "POST", "/admin/api/rooms/ABCD/action", `{"type":"ban","player":"x","minutes":525601}`), 400, "bad_minutes")
	expect(t, e.do(t, "POST", "/admin/api/rooms/ABCD/action", `{"type":"ban","player":"x","minutes":-1}`), 400, "bad_minutes")
	expect(t, e.do(t, "POST", "/admin/api/rooms/ABCD/action", `{"type":"notice","text":"`+strings.Repeat("я", 201)+`"}`), 400, "text_too_long")
	expect(t, e.do(t, "POST", "/admin/api/rooms/ABCD/action", `{"type":"rename","player":"x"}`), 400, "bad_request")
	expect(t, e.do(t, "POST", "/admin/api/rooms/ABCD/action", `{"type":"settings"}`), 400, "bad_request")
	expect(t, e.do(t, "POST", "/admin/api/rooms/ABCD/action", `not json`), 400, "bad_request")

	// hub error mapping
	e.ops.actErr = fmt.Errorf("%w: not_enough_players", hub.ErrBadAction)
	expect(t, e.do(t, "POST", "/admin/api/rooms/ABCD/action", `{"type":"start"}`), 400, "not_enough_players")
	e.ops.actErr = hub.ErrBadAction
	expect(t, e.do(t, "POST", "/admin/api/rooms/ABCD/action", `{"type":"start"}`), 400, "bad_action")
	e.ops.actErr = errors.New("hub: room did not respond")
	expect(t, e.do(t, "POST", "/admin/api/rooms/ABCD/action", `{"type":"start"}`), 500, "internal")
}

func TestBodyLimit(t *testing.T) {
	e := setup(t, false)
	big := `{"text":"` + strings.Repeat("a", 70<<10) + `"}`
	expect(t, e.do(t, "POST", "/admin/api/announce", big), 413, "too_large")
}

func TestBans(t *testing.T) {
	e := setup(t, false)
	rec := e.do(t, "GET", "/admin/api/bans", "")
	if strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("bans = %s", rec.Body)
	}
	rec = e.do(t, "POST", "/admin/api/bans", `{"ip":" 203.0.113.5 ","minutes":30,"reason":"spam"}`)
	expect(t, rec, 200, "")
	var b store.Ban
	json.Unmarshal(rec.Body.Bytes(), &b)
	if b.ID != "b1" || b.IP != "203.0.113.5" {
		t.Fatalf("ban = %s", rec.Body)
	}
	expect(t, e.do(t, "POST", "/admin/api/bans", `{"name":"  BadGuy ","minutes":0}`), 200, "")
	if got := e.ops.banArgs; got[0] != "203.0.113.5||30|spam" || got[1] != fmt.Sprintf("|badguy|%d|", permanentMinutes) {
		t.Fatalf("banArgs = %v", got)
	}
	expect(t, e.do(t, "POST", "/admin/api/bans", `{"minutes":5}`), 400, "ip_or_name_required")
	expect(t, e.do(t, "POST", "/admin/api/bans", `{"ip":"1.2.3","minutes":5}`), 400, "bad_ip")
	expect(t, e.do(t, "POST", "/admin/api/bans", `{"ip":"1.2.3.4"}`), 400, "bad_minutes")
	expect(t, e.do(t, "POST", "/admin/api/bans", `{"ip":"1.2.3.4","minutes":600000}`), 400, "bad_minutes")
	expect(t, e.do(t, "DELETE", "/admin/api/bans/b1", ""), 200, "")
	expect(t, e.do(t, "DELETE", "/admin/api/bans/zz", ""), 404, "not_found")
}

func TestAnnounceAndConfig(t *testing.T) {
	e := setup(t, false)
	expect(t, e.do(t, "POST", "/admin/api/announce", `{"text":" Giveaway at 8 PM! "}`), 200, "")
	expect(t, e.do(t, "POST", "/admin/api/announce", `{"text":""}`), 200, "")
	expect(t, e.do(t, "POST", "/admin/api/announce", `{"text":"`+strings.Repeat("ქ", 201)+`"}`), 400, "text_too_long")
	expect(t, e.do(t, "POST", "/admin/api/announce", `{"text":"`+strings.Repeat("ქ", 200)+`"}`), 200, "")
	if a := e.ops.announced; len(a) != 3 || a[0] != "Giveaway at 8 PM!" || a[1] != "" {
		t.Fatalf("announced = %q", a)
	}
	expect(t, e.do(t, "POST", "/admin/api/config", `{"creationOpen":false}`), 200, "")
	if e.ops.cfg[0] == nil || *e.ops.cfg[0] || e.ops.cfg[1] != nil {
		t.Fatalf("cfg = %v", e.ops.cfg)
	}
}

func TestHistory(t *testing.T) {
	e := setup(t, false)
	for i := 1; i <= 3; i++ {
		e.st.AppendMatch(store.MatchRecord{
			ID: fmt.Sprintf("m%d", i), Code: "ABCD", Mode: "classic",
			StartedAt: 1_700_000_000_000, EndedAt: 1_700_000_060_000, Winner: "crew", Reason: "impostors_caught", Rounds: 2,
			Players: []store.MatchPlayer{
				{Name: "=HYPERLINK(\"x\")", Role: "crew", Alive: true, Won: true},
				{Name: "bob", Role: "impostor", Infected: true},
			},
		})
	}
	e.st.AppendMatch(store.MatchRecord{ID: "m4", Code: "WXYZ", Mode: "twins"})
	rec := e.do(t, "GET", "/admin/api/history?limit=2", "")
	expect(t, rec, 200, "")
	var ms []store.MatchRecord
	json.Unmarshal(rec.Body.Bytes(), &ms)
	if len(ms) != 2 || ms[0].ID != "m4" || ms[1].ID != "m3" {
		t.Fatalf("history = %s", rec.Body)
	}
	if !strings.Contains(rec.Body.String(), `"players":[]`) {
		t.Fatalf("players should be [] not null: %s", rec.Body)
	}
	rec = e.do(t, "GET", "/admin/api/history", "")
	json.Unmarshal(rec.Body.Bytes(), &ms)
	if len(ms) != 4 {
		t.Fatalf("default limit len=%d", len(ms))
	}
	rec = e.do(t, "GET", "/admin/api/history?limit=0", "")
	json.Unmarshal(rec.Body.Bytes(), &ms)
	if len(ms) != 1 {
		t.Fatalf("limit clamp len=%d", len(ms))
	}
	expect(t, e.do(t, "GET", "/admin/api/history?limit=abc", ""), 400, "bad_request")

	rec = e.do(t, "GET", "/admin/api/history.csv", "")
	expect(t, rec, 200, "")
	if !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("content-type = %q", rec.Header().Get("Content-Type"))
	}
	rows, err := csv.NewReader(rec.Body).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(rows[0], ",") != "match_id,code,mode,started_at,ended_at,winner,reason,rounds,player,role,alive,won,infected,twin" {
		t.Fatalf("header = %v", rows[0])
	}
	if len(rows) != 1+1+3*2 {
		t.Fatalf("rows = %d", len(rows))
	}
	if rows[1][0] != "m4" || rows[1][8] != "" {
		t.Fatalf("row1 = %v", rows[1])
	}
	r := rows[2]
	if r[0] != "m3" || r[3] != "2023-11-14T22:13:20Z" || r[4] != "2023-11-14T22:14:20Z" || r[8] != `'=HYPERLINK("x")` || r[10] != "true" {
		t.Fatalf("row2 = %v", r)
	}
	if rows[3][12] != "true" || rows[3][8] != "bob" {
		t.Fatalf("row3 = %v", rows[3])
	}
}

func TestCSVSafe(t *testing.T) {
	for in, want := range map[string]string{"=1+1": "'=1+1", "+x": "'+x", "-3": "'-3", "@a": "'@a", "ok": "ok", "": ""} {
		if got := csvSafe(in); got != want {
			t.Errorf("csvSafe(%q) = %q", in, got)
		}
	}
}
