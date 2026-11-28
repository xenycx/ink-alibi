package admin

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"inkalibi/internal/economy"
	"inkalibi/internal/hub"
	"inkalibi/internal/store"
)

// Economy admin: settings, Discord app, profile lookup/grants/freeze, room
// grants (events) and a database backup download.

func (h *handler) econRoutes() {
	m := h.mux
	m.HandleFunc("GET /admin/api/economy", h.priv(h.econ(h.handleEconomy)))
	m.HandleFunc("POST /admin/api/economy", h.priv(h.econ(h.handleSetEconomy)))
	m.HandleFunc("POST /admin/api/economy/discord", h.priv(h.econ(h.handleEconomyDiscord)))
	m.HandleFunc("GET /admin/api/economy/backup", h.priv(h.econ(h.handleEconomyBackup)))
	m.HandleFunc("GET /admin/api/economy/profiles/{id}", h.priv(h.econ(h.handleEconProfile)))
	m.HandleFunc("POST /admin/api/economy/profiles/{id}/grant", h.priv(h.econ(h.handleEconGrant)))
	m.HandleFunc("POST /admin/api/economy/profiles/{id}/freeze", h.priv(h.econ(h.handleEconFreeze)))
	m.HandleFunc("POST /admin/api/rooms/{code}/grant", h.priv(h.econ(h.handleRoomGrant)))
	h.shopItemRoutes()
}

func (h *handler) econ(fn http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.opts.Economy == nil {
			writeErr(w, http.StatusNotFound, "economy_unavailable")
			return
		}
		fn(w, r)
	}
}

type econView struct {
	Stats   economy.Stats `json:"stats"`
	Discord struct {
		Ready    bool   `json:"ready"`
		FromEnv  bool   `json:"fromEnv"`
		ClientID string `json:"clientId"`
	} `json:"discord"`
}

func (h *handler) econView(r *http.Request) (econView, error) {
	var v econView
	st, err := h.opts.Economy.Stats(r.Context())
	if err != nil {
		return v, err
	}
	v.Stats = st
	v.Discord.Ready = h.opts.Economy.DiscordReady()
	v.Discord.FromEnv = economy.DiscordFromEnv()
	if !v.Discord.FromEnv {
		v.Discord.ClientID = h.store.Secrets().DiscordClientID
	}
	return v, nil
}

