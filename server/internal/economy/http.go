package economy

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"inkalibi/internal/auth"
)

// Public HTTP API under /api/. Requests authenticate with the header
// "Authorization: Profile <id>.<key>" (never a cookie), so they need no CSRF
// protection; the two cookie-based Discord endpoints check X-Ink and Origin.

const (
	maxAPIBody      = 64 << 10
	stateCookie     = "ia_dstate"
	claimCookie     = "ia_dclaim"
	discordCallback = "/api/auth/discord/callback"
)

// HTTPOptions configure the API handler.
type HTTPOptions struct {
	Dev    bool
	Client *http.Client // outbound (Discord); nil = 10 s timeout client
	Logger *slog.Logger
}

type api struct {
	s      *Service
	dev    bool
	client *http.Client
	log    *slog.Logger

	create *ipBucket // new profiles per IP
	write  *ipBucket // purchases, equips, deck saves per IP
	redeem *ipBucket // recovery code attempts per IP
	oauth  *ipBucket // Discord starts per IP
}

// Handler returns the /api/ handler for the economy routes.
func (s *Service) Handler(o HTTPOptions) http.Handler {
	a := &api{s: s, dev: o.Dev, client: o.Client, log: o.Logger,
		// A whole party on one network creates profiles at once.
		create: newIPBucket(40.0/3600, 40),
		write:  newIPBucket(5, 60),
		redeem: newIPBucket(10.0/3600, 10),
		oauth:  newIPBucket(20.0/3600, 20),
	}
	if a.client == nil {
		a.client = &http.Client{Timeout: 10 * time.Second}
	}
	if a.log == nil {
		a.log = slog.Default()
	}
	m := http.NewServeMux()
	m.HandleFunc("POST /api/profile", a.handleCreate)
	m.HandleFunc("DELETE /api/profile", a.authed(a.handleDelete))
	m.HandleFunc("GET /api/me", a.authed(a.handleMe))
	m.HandleFunc("GET /api/shop", a.handleShop)
	m.HandleFunc("GET /api/shop/img/{id}", a.handleShopImage)
	m.HandleFunc("POST /api/shop/buy", a.authed(a.limited(a.handleBuy)))
	m.HandleFunc("POST /api/shop/sketchbook", a.authed(a.limited(a.handleSketchbook)))
	m.HandleFunc("POST /api/equip", a.authed(a.limited(a.handleEquip)))
	m.HandleFunc("POST /api/profile/recovery", a.authed(a.limited(a.handleRecovery)))
	m.HandleFunc("POST /api/profile/redeem", a.handleRedeem)
	m.HandleFunc("POST /api/profile/claim", a.handleClaim)
	m.HandleFunc("GET /api/decks", a.authed(a.handleDecks))
	m.HandleFunc("PUT /api/decks", a.authed(a.limited(a.handleSaveDeck)))
	m.HandleFunc("POST /api/auth/discord/start", a.authed(a.handleDiscordStart))
	m.HandleFunc("GET "+discordCallback, a.handleDiscordCallback)
	m.HandleFunc("DELETE /api/auth/discord", a.authed(a.limited(a.handleDiscordUnlink)))
	m.HandleFunc("PUT /api/auth/discord/pic", a.authed(a.limited(a.handleDiscordPic)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, maxAPIBody)
		}
		m.ServeHTTP(w, r)
	})
}

type authedFn func(w http.ResponseWriter, r *http.Request, id string)

func (a *api) authed(fn authedFn) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cred, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Profile ")
		if !ok {
			writeErr(w, http.StatusUnauthorized, ErrUnauthorized)
			return
		}
		id, err := a.s.Authenticate(r.Context(), strings.TrimSpace(cred))
		if err != nil {
			a.fail(w, err)
			return
		}
		fn(w, r, id)
	}
}

func (a *api) limited(fn authedFn) authedFn {
	return func(w http.ResponseWriter, r *http.Request, id string) {
		if !a.write.allow(auth.ClientIP(r)) {
			writeErr(w, http.StatusTooManyRequests, codeErr("rate_limited"))
			return
		}
		fn(w, r, id)
	}
}

func (a *api) handleCreate(w http.ResponseWriter, r *http.Request) {
	if !a.create.allow(auth.ClientIP(r)) {
		writeErr(w, http.StatusTooManyRequests, codeErr("rate_limited"))
		return
	}
	cred, err := a.s.Create(r.Context())
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"credential": cred})
}

