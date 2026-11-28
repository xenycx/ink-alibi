// Package admin serves the admin REST API under /admin/api/.
package admin

import (
	"cmp"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"inkalibi/internal/ai"
	"inkalibi/internal/auth"
	"inkalibi/internal/game"
	"inkalibi/internal/hub"
	"inkalibi/internal/store"
)

const (
	maxBody          = 64 << 10
	maxAnnounceRunes = 200
	maxReasonRunes   = 200
	maxNameRunes     = 64
	maxBanMinutes    = 525600             // one year
	permanentMinutes = 10 * 365 * 24 * 60 // minutes = 0 ⇒ 10 years
	loginPerMinute   = 5
	// globalFailsPerMinute caps failed secret checks (login, setup code, current
	// password) across all IPs, against distributed guessing.
	globalFailsPerMinute = 30
	setupPerMinute       = 5  // setup attempts per IP
	setupGlobalPerMinute = 30 // setup attempts in total
	aiTestPerMinute      = 3
	defaultHistory       = 100
	maxHistory           = 2000
	roomAlphabet         = "ABCDEFGHJKLMNPQRSTUVWXYZ"
)

var actionTypes = map[string]bool{
	"close": true, "lock": true, "unlock": true, "start": true, "skip": true, "end": true,
	"again": true, "settings": true, "host": true, "kick": true, "ban": true, "mute": true,
	"unmute": true, "rename": true, "notice": true,
}

// playerActions need a "player" id.
var playerActions = map[string]bool{"host": true, "kick": true, "ban": true, "mute": true, "unmute": true, "rename": true}

type handler struct {
	ops   hub.AdminOps
	auth  *auth.Auth
	store *store.Store
	gen   *ai.Generator // nil: AI settings unavailable
	opts  Options
	dev   bool
	log   *slog.Logger
	login *limiter
	mux   *http.ServeMux

	fails       *failCounter // global failed secret checks
	setupIP     *limiter
	setupGlobal *limiter
	pwIP        *limiter
	aiTest      *limiter
	packGen     *limiter   // event pack generations
	secretsMu   sync.Mutex // serialises setup / password / AI-key changes
	shopArt     shopArt    // custom shop item artwork (shopitems.go)
}

// New returns the admin API handler; mount it at "/admin/api/" (it sees full paths).
// It is NewWithOptions without an AI generator, with ADMIN_TOKEN read from the environment.
func New(ops hub.AdminOps, a *auth.Auth, st *store.Store, dev bool) http.Handler {
	return NewWithOptions(ops, a, st, nil, Options{Dev: dev, AdminToken: strings.TrimSpace(os.Getenv("ADMIN_TOKEN"))})
}

