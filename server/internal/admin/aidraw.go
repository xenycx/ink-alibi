package admin

import (
	"net/http"

	"inkalibi/internal/auth"
	"inkalibi/internal/hub"
)

// "Draw with AI": the admin has a Workers AI model draw on their own board
// in a room where they play with an admin session (see hub/aidraw.go).
//
//	GET  /admin/api/aidraw                     settings, defaults, models
//	POST /admin/api/aidraw                     {model, systemPrompt} ("" = default)
//	GET  /admin/api/rooms/{code}/aidraw        job status + admin players
//	POST /admin/api/rooms/{code}/aidraw        {player?, subject?, model?} start
//	POST /admin/api/rooms/{code}/aidraw/stop   stop

func (h *handler) aiDrawRoutes() {
	m := h.mux
	m.HandleFunc("GET /admin/api/aidraw", h.priv(h.aiDraw(h.handleAIDrawInfo)))
	m.HandleFunc("POST /admin/api/aidraw", h.priv(h.aiDraw(h.handleAIDrawSettings)))
	m.HandleFunc("GET /admin/api/rooms/{code}/aidraw", h.priv(h.aiDraw(h.handleAIDrawStatus)))
	m.HandleFunc("POST /admin/api/rooms/{code}/aidraw", h.priv(h.aiDraw(h.handleAIDrawStart)))
	m.HandleFunc("POST /admin/api/rooms/{code}/aidraw/stop", h.priv(h.aiDraw(h.handleAIDrawStop)))
}

func (h *handler) aiDrawOps() hub.AIDrawOps {
	ops, _ := h.ops.(hub.AIDrawOps)
	return ops
}

// aiDraw answers 503 when the hub has no Draw with AI support.
func (h *handler) aiDraw(fn http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.aiDrawOps() == nil {
			writeErr(w, http.StatusServiceUnavailable, "aidraw_unavailable")
			return
		}
		fn(w, r)
	}
}

func (h *handler) handleAIDrawInfo(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, h.aiDrawOps().AIDrawSettings())
}

func (h *handler) handleAIDrawSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Model        string `json:"model"`
		SystemPrompt string `json:"systemPrompt"`
	}
	if !decode(w, r, &body, false) {
		return
	}
	ops := h.aiDrawOps()
	if err := ops.SetAIDrawSettings(body.Model, body.SystemPrompt); err != nil {
		h.writeHubErr(w, err)
		return
	}
	h.log.Info("AI drawing settings changed", "ip", auth.ClientIP(r), "model", body.Model)
	writeJSON(w, http.StatusOK, ops.AIDrawSettings())
}

func (h *handler) handleAIDrawStatus(w http.ResponseWriter, r *http.Request) {
	code, ok := roomCode(r)
	if !ok {
		writeErr(w, http.StatusNotFound, "room_not_found")
		return
	}
	v, err := h.aiDrawOps().AIDrawStatus(code)
	if err != nil {
		h.writeHubErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (h *handler) handleAIDrawStart(w http.ResponseWriter, r *http.Request) {
	code, ok := roomCode(r)
	if !ok {
		writeErr(w, http.StatusNotFound, "room_not_found")
		return
	}
	var body hub.AIDrawRequest
	if !decode(w, r, &body, true) {
		return
	}
	v, err := h.aiDrawOps().AIDrawStart(code, body)
	if err != nil {
		h.writeHubErr(w, err)
		return
	}
	h.log.Info("admin started AI drawing", "ip", auth.ClientIP(r), "room", code, "player", v.Player)
	writeJSON(w, http.StatusOK, v)
}

func (h *handler) handleAIDrawStop(w http.ResponseWriter, r *http.Request) {
	code, ok := roomCode(r)
	if !ok {
		writeErr(w, http.StatusNotFound, "room_not_found")
		return
	}
	v, err := h.aiDrawOps().AIDrawStop(code)
	if err != nil {
		h.writeHubErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}
