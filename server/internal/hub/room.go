package hub

import (
	"context"
	"log/slog"
	"math/rand/v2"
	"runtime/debug"
	"sort"
	"sync/atomic"
	"time"

	"inkalibi/internal/game"
	"inkalibi/internal/prompts"
	"inkalibi/internal/proto"
)

const (
	inboxSize       = 1024
	drainPerLoop    = 64 // extra events handled per iteration before one coalesced flush
	gameGrace       = 90 * time.Second
	lobbyGrace      = 20 * time.Second
	emptyRoomTTL    = 5 * time.Minute
	adminRoomIdle   = 30 * time.Minute
	maxChatLog      = 200
	minTimerWait    = 5 * time.Millisecond
	summaryInterval = time.Second
	callTimeout     = 5 * time.Second
)

// Room events (sent through room.in).
type (
	joinKind int

	joinReq struct {
		kind   joinKind
		c      *client
		name   string      // cleaned (create/join)
		avatar string      // valid seed or "" (create/join)
		prof   *profile    // economy profile or nil (create/join)
		token  string      // resume
		reply  chan string // "" = ok, else error code
	}
	msgEv struct {
		c *client
		m proto.ClientMsg
	}
	strokeEv struct {
		c *client
		f proto.Frame
	}
	discEv  struct{ c *client }
	nudgeEv struct{} // hub-level change (config, announcement): re-send state
	callReq struct {
		fn    func(r *room, now time.Time) error
		reply chan error
	}
)

const (
	joinCreate joinKind = iota
	joinJoin
	joinResume
	joinObserve
)

type player struct {
	id, name, token, ip string
	avatar              string // DiceBear seed, default = id
	slot                int
	client              *client // nil while disconnected
	spectator           bool
	muted               bool
	joinedAt            time.Time
	graceUntil          time.Time // zero while connected
	chatRL              *bucket
	resumeRL            *bucket // resumes (each queues a snapshot)
	replayRL            *bucket // replay requests (each answer can be MiBs)

	// Stroke state for strokeRound.
	strokeRound int
	points      int
	fills       int
	open        bool
	pressure    bool // the open stroke was begun with FlagPressure (expects POINTS2)

	// Economy.
	prof         *profile    // nil = guest
	reactRL      *bucket     // sticker reactions
	translateRL  *bucket     // chat translations
	matchStrokes int         // strokes begun this match
	roundStrokes map[int]int // strokes begun per round this match
	rewards      [][]byte    // reward messages of this gameover (re-sent on resume)
}

// room is the actor owning one game room. Every field below the channels is
// owned by the run goroutine; other goroutines only use post/call and the
// atomically published summary.
type room struct {
	h         *Hub
	code      string
	log       *slog.Logger
	in        chan any
	done      chan struct{}
	ctx       context.Context // cancelled when the room exits (aborts AI calls)
	cancel    context.CancelFunc
	createdAt time.Time
	summary   atomic.Pointer[RoomSummary]

	creatorIP   string // set once by createRoom; read under h.mu
	adminHosted bool
	locked      bool
	everJoined  bool
	closed      bool // exit the loop after this iteration

	settings game.Settings
	g        *game.Game
	rng      *rand.Rand

	players   map[string]*player // by id
	tokens    map[string]*player
	members   map[*client]*player // connected players
	observers map[*client]struct{}
	slots     [maxPlayersPerRoom]bool
	hostID    string

	chatSeq int64
	chat    []ChatEntry

	strokes    *strokeStore
	seenRound  int
	seenPhase  game.Phase
	roundStart time.Time

	matchStart    time.Time
	matchNames    map[string]string
	matchAvatars  map[string]string // avatars of the match players (departed players keep theirs)
	matchProfiles map[string]string // player id -> economy profile id of the match players

	// visibility (see visibility.go)
	heldFrom    int       // first round-log entry not yet released to held players
	lastRelease time.Time // last release of held strokes

	stamps      map[string]map[string]string // gameover: voter -> kind -> target
	stampsUntil time.Time                    // zero = stamp vote closed

	ai    roomAI
	match matchAI // per-match AI state: clues, judge, recap
	words roomWords
	// translating: chat translations in flight by cache key, with who waits for them
	translating map[string][]translateWaiter

	dirty         bool
	lastActive    time.Time
	emptySince    time.Time
	lastPublished time.Time

	catLang string
	catVer  uint64 // lib.Version() of cats
	cats    []game.CategoryInfo

	// deck is reused across games while deckKey (its inputs) is unchanged.
	deck    *prompts.Deck
	deckKey string

	// aidraw is the admin's "Draw with AI" job (aidraw.go).
	aidraw aiDrawState
}