// NewWithOptions returns the admin API handler including first-run setup
// (/admin/api/setup*) and server settings (/admin/api/server*). gen may be nil.
func NewWithOptions(ops hub.AdminOps, a *auth.Auth, st *store.Store, gen *ai.Generator, opts Options) http.Handler {
	h := &handler{ops: ops, auth: a, store: st, gen: gen, opts: opts, dev: opts.Dev, log: opts.logger(),
		login:       newLimiter(loginPerMinute, time.Minute),
		fails:       &failCounter{n: globalFailsPerMinute, window: time.Minute, now: time.Now},
		setupIP:     newLimiter(setupPerMinute, time.Minute),
		setupGlobal: newLimiter(setupGlobalPerMinute, time.Minute),
		pwIP:        newLimiter(loginPerMinute, time.Minute),
		aiTest:      newLimiter(aiTestPerMinute, time.Minute),
		mux:         http.NewServeMux()}
	m := h.mux
	m.HandleFunc("GET /admin/api/setup/status", h.handleSetupStatus)
	m.HandleFunc("POST /admin/api/setup", h.handleSetup)
	m.HandleFunc("GET /admin/api/server", h.priv(h.handleServer))
	m.HandleFunc("POST /admin/api/server/password", h.priv(h.handlePassword))
	m.HandleFunc("POST /admin/api/server/ai", h.priv(h.handleServerAI))
	m.HandleFunc("POST /admin/api/server/ai/test", h.priv(h.handleAITest))
	m.HandleFunc("POST /admin/api/server/ai/features", h.priv(h.handleAIFeatures))
	m.HandleFunc("POST /admin/api/login", h.handleLogin)
	m.HandleFunc("POST /admin/api/logout", h.priv(h.handleLogout))
	m.HandleFunc("GET /admin/api/me", h.handleMe) // public: {admin:false} when signed out
	m.HandleFunc("GET /admin/api/stats", h.priv(h.handleStats))
	m.HandleFunc("GET /admin/api/rooms", h.priv(h.handleRooms))
	m.HandleFunc("POST /admin/api/rooms", h.priv(h.handleCreateRoom))
	m.HandleFunc("GET /admin/api/rooms/{code}", h.priv(h.handleRoom))
	m.HandleFunc("POST /admin/api/rooms/{code}/action", h.priv(h.handleAction))
	m.HandleFunc("GET /admin/api/bans", h.priv(h.handleBans))
	m.HandleFunc("POST /admin/api/bans", h.priv(h.handleAddBan))
	m.HandleFunc("DELETE /admin/api/bans/{id}", h.priv(h.handleRemoveBan))
	m.HandleFunc("POST /admin/api/announce", h.priv(h.handleAnnounce))
	m.HandleFunc("POST /admin/api/config", h.priv(h.handleConfig))
	m.HandleFunc("GET /admin/api/history", h.priv(h.handleHistory))
	m.HandleFunc("GET /admin/api/history.csv", h.priv(h.handleHistoryCSV))
	m.HandleFunc("GET /admin/api/look", h.priv(h.handleLook))
	m.HandleFunc("POST /admin/api/look", h.priv(h.handleSetLook))
	m.HandleFunc("POST /admin/api/sounds/packs", h.priv(h.handleCreatePack))
	m.HandleFunc("PUT /admin/api/sounds/packs/{id}/{event}", h.priv(h.handlePutSound))
	m.HandleFunc("POST /admin/api/sounds/packs/{id}/zip", h.priv(h.handlePutZip))
	m.HandleFunc("DELETE /admin/api/sounds/packs/{id}", h.priv(h.handleDeleteSound))
	m.HandleFunc("DELETE /admin/api/sounds/packs/{id}/{event}", h.priv(h.handleDeleteSound))
	h.econRoutes()
	h.packRoutes()
	h.aiDrawRoutes()
	h.testBotRoutes()
	m.HandleFunc("/admin/api/", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, http.StatusNotFound, "not_found")
	})
	return h
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, bodyLimit(r))
	}
	h.mux.ServeHTTP(w, r)
}

// priv requires a valid admin session; non-GET requests also need the CSRF checks.
func (h *handler) priv(fn http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !h.auth.Verify(r) {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		if !h.csrfOK(r) {
			writeErr(w, http.StatusForbidden, "forbidden")
			return
		}
		fn(w, r)
	}
}

// csrfOK: every non-GET/HEAD request needs X-Admin: 1 and, if an Origin header is
// present, an Origin whose host equals the request Host (dev also allows loopback origins).
func (h *handler) csrfOK(r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return true
	}
	if r.Header.Get("X-Admin") != "1" {
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}
	if h.dev {
		switch u.Hostname() {
		case "localhost", "127.0.0.1", "::1":
			return true
		}
	}
	return false
}

// ---- handlers ----

func (h *handler) handleLogin(w http.ResponseWriter, r *http.Request) {
	if !h.csrfOK(r) {
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	ip := auth.ClientIP(r)
	if !h.allowSecretCheck(w, h.login, ip, "admin login") {
		return
	}
	// "password" (after setup) or "token" (ADMIN_TOKEN / setup code); both are accepted.
	var body struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if !decode(w, r, &body, false) {
		return
	}
	// Password mode prefers "password"; token mode (ADMIN_TOKEN / setup code)
	// prefers "token" and ignores surrounding whitespace.
	var secret string
	if h.auth.HasPassword() {
		secret = cmp.Or(body.Password, body.Token)
	} else {
		secret = strings.TrimSpace(cmp.Or(body.Token, body.Password))
	}
	if secret == "" || len(secret) > 4*auth.MaxPasswordRunes || !h.auth.CheckLogin(secret) {
		h.fails.record()
		h.log.Warn("admin login failed", "ip", ip)
		writeErr(w, http.StatusUnauthorized, "bad_token")
		return
	}
	h.auth.Issue(w, !h.dev)
	h.log.Info("admin login ok", "ip", ip)
	writeOK(w)
}

func (h *handler) handleLogout(w http.ResponseWriter, r *http.Request) {
	h.auth.Clear(w)
	writeOK(w)
}

// handleMe answers 200 {admin: bool}: a signed-out console boot is not an error.
func (h *handler) handleMe(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"admin": h.auth.Verify(r)})
}

