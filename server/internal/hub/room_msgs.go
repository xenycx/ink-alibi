package hub

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"inkalibi/internal/game"
	"inkalibi/internal/look"
	"inkalibi/internal/prompts"
	"inkalibi/internal/proto"
	"inkalibi/internal/store"
)

const (
	chatPerSec = 1 / 0.7 // 1 message / 700 ms
	chatBurst  = 4

	modeOneCanvas = "onecanvas"
	modeTwins     = "twins"
)

// customCategoryName is the category label of custom prompts per language.
func customCategoryName(lang string) string {
	if lang == "ka" {
		return "საკუთარი"
	}
	return "Custom"
}

const aiCategoryName = "AI"

// ChatEntry is a stored chat message (admin RoomDetail).
type ChatEntry struct {
	ID      int64  `json:"id"`
	From    string `json:"from"`
	Name    string `json:"name"`
	Text    string `json:"text"`
	Channel string `json:"channel"`
	TS      int64  `json:"ts"`
}

func (r *room) handleMsg(c *client, m proto.ClientMsg, now time.Time) {
	p := r.members[c]
	if p == nil {
		if _, ok := r.observers[c]; !ok {
			return // stale socket (replaced by a resume or already removed)
		}
		switch m.T {
		case proto.TypeLeave:
			delete(r.observers, c)
			c.sendAndClose(nil)
		case proto.TypeReplay:
			r.handleReplay(c, c.replays, m.Round, now)
		default:
			c.sendError(proto.ErrBadRequest)
		}
		return
	}
	r.lastActive = now
	var code string
	switch m.T {
	case proto.TypeSettings:
		if !r.isHost(p) {
			code = proto.ErrNotHost
			break
		}
		var s game.Settings
		if len(m.Settings) == 0 || json.Unmarshal(m.Settings, &s) != nil {
			code = proto.ErrBadRequest
			break
		}
		code = r.setSettings(s, now, c)
	case proto.TypeStart:
		if !r.isHost(p) {
			code = proto.ErrNotHost
			break
		}
		code = r.startGame(now)
	case proto.TypeKick:
		if !r.isHost(p) {
			code = proto.ErrNotHost
			break
		}
		t := r.players[string(m.ID)]
		if t == nil || t == p {
			code = proto.ErrBadTarget
			break
		}
		r.log.Info("player kicked by host", "player", t.id)
		r.kick(t, now)
	case proto.TypeVote:
		code = r.gameAction(p, func() error { return r.g.Vote(p.id, m.Target, now) })
	case proto.TypeNight:
		code = r.gameAction(p, func() error { return r.g.NightPick(p.id, m.Target, now) })
	case proto.TypeChat:
		code = r.handleChat(p, m.Text, m.Channel, now)
	case proto.TypeAgain:
		if !r.isHost(p) {
			code = proto.ErrNotHost
			break
		}
		code = r.again(now)
	case proto.TypeReplay:
		r.handleReplay(c, p.replayRL, m.Round, now)
	case proto.TypeLeave:
		r.removePlayer(p, now)
		c.sendAndClose(nil)
	case proto.TypeAvatar:
		code = r.setAvatar(p, m.Seed)
	case proto.TypeStamp:
		code = r.handleStamp(p, m.Kind, m.Target)
	case proto.TypeGuess:
		code = r.handleGuess(p, m.Text, now)
	case proto.TypeReact:
		code = r.handleReact(p, m.Target, m.Sticker, now)
	case proto.TypeAIWords:
		code = r.handleAIWords(c, p, m, now)
	case proto.TypeTranslate:
		code = r.handleTranslate(c, p, m, now)
	default:
		code = proto.ErrBadRequest
	}
	if code != "" {
		c.sendError(code)
	}
}

// gameAction runs a vote/night action and maps game errors to codes.
func (r *room) gameAction(p *player, fn func() error) string {
	if r.g == nil || p.spectator {
		return proto.ErrBadPhase
	}
	if err := fn(); err != nil {
		return gameErrCode(err)
	}
	r.dirty = true
	return ""
}

func gameErrCode(err error) string {
	switch {
	case errors.Is(err, game.ErrBadPhase):
		return proto.ErrBadPhase
	case errors.Is(err, game.ErrBadTarget):
		return proto.ErrBadTarget
	case errors.Is(err, game.ErrNotEnoughPlayers):
		return proto.ErrNotEnoughPlayers
	case errors.Is(err, prompts.ErrNotEnoughPrompts):
		return proto.ErrNotEnoughPrompts
	}
	// game.ErrNotAllowed (dead player voting, crew picking at night, ...) and
	// anything unexpected: the request itself is not acceptable.
	return proto.ErrBadRequest
}