func newRoom(h *Hub, code string, adminHosted, locked bool, settings game.Settings, now time.Time) *room {
	ctx, cancel := context.WithCancel(context.Background())
	r := &room{
		h:           h,
		code:        code,
		log:         h.log.With("room", code),
		in:          make(chan any, inboxSize),
		done:        make(chan struct{}),
		ctx:         ctx,
		cancel:      cancel,
		createdAt:   now,
		adminHosted: adminHosted,
		locked:      locked,
		settings:    withSlices(settings),
		rng:         rand.New(rand.NewPCG(uint64(randUint32())<<32|uint64(randUint32()), uint64(randUint32())<<32|uint64(randUint32()))),
		players:     make(map[string]*player),
		tokens:      make(map[string]*player),
		members:     make(map[*client]*player),
		observers:   make(map[*client]struct{}),
		strokes:     newStrokeStore(maxRoundLogBytes, maxRoomLogBytes),
		seenPhase:   game.PhaseLobby,
		ai:          roomAI{status: aiIdle},
		lastActive:  now,
		emptySince:  now,
	}
	r.strokes.budget, r.strokes.budgetCap = &h.strokeBytes, int64(h.cfg.StrokeBudget)
	r.publishSummary(now)
	return r
}

// post delivers ev to the room, blocking while the inbox is full. It returns
// false once the room is gone.
func (r *room) post(ev any) bool {
	select {
	case r.in <- ev:
		return true
	case <-r.done:
		return false
	}
}

// call runs fn inside the room goroutine and waits for its result.
func (r *room) call(fn func(r *room, now time.Time) error) error {
	req := &callReq{fn: fn, reply: make(chan error, 1)}
	t := time.NewTimer(callTimeout)
	defer t.Stop()
	select {
	case r.in <- req:
	case <-r.done:
		return ErrNoRoom
	case <-t.C:
		return errTimeout
	}
	select {
	case err := <-req.reply:
		return err
	case <-r.done:
		select {
		case err := <-req.reply:
			return err
		default:
			return ErrNoRoom
		}
	case <-t.C:
		return errTimeout
	}
}

func (r *room) run() {
	defer r.exit()
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for !r.closed {
		r.resetTimer(timer, time.Now())
		select {
		case ev := <-r.in:
			r.handle(ev)
		drain:
			for i := 0; i < drainPerLoop && !r.closed; i++ {
				select {
				case ev := <-r.in:
					r.handle(ev)
				default:
					break drain
				}
			}
		case <-timer.C:
		case <-r.h.quit:
			// Server shutdown: the hub already sent bye{restart} to every socket.
			return
		}
		if r.closed {
			return
		}
		now := time.Now()
		r.tick(now)
		if r.closed {
			return
		}
		flushed := r.flush(now)
		if flushed || now.Sub(r.lastPublished) >= summaryInterval {
			r.publishSummary(now)
		}
	}
}

// exit runs when the goroutine ends for any reason, including a panic.
func (r *room) exit() {
	if p := recover(); p != nil {
		r.log.Error("room goroutine panicked; closing room", "panic", p, "stack", string(debug.Stack()))
		func() {
			defer func() { _ = recover() }()
			r.byeAll(proto.ByeClosedMsg)
		}()
	}
	r.h.removeRoom(r)
	r.strokes.reset() // return the room's share of the stroke budget
	r.cancel()
	close(r.done)
	r.log.Debug("room closed")
}

