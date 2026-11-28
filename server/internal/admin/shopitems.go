package admin

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"inkalibi/internal/economy"
	"inkalibi/internal/imagegen"
	"inkalibi/internal/store"
)

// Custom shop items: the admin writes a prompt, Cloudflare Workers AI draws
// the artwork (a draft kept in memory for half an hour), and the admin turns
// a draft into a shop item with a name, price and rarity.

const (
	draftTTL       = 30 * time.Minute
	maxDrafts      = 24
	genPerMinute   = 8
	maxUploadBytes = 4 << 20
)

type artDraft struct {
	img    []byte
	mime   string
	slot   string
	prompt string
	model  string
	exp    time.Time
}

type shopArt struct {
	once   sync.Once
	mu     sync.Mutex
	drafts map[string]artDraft
	gen    *limiter
	client *imagegen.Client
}

func (h *handler) art() *shopArt {
	a := &h.shopArt
	a.once.Do(func() {
		a.drafts = map[string]artDraft{}
		a.gen = newLimiter(genPerMinute, time.Minute)
		a.client = &imagegen.Client{HTTP: &http.Client{}, Creds: h.imageCreds}
	})
	return a
}

func (h *handler) imageCreds() imagegen.Creds {
	if c := imagegen.EnvCreds(); c.Ready() {
		return c
	}
	sec := h.store.Secrets()
	return imagegen.Creds{AccountID: sec.CFAccountID, Token: sec.CFAPIToken}
}

func (h *handler) shopItemRoutes() {
	m := h.mux
	m.HandleFunc("GET /admin/api/economy/items", h.priv(h.econ(h.handleShopItems)))
	m.HandleFunc("POST /admin/api/economy/items", h.priv(h.econ(h.handleCreateShopItem)))
	m.HandleFunc("POST /admin/api/economy/items/generate", h.priv(h.econ(h.handleGenerateArt)))
	m.HandleFunc("POST /admin/api/economy/items/upload", h.priv(h.econ(h.handleUploadArt)))
	m.HandleFunc("PUT /admin/api/economy/items/{id}", h.priv(h.econ(h.handleUpdateShopItem)))
	m.HandleFunc("DELETE /admin/api/economy/items/{id}", h.priv(h.econ(h.handleDeleteShopItem)))
	m.HandleFunc("POST /admin/api/economy/imagegen", h.priv(h.econ(h.handleImagegenCreds)))
	m.HandleFunc("GET /admin/api/economy/builtin", h.priv(h.econ(h.handleBuiltinItems)))
	m.HandleFunc("PUT /admin/api/economy/builtin/{id}", h.priv(h.econ(h.handleSetBuiltin)))
	m.HandleFunc("DELETE /admin/api/economy/builtin/{id}", h.priv(h.econ(h.handleResetBuiltin)))
}

type shopItemsView struct {
	Items    []economy.CustomItem `json:"items"`
	Slots    []string             `json:"slots"`
	Models   []imagegen.Model     `json:"models"`
	Imagegen struct {
		Ready     bool   `json:"ready"`
		FromEnv   bool   `json:"fromEnv"`
		AccountID string `json:"accountId"`
	} `json:"imagegen"`
}

func (h *handler) handleShopItems(w http.ResponseWriter, r *http.Request) {
	items, err := h.opts.Economy.CustomItems(r.Context())
	if err != nil {
		h.econErr(w, err)
		return
	}
	v := shopItemsView{Items: items, Slots: economy.CustomSlots, Models: imagegen.Models}
	env := imagegen.EnvCreds()
	v.Imagegen.FromEnv = env.Ready()
	v.Imagegen.Ready = h.imageCreds().Ready()
	if !v.Imagegen.FromEnv {
		v.Imagegen.AccountID = h.store.Secrets().CFAccountID
	}
	writeJSON(w, http.StatusOK, v)
}

