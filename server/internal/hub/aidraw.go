package hub

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"inkalibi/internal/aidraw"
	"inkalibi/internal/game"
	"inkalibi/internal/imagegen"
	"inkalibi/internal/proto"
	"inkalibi/internal/store"
)

// "Draw with AI": the admin, playing in a room with an admin session, has a
// Workers AI text model sketch the subject on their own board. The model's
// strokes are humanised (aidraw.Humanize) and injected one frame at a time
// through handleStroke as that player, so they are validated, relayed,
// logged and replayed exactly like strokes from the player's own client.
// Only legacy ops (BEGIN / POINTS / END) are used.

// AIDraw job states.
const (
	aiDrawIdle     = "idle"
	aiDrawThinking = "thinking" // waiting for the model
	aiDrawDrawing  = "drawing"
	aiDrawDone     = "done"
	aiDrawStopped  = "stopped"
	aiDrawError    = "error"
)

// Error codes specific to Draw with AI (ActionError codes).
const (
	ErrAIDrawUnavailable = "aidraw_unavailable" // no Cloudflare credentials
	ErrAIDrawBadModel    = "bad_model"
	ErrAIDrawTooLate     = "too_late" // not enough time left in the turn
)

const (
	aiDrawMaxBudget  = 75 * time.Second // longest drawing
	aiDrawMinBudget  = 4 * time.Second
	aiDrawSafety     = 1500 * time.Millisecond // finish before the deadline
	aiDrawThinkGuess = 8 * time.Second         // typical model latency, for the budget hint
	aiDrawStubDelay  = 1500 * time.Millisecond
)

// aiDrawState is the room's Draw with AI job (room goroutine only).
type aiDrawState struct {
	job     int // id of the current job; stale events are ignored
	status  string
	player  string
	subject string
	model   string
	err     string
	round   int
	sent    int
	planned int
	open    bool // an injected stroke is open
	ctx     context.Context
	cancel  context.CancelFunc
}

// AIDrawOps is the admin console's Draw with AI API (implemented by *Hub).
type AIDrawOps interface {
	AIDrawSettings() AIDrawInfo
	SetAIDrawSettings(model, systemPrompt string) error
	AIDrawStatus(code string) (AIDrawView, error)
	AIDrawStart(code string, req AIDrawRequest) (AIDrawView, error)
	AIDrawStop(code string) (AIDrawView, error)
}

var _ AIDrawOps = (*Hub)(nil)

// AIDrawInfo is GET /admin/api/aidraw.
type AIDrawInfo struct {
	Model         string         `json:"model"`        // "" = default
	SystemPrompt  string         `json:"systemPrompt"` // "" = default
	DefaultModel  string         `json:"defaultModel"`
	DefaultPrompt string         `json:"defaultPrompt"`
	Models        []aidraw.Model `json:"models"`
	Ready         bool           `json:"ready"` // credentials (or the stub) available
	Stub          bool           `json:"stub"`
}

// AIDrawRequest is POST /admin/api/rooms/{code}/aidraw.
type AIDrawRequest struct {
	Player  string `json:"player,omitempty"`  // "" = the only admin player in the room
	Subject string `json:"subject,omitempty"` // "" = the player's own word
	Model   string `json:"model,omitempty"`   // "" = the saved model
}

// AIDrawCandidate is a player connected with an admin session.
type AIDrawCandidate struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Slot     int    `json:"slot"`
	Prompt   string `json:"prompt"` // what "my word" would draw
	Impostor bool   `json:"impostor"`
	CanDraw  bool   `json:"canDraw"`
}

// AIDrawView is the room's Draw with AI status.
type AIDrawView struct {
	Status     string            `json:"status"`
	Player     string            `json:"player,omitempty"`
	Subject    string            `json:"subject,omitempty"`
	Model      string            `json:"model,omitempty"`
	Error      string            `json:"error,omitempty"`
	Progress   float64           `json:"progress"` // 0..1 of the planned frames sent
	Phase      game.Phase        `json:"phase"`
	Candidates []AIDrawCandidate `json:"candidates"`
}

// ---- settings --------------------------------------------------------------

// cfCreds returns the Workers AI credentials: environment first, then the
// admin console secrets (shared with shop item artwork).
func (h *Hub) cfCreds() imagegen.Creds {
	if c := imagegen.EnvCreds(); c.Ready() {
		return c
	}
	if h.cfg.Store == nil {
		return imagegen.Creds{}
	}
	sec := h.cfg.Store.Secrets()
	return imagegen.Creds{AccountID: sec.CFAccountID, Token: sec.CFAPIToken}
}