func (r *room) handle(ev any) {
	now := time.Now()
	r.advance(now)
	switch e := ev.(type) {
	case *joinReq:
		r.lastActive = now
		e.reply <- r.handleJoin(e, now)
	case msgEv:
		r.handleMsg(e.c, e.m, now)
	case strokeEv:
		r.lastActive = now
		r.handleStroke(e.c, e.f, now)
	case discEv:
		r.handleDisconnect(e.c, now)
	case *callReq:
		e.reply <- e.fn(r, now)
	case aiResult:
		r.handleAIResult(e, now)
	case clueResult:
		r.handleClueResult(e, now)
	case judgeResult:
		r.handleJudgeResult(e, now)
	case recapResult:
		r.handleRecapResult(e, now)
	case aiWordsResult:
		r.handleAIWordsResult(e, now)
	case translateResult:
		r.handleTranslateResult(e, now)
	case nudgeEv:
		r.dirty = true
	}
	if r.g != nil {
		r.observeGame(now)
	}
}

// advance runs due game transitions.
func (r *room) advance(now time.Time) {
	if r.g == nil {
		return
	}
	if r.g.Advance(now) {
		r.dirty = true
	}
	r.observeGame(now)
}

func (r *room) tick(now time.Time) {
	r.advance(now)
	for _, p := range r.sortedPlayers() {
		if !p.graceUntil.IsZero() && !now.Before(p.graceUntil) {
			r.removePlayer(p, now)
		}
	}
	if r.g != nil {
		r.observeGame(now)
	}
	r.tickVisibility(now)
	if r.stampsOpen() && !now.Before(r.stampsUntil) {
		r.closeStamps()
	}
	if len(r.members) > 0 {
		r.emptySince = time.Time{}
	} else if r.emptySince.IsZero() {
		r.emptySince = now
	}
	if d := r.gcDeadline(); !d.IsZero() && !now.Before(d) {
		r.log.Info("closing idle room")
		r.byeAll(proto.ByeClosedMsg) // only observers can be left here
		r.closed = true
	}
}

func (r *room) gcDeadline() time.Time {
	if len(r.members) > 0 {
		return time.Time{}
	}
	if r.adminHosted && !r.everJoined {
		return r.createdAt.Add(adminRoomIdle)
	}
	if r.emptySince.IsZero() {
		return time.Time{}
	}
	return r.emptySince.Add(emptyRoomTTL)
}

func (r *room) nextDeadline() time.Time {
	var d time.Time
	consider := func(t time.Time) {
		if !t.IsZero() && (d.IsZero() || t.Before(d)) {
			d = t
		}
	}
	if r.g != nil {
		consider(r.g.Deadline())
	}
	for _, p := range r.players {
		consider(p.graceUntil)
	}
	consider(r.stampsUntil)
	consider(r.nextRelease(time.Now()))
	consider(r.gcDeadline()) // tick keeps emptySince current after every iteration
	return d
}

func (r *room) resetTimer(t *time.Timer, now time.Time) {
	wait := time.Hour
	if d := r.nextDeadline(); !d.IsZero() {
		wait = d.Sub(now)
	}
	// A floor keeps a misbehaving deadline from turning into a busy loop.
	wait = max(wait, minTimerWait)
	t.Reset(wait)
}

// observeGame reacts to game transitions: new round (stroke log), leaving the
// drawing phase (log duration) and reaching gameover (match record).
func (r *room) observeGame(now time.Time) {
	g := r.g
	round, phase := g.Round(), g.Phase()
	if r.seenPhase == game.PhaseDrawing && (phase != game.PhaseDrawing || round != r.seenRound) {
		r.strokes.setDuration(r.seenRound, msSince(r.roundStart, now))
		// drawing is over: everyone gets what visibility held back
		r.releaseHeldOnEnd(now)
	}
	if round != r.seenRound {
		if round > 0 {
			r.strokes.startRound(round)
		}
		r.seenRound = round
		r.dirty = true
		r.prepareClues(now)
	}
	if phase != r.seenPhase {
		if phase == game.PhaseDrawing {
			r.roundStart = g.RoundStart()
			r.heldFrom, r.lastRelease = r.strokes.count(round), r.roundStart
		}
		prev := r.seenPhase
		r.seenPhase = phase
		r.dirty = true
		if phase == game.PhaseGameOver && prev != game.PhaseGameOver {
			r.recordMatch(now)
			r.openStamps(now)
			r.startRecap(now)
		}
	}
}

// msSince returns the non-negative milliseconds from start to now.
func msSince(start, now time.Time) uint32 {
	if start.IsZero() || !now.After(start) {
		return 0
	}
	ms := now.Sub(start).Milliseconds()
	if ms > int64(^uint32(0)) {
		return ^uint32(0)
	}
	return uint32(ms)
}