func (h *handler) handleStats(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.ops.Stats())
}

func (h *handler) handleRooms(w http.ResponseWriter, r *http.Request) {
	rooms := h.ops.Rooms()
	if rooms == nil {
		rooms = []hub.RoomSummary{}
	}
	writeJSON(w, http.StatusOK, rooms)
}

func (h *handler) handleCreateRoom(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Settings *game.Settings `json:"settings"`
		Locked   bool           `json:"locked"`
	}
	if !decode(w, r, &body, true) {
		return
	}
	code, err := h.ops.CreateRoom(body.Settings, body.Locked)
	if err != nil {
		h.writeHubErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"code": code})
}

func (h *handler) handleRoom(w http.ResponseWriter, r *http.Request) {
	code, ok := roomCode(r)
	if !ok {
		writeErr(w, http.StatusNotFound, "room_not_found")
		return
	}
	d, ok := h.ops.Room(code)
	if !ok {
		writeErr(w, http.StatusNotFound, "room_not_found")
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (h *handler) handleAction(w http.ResponseWriter, r *http.Request) {
	code, ok := roomCode(r)
	if !ok {
		writeErr(w, http.StatusNotFound, "room_not_found")
		return
	}
	raw, ok := readBody(w, r, false)
	if !ok {
		return
	}
	// Validate using a local view of the JSON (fixed field names), then
	// decode into the hub type.
	var in struct {
		Type     string          `json:"type"`
		Player   string          `json:"player"`
		Settings json.RawMessage `json:"settings"`
		Text     *string         `json:"text"`
		Minutes  *int            `json:"minutes"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request")
		return
	}
	if !actionTypes[in.Type] {
		writeErr(w, http.StatusBadRequest, "bad_action")
		return
	}
	if playerActions[in.Type] && in.Player == "" {
		writeErr(w, http.StatusBadRequest, "bad_target")
		return
	}
	if in.Type == "settings" && (len(in.Settings) == 0 || string(in.Settings) == "null") {
		writeErr(w, http.StatusBadRequest, "bad_request")
		return
	}
	if in.Text != nil && utf8.RuneCountInString(*in.Text) > maxAnnounceRunes {
		writeErr(w, http.StatusBadRequest, "text_too_long")
		return
	}
	if (in.Type == "rename" || in.Type == "notice") && (in.Text == nil || strings.TrimSpace(*in.Text) == "") {
		writeErr(w, http.StatusBadRequest, "bad_request")
		return
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request")
		return
	}
	if in.Type == "ban" {
		m := 0
		if in.Minutes != nil {
			m = *in.Minutes
		}
		if m < 0 || m > maxBanMinutes {
			writeErr(w, http.StatusBadRequest, "bad_minutes")
			return
		}
		if m == 0 {
			m = permanentMinutes
		}
		fields["minutes"] = json.RawMessage(strconv.Itoa(m))
	}
	if in.Text != nil {
		t, _ := json.Marshal(cleanText(*in.Text))
		fields["text"] = t
	}
	norm, _ := json.Marshal(fields)
	var act hub.AdminAction
	if err := json.Unmarshal(norm, &act); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request")
		return
	}
	if err := h.ops.Act(code, act); err != nil {
		h.writeHubErr(w, err)
		return
	}
	h.log.Info("admin action", "room", code, "type", in.Type, "ip", auth.ClientIP(r))
	writeOK(w)
}

func (h *handler) handleBans(w http.ResponseWriter, r *http.Request) {
	bans := h.ops.Bans()
	if bans == nil {
		bans = []store.Ban{}
	}
	writeJSON(w, http.StatusOK, bans)
}

func (h *handler) handleAddBan(w http.ResponseWriter, r *http.Request) {
	var body struct {
		IP      string `json:"ip"`
		Name    string `json:"name"`
		Minutes *int   `json:"minutes"`
		Reason  string `json:"reason"`
	}
	if !decode(w, r, &body, false) {
		return
	}
	ip := strings.TrimSpace(body.IP)
	if ip != "" {
		p := net.ParseIP(ip)
		if p == nil {
			writeErr(w, http.StatusBadRequest, "bad_ip")
			return
		}
		ip = p.String()
	}
	name := strings.ToLower(cleanText(body.Name))
	if utf8.RuneCountInString(name) > maxNameRunes {
		writeErr(w, http.StatusBadRequest, "bad_name")
		return
	}
	if ip == "" && name == "" {
		writeErr(w, http.StatusBadRequest, "ip_or_name_required")
		return
	}
	if body.Minutes == nil || *body.Minutes < 0 || *body.Minutes > maxBanMinutes {
		writeErr(w, http.StatusBadRequest, "bad_minutes")
		return
	}
	minutes := *body.Minutes
	if minutes == 0 {
		minutes = permanentMinutes
	}
	reason := cleanText(body.Reason)
	if utf8.RuneCountInString(reason) > maxReasonRunes {
		writeErr(w, http.StatusBadRequest, "text_too_long")
		return
	}
	b := h.ops.AddBan(ip, name, minutes, reason)
	h.log.Info("admin ban added", "id", b.ID, "ip", auth.ClientIP(r))
	writeJSON(w, http.StatusOK, b)
}

func (h *handler) handleRemoveBan(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" || len(id) > 64 || !h.ops.RemoveBan(id) {
		writeErr(w, http.StatusNotFound, "not_found")
		return
	}
	writeOK(w)
}

func (h *handler) handleAnnounce(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Text string `json:"text"`
	}
	if !decode(w, r, &body, false) {
		return
	}
	text := cleanText(body.Text)
	if utf8.RuneCountInString(text) > maxAnnounceRunes {
		writeErr(w, http.StatusBadRequest, "text_too_long")
		return
	}
	h.ops.Announce(text)
	writeOK(w)
}

func (h *handler) handleConfig(w http.ResponseWriter, r *http.Request) {
	var body struct {
		CreationOpen *bool `json:"creationOpen"`
		AIEnabled    *bool `json:"aiEnabled"`
	}
	if !decode(w, r, &body, false) {
		return
	}
	h.ops.SetConfig(body.CreationOpen, body.AIEnabled)
	writeJSON(w, http.StatusOK, h.ops.Stats())
}

func historyLimit(r *http.Request) (int, bool) {
	q := r.URL.Query().Get("limit")
	if q == "" {
		return defaultHistory, true
	}
	n, err := strconv.Atoi(q)
	if err != nil {
		return 0, false
	}
	return min(max(n, 1), maxHistory), true
}

func (h *handler) handleHistory(w http.ResponseWriter, r *http.Request) {
	limit, ok := historyLimit(r)
	if !ok {
		writeErr(w, http.StatusBadRequest, "bad_request")
		return
	}
	ms := h.store.Matches(limit)
	if ms == nil {
		ms = []store.MatchRecord{}
	}
	for i := range ms {
		if ms[i].Players == nil {
			ms[i].Players = []store.MatchPlayer{}
		}
	}
	writeJSON(w, http.StatusOK, ms)
}

func (h *handler) handleHistoryCSV(w http.ResponseWriter, r *http.Request) {
	ms := h.store.Matches(maxHistory)
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="inkalibi-history.csv"`)
	cw := csv.NewWriter(w)
	cw.Write([]string{"match_id", "code", "mode", "started_at", "ended_at", "winner", "reason", "rounds",
		"player", "role", "alive", "won", "infected", "twin"})
	ts := func(ms int64) string {
		if ms <= 0 {
			return ""
		}
		return time.UnixMilli(ms).UTC().Format(time.RFC3339)
	}
	for _, m := range ms {
		base := []string{m.ID, m.Code, m.Mode, ts(m.StartedAt), ts(m.EndedAt), m.Winner, m.Reason, strconv.Itoa(m.Rounds)}
		players := m.Players
		if len(players) == 0 {
			players = []store.MatchPlayer{{}}
		}
		for _, p := range players {
			row := append(append([]string(nil), base...), p.Name, p.Role)
			if p == (store.MatchPlayer{}) {
				row = append(row, "", "", "", "")
			} else {
				row = append(row, strconv.FormatBool(p.Alive), strconv.FormatBool(p.Won),
					strconv.FormatBool(p.Infected), strconv.FormatBool(p.Twin))
			}
			for i := range row {
				row[i] = csvSafe(row[i])
			}
			cw.Write(row)
		}
	}
	cw.Flush()
}

// csvSafe neutralises spreadsheet formula injection.
func csvSafe(s string) string {
	if s == "" {
		return s
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	}
	return s
}

// ---- helpers ----

func roomCode(r *http.Request) (string, bool) {
	c := strings.ToUpper(strings.TrimSpace(r.PathValue("code")))
	if len(c) != 4 {
		return "", false
	}
	for _, ch := range c {
		if !strings.ContainsRune(roomAlphabet, ch) {
			return "", false
		}
	}
	return c, true
}

// cleanText trims and removes control/format characters (newlines become spaces).
func cleanText(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			return ' '
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == utf8.RuneError:
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}

func readBody(w http.ResponseWriter, r *http.Request, allowEmpty bool) ([]byte, bool) {
	b, err := io.ReadAll(r.Body)
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeErr(w, http.StatusRequestEntityTooLarge, "too_large")
		} else {
			writeErr(w, http.StatusBadRequest, "bad_request")
		}
		return nil, false
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		if allowEmpty {
			return []byte("{}"), true
		}
		writeErr(w, http.StatusBadRequest, "bad_request")
		return nil, false
	}
	return b, true
}