// aiDrawGen returns the generator and whether it can be used now.
func (h *Hub) aiDrawGen() (aidraw.Generator, bool) {
	if h.cfg.AIDraw != nil {
		return h.cfg.AIDraw, true
	}
	if aidraw.StubFromEnv() {
		return aidraw.Stub{Delay: aiDrawStubDelay}, true
	}
	c := &aidraw.Client{Creds: h.cfCreds}
	return c, c.Ready()
}

// AIDrawSettings implements AIDrawOps.
func (h *Hub) AIDrawSettings() AIDrawInfo {
	s := h.config().AIDraw
	_, ready := h.aiDrawGen()
	return AIDrawInfo{
		Model: s.Model, SystemPrompt: s.SystemPrompt,
		DefaultModel: aidraw.DefaultModel, DefaultPrompt: aidraw.DefaultSystemPrompt,
		Models: aidraw.Models, Ready: ready, Stub: h.cfg.AIDraw == nil && aidraw.StubFromEnv(),
	}
}

// SetAIDrawSettings implements AIDrawOps. Empty values restore the defaults.
func (h *Hub) SetAIDrawSettings(model, systemPrompt string) error {
	model = strings.TrimSpace(model)
	if model != "" && !aidraw.ValidModel(model) {
		return badAction(ErrAIDrawBadModel)
	}
	systemPrompt = strings.TrimSpace(systemPrompt)
	if utf8.RuneCountInString(systemPrompt) > aidraw.MaxSystemPromptRunes || !utf8.ValidString(systemPrompt) {
		return badAction(proto.ErrBadRequest)
	}
	if model == aidraw.DefaultModel {
		model = ""
	}
	if systemPrompt == strings.TrimSpace(aidraw.DefaultSystemPrompt) {
		systemPrompt = ""
	}
	h.updateConfig(func(c *store.Config) { c.AIDraw = store.AIDraw{Model: model, SystemPrompt: systemPrompt} })
	return nil
}

// ---- room API --------------------------------------------------------------

func (h *Hub) aiDrawCall(code string, fn func(r *room, now time.Time) error) (AIDrawView, error) {
	code, ok := normalizeCode(code)
	if !ok {
		return AIDrawView{}, ErrNoRoom
	}
	r := h.lookup(code)
	if r == nil {
		return AIDrawView{}, ErrNoRoom
	}
	var v AIDrawView
	err := r.call(func(r *room, now time.Time) error {
		if err := fn(r, now); err != nil {
			return err
		}
		v = r.aiDrawView(now)
		return nil
	})
	return v, err
}

// AIDrawStatus implements AIDrawOps.
func (h *Hub) AIDrawStatus(code string) (AIDrawView, error) {
	return h.aiDrawCall(code, func(*room, time.Time) error { return nil })
}

// AIDrawStop implements AIDrawOps.
func (h *Hub) AIDrawStop(code string) (AIDrawView, error) {
	return h.aiDrawCall(code, func(r *room, now time.Time) error {
		if s := r.aidraw.status; s == aiDrawThinking || s == aiDrawDrawing {
			r.aiDrawFinish(aiDrawStopped, "", now)
		}
		return nil
	})
}

// AIDrawStart implements AIDrawOps.
func (h *Hub) AIDrawStart(code string, req AIDrawRequest) (AIDrawView, error) {
	gen, ready := h.aiDrawGen()
	if !ready {
		return AIDrawView{}, badAction(ErrAIDrawUnavailable)
	}
	s := h.config().AIDraw
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = s.Model
	}
	if model == "" {
		model = aidraw.DefaultModel
	}
	if !aidraw.ValidModel(model) {
		return AIDrawView{}, badAction(ErrAIDrawBadModel)
	}
	subject := ""
	if strings.TrimSpace(req.Subject) != "" {
		var ok bool
		if subject, ok = cleanText(req.Subject, aidraw.MaxSubjectRunes); !ok {
			return AIDrawView{}, badAction(proto.ErrBadRequest)
		}
	}
	return h.aiDrawCall(code, func(r *room, now time.Time) error {
		return r.aiDrawStart(gen, req.Player, subject, model, s.SystemPrompt, now)
	})
}

// ---- room goroutine --------------------------------------------------------