// inRound reports whether a round is running (snapshot-worthy phases).
func (r *room) inRound() bool {
	if r.g == nil {
		return false
	}
	switch r.g.Phase() {
	case game.PhaseReveal, game.PhaseDrawing, game.PhaseVoting, game.PhaseResult, game.PhaseNight, game.PhaseGuess:
		return true
	}
	return false
}

func (r *room) phase() game.Phase {
	if r.g == nil {
		return game.PhaseLobby
	}
	return r.g.Phase()
}

func (r *room) sortedPlayers() []*player {
	out := make([]*player, 0, len(r.players))
	for _, p := range r.players {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].slot < out[j].slot })
	return out
}

func (r *room) isHost(p *player) bool {
	return !r.adminHosted && p != nil && r.hostID == p.id
}

// inGame reports whether p takes part in the running game.
func (r *room) inGame(p *player) bool { return r.g != nil && !p.spectator }

// broadcast sends data to every connected player and observer.
func (r *room) broadcast(data []byte) {
	for c := range r.members {
		c.send(data)
	}
	for c := range r.observers {
		c.send(data)
	}
}

func (r *room) broadcastNotice(key string, params map[string]any) {
	r.broadcast(proto.NoticeMsg(key, params))
}

// byeAll sends bye(reason) and closes every socket of the room.
func (r *room) byeAll(msg []byte) {
	for c := range r.members {
		c.sendAndClose(msg)
	}
	for c := range r.observers {
		c.sendAndClose(msg)
	}
}

func (r *room) allocSlot() int {
	for i, used := range r.slots {
		if !used {
			r.slots[i] = true
			return i
		}
	}
	return -1
}

// removePlayer drops p from the room permanently (leave, kick, grace expiry,
// again). The caller closes p's socket if needed.
func (r *room) removePlayer(p *player, now time.Time) {
	if p.client != nil {
		delete(r.members, p.client)
		p.client = nil
	}
	delete(r.players, p.id)
	delete(r.tokens, p.token)
	inMatch := r.inGame(p) && r.g.Phase() != game.PhaseGameOver
	// Mid-match the slot stays taken: the departed player's boards and results
	// are listed by slot until the lobby (again() frees it).
	if !inMatch && p.slot >= 0 && p.slot < len(r.slots) {
		r.slots[p.slot] = false
	}
	if inMatch {
		r.g.Eliminate(p.id, now)
	}
	if r.hostID == p.id {
		r.pickHost(p.slot)
	}
	r.dirty = true
}

// kick notifies p and removes it.
func (r *room) kick(p *player, now time.Time) {
	if p.client != nil {
		p.client.sendAndClose(proto.KickedMsg)
	}
	r.removePlayer(p, now)
}

// pickHost hands the host role to the next connected player after slot
// (cyclically), else to any remaining player.
func (r *room) pickHost(fromSlot int) {
	r.hostID = ""
	if r.adminHosted {
		return
	}
	ps := r.sortedPlayers()
	if len(ps) == 0 {
		return
	}
	start := 0
	for i, p := range ps {
		if p.slot > fromSlot {
			start = i
			break
		}
	}
	for i := range ps {
		if p := ps[(start+i)%len(ps)]; p.client != nil {
			r.hostID = p.id
			return
		}
	}
	r.hostID = ps[start].id
}

func (r *room) handleDisconnect(c *client, now time.Time) {
	if _, ok := r.observers[c]; ok {
		delete(r.observers, c)
		return
	}
	p := r.members[c]
	if p == nil {
		return // replaced by a resume, or already removed
	}
	delete(r.members, c)
	p.client = nil
	grace := lobbyGrace
	if r.g != nil {
		grace = gameGrace
	}
	p.graceUntil = now.Add(grace)
	if r.inGame(p) {
		r.g.SetConnected(p.id, false, now)
	}
	// the host's tab closed: someone connected takes over (start, settings,
	// kick, play again) instead of the room waiting out the grace
	if r.hostID == p.id && r.anyConnected() {
		r.pickHost(p.slot)
	}
	r.dirty = true
}

// anyConnected reports whether some player still has a socket.
func (r *room) anyConnected() bool {
	for _, q := range r.players {
		if q.client != nil {
			return true
		}
	}
	return false
}