func (a *api) handleDelete(w http.ResponseWriter, r *http.Request, id string) {
	if err := a.s.Delete(r.Context(), id); err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *api) handleMe(w http.ResponseWriter, r *http.Request, id string) {
	me, err := a.s.Me(r.Context(), id)
	if err != nil {
		a.fail(w, err)
		return
	}
	left, err := a.s.SketchbookLeft(r.Context(), id)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Me
		SketchbookLeft int  `json:"sketchbookLeft"`
		DiscordReady   bool `json:"discordReady"`
	}{me, left, a.s.DiscordReady()})
}

func (a *api) handleShop(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, a.s.Shop())
}

type itemBody struct {
	Item string `json:"item"`
}

func (a *api) handleBuy(w http.ResponseWriter, r *http.Request, id string) {
	var b itemBody
	if !decode(w, r, &b) {
		return
	}
	wal, err := a.s.Buy(r.Context(), id, b.Item)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"wallet": wal, "item": b.Item})
}

func (a *api) handleSketchbook(w http.ResponseWriter, r *http.Request, id string) {
	item, wal, err := a.s.Sketchbook(r.Context(), id)
	if err != nil {
		a.fail(w, err)
		return
	}
	left, _ := a.s.SketchbookLeft(r.Context(), id)
	writeJSON(w, http.StatusOK, map[string]any{"wallet": wal, "item": item, "left": left})
}

func (a *api) handleEquip(w http.ResponseWriter, r *http.Request, id string) {
	var b itemBody
	if !decode(w, r, &b) {
		return
	}
	if _, err := a.s.Equip(r.Context(), id, b.Item); err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *api) handleRecovery(w http.ResponseWriter, r *http.Request, id string) {
	code, err := a.s.NewRecoveryCode(r.Context(), id)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"code": code})
}

func (a *api) handleRedeem(w http.ResponseWriter, r *http.Request) {
	ip := auth.ClientIP(r)
	if a.redeem.exhausted(ip) {
		writeErr(w, http.StatusTooManyRequests, codeErr("rate_limited"))
		return
	}
	var b struct {
		Code string `json:"code"`
	}
	if !decode(w, r, &b) {
		return
	}
	cred, err := a.s.Redeem(r.Context(), b.Code)
	if errors.Is(err, ErrBadCode) {
		a.redeem.allow(ip) // only failures use up the budget
	}
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"credential": cred})
}

func (a *api) handleDecks(w http.ResponseWriter, r *http.Request, id string) {
	decks, slots, err := a.s.Decks(r.Context(), id)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"decks": decks, "slots": slots})
}

func (a *api) handleSaveDeck(w http.ResponseWriter, r *http.Request, id string) {
	var d Deck
	if !decode(w, r, &d) {
		return
	}
	if err := a.s.SaveDeck(r.Context(), id, d); err != nil {
		a.fail(w, err)
		return
	}
	a.handleDecks(w, r, id)
}

// ---- Discord ---------------------------------------------------------------

// baseURL is the public origin used for the OAuth redirect URI.
func (a *api) baseURL(r *http.Request) string {
	if u := strings.TrimRight(strings.TrimSpace(os.Getenv("PUBLIC_URL")), "/"); u != "" {
		return u
	}
	scheme := "https"
	if a.dev {
		scheme = "http"
	}
	return scheme + "://" + r.Host
}

func (a *api) cookie(name, value string, maxAge time.Duration) *http.Cookie {
	return &http.Cookie{Name: name, Value: value, Path: "/api/", MaxAge: int(maxAge.Seconds()),
		HttpOnly: true, Secure: !a.dev, SameSite: http.SameSiteLaxMode}
}

func (a *api) handleDiscordStart(w http.ResponseWriter, r *http.Request, id string) {
	if !a.oauth.allow(auth.ClientIP(r)) {
		writeErr(w, http.StatusTooManyRequests, codeErr("rate_limited"))
		return
	}
	u, nonce, err := a.s.DiscordStart(id, a.baseURL(r)+discordCallback)
	if err != nil {
		a.fail(w, err)
		return
	}
	http.SetCookie(w, a.cookie(stateCookie, nonce, discordStateTTL))
	writeJSON(w, http.StatusOK, map[string]string{"url": u})
}