// normalizeSettings validates hard limits, then clamps via game.Normalize.
func normalizeSettings(s game.Settings) (game.Settings, string) {
	if err := checkSettingsLimits(s.Custom, s.AITheme); err != nil {
		return game.Settings{}, proto.ErrBadRequest
	}
	s.AITheme = strings.TrimSpace(s.AITheme)
	ns, err := s.Normalize()
	if err != nil {
		return game.Settings{}, proto.ErrBadRequest
	}
	return withSlices(ns), ""
}

// withSlices makes nil slices empty so they encode as [] (the client expects arrays).
func withSlices(s game.Settings) game.Settings {
	if s.Categories == nil {
		s.Categories = []string{}
	}
	if s.Custom == nil {
		s.Custom = []string{}
	}
	return s
}

// setSettings applies new settings (lobby only). requester receives AI
// rate-limit errors; nil for admin changes.
func (r *room) setSettings(s game.Settings, now time.Time, requester *client) string {
	if r.g != nil {
		return proto.ErrBadPhase
	}
	ns, code := normalizeSettings(s)
	if code != "" {
		return code
	}
	r.settings = ns
	r.dirty = true
	if ns.AI {
		r.maybeStartAI(now, requester)
	}
	return ""
}

// startGame starts a game with the connected non-spectator players.
func (r *room) startGame(now time.Time) string {
	if r.g != nil {
		return proto.ErrBadPhase
	}
	var ps []game.Player
	inMatch := make(map[string]bool)
	for _, p := range r.sortedPlayers() {
		if p.client != nil && !p.spectator {
			ps = append(ps, game.Player{ID: p.id, Name: p.name, Slot: p.slot})
			inMatch[p.id] = true
		}
	}
	if len(ps) < max(game.MinPlayers, r.settings.MinPlayers) {
		return proto.ErrNotEnoughPlayers
	}
	deck, usedAI, err := r.buildDeck()
	if err != nil {
		if !errors.Is(err, prompts.ErrNotEnoughPrompts) {
			r.log.Error("build deck", "err", err)
		}
		return gameErrCode(err)
	}
	g, err := game.New(r.settings, ps, deck, r.rng, now)
	if err != nil {
		if !errors.Is(err, game.ErrNotEnoughPlayers) && !errors.Is(err, prompts.ErrNotEnoughPrompts) {
			r.log.Error("start game", "err", err)
		}
		return gameErrCode(err)
	}
	r.g = g
	r.match = matchAI{seq: r.match.seq + 1, clueAsked: map[string]bool{}}
	if usedAI && r.settings.Hint == game.HintClue && r.h.aiFeatures().Clues {
		g.SetClues(r.ai.clues) // AI decks bring their own clues
	}
	r.matchStart = now
	r.matchNames = make(map[string]string, len(ps))
	r.matchAvatars = make(map[string]string, len(ps))
	r.matchProfiles = make(map[string]string, len(ps))
	for _, gp := range ps {
		r.matchNames[gp.ID] = gp.Name
		if q := r.players[gp.ID]; q != nil {
			r.matchAvatars[gp.ID] = q.avatar
			if q.prof != nil {
				r.matchProfiles[gp.ID] = q.prof.id
			}
		}
	}
	for _, p := range r.players {
		// Players that were disconnected at start sit this game out.
		p.spectator = !inMatch[p.id]
		p.strokeRound, p.points, p.fills, p.open = 0, 0, 0, false
		p.matchStrokes, p.roundStrokes, p.rewards = 0, map[int]int{}, nil
		// A lobby disconnect (20 s grace) now gets the in-game grace.
		if !p.graceUntil.IsZero() {
			p.graceUntil = now.Add(gameGrace)
		}
	}
	r.strokes.reset()
	r.seenRound = 0
	r.seenPhase = game.PhaseLobby
	r.roundStart = time.Time{}
	r.dirty = true
	r.log.Info("game started", "players", len(ps), "mode", r.settings.Mode, "ai", usedAI)
	if r.settings.AI && !usedAI {
		r.broadcastNotice("ai_fallback", nil)
	}
	r.observeGame(now)
	return ""
}