func decode(w http.ResponseWriter, r *http.Request, v any, allowEmpty bool) bool {
	b, ok := readBody(w, r, allowEmpty)
	if !ok {
		return false
	}
	if err := json.Unmarshal(b, v); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request")
		return false
	}
	return true
}

// writeHubErr maps hub errors: ErrNoRoom → 404 room_not_found; ErrBadAction (or any
// error carrying Code()) → 400 with its protocol code; anything else → 500 internal.
func (h *handler) writeHubErr(w http.ResponseWriter, err error) {
	if errors.Is(err, hub.ErrNoRoom) {
		writeErr(w, http.StatusNotFound, "room_not_found")
		return
	}
	if code, ok := errCode(err); ok {
		writeErr(w, http.StatusBadRequest, code)
		return
	}
	h.log.Error("admin: hub error", "err", err)
	writeErr(w, http.StatusInternalServerError, "internal")
}

// errCode extracts a protocol code from a hub error: an error implementing
// Code() string wins; otherwise, for errors wrapping ErrBadAction, the first
// ": "-separated part of the message that looks like a code and is not the
// generic ErrBadAction text (falling back to "bad_action").
func errCode(err error) (string, bool) {
	var c interface{ Code() string }
	if errors.As(err, &c) && isCode(c.Code()) {
		return c.Code(), true
	}
	if !errors.Is(err, hub.ErrBadAction) {
		return "", false
	}
	generic := hub.ErrBadAction.Error()
	for _, part := range strings.Split(err.Error(), ": ") {
		part = strings.TrimSpace(part)
		if part != generic && isCode(part) {
			return part, true
		}
	}
	return "bad_action", true
}

func isCode(s string) bool {
	if s == "" || len(s) > 40 || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]string{"error": code})
}

func writeOK(w http.ResponseWriter) { writeJSON(w, http.StatusOK, map[string]bool{"ok": true}) }

// ---- login rate limiter (fixed window per IP) ----

type limiter struct {
	mu     sync.Mutex
	n      int
	window time.Duration
	now    func() time.Time
	m      map[string]*bucket
}

type bucket struct {
	start time.Time
	count int
}

func newLimiter(n int, window time.Duration) *limiter {
	return &limiter{n: n, window: window, now: time.Now, m: map[string]*bucket{}}
}

func (l *limiter) allow(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if len(l.m) > 10000 { // bound memory
		for k, b := range l.m {
			if now.Sub(b.start) >= l.window {
				delete(l.m, k)
			}
		}
	}
	b := l.m[key]
	if b == nil || now.Sub(b.start) >= l.window {
		l.m[key] = &bucket{start: now, count: 1}
		return true, 0
	}
	if b.count >= l.n {
		return false, b.start.Add(l.window).Sub(now)
	}
	b.count++
	return true, 0
}
