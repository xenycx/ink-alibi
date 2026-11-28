package admin

import (
	"errors"
	"net/http"
	"time"

	"inkalibi/internal/auth"
	"inkalibi/internal/hub"
	"inkalibi/internal/store"
)

// Event packs: admin prompt packs (AI-generated for a theme, reviewed and
// saved). See hub/packs.go.

const (
	packGenPerMinute = 4
	maxPackBody      = 256 << 10
)

func (h *handler) packRoutes() {
	h.packGen = newLimiter(packGenPerMinute, time.Minute)
	m := h.mux
	m.HandleFunc("GET /admin/api/packs", h.priv(h.handlePacks))
	m.HandleFunc("POST /admin/api/packs", h.priv(h.handleCreateEventPack))
	m.HandleFunc("POST /admin/api/packs/generate", h.priv(h.handleGeneratePack))
	m.HandleFunc("PUT /admin/api/packs/{id}", h.priv(h.handleUpdateEventPack))
	m.HandleFunc("DELETE /admin/api/packs/{id}", h.priv(h.handleDeleteEventPack))
}

// packBody is the editable part of a pack (POST, PUT; PUT may leave fields out).
type packBody struct {
	Name  *string          `json:"name"`
	Theme *string          `json:"theme"`
	EN    *store.PackWords `json:"en"`
	KA    *store.PackWords `json:"ka"`
}

func (b packBody) apply(p *store.EventPack) {
	if b.Name != nil {
		p.Name = *b.Name
	}
	if b.Theme != nil {
		p.Theme = *b.Theme
	}
	if b.EN != nil {
		p.EN = *b.EN
	}
	if b.KA != nil {
		p.KA = *b.KA
	}
}

// GET /admin/api/packs → {packs: EventPack[]}.
func (h *handler) handlePacks(w http.ResponseWriter, r *http.Request) {
	packs := h.ops.EventPacks()
	if packs == nil {
		packs = []store.EventPack{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"packs": packs})
}

// POST /admin/api/packs/generate {theme} → EventPackDraft (nothing is saved).
func (h *handler) handleGeneratePack(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Theme string `json:"theme"`
	}
	if !decode(w, r, &body, false) {
		return
	}
	if ok, retry := h.packGen.allow("*"); !ok {
		tooMany(w, retry)
		return
	}
	d, err := h.ops.GenerateEventPack(r.Context(), body.Theme)
	if err != nil {
		h.packErr(w, err)
		return
	}
	h.log.Info("event pack generated", "ip", auth.ClientIP(r), "en", len(d.EN.Words), "ka", len(d.KA.Words), "failed", d.Failed)
	writeJSON(w, http.StatusOK, d)
}

// POST /admin/api/packs {name, theme?, en, ka} → EventPack.
func (h *handler) handleCreateEventPack(w http.ResponseWriter, r *http.Request) {
	var body packBody
	if !decode(w, r, &body, false) {
		return
	}
	var p store.EventPack
	body.apply(&p)
	saved, err := h.ops.SaveEventPack(p)
	if err != nil {
		h.packErr(w, err)
		return
	}
	h.log.Info("event pack created", "ip", auth.ClientIP(r), "id", saved.ID)
	writeJSON(w, http.StatusOK, saved)
}

// PUT /admin/api/packs/{id} {name?, theme?, en?, ka?} → EventPack (rename = {name}).
func (h *handler) handleUpdateEventPack(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var p store.EventPack
	found := false
	for _, x := range h.ops.EventPacks() {
		if x.ID == id {
			p, found = x, true
			break
		}
	}
	if !found {
		writeErr(w, http.StatusNotFound, "not_found")
		return
	}
	var body packBody
	if !decode(w, r, &body, false) {
		return
	}
	body.apply(&p)
	saved, err := h.ops.SaveEventPack(p)
	if err != nil {
		h.packErr(w, err)
		return
	}
	h.log.Info("event pack changed", "ip", auth.ClientIP(r), "id", saved.ID)
	writeJSON(w, http.StatusOK, saved)
}

// DELETE /admin/api/packs/{id}.
func (h *handler) handleDeleteEventPack(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := h.ops.DeleteEventPack(id); err != nil {
		h.packErr(w, err)
		return
	}
	h.log.Info("event pack deleted", "ip", auth.ClientIP(r), "id", id)
	writeOK(w)
}

// packErr maps a *hub.PackError to its HTTP status.
func (h *handler) packErr(w http.ResponseWriter, err error) {
	var pe *hub.PackError
	if !errors.As(err, &pe) {
		h.log.Error("admin: event pack error", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal")
		return
	}
	status := http.StatusBadRequest
	switch pe.Code() {
	case hub.PackNotFound:
		status = http.StatusNotFound
	case hub.PackTooMany:
		status = http.StatusConflict
	case hub.PackAIOff:
		status = http.StatusServiceUnavailable
	case hub.PackRateLimited:
		status = http.StatusTooManyRequests
	case hub.PackAIFailed:
		status = http.StatusBadGateway
	case hub.PackStorageError:
		status = http.StatusInternalServerError
	}
	writeErr(w, status, pe.Code())
}