// buildDeck builds the prompt deck: AI prompts when requested and ready,
// otherwise the packs (+ custom prompts). The deck is kept on the room and
// reused by later games while its inputs are unchanged, so prompts do not
// repeat across games until the pool is exhausted.
func (r *room) buildDeck() (*prompts.Deck, bool, error) {
	s := r.settings
	lib := r.h.lib
	twins := s.Mode == modeTwins
	if s.AI && r.ai.status == aiReady && r.ai.key == r.aiPromptsKey() && r.h.aiAvailable() {
		// r.ai.gen identifies the AI batch: it changes with every new batch.
		aiID := "ai\x00" + strconv.Itoa(r.ai.gen) + "\x00" + s.Lang + "\x00" + strconv.FormatBool(twins)
		if twins && len(r.ai.twins) < 3 {
			// Not enough AI pairs: twins rounds use the pack pairs.
			d, err := r.deckFor(aiID+"\x00packtwins\x00"+strings.Join(s.Categories, ","), func() (*prompts.Deck, error) {
				return lib.NewDeck(s.Lang, s.Categories, nil, false, true, nil, customCategoryName(s.Lang), r.rng)
			})
			if err == nil {
				return d, true, nil
			}
		} else {
			d, err := r.deckFor(aiID, func() (*prompts.Deck, error) {
				return lib.NewDeck(s.Lang, nil, r.ai.prompts, true, twins, r.ai.twins, aiCategoryName, r.rng)
			})
			if err == nil {
				return d, true, nil
			}
			r.log.Warn("AI deck unusable, falling back to packs", "err", err)
		}
	}
	// the library version: event packs changed ⇒ a new deck
	key := strings.Join([]string{"packs", strconv.FormatUint(lib.Version(), 10), s.Lang, strconv.FormatBool(twins), strconv.FormatBool(s.CustomOnly),
		strings.Join(s.Categories, ","), strings.Join(s.Custom, "\n")}, "\x00")
	d, err := r.deckFor(key, func() (*prompts.Deck, error) {
		return lib.NewDeck(s.Lang, s.Categories, s.Custom, s.CustomOnly, twins, nil, customCategoryName(s.Lang), r.rng)
	})
	return d, false, err
}

// deckFor returns the room's deck if it was built from the same inputs (key),
// else builds and remembers a new one.
func (r *room) deckFor(key string, build func() (*prompts.Deck, error)) (*prompts.Deck, error) {
	if r.deck != nil && r.deckKey == key {
		return r.deck, nil
	}
	d, err := build()
	if err != nil {
		return nil, err
	}
	r.deck, r.deckKey = d, key
	return d, nil
}

// again returns from gameover to the lobby.
func (r *room) again(now time.Time) string {
	if r.g == nil || r.g.Phase() != game.PhaseGameOver {
		return proto.ErrBadPhase
	}
	r.closeStamps()
	r.stamps = nil
	r.g = nil
	r.match = matchAI{seq: r.match.seq + 1} // late AI results of the old match are ignored
	r.matchNames = nil
	r.matchAvatars = nil
	r.matchProfiles = nil
	r.strokes.reset()
	r.seenRound = 0
	r.seenPhase = game.PhaseLobby
	r.roundStart = time.Time{}
	// Disconnected players stay: their graceUntil (set on disconnect) removes
	// them if they do not come back in time.
	// slots of players who left mid-match were kept for the old match's view
	r.slots = [maxPlayersPerRoom]bool{}
	for _, p := range r.players {
		if p.slot >= 0 && p.slot < len(r.slots) {
			r.slots[p.slot] = true
		}
	}
	for _, p := range r.players {
		p.spectator = false
		p.strokeRound, p.points, p.fills, p.open = 0, 0, 0, false
		p.matchStrokes, p.roundStrokes, p.rewards = 0, nil, nil
	}
	r.dirty = true
	return ""
}

// recordMatch persists the finished game (called once on reaching gameover).
func (r *room) recordMatch(now time.Time) {
	var v game.RoomView
	r.g.Fill(&v, "")
	if v.End == nil {
		r.log.Error("gameover without end view")
		return
	}
	rec := store.MatchRecord{
		ID:        randHex(8),
		Code:      r.code,
		Mode:      r.settings.Mode,
		StartedAt: r.matchStart.UnixMilli(),
		EndedAt:   now.UnixMilli(),
		Winner:    v.End.Winner,
		Reason:    v.End.Reason,
		Rounds:    r.g.Round(),
	}
	for _, er := range v.End.Roles {
		name := r.matchNames[er.ID]
		p := r.players[er.ID]
		if p != nil {
			name = p.name
		}
		left := p == nil // left or was kicked before the end: never a winner
		won := !left && ((v.End.Winner == "crew" && er.Role == game.RoleCrew) ||
			(v.End.Winner == "impostors" && er.Role == game.RoleImpostor))
		rec.Players = append(rec.Players, store.MatchPlayer{
			Profile:  r.matchProfiles[er.ID],
			Name:     name,
			Role:     string(er.Role),
			Alive:    r.g.IsAlive(er.ID),
			Won:      won,
			Left:     left,
			Infected: er.Infected,
			Twin:     er.Twin,
		})
	}
	r.h.gamesPlayed.Add(1)
	r.settleMatch(rec.ID, now)
	r.log.Info("game over", "winner", rec.Winner, "reason", rec.Reason, "rounds", rec.Rounds)
	if st := r.h.cfg.Store; st != nil {
		r.h.bg.Add(1)
		go func() {
			defer r.h.bg.Done()
			if err := st.AppendMatch(rec); err != nil {
				r.h.log.Error("append match", "err", err)
			}
		}()
	}
}