// aiDrawCandidates are the connected game players with an admin session.
func (r *room) aiDrawCandidates(now time.Time) []AIDrawCandidate {
	out := []AIDrawCandidate{}
	for _, p := range r.sortedPlayers() {
		if p.client == nil || !p.client.admin {
			continue
		}
		c := AIDrawCandidate{ID: p.id, Name: p.name, Slot: p.slot}
		if r.g != nil && r.g.HasPlayer(p.id) {
			c.Prompt, c.Impostor = r.aiDrawSubject(p)
			c.CanDraw = r.g.CanDraw(p.id, now)
		}
		out = append(out, c)
	}
	return out
}

// aiDrawSubject is what "my word" means for p: the prompt (or the twin's
// prompt); an impostor, who has no word, gets the category to bluff with.
func (r *room) aiDrawSubject(p *player) (subject string, impostor bool) {
	var v game.RoomView
	r.g.Fill(&v, p.id)
	if v.Me.Prompt != "" {
		return v.Me.Prompt, false
	}
	if v.Me.Category != "" {
		return "something vague that could fit the category \"" + v.Me.Category + "\"", true
	}
	return "", v.Me.Role == game.RoleImpostor
}

func (r *room) aiDrawView(now time.Time) AIDrawView {
	st := &r.aidraw
	v := AIDrawView{
		Status: st.status, Player: st.player, Subject: st.subject, Model: st.model, Error: st.err,
		Phase: game.PhaseLobby, Candidates: r.aiDrawCandidates(now),
	}
	if v.Status == "" {
		v.Status = aiDrawIdle
	}
	if st.planned > 0 {
		v.Progress = float64(st.sent) / float64(st.planned)
	}
	if r.g != nil {
		v.Phase = r.g.Phase()
	}
	return v
}

// postFn posts fn to the room without waiting for it (callReq with a buffered
// reply nobody reads). It reports false once the room is gone.
func (r *room) postFn(fn func(r *room, now time.Time)) bool {
	return r.post(&callReq{fn: func(r *room, now time.Time) error { fn(r, now); return nil }, reply: make(chan error, 1)})
}

func (r *room) aiDrawStart(gen aidraw.Generator, playerID, subject, model, system string, now time.Time) error {
	if r.g == nil || r.g.Phase() != game.PhaseDrawing {
		return badAction(proto.ErrBadPhase)
	}
	var p *player
	if playerID != "" {
		p = r.players[playerID]
	} else if cs := r.aiDrawCandidates(now); len(cs) == 1 {
		p = r.players[cs[0].ID]
	} else if len(cs) == 0 {
		return badAction(proto.ErrNotAdmin)
	}
	if p == nil || !r.g.HasPlayer(p.id) {
		return badAction(proto.ErrBadTarget)
	}
	// Only a player connected with a valid admin session can be drawn for.
	if p.client == nil || !p.client.admin {
		return badAction(proto.ErrNotAdmin)
	}
	if !r.g.CanDraw(p.id, now) {
		return badAction(proto.ErrBadPhase)
	}
	if subject == "" {
		subject, _ = r.aiDrawSubject(p)
		if subject == "" {
			return badAction(proto.ErrBadRequest)
		}
	}
	left := r.g.Deadline().Sub(now) - aiDrawSafety
	if left < aiDrawMinBudget {
		return badAction(ErrAIDrawTooLate)
	}
	if s := r.aidraw.status; s == aiDrawThinking || s == aiDrawDrawing {
		r.aiDrawFinish(aiDrawStopped, "", now)
	}

	ctx, cancel := context.WithCancel(r.ctx)
	st := &r.aidraw
	st.job++
	job := st.job
	*st = aiDrawState{
		job: job, status: aiDrawThinking, player: p.id, subject: subject, model: model,
		round: r.seenRound, ctx: ctx, cancel: cancel,
	}
	r.log.Info("admin AI drawing", "player", p.id, "model", model)

	hint := min(aiDrawMaxBudget, max(aiDrawMinBudget, left-aiDrawThinkGuess))
	req := aidraw.Request{Model: model, System: system, Subject: subject, Budget: hint, Lang: r.settings.Lang}
	go func() {
		var strokes []aidraw.Stroke
		var err error
		func() {
			defer func() {
				if p := recover(); p != nil {
					err = fmt.Errorf("aidraw panic: %v", p)
				}
			}()
			strokes, err = gen.Draw(ctx, req)
		}()
		r.postFn(func(r *room, now time.Time) { r.aiDrawReady(job, strokes, err, now) })
	}()
	return nil
}