func (h *handler) handleEconomy(w http.ResponseWriter, r *http.Request) {
	v, err := h.econView(r)
	if err != nil {
		h.econErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (h *handler) handleSetEconomy(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled    *bool    `json:"enabled"`
		Multiplier *float64 `json:"multiplier"`
		DailyCap   *int     `json:"dailyCap"`
	}
	if !decode(w, r, &body, false) {
		return
	}
	if body.Multiplier != nil && (*body.Multiplier < 0.5 || *body.Multiplier > 5) {
		writeErr(w, http.StatusBadRequest, "bad_multiplier")
		return
	}
	if body.DailyCap != nil && (*body.DailyCap < 50 || *body.DailyCap > 100000) {
		writeErr(w, http.StatusBadRequest, "bad_cap")
		return
	}
	h.ops.SetEconomy(body.Enabled, body.Multiplier, body.DailyCap)
	h.handleEconomy(w, r)
}

func (h *handler) handleEconomyDiscord(w http.ResponseWriter, r *http.Request) {
	if economy.DiscordFromEnv() {
		writeErr(w, http.StatusConflict, "discord_from_env")
		return
	}
	var body struct {
		ClientID     string `json:"clientId"`
		ClientSecret string `json:"clientSecret"`
		Clear        bool   `json:"clear"`
	}
	if !decode(w, r, &body, false) {
		return
	}
	id, secret := strings.TrimSpace(body.ClientID), strings.TrimSpace(body.ClientSecret)
	if !body.Clear && (id == "" || len(id) > 32 || len(secret) > 128) {
		writeErr(w, http.StatusBadRequest, "bad_request")
		return
	}
	for _, c := range id {
		if c < '0' || c > '9' {
			writeErr(w, http.StatusBadRequest, "bad_client_id")
			return
		}
	}
	h.secretsMu.Lock()
	_, err := h.store.UpdateSecrets(func(s *store.Secrets) {
		if body.Clear {
			s.DiscordClientID, s.DiscordClientSecret = "", ""
			return
		}
		s.DiscordClientID = id
		if secret != "" { // empty keeps the saved secret
			s.DiscordClientSecret = secret
		}
	})
	h.secretsMu.Unlock()
	if err != nil {
		h.log.Error("admin: save discord app", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal")
		return
	}
	h.log.Info("admin: discord app updated", "clear", body.Clear)
	h.handleEconomy(w, r)
}

func (h *handler) handleEconomyBackup(w http.ResponseWriter, r *http.Request) {
	name := fmt.Sprintf("inkalibi-economy-%s.db", time.Now().UTC().Format("20060102-150405"))
	w.Header().Set("Content-Type", "application/vnd.sqlite3")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	if err := h.opts.Economy.Backup(r.Context(), w); err != nil {
		h.log.Error("admin: economy backup", "err", err)
	}
}

func (h *handler) handleEconProfile(w http.ResponseWriter, r *http.Request) {
	p, err := h.opts.Economy.AdminProfile(r.Context(), r.PathValue("id"))
	if err != nil {
		h.econErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

type grantBody struct {
	Ink  int    `json:"ink"`
	Nibs int    `json:"nibs"`
	Note string `json:"note"`
}

func (h *handler) handleEconGrant(w http.ResponseWriter, r *http.Request) {
	var body grantBody
	if !decode(w, r, &body, false) {
		return
	}
	id := strings.ToLower(r.PathValue("id"))
	if _, err := h.opts.Economy.Grant(r.Context(), id, body.Ink, body.Nibs, "admin: "+cleanText(body.Note)); err != nil {
		h.econErr(w, err)
		return
	}
	h.log.Info("admin: economy grant", "profile", id, "ink", body.Ink, "nibs", body.Nibs)
	h.handleEconProfile(w, r)
}

func (h *handler) handleEconFreeze(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Frozen bool `json:"frozen"`
	}
	if !decode(w, r, &body, false) {
		return
	}
	id := strings.ToLower(r.PathValue("id"))
	if err := h.opts.Economy.SetFrozen(r.Context(), id, body.Frozen); err != nil {
		h.econErr(w, err)
		return
	}
	h.log.Info("admin: economy freeze", "profile", id, "frozen", body.Frozen)
	h.handleEconProfile(w, r)
}

func (h *handler) handleRoomGrant(w http.ResponseWriter, r *http.Request) {
	code, ok := roomCode(r)
	if !ok {
		writeErr(w, http.StatusNotFound, "room_not_found")
		return
	}
	var body grantBody
	if !decode(w, r, &body, false) {
		return
	}
	if body.Ink < 0 || body.Nibs < 0 || body.Ink > 10000 || body.Nibs > 100 || (body.Ink == 0 && body.Nibs == 0) {
		writeErr(w, http.StatusBadRequest, "bad_request")
		return
	}
	ids, err := h.ops.RoomProfiles(code)
	if err != nil {
		h.writeHubErr(w, err)
		return
	}
	n := h.opts.Economy.GrantMany(r.Context(), ids, body.Ink, body.Nibs, "event "+code+": "+cleanText(body.Note))
	h.log.Info("admin: room grant", "room", code, "profiles", n, "ink", body.Ink, "nibs", body.Nibs)
	writeJSON(w, http.StatusOK, map[string]int{"granted": n})
}

func (h *handler) econErr(w http.ResponseWriter, err error) {
	var c interface{ Code() string }
	if errors.As(err, &c) {
		status := http.StatusBadRequest
		if errors.Is(err, economy.ErrNotFound) {
			status = http.StatusNotFound
		}
		writeErr(w, status, c.Code())
		return
	}
	if errors.Is(err, hub.ErrNoRoom) {
		writeErr(w, http.StatusNotFound, "room_not_found")
		return
	}
	h.log.Error("admin: economy", "err", err)
	writeErr(w, http.StatusInternalServerError, "internal")
}