// handleChat applies the chat channel rules.
func (r *room) handleChat(p *player, text, channel string, now time.Time) string {
	if p.muted {
		return proto.ErrMuted
	}
	text, ok := cleanText(text, maxChatRunes)
	if !ok {
		return proto.ErrBadRequest
	}
	if channel == "" {
		channel = proto.ChannelAll
	}
	if channel != proto.ChannelAll && channel != proto.ChannelImp {
		return proto.ErrBadRequest
	}
	phase := r.phase()
	dead := r.isDead(p)
	ch := channel
	switch channel {
	case proto.ChannelImp:
		if r.g == nil || phase == game.PhaseGameOver || dead || !r.isImpostor(p) {
			return proto.ErrBadRequest
		}
	case proto.ChannelAll:
		switch phase {
		case game.PhaseReveal, game.PhaseDrawing, game.PhaseVoting, game.PhaseNight, game.PhaseGuess:
			if dead {
				ch = proto.ChannelGhost
			}
		}
	}
	if !p.chatRL.allow(now, 1) {
		return proto.ErrRateLimited
	}
	r.chatSeq++
	e := ChatEntry{ID: r.chatSeq, From: p.id, Name: p.name, Text: text, Channel: ch, TS: now.UnixMilli()}
	r.chat = append(r.chat, e)
	if len(r.chat) > maxChatLog {
		n := copy(r.chat, r.chat[len(r.chat)-maxChatLog:])
		clear(r.chat[n:])
		r.chat = r.chat[:n]
	}
	msg := proto.ChatMsg(e.ID, e.From, e.Name, e.Text, e.Channel, e.TS)
	for c, q := range r.members {
		if r.canSee(q, ch, phase) {
			c.send(msg)
		}
	}
	for c := range r.observers {
		c.send(msg)
	}
	return ""
}

// isDead: spectators and eliminated players (never in the lobby).
func (r *room) isDead(p *player) bool {
	if r.g == nil {
		return false
	}
	return p.spectator || !r.g.IsAlive(p.id)
}

func (r *room) isImpostor(p *player) bool {
	if !r.inGame(p) {
		return false
	}
	role, ok := r.g.RoleOf(p.id)
	return ok && role == game.RoleImpostor
}

func (r *room) canSee(q *player, ch string, phase game.Phase) bool {
	switch ch {
	case proto.ChannelImp:
		return r.isImpostor(q)
	case proto.ChannelGhost:
		return phase == game.PhaseGameOver || r.isDead(q)
	}
	return true
}

// handleReplay answers a replay request. rl is the requester's replay limit
// (per player, so reconnecting does not reset it; per socket for observers).
func (r *room) handleReplay(c *client, rl *bucket, round int, now time.Time) {
	if r.g == nil || r.g.Phase() != game.PhaseGameOver {
		c.sendError(proto.ErrBadPhase)
		return
	}
	if round < 1 || round > r.g.Round() {
		c.sendError(proto.ErrBadRequest)
		return
	}
	// A client that is not draining its queue gets no multi-MiB answer.
	if !rl.allow(now, 1) || len(c.out) > cap(c.out)/2 || c.queued.Load() > maxQueuedBytes/2 {
		c.sendError(proto.ErrRateLimited)
		return
	}
	c.sendBinary(r.strokes.encode(proto.LogReplay, round, 0))
}

// setAvatar changes p's avatar seed: lobby only, valid seeds only.
func (r *room) setAvatar(p *player, seed string) string {
	if r.g != nil {
		return proto.ErrBadPhase
	}
	if !look.ValidSeed(seed) {
		return proto.ErrBadRequest
	}
	if p.avatar != seed {
		p.avatar = seed
		r.dirty = true
	}
	return ""
}
