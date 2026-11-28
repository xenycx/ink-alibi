package admin

import (
	"net/http"

	"inkalibi/internal/auth"
	"inkalibi/internal/hub"
)

// Test bots: server-side bots that play and draw with AI (see hub/testbots.go).
//
//	POST   /admin/api/testlobby            {bots, lang} → {code, bots}
//	GET    /admin/api/rooms/{code}/bots    → {bots}
//	POST   /admin/api/rooms/{code}/bots    {n} → {bots}
//	DELETE /admin/api/rooms/{code}/bots    → {bots: 0}

func (h *handler) testBotRoutes() {
	m := h.mux
	m.HandleFunc("POST /admin/api/testlobby", h.priv(h.testBots(h.handleTestLobby)))
	m.HandleFunc("GET /admin/api/rooms/{code}/bots", h.priv(h.testBots(h.handleBotsGet)))
	m.HandleFunc("POST /admin/api/rooms/{code}/bots", h.priv(h.testBots(h.handleBotsAdd)))
	m.HandleFunc("DELETE /admin/api/rooms/{code}/bots", h.priv(h.testBots(h.handleBotsRemove)))
}

func (h *handler) testBotOps() hub.TestBotOps {
	ops, _ := h.ops.(hub.TestBotOps)
	return ops
}

func (h *handler) testBots(fn http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.testBotOps() == nil {
			writeErr(w, http.StatusServiceUnavailable, hub.ErrTestBotsUnavailable)
			return
		}
		fn(w, r)
	}
}

func botCount(n int) int {
	if n <= 0 {
		return 4
	}
	return min(n, hub.MaxTestBots)
}

func (h *handler) handleTestLobby(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Bots int    `json:"bots"`
		Lang string `json:"lang"`
	}
	if !decode(w, r, &body, true) {
		return
	}
	ops := h.testBotOps()
	code, err := ops.CreateTestLobby(botCount(body.Bots), body.Lang)
	if err != nil && code == "" {
		h.writeHubErr(w, err)
		return
	}
	h.log.Info("admin created test lobby", "ip", auth.ClientIP(r), "room", code, "bots", body.Bots)
	writeJSON(w, http.StatusOK, map[string]any{"code": code, "bots": ops.TestBots(code)})
}

func (h *handler) handleBotsGet(w http.ResponseWriter, r *http.Request) {
	code, ok := roomCode(r)
	if !ok {
		writeErr(w, http.StatusNotFound, "room_not_found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"bots": h.testBotOps().TestBots(code)})
}

func (h *handler) handleBotsAdd(w http.ResponseWriter, r *http.Request) {
	code, ok := roomCode(r)
	if !ok {
		writeErr(w, http.StatusNotFound, "room_not_found")
		return
	}
	var body struct {
		N int `json:"n"`
	}
	if !decode(w, r, &body, true) {
		return
	}
	n, err := h.testBotOps().AddTestBots(code, botCount(body.N))
	if err != nil {
		h.writeHubErr(w, err)
		return
	}
	h.log.Info("admin added test bots", "ip", auth.ClientIP(r), "room", code, "bots", n)
	writeJSON(w, http.StatusOK, map[string]int{"bots": n})
}

func (h *handler) handleBotsRemove(w http.ResponseWriter, r *http.Request) {
	code, ok := roomCode(r)
	if !ok {
		writeErr(w, http.StatusNotFound, "room_not_found")
		return
	}
	h.testBotOps().RemoveTestBots(code)
	writeJSON(w, http.StatusOK, map[string]int{"bots": 0})
}
