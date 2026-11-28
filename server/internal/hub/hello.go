package hub

import (
	"encoding/json"
	"errors"
	"time"

	"inkalibi/internal/game"
	"inkalibi/internal/look"
	"inkalibi/internal/proto"
)

// byeReplacedMsg tells a socket that a newer resume took over its session.
var byeReplacedMsg = proto.Marshal(proto.Bye{T: "bye", Reason: "replaced"})

// hello performs the hello handshake for c. On success the client has
// been registered in the returned room (welcome/state/snapshot are queued);
// on failure an error and a close are queued and nil is returned.
func (h *Hub) hello(c *client, m proto.ClientMsg) *room {
	fail := func(code string) *room {
		c.sendAndClose(proto.ErrorMsg(code))
		return nil
	}
	now := time.Now()
	switch m.Action {
	case proto.ActionCreate:
		name, ok := cleanName(m.Name)
		if !ok {
			return fail(proto.ErrBadName)
		}
		if h.isBanned(c.ip, name, now) {
			return fail(proto.ErrBanned)
		}
		if !h.config().CreationOpen {
			return fail(proto.ErrCreationClosed)
		}
		if !h.createLimit.allow(c.ip, now) {
			return fail(proto.ErrRateLimited)
		}
		lang := "en"
		if m.Lang == "ka" {
			lang = "ka"
		}
		settings := createSettings(lang, m.Settings)
		r, err := h.createRoom(false, false, settings, c.ip)
		if errors.Is(err, errIPRooms) {
			return fail(proto.ErrTooManyRooms)
		}
		if err != nil {
			if !errors.Is(err, errServerFull) && !errors.Is(err, errClosing) {
				h.log.Error("create room", "err", err)
			}
			return fail(proto.ErrServerFull)
		}
		h.log.Info("room created", "room", r.code)
		joined := h.joinRoom(c, r, &joinReq{kind: joinCreate, name: name, avatar: helloAvatar(m.Avatar), prof: h.resolveProfile(m.Profile)})
		if joined != nil && settings.AI {
			_ = r.call(func(r *room, now time.Time) error { r.maybeStartAI(now, c); return nil })
		}
		return joined

	case proto.ActionJoin:
		if h.lookupLimit.exhausted(c.ip, now) {
			return fail(proto.ErrRateLimited)
		}
		name, ok := cleanName(m.Name)
		if !ok {
			return fail(proto.ErrBadName)
		}
		code, ok := normalizeCode(m.Code)
		if !ok {
			return fail(h.lookupFailed(c.ip, proto.ErrRoomNotFound, now))
		}
		r := h.lookup(code)
		if r == nil {
			return fail(h.lookupFailed(c.ip, proto.ErrRoomNotFound, now))
		}
		return h.joinRoom(c, r, &joinReq{kind: joinJoin, name: name, avatar: helloAvatar(m.Avatar), prof: h.resolveProfile(m.Profile)})

	case proto.ActionResume:
		// A missing room and a bad token answer the same, so resume is no
		// oracle for which room codes exist.
		if h.lookupLimit.exhausted(c.ip, now) {
			return fail(proto.ErrRateLimited)
		}
		code, ok := normalizeCode(m.Code)
		if !ok || !validToken(m.Token) {
			return fail(h.lookupFailed(c.ip, proto.ErrSessionExpired, now))
		}
		r := h.lookup(code)
		if r == nil {
			return fail(h.lookupFailed(c.ip, proto.ErrSessionExpired, now))
		}
		return h.joinRoom(c, r, &joinReq{kind: joinResume, token: m.Token})

	case proto.ActionObserve:
		if !c.admin {
			return fail(proto.ErrNotAdmin)
		}
		if h.lookupLimit.exhausted(c.ip, now) {
			return fail(proto.ErrRateLimited)
		}
		code, ok := normalizeCode(m.Code)
		if !ok {
			return fail(h.lookupFailed(c.ip, proto.ErrRoomNotFound, now))
		}
		r := h.lookup(code)
		if r == nil {
			return fail(h.lookupFailed(c.ip, proto.ErrRoomNotFound, now))
		}
		return h.joinRoom(c, r, &joinReq{kind: joinObserve})
	}
	return fail(proto.ErrBadRequest)
}

// helloAvatar returns the hello's avatar seed if valid, else "" (= default:
// the player id). An invalid seed is ignored, never an error.
func helloAvatar(s string) string {
	if look.ValidSeed(s) {
		return s
	}
	return ""
}

// joinRoom hands the join request to the room goroutine and waits for it.
func (h *Hub) joinRoom(c *client, r *room, req *joinReq) *room {
	req.c = c
	req.reply = make(chan string, 1)
	code := proto.ErrRoomNotFound
	if r.post(req) {
		select {
		case code = <-req.reply:
		case <-r.done:
			select {
			case code = <-req.reply:
			default:
			}
		}
	}
	if code == proto.ErrRoomNotFound || code == proto.ErrSessionExpired {
		code = h.lookupFailed(c.ip, code, time.Now())
	}
	if code != "" {
		c.sendAndClose(proto.ErrorMsg(code))
		return nil
	}
	return r
}

// lookupFailed charges a failed room lookup (unknown code or token) to ip.
// It returns code, or rate_limited once the IP has used up its budget, which
// caps room-code enumeration.
func (h *Hub) lookupFailed(ip, code string, now time.Time) string {
	if !h.lookupLimit.allow(ip, now) {
		return proto.ErrRateLimited
	}
	return code
}

