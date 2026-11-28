package admin

// First-run setup and server settings.

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"inkalibi/internal/ai"
	"inkalibi/internal/auth"
	"inkalibi/internal/economy"
	"inkalibi/internal/store"
)

const (
	maxKeyLen   = 256
	maxModelLen = 64
	aiTestTTL   = 25 * time.Second
)

var modelRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,63}$`)

// Options configures NewWithOptions and Bootstrap.
type Options struct {
	// Dev relaxes the cookie Secure flag and the Origin check (DEV=1).
	Dev bool
	// AdminToken is env ADMIN_TOKEN ("" = unset). When set the server counts as
	// configured "by environment" and this token stays the admin password.
	AdminToken string
	// AIModelFromEnv: env DEEPSEEK_MODEL is set, so the stored model is not applied
	// and the console cannot change it.
	AIModelFromEnv bool
	// Logger defaults to slog.Default().
	Logger *slog.Logger
	// Economy is the player economy (nil: the economy endpoints answer 404).
	Economy *economy.Service
}

func (o Options) logger() *slog.Logger {
	if o.Logger != nil {
		return o.Logger
	}
	return slog.Default()
}

// OptionsFromEnv reads ADMIN_TOKEN and DEEPSEEK_MODEL from the environment.
func OptionsFromEnv(dev bool) Options {
	return Options{
		Dev:            dev,
		AdminToken:     strings.TrimSpace(os.Getenv("ADMIN_TOKEN")),
		AIModelFromEnv: strings.TrimSpace(os.Getenv("DEEPSEEK_MODEL")) != "",
	}
}

// Bootstrap builds the admin Auth from the environment and secrets.json and applies
// the stored AI key/model to gen (when the environment does not provide them).
//
//   - ADMIN_TOKEN set: token mode with that token (configured by environment).
//   - secrets.json has a password: password mode; a leftover admin-token.txt is removed.
//   - otherwise (unconfigured): the token in admin-token.txt (generated if missing)
//     is the one-time setup code and also still works as the admin login.
//
// While setup is pending it logs one line with the setup code and its file
// (the code is single-use and stops working once setup is done). It never
// logs the admin password, the session secret or the DeepSeek key, and never
// logs the code once configured or when ADMIN_TOKEN is set.
func Bootstrap(st *store.Store, gen *ai.Generator, opts Options) (*auth.Auth, error) {
	log := opts.logger()
	sec := st.Secrets()
	var a *auth.Auth
	switch {
	case opts.AdminToken != "":
		token, _, err := auth.LoadOrCreateToken(opts.AdminToken, st.Dir())
		if err != nil {
			return nil, err
		}
		a = auth.New(token)
		log.Info("admin console configured by environment (ADMIN_TOKEN)")
	case sec.HasPassword():
		a = auth.New("")
		if err := a.UsePassword(sec.AdminPasswordHash, sec.SessionSecret); err != nil {
			return nil, errors.New("admin: secrets.json holds an invalid password hash or session secret; fix or remove it")
		}
		if err := auth.RemoveTokenFile(st.Dir()); err != nil {
			log.Warn("could not remove used setup code", "err", err)
		}
		log.Info("admin console configured")
	default:
		token, generated, err := auth.LoadOrCreateToken("", st.Dir())
		if err != nil {
			return nil, err
		}
		a = auth.New(token)
		// One line per boot, with the code itself, so it can be copied from
		// any host's log view when the data folder is hard to reach. The log
		// is owner-only and the code dies the moment setup completes.
		log.Warn("first-run setup pending: open /setup",
			"file", filepath.Join(st.Dir(), auth.TokenFile), "code", token, "generated", generated)
	}
	if gen != nil {
		if !gen.KeyFromEnv() && sec.DeepseekKey != "" {
			_ = gen.SetKey(sec.DeepseekKey)
		}
		if !opts.AIModelFromEnv && sec.DeepseekModel != "" {
			gen.SetModel(sec.DeepseekModel)
		}
	}
	return a, nil
}

// ---- state ----

func (h *handler) byEnv() bool      { return h.opts.AdminToken != "" }
func (h *handler) configured() bool { return h.byEnv() || h.auth.HasPassword() }
func (h *handler) aiFromEnv() bool  { return h.gen != nil && h.gen.KeyFromEnv() }

type aiState struct {
	Available    bool   `json:"available"`
	Source       string `json:"source"`
	Masked       string `json:"masked"`
	Model        string `json:"model"`
	ModelFromEnv bool   `json:"modelFromEnv"`
	Supported    bool   `json:"supported"` // false: server built without an AI generator
}

func (h *handler) aiState() aiState {
	if h.gen == nil {
		return aiState{Source: ai.SourceNone}
	}
	in := h.gen.Info()
	return aiState{Available: in.Available, Source: in.Source, Masked: in.Masked, Model: in.Model,
		ModelFromEnv: h.opts.AIModelFromEnv, Supported: true}
}

// ---- rate limiting helpers ----

// failCounter is a fixed-window count of failures across all clients.
type failCounter struct {
	mu     sync.Mutex
	n      int
	window time.Duration
	now    func() time.Time
	start  time.Time
	count  int
}

func (f *failCounter) blocked() (bool, time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.now()
	if now.Sub(f.start) >= f.window {
		return false, 0
	}
	if f.count >= f.n {
		return true, f.start.Add(f.window).Sub(now)
	}
	return false, 0
}

func (f *failCounter) record() {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.now()
	if now.Sub(f.start) >= f.window {
		f.start, f.count = now, 0
	}
	f.count++
}

func tooMany(w http.ResponseWriter, retry time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(max(1, int(retry.Seconds()+0.999))))
	writeErr(w, http.StatusTooManyRequests, "rate_limited")
}

// allowSecretCheck applies the per-IP limiter l and the global failure cap.
func (h *handler) allowSecretCheck(w http.ResponseWriter, l *limiter, ip, what string) bool {
	if blocked, retry := h.fails.blocked(); blocked {
		h.log.Warn(what+" rate limited (global)", "ip", ip)
		tooMany(w, retry)
		return false
	}
	if ok, retry := l.allow(ip); !ok {
		h.log.Warn(what+" rate limited", "ip", ip)
		tooMany(w, retry)
		return false
	}
	return true
}

// ---- validation ----

func validKey(k string) bool {
	if k == "" || len(k) > maxKeyLen {
		return false
	}
	for i := 0; i < len(k); i++ {
		if k[i] < 0x21 || k[i] > 0x7e {
			return false
		}
	}
	return true
}

func validModel(m string) bool { return modelRe.MatchString(m) }

func passwordErr(err error) string {
	if errors.Is(err, auth.ErrLongPassword) {
		return "password_too_long"
	}
	return "weak_password"
}

// ---- handlers ----

// GET /admin/api/setup/status (public).
func (h *handler) handleSetupStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{
		"configured":     h.configured(),
		"byEnv":          h.byEnv(),
		"aiFromEnv":      h.aiFromEnv(),
		"aiModelFromEnv": h.opts.AIModelFromEnv,
		"aiSupported":    h.gen != nil,
		"economy":        h.opts.Economy != nil,
		"discordFromEnv": economy.DiscordFromEnv(),
	})
}

// POST /admin/api/setup (public, only while unconfigured).
func (h *handler) handleSetup(w http.ResponseWriter, r *http.Request) {
	if !h.csrfOK(r) {
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	if h.configured() {
		writeErr(w, http.StatusConflict, "already_configured")
		return
	}
	ip := auth.ClientIP(r)
	if blocked, retry := h.fails.blocked(); blocked {
		h.log.Warn("setup rate limited (global failures)", "ip", ip)
		tooMany(w, retry)
		return
	}
	if ok, retry := h.setupGlobal.allow("*"); !ok {
		h.log.Warn("setup rate limited (global)", "ip", ip)
		tooMany(w, retry)
		return
	}
	if ok, retry := h.setupIP.allow(ip); !ok {
		h.log.Warn("setup rate limited", "ip", ip)
		tooMany(w, retry)
		return
	}
	var body struct {
		Code          string  `json:"code"`
		Password      string  `json:"password"`
		DeepseekKey   *string `json:"deepseekKey"`
		DeepseekModel *string `json:"deepseekModel"`
		CreationOpen  *bool   `json:"creationOpen"`
		// Player economy (optional).
		EconomyEnabled      *bool  `json:"economyEnabled"`
		DiscordClientID     string `json:"discordClientId"`
		DiscordClientSecret string `json:"discordClientSecret"`
	}
	if !decode(w, r, &body, false) {
		return
	}

	h.secretsMu.Lock()
	defer h.secretsMu.Unlock()
	if h.configured() {
		writeErr(w, http.StatusConflict, "already_configured")
		return
	}
	code := strings.TrimSpace(body.Code)
	if code == "" || len(code) > 256 || !h.auth.CheckToken(code) {
		h.fails.record()
		h.log.Warn("setup: wrong setup code", "ip", ip)
		writeErr(w, http.StatusUnauthorized, "bad_code")
		return
	}
	if err := auth.ValidatePassword(body.Password); err != nil {
		writeErr(w, http.StatusBadRequest, passwordErr(err))
		return
	}
	key := ""
	if body.DeepseekKey != nil {
		key = strings.TrimSpace(*body.DeepseekKey)
	}
	if key != "" {
		switch {
		case h.gen == nil:
			writeErr(w, http.StatusBadRequest, "ai_unsupported")
			return
		case h.gen.KeyFromEnv():
			writeErr(w, http.StatusConflict, "ai_from_env")
			return
		case !validKey(key):
			writeErr(w, http.StatusBadRequest, "bad_key")
			return
		}
	}
	model := ""
	if body.DeepseekModel != nil {
		model = strings.TrimSpace(*body.DeepseekModel)
	}
	if model != "" {
		switch {
		case h.gen == nil:
			writeErr(w, http.StatusBadRequest, "ai_unsupported")
			return
		case h.opts.AIModelFromEnv:
			writeErr(w, http.StatusConflict, "model_from_env")
			return
		case !validModel(model):
			writeErr(w, http.StatusBadRequest, "bad_model")
			return
		}
	}

	discordID, discordSecret := strings.TrimSpace(body.DiscordClientID), strings.TrimSpace(body.DiscordClientSecret)
	if discordID != "" || discordSecret != "" {
		switch {
		case economy.DiscordFromEnv():
			writeErr(w, http.StatusConflict, "discord_from_env")
			return
		case !validDiscordID(discordID):
			writeErr(w, http.StatusBadRequest, "bad_client_id")
			return
		case discordSecret == "" || len(discordSecret) > 128 || strings.ContainsAny(discordSecret, " \t\r\n"):
			writeErr(w, http.StatusBadRequest, "bad_client_secret")
			return
		}
	}

	hash, err := auth.HashPassword(body.Password)
	if err != nil {
		h.internal(w, "setup: hash", err)
		return
	}
	secret, err := auth.NewSessionSecret()
	if err != nil {
		h.internal(w, "setup: session secret", err)
		return
	}
	if _, err := h.store.UpdateSecrets(func(s *store.Secrets) {
		s.AdminPasswordHash = hash
		s.SessionSecret = secret
		if key != "" {
			s.DeepseekKey = key
		}
		if model != "" {
			s.DeepseekModel = model
		}
		if discordID != "" {
			s.DiscordClientID, s.DiscordClientSecret = discordID, discordSecret
		}
		s.SetupDoneAt = time.Now().UnixMilli()
	}); err != nil {
		h.internal(w, "setup: save secrets", err)
		return
	}
	if err := h.auth.UsePassword(hash, secret); err != nil {
		h.internal(w, "setup: apply password", err)
		return
	}
	if key != "" {
		_ = h.gen.SetKey(key)
	}
	if model != "" {
		h.gen.SetModel(model)
	}
	if body.CreationOpen != nil && h.ops != nil {
		h.ops.SetConfig(body.CreationOpen, nil)
	}
	if body.EconomyEnabled != nil && h.ops != nil {
		h.ops.SetEconomy(body.EconomyEnabled, nil, nil)
	}
	if err := auth.RemoveTokenFile(h.store.Dir()); err != nil {
		// The code is already invalid (password mode); only the file lingers.
		h.log.Warn("setup: could not remove the used setup code file", "err", err)
	}
	h.auth.Issue(w, !h.dev)
	h.log.Info("first-run setup completed", "ip", ip, "aiKeyStored", key != "", "discordStored", discordID != "")
	writeOK(w)
}

// GET /admin/api/server.
func (h *handler) handleServer(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"configured":  h.configured(),
		"byEnv":       h.byEnv(),
		"setupDoneAt": h.store.Secrets().SetupDoneAt,
		"ai":          h.aiState(),
		"aiFeatures":  h.aiFeatures(),
	})
}

// aiFeatures is the admin's AI feature switches (defaults without a hub).
func (h *handler) aiFeatures() store.AIFeatures {
	if h.ops == nil {
		return store.DefaultAIFeatures()
	}
	return h.ops.AIFeatures()
}

// POST /admin/api/server/ai/features {clues?, scenes?, judge?, recap?}: the
// body is decoded onto the current switches, so it only names what changes.
func (h *handler) handleAIFeatures(w http.ResponseWriter, r *http.Request) {
	if h.ops == nil {
		writeErr(w, http.StatusServiceUnavailable, "internal")
		return
	}
	f := h.ops.AIFeatures()
	if !decode(w, r, &f, false) {
		return
	}
	h.ops.SetAIFeatures(f)
	h.log.Info("AI features changed", "ip", auth.ClientIP(r), "features", f)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "aiFeatures": f})
}

// POST /admin/api/server/password {current, next}.
func (h *handler) handlePassword(w http.ResponseWriter, r *http.Request) {
	if h.byEnv() {
		writeErr(w, http.StatusConflict, "password_from_env")
		return
	}
	if !h.auth.HasPassword() {
		writeErr(w, http.StatusConflict, "not_configured")
		return
	}
	ip := auth.ClientIP(r)
	if !h.allowSecretCheck(w, h.pwIP, ip, "password change") {
		return
	}
	var body struct {
		Current string `json:"current"`
		Next    string `json:"next"`
	}
	if !decode(w, r, &body, false) {
		return
	}
	h.secretsMu.Lock()
	defer h.secretsMu.Unlock()
	if body.Current == "" || len(body.Current) > 4*auth.MaxPasswordRunes || !h.auth.CheckPassword(body.Current) {
		h.fails.record()
		h.log.Warn("password change: wrong current password", "ip", ip)
		// 400, not 401: the session itself is fine.
		writeErr(w, http.StatusBadRequest, "bad_password")
		return
	}
	if err := auth.ValidatePassword(body.Next); err != nil {
		writeErr(w, http.StatusBadRequest, passwordErr(err))
		return
	}
	hash, err := auth.HashPassword(body.Next)
	if err != nil {
		h.internal(w, "password: hash", err)
		return
	}
	secret, err := auth.NewSessionSecret()
	if err != nil {
		h.internal(w, "password: session secret", err)
		return
	}
	if _, err := h.store.UpdateSecrets(func(s *store.Secrets) {
		s.AdminPasswordHash = hash
		s.SessionSecret = secret
	}); err != nil {
		h.internal(w, "password: save secrets", err)
		return
	}
	if err := h.auth.UsePassword(hash, secret); err != nil {
		h.internal(w, "password: apply", err)
		return
	}
	h.auth.Issue(w, !h.dev) // every other session is now invalid
	h.log.Info("admin password changed; all other sessions signed out", "ip", ip)
	writeOK(w)
}

// POST /admin/api/server/ai {deepseekKey?, deepseekModel?}.
func (h *handler) handleServerAI(w http.ResponseWriter, r *http.Request) {
	if h.gen == nil {
		writeErr(w, http.StatusBadRequest, "ai_unsupported")
		return
	}
	var body struct {
		DeepseekKey   *string `json:"deepseekKey"`
		DeepseekModel *string `json:"deepseekModel"`
	}
	if !decode(w, r, &body, false) {
		return
	}
	if body.DeepseekKey == nil && body.DeepseekModel == nil {
		writeErr(w, http.StatusBadRequest, "bad_request")
		return
	}
	var key, model string
	if body.DeepseekKey != nil {
		// DEEPSEEK_API_KEY wins: the key cannot be replaced or cleared here.
		if h.gen.KeyFromEnv() {
			writeErr(w, http.StatusConflict, "ai_from_env")
			return
		}
		key = strings.TrimSpace(*body.DeepseekKey)
		if key != "" && !validKey(key) {
			writeErr(w, http.StatusBadRequest, "bad_key")
			return
		}
	}
	if body.DeepseekModel != nil {
		if h.opts.AIModelFromEnv {
			writeErr(w, http.StatusConflict, "model_from_env")
			return
		}
		model = strings.TrimSpace(*body.DeepseekModel)
		if model != "" && !validModel(model) {
			writeErr(w, http.StatusBadRequest, "bad_model")
			return
		}
	}
	h.secretsMu.Lock()
	defer h.secretsMu.Unlock()
	if _, err := h.store.UpdateSecrets(func(s *store.Secrets) {
		if body.DeepseekKey != nil {
			s.DeepseekKey = key
		}
		if body.DeepseekModel != nil {
			s.DeepseekModel = model
		}
	}); err != nil {
		h.internal(w, "ai: save secrets", err)
		return
	}
	if body.DeepseekKey != nil {
		if err := h.gen.SetKey(key); err != nil {
			writeErr(w, http.StatusConflict, "ai_from_env")
			return
		}
	}
	if body.DeepseekModel != nil {
		h.gen.SetModel(model)
	}
	h.log.Info("AI settings changed", "ip", auth.ClientIP(r),
		"keyChanged", body.DeepseekKey != nil, "keyCleared", body.DeepseekKey != nil && key == "",
		"modelChanged", body.DeepseekModel != nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ai": h.aiState()})
}

var statusRe = regexp.MustCompile(`upstream status (\d{3})`)

// aiErrorCode maps a generator error to a short, key-free code.
func aiErrorCode(err error) string {
	switch {
	case errors.Is(err, ai.ErrUnavailable):
		return "no_key"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	}
	if m := statusRe.FindStringSubmatch(err.Error()); m != nil {
		switch m[1] {
		case "401", "403":
			return "key_rejected"
		case "402":
			return "insufficient_balance"
		case "429":
			return "upstream_rate_limited"
		}
		return "upstream_" + m[1]
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "request:"):
		return "network"
	case strings.Contains(msg, "JSON"), strings.Contains(msg, "decode"), strings.Contains(msg, "no usable"),
		strings.Contains(msg, "no choices"), strings.Contains(msg, "not a JSON"):
		return "bad_response"
	}
	return "failed"
}

// POST /admin/api/server/ai/test.
func (h *handler) handleAITest(w http.ResponseWriter, r *http.Request) {
	if ok, retry := h.aiTest.allow("*"); !ok {
		tooMany(w, retry)
		return
	}
	if h.gen == nil || !h.gen.Available() {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "count": 0, "error": "no_key"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), aiTestTTL)
	defer cancel()
	prompts, _, err := h.gen.Generate(ctx, "en", "test", 5)
	if err != nil {
		code := aiErrorCode(err)
		h.log.Warn("AI test failed", "code", code, "err", err) // err is already key-scrubbed by ai
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "count": 0, "error": code})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "count": len(prompts)})
}

func (h *handler) internal(w http.ResponseWriter, what string, err error) {
	h.log.Error("admin: "+what, "err", err)
	writeErr(w, http.StatusInternalServerError, "internal")
}

// validDiscordID: Discord application ids are numeric snowflakes.
func validDiscordID(id string) bool {
	if id == "" || len(id) > 32 {
		return false
	}
	for _, c := range id {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