// artPrompt wraps the admin's idea in the style each slot needs.
func artPrompt(slot, idea string) string {
	switch slot {
	case economy.SlotPaper:
		return "Seamless, subtle drawing-paper texture for a sketch canvas. Very light, pale pastel tones, low contrast, " +
			"soft and even across the whole image, nothing bold in the middle, no text, no letters. Theme: " + idea
	default: // badge
		return "One cute badge icon, centered, bold simple shapes, thick dark outline, flat bright colours, " +
			"plain white background, sticker style, no text, no letters. Subject: " + idea
	}
}

func (h *handler) putDraft(d artDraft) string {
	a := h.art()
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	tok := hex.EncodeToString(b)
	now := time.Now()
	d.exp = now.Add(draftTTL)
	a.mu.Lock()
	defer a.mu.Unlock()
	for k, v := range a.drafts {
		if now.After(v.exp) {
			delete(a.drafts, k)
		}
	}
	for len(a.drafts) >= maxDrafts {
		var oldest string
		for k, v := range a.drafts {
			if oldest == "" || v.exp.Before(a.drafts[oldest].exp) {
				oldest = k
			}
		}
		delete(a.drafts, oldest)
	}
	a.drafts[tok] = d
	return tok
}

func draftReply(w http.ResponseWriter, tok string, d artDraft) {
	writeJSON(w, http.StatusOK, map[string]string{
		"draft": tok,
		"image": "data:" + d.mime + ";base64," + base64.StdEncoding.EncodeToString(d.img),
	})
}

func (h *handler) handleGenerateArt(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Prompt string `json:"prompt"`
		Slot   string `json:"slot"`
		Model  string `json:"model"`
	}
	if !decode(w, r, &body, false) {
		return
	}
	a := h.art()
	if !a.client.Ready() {
		writeErr(w, http.StatusConflict, "imagegen_unavailable")
		return
	}
	if body.Slot != economy.SlotPaper && body.Slot != economy.SlotBadge {
		writeErr(w, http.StatusBadRequest, "bad_slot")
		return
	}
	idea := strings.TrimSpace(body.Prompt)
	if n := len([]rune(idea)); n < 3 || n > 400 {
		writeErr(w, http.StatusBadRequest, "bad_prompt")
		return
	}
	if body.Model == "" {
		body.Model = imagegen.Models[0].ID
	}
	if ok, _ := a.gen.allow("gen"); !ok {
		writeErr(w, http.StatusTooManyRequests, "rate_limited")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 100*time.Second)
	defer cancel()
	img, mime, err := a.client.Generate(ctx, body.Model, artPrompt(body.Slot, idea))
	if err != nil {
		switch {
		case errors.Is(err, imagegen.ErrBadModel):
			writeErr(w, http.StatusBadRequest, "bad_model")
		case errors.Is(err, imagegen.ErrBadPrompt):
			writeErr(w, http.StatusBadRequest, "bad_prompt")
		default:
			h.log.Warn("admin: image generation failed", "model", body.Model, "err", err)
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "imagegen_failed", "detail": err.Error()})
		}
		return
	}
	d := artDraft{img: img, mime: mime, slot: body.Slot, prompt: idea, model: body.Model}
	draftReply(w, h.putDraft(d), d)
}

// handleUploadArt takes a PNG/JPEG/WebP (raw body) as a draft instead of a generated one.
func (h *handler) handleUploadArt(w http.ResponseWriter, r *http.Request) {
	slot := r.URL.Query().Get("slot")
	if slot != economy.SlotPaper && slot != economy.SlotBadge {
		writeErr(w, http.StatusBadRequest, "bad_slot")
		return
	}
	b, ok := readBody(w, r, false)
	if !ok {
		return
	}
	mime := imagegen.Sniff(b)
	if mime == "" {
		writeErr(w, http.StatusBadRequest, "bad_image")
		return
	}
	d := artDraft{img: b, mime: mime, slot: slot, model: "upload"}
	draftReply(w, h.putDraft(d), d)
}