// aiDrawReady starts pacing the strokes once the model answered.
func (r *room) aiDrawReady(job int, strokes []aidraw.Stroke, err error, now time.Time) {
	st := &r.aidraw
	if job != st.job || st.status != aiDrawThinking {
		return
	}
	if err != nil {
		r.log.Warn("AI drawing failed", "err", err)
		msg := "The model didn't return a usable drawing."
		if errors.Is(err, aidraw.ErrUnavailable) {
			msg = "No Cloudflare credentials."
		} else if !errors.Is(err, aidraw.ErrBadOutput) {
			msg = truncRunes(err.Error(), 200)
		}
		r.aiDrawFinish(aiDrawError, msg, now)
		return
	}
	p := r.players[st.player]
	if p == nil || r.g == nil || r.seenRound != st.round || !r.g.CanDraw(p.id, now) {
		r.aiDrawFinish(aiDrawError, "The turn ended before the model answered.", now)
		return
	}
	budget := min(aiDrawMaxBudget, r.g.Deadline().Sub(now)-aiDrawSafety)
	plan := aidraw.Humanize(strokes, budget, r.rng)
	if len(plan) == 0 {
		r.aiDrawFinish(aiDrawError, "Not enough time left to draw.", now)
		return
	}
	st.status, st.planned, st.sent = aiDrawDrawing, len(plan), 0
	go r.aiDrawPace(st.ctx, job, plan)
}

// aiDrawPace sends plan's frames to the room at their times.
func (r *room) aiDrawPace(ctx context.Context, job int, plan []aidraw.Action) {
	start := time.Now()
	t := time.NewTimer(time.Hour)
	defer t.Stop()
	for i, a := range plan {
		if d := time.Until(start.Add(a.At)); d > 0 {
			t.Reset(d)
			select {
			case <-t.C:
			case <-ctx.Done():
				return
			}
		} else if ctx.Err() != nil {
			return
		}
		f, last := a.Frame, i == len(plan)-1
		if !r.postFn(func(r *room, now time.Time) { r.aiDrawFrame(job, f, last, now) }) {
			return
		}
	}
}

// aiDrawFrame injects one paced frame.
func (r *room) aiDrawFrame(job int, f proto.Frame, last bool, now time.Time) {
	st := &r.aidraw
	if job != st.job || st.status != aiDrawDrawing {
		return
	}
	p := r.players[st.player]
	if p == nil || p.client == nil || !p.client.admin || r.g == nil {
		r.aiDrawFinish(aiDrawStopped, "The player left.", now)
		return
	}
	if f.Op != proto.OpEnd && (r.seenRound != st.round || !r.g.CanDraw(p.id, now)) {
		r.aiDrawFinish(aiDrawDone, "The turn ended.", now)
		return
	}
	r.aiDrawInject(p, f, now)
	st.sent++
	if last {
		r.aiDrawFinish(aiDrawDone, "", now)
	}
}

// aiDrawInject runs f through handleStroke as p (validation, relay to the
// others, round log) and mirrors it to p's own socket, whose board does not
// draw it locally.
func (r *room) aiDrawInject(p *player, f proto.Frame, now time.Time) {
	c := p.client
	if c == nil {
		return
	}
	wasOpen, before := p.open, p.points
	if p.strokeRound != r.seenRound {
		wasOpen, before = false, 0
	}
	r.lastActive = now
	r.handleStroke(c, f, now)
	ok := false
	switch f.Op {
	case proto.OpBegin:
		ok = p.open
	case proto.OpPoints:
		if n := p.points - before; n > 0 {
			ok = true
			f.Points = f.Points[:min(n, len(f.Points))]
		}
	case proto.OpEnd:
		ok = wasOpen
	}
	r.aidraw.open = p.open
	if !ok {
		return
	}
	canvas := r.g.Canvas(p.id)
	if canvas < 0 || canvas > 255 {
		return
	}
	if frame, err := proto.EncodeRelay(f, byte(canvas), byte(p.slot)); err == nil {
		c.sendBinary(frame)
	}
}

// aiDrawFinish ends the job, closing an open stroke so no board keeps a
// dangling one.
func (r *room) aiDrawFinish(status, msg string, now time.Time) {
	st := &r.aidraw
	if st.cancel != nil {
		st.cancel()
		st.cancel = nil
	}
	if st.open {
		if p := r.players[st.player]; p != nil && p.client != nil && r.g != nil {
			r.aiDrawInject(p, proto.Frame{Op: proto.OpEnd}, now)
		}
		st.open = false
	}
	st.status, st.err = status, msg
}