func (a *api) handleDiscordCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	nonce := ""
	if c, err := r.Cookie(stateCookie); err == nil {
		nonce = c.Value
	}
	http.SetCookie(w, a.cookie(stateCookie, "", -time.Second))
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	tok := a.s.DiscordFinish(ctx, a.client, q.Get("code"), q.Get("state"), nonce, a.baseURL(r)+discordCallback)
	http.SetCookie(w, a.cookie(claimCookie, tok, claimTTL))
	http.Redirect(w, r, "/?"+url.Values{"discord": {"1"}}.Encode(), http.StatusSeeOther)
}

// sameOrigin is the CSRF check for the cookie-based claim.
func (a *api) sameOrigin(r *http.Request) bool {
	if r.Header.Get("X-Ink") != "1" {
		return false
	}
	o := r.Header.Get("Origin")
	if o == "" {
		return true
	}
	u, err := url.Parse(o)
	if err != nil {
		return false
	}
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}
	return a.dev && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1")
}

func (a *api) handleClaim(w http.ResponseWriter, r *http.Request) {
	if !a.sameOrigin(r) {
		writeErr(w, http.StatusForbidden, codeErr("forbidden"))
		return
	}
	c, err := r.Cookie(claimCookie)
	http.SetCookie(w, a.cookie(claimCookie, "", -time.Second))
	if err != nil {
		writeErr(w, http.StatusNotFound, ErrNotFound)
		return
	}
	outcome, cred, ok := a.s.TakeClaim(c.Value)
	if !ok {
		writeErr(w, http.StatusNotFound, ErrNotFound)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"outcome": outcome, "credential": cred})
}

func (a *api) handleDiscordUnlink(w http.ResponseWriter, r *http.Request, id string) {
	if err := a.s.UnlinkDiscord(r.Context(), id); err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *api) handleShopImage(w http.ResponseWriter, r *http.Request) {
	b, err := a.s.CustomImage(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	mime := http.DetectContentType(b)
	if !strings.HasPrefix(mime, "image/") {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable") // artwork never changes for an id
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(b)
}

func (a *api) handleDiscordPic(w http.ResponseWriter, r *http.Request, id string) {
	var b struct {
		On bool `json:"on"`
	}
	if !decode(w, r, &b) {
		return
	}
	if err := a.s.SetUseDiscordPic(r.Context(), id, b.On); err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---- helpers ---------------------------------------------------------------

func (a *api) fail(w http.ResponseWriter, err error) {
	code, ok := isCode(err)
	if !ok {
		a.log.Error("economy api", "err", err)
		writeErr(w, http.StatusInternalServerError, codeErr("internal"))
		return
	}
	status := http.StatusBadRequest
	switch err {
	case ErrUnauthorized:
		status = http.StatusUnauthorized
	case ErrNotFound:
		status = http.StatusNotFound
	case ErrDisabled, ErrFrozen:
		status = http.StatusForbidden
	case ErrPoor, ErrOwned, ErrNothingLeft:
		status = http.StatusConflict
	}
	writeJSON(w, status, map[string]string{"error": code})
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	b, err := io.ReadAll(r.Body)
	if err != nil || json.Unmarshal(b, v) != nil {
		writeErr(w, http.StatusBadRequest, ErrBadRequest)
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, e codeErr) {
	writeJSON(w, status, map[string]string{"error": e.Code()})
}

// ipBucket is a token bucket per IP.
type ipBucket struct {
	mu    sync.Mutex
	rate  float64
	burst float64
	m     map[string]*tb
}

type tb struct {
	tokens float64
	last   time.Time
}

func newIPBucket(rate, burst float64) *ipBucket {
	return &ipBucket{rate: rate, burst: burst, m: map[string]*tb{}}
}

func (b *ipBucket) get(ip string, now time.Time) *tb {
	if len(b.m) > 10000 {
		for k, v := range b.m {
			if now.Sub(v.last).Seconds()*b.rate >= b.burst {
				delete(b.m, k)
			}
		}
	}
	t := b.m[ip]
	if t == nil {
		t = &tb{tokens: b.burst, last: now}
		b.m[ip] = t
	}
	t.tokens = min(b.burst, t.tokens+now.Sub(t.last).Seconds()*b.rate)
	t.last = now
	return t
}

func (b *ipBucket) allow(ip string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	t := b.get(ip, time.Now())
	if t.tokens < 1 {
		return false
	}
	t.tokens--
	return true
}

func (b *ipBucket) exhausted(ip string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.get(ip, time.Now()).tokens < 1
}