func (h *handler) handleCreateShopItem(w http.ResponseWriter, r *http.Request) {
	var body struct {
		economy.CustomInput
		Draft string `json:"draft"`
	}
	if !decode(w, r, &body, false) {
		return
	}
	a := h.art()
	a.mu.Lock()
	d, ok := a.drafts[body.Draft]
	if ok && time.Now().After(d.exp) {
		ok = false
	}
	a.mu.Unlock()
	if !ok {
		writeErr(w, http.StatusBadRequest, "draft_expired")
		return
	}
	in := body.CustomInput
	in.Slot, in.Prompt, in.Model = d.slot, d.prompt, d.model
	it, err := h.opts.Economy.CreateCustom(r.Context(), in, d.img)
	if err != nil {
		h.econErr(w, err)
		return
	}
	a.mu.Lock()
	delete(a.drafts, body.Draft)
	a.mu.Unlock()
	h.log.Info("admin: custom shop item created", "item", it.ID, "slot", it.Slot)
	writeJSON(w, http.StatusOK, it)
}

func (h *handler) handleUpdateShopItem(w http.ResponseWriter, r *http.Request) {
	var in economy.CustomInput
	if !decode(w, r, &in, false) {
		return
	}
	it, err := h.opts.Economy.UpdateCustom(r.Context(), r.PathValue("id"), in)
	if err != nil {
		h.econErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, it)
}

func (h *handler) handleDeleteShopItem(w http.ResponseWriter, r *http.Request) {
	if err := h.opts.Economy.DeleteCustom(r.Context(), r.PathValue("id")); err != nil {
		h.econErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (h *handler) handleImagegenCreds(w http.ResponseWriter, r *http.Request) {
	if imagegen.EnvCreds().Ready() {
		writeErr(w, http.StatusConflict, "imagegen_from_env")
		return
	}
	var body struct {
		AccountID string `json:"accountId"`
		Token     string `json:"token"`
		Clear     bool   `json:"clear"`
	}
	if !decode(w, r, &body, false) {
		return
	}
	acct, tok := strings.TrimSpace(body.AccountID), strings.TrimSpace(body.Token)
	if !body.Clear {
		if len(acct) != 32 || len(tok) > 200 {
			writeErr(w, http.StatusBadRequest, "bad_account")
			return
		}
		if _, err := hex.DecodeString(acct); err != nil {
			writeErr(w, http.StatusBadRequest, "bad_account")
			return
		}
	}
	h.secretsMu.Lock()
	_, err := h.store.UpdateSecrets(func(s *store.Secrets) {
		if body.Clear {
			s.CFAccountID, s.CFAPIToken = "", ""
			return
		}
		s.CFAccountID = strings.ToLower(acct)
		if tok != "" { // empty keeps the saved token
			s.CFAPIToken = tok
		}
	})
	h.secretsMu.Unlock()
	if err != nil {
		h.log.Error("admin: save cloudflare credentials", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal")
		return
	}
	h.log.Info("admin: cloudflare credentials updated", "clear", body.Clear)
	h.handleShopItems(w, r)
}

// Built-in items: reprice, re-rarity or retire the shipped catalog.

func (h *handler) handleBuiltinItems(w http.ResponseWriter, r *http.Request) {
	items, err := h.opts.Economy.BuiltinItems(r.Context())
	if err != nil {
		h.econErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *handler) handleSetBuiltin(w http.ResponseWriter, r *http.Request) {
	var o economy.Override
	if !decode(w, r, &o, false) {
		return
	}
	it, err := h.opts.Economy.SetOverride(r.Context(), r.PathValue("id"), o)
	if err != nil {
		h.econErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, it)
}

func (h *handler) handleResetBuiltin(w http.ResponseWriter, r *http.Request) {
	it, err := h.opts.Economy.ResetOverride(r.Context(), r.PathValue("id"))
	if err != nil {
		h.econErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, it)
}