// handleJoin runs in the room goroutine. It returns "" on success (after
// queueing welcome, state and, mid-round, the snapshot) or an error code.
func (r *room) handleJoin(req *joinReq, now time.Time) string {
	c := req.c
	switch req.kind {
	case joinObserve:
		r.observers[c] = struct{}{}
		r.sendWelcome(c, nil, now)
		return ""

	case joinResume:
		p := r.tokens[req.token]
		if p == nil {
			return proto.ErrSessionExpired
		}
		// Every resume queues a snapshot of the round (up to MiBs).
		if !p.resumeRL.allow(now, 1) {
			return proto.ErrRateLimited
		}
		if r.h.isBanned(c.ip, p.name, now) {
			return proto.ErrBanned
		}
		if old := p.client; old != nil {
			// Same player reconnected from a new socket: retire the old one,
			// telling it why so a duplicate tab does not auto-resume and
			// knock this socket off in turn.
			delete(r.members, old)
			old.sendAndClose(byeReplacedMsg)
		}
		p.client = c
		p.ip = c.ip
		p.graceUntil = time.Time{}
		r.members[c] = p
		if r.inGame(p) {
			r.g.SetConnected(p.id, true, now)
		}
		r.dirty = true
		r.sendWelcome(c, p, now)
		return ""
	}

	// create / join
	if r.locked && req.kind != joinCreate {
		return proto.ErrRoomLocked
	}
	if r.h.isBanned(c.ip, req.name, now) {
		return proto.ErrBanned
	}
	if len(r.players) >= r.playerLimit() {
		return proto.ErrRoomFull
	}
	key := nameKey(req.name)
	for _, q := range r.players {
		if nameKey(q.name) == key {
			return proto.ErrNameTaken
		}
	}
	slot := r.allocSlot()
	if slot < 0 {
		return proto.ErrRoomFull
	}
	id := r.uniquePlayerID()
	avatar := req.avatar
	if avatar == "" {
		avatar = id
	}
	p := &player{
		id:          id,
		avatar:      avatar,
		name:        req.name,
		token:       newToken(),
		ip:          c.ip,
		slot:        slot,
		client:      c,
		spectator:   r.g != nil,
		joinedAt:    now,
		chatRL:      newBucket(chatPerSec, chatBurst),
		resumeRL:    newBucket(resumePerSec, resumeBurst),
		replayRL:    newBucket(replayPerSec, replayBurst),
		reactRL:     newBucket(reactPerSec, reactBurst),
		translateRL: newBucket(translatePerSec, translateBurst),
	}
	// One profile per room: a second tab of the same profile plays as a guest,
	// so a match can never pay one profile twice.
	if req.prof != nil && !r.hasProfile(req.prof.id) {
		p.prof = req.prof
	}
	r.players[p.id] = p
	r.tokens[p.token] = p
	r.members[c] = p
	r.everJoined = true
	if r.hostID == "" && !r.adminHosted {
		r.hostID = p.id
	}
	r.dirty = true
	r.log.Debug("player joined", "player", p.id, "spectator", p.spectator)
	r.sendWelcome(c, p, now)
	return ""
}

// playerLimit is the room's join limit: settings.MaxPlayers, capped by the
// hard limit maxPlayersPerRoom. Every player counts, spectators included.
// Lowering it never removes anyone; it only refuses new joins.
func (r *room) playerLimit() int {
	n := r.settings.MaxPlayers
	if n <= 0 || n > maxPlayersPerRoom {
		return maxPlayersPerRoom
	}
	return n
}

func (r *room) uniquePlayerID() string {
	for {
		id := newPlayerID()
		if _, taken := r.players[id]; !taken && (r.matchNames == nil || r.matchNames[id] == "") {
			return id
		}
	}
}

// sendWelcome queues welcome, the personal state and (mid-round) the
// snapshot LOG for c. p == nil means an observer.
func (r *room) sendWelcome(c *client, p *player, now time.Time) {
	if p == nil {
		c.send(proto.WelcomeMsg("", "", r.code, -1))
	} else {
		c.send(proto.WelcomeMsg(p.id, p.token, r.code, p.slot))
	}
	c.send(r.h.lookMsg())
	tmpl, base := r.viewTemplate(), r.basePlayers()
	v := r.viewFor(tmpl, base, p)
	c.send(proto.StateMsg(now.UnixMilli(), &v))
	if r.inRound() {
		c.sendBinary(r.snapshotFor(p, now))
	}
	if p != nil && r.phase() == game.PhaseGameOver {
		for _, msg := range p.rewards {
			c.send(msg)
		}
	}
}

// createSettings returns the settings a new room starts with: the host's
// saved settings from hello create (raw JSON, layered over the defaults so
// fields an older client omits keep their default) when they are valid,
// otherwise the defaults. lang (the UI language) is only the default word
// language: a saved word language is the host's own choice and is kept.
func createSettings(lang string, raw json.RawMessage) game.Settings {
	def := game.DefaultSettings(lang)
	if len(raw) == 0 {
		return def
	}
	s := def
	if json.Unmarshal(raw, &s) != nil {
		return def
	}
	ns, code := normalizeSettings(s)
	if code != "" {
		return def
	}
	return ns
}
