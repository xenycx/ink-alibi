package hub

import (
	"context"
	"sort"
	"time"

	"inkalibi/internal/economy"
	"inkalibi/internal/game"
	"inkalibi/internal/proto"
)

// Economy glue: profiles on players, cosmetics in the view, server-side
// payouts at gameover, post-game stamps and voting reactions.

const (
	stampWindow   = 60 * time.Second
	reactPerSec   = 1 / 1.5
	reactBurst    = 3
	profileLookup = 3 * time.Second
	settleTimeout = 10 * time.Second
)

// profile is the economy identity a player joined with.
type profile struct {
	id   string
	look economy.Look
}

// resolveProfile authenticates a hello credential. Any failure means "play
// as a guest": never an error for the player.
func (h *Hub) resolveProfile(cred string) *profile {
	econ := h.cfg.Economy
	if econ == nil || cred == "" || len(cred) > 80 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), profileLookup)
	defer cancel()
	id, err := econ.Authenticate(ctx, cred)
	if err != nil {
		return nil
	}
	look, err := econ.Look(ctx, id)
	if err != nil {
		return nil
	}
	return &profile{id: id, look: look}
}

// ProfileLookChanged pushes a profile's new cosmetics to the rooms it plays
// in (economy.Service.OnLookChange). Best effort, never blocks the caller.
func (h *Hub) ProfileLookChanged(profileID string, look economy.Look) {
	for _, r := range h.snapshotRooms() {
		go func() {
			_ = r.call(func(r *room, _ time.Time) error {
				for _, p := range r.players {
					if p.prof != nil && p.prof.id == profileID {
						p.prof.look = look
						r.dirty = true
					}
				}
				return nil
			})
		}()
	}
}

// RoomProfiles returns the profile ids of a room's players (admin grants).
func (h *Hub) RoomProfiles(code string) ([]string, error) {
	r := h.lookup(code)
	if r == nil {
		return nil, ErrNoRoom
	}
	var out []string
	err := r.call(func(r *room, _ time.Time) error {
		for _, p := range r.players {
			if p.prof != nil {
				out = append(out, p.prof.id)
			}
		}
		return nil
	})
	return out, err
}

// hasProfile reports whether another player of the room uses profile id.
func (r *room) hasProfile(id string) bool {
	for _, p := range r.players {
		if p.prof != nil && p.prof.id == id {
			return true
		}
	}
	return false
}

// cosFor is the view's cosmetics for p (nil when everything is default).
// picFor is p's Discord picture URL ("" without a linked, shown picture).
func picFor(p *player) string {
	if p == nil || p.prof == nil {
		return ""
	}
	return p.prof.look.Pic
}

func cosFor(p *player) *game.Cos {
	if p == nil || p.prof == nil {
		return nil
	}
	l := p.prof.look
	def := func(v, slot string) string {
		if v == economy.Defaults[slot] {
			return ""
		}
		return v
	}
	c := game.Cos{
		Paper: def(l.Paper, economy.SlotPaper), Pen: def(l.Pen, economy.SlotPen), Frame: def(l.Frame, economy.SlotFrame),
		FX: def(l.FX, economy.SlotFX), Badge: def(l.Badge, economy.SlotBadge), Palette: l.Palette, Level: l.Level,
	}
	if c == (game.Cos{Level: 1}) || c == (game.Cos{}) {
		return nil
	}
	return &c
}

// roomTheme is the host's theme ("" = default).
func (r *room) roomTheme() string {
	if r.adminHosted {
		return ""
	}
	p := r.players[r.hostID]
	if p == nil || p.prof == nil || p.prof.look.Theme == economy.Defaults[economy.SlotTheme] {
		return ""
	}
	return p.prof.look.Theme
}

// colorAllowed checks a stroke colour against the author's palette.
func colorAllowed(p *player, color byte) bool {
	c := int(color)
	if c < economy.BaseColors {
		return true
	}
	return p.prof != nil && p.prof.look.Palette > 0 && economy.PaletteBlockOf(c) == p.prof.look.Palette
}

// ---- payouts ---------------------------------------------------------------

// settleMatch pays the finished match out (called once from recordMatch).
func (r *room) settleMatch(ref string, now time.Time) {
	econ := r.h.cfg.Economy
	if econ == nil || r.g == nil {
		return
	}
	sum := r.g.Summary()
	short := sum.Rounds < economy.MinRounds && now.Sub(r.matchStart) < economy.MinMatchSeconds*time.Second
	eligible := 0
	for _, ps := range sum.Players {
		if p := r.players[ps.ID]; p != nil && p.prof != nil && !p.spectator {
			eligible++
		}
	}
	var inputs []economy.MatchInput
	for _, ps := range sum.Players {
		pid := r.matchProfiles[ps.ID]
		if pid == "" {
			continue
		}
		p := r.players[ps.ID]
		in := economy.MatchInput{ProfileID: pid}
		switch {
		case p == nil || p.spectator:
			in.Ineligible = economy.NoPayLeft
		case sum.Reason == game.ReasonAdmin:
			in.Ineligible = economy.NoPayAdmin
		case eligible < economy.MinEligible:
			in.Ineligible = economy.NoPayPlayers
		case short:
			in.Ineligible = economy.NoPayShort
		case p.matchStrokes < economy.MinStrokes:
			in.Ineligible = economy.NoPayStrokes
		}
		maxRound := 0
		if p != nil {
			for _, n := range p.roundStrokes {
				maxRound = max(maxRound, n)
			}
			in.Facts.Strokes = p.matchStrokes
		}
		in.Facts.Role = string(ps.Role)
		in.Facts.StartImpostor = ps.StartRole == game.RoleImpostor
		in.Facts.Won = ps.Won && p != nil
		in.Facts.CorrectVotes = ps.CorrectVotes
		in.Facts.RoundsSurvived = ps.RoundsSurvived
		in.Facts.Awards = ps.Awards
		in.Facts.AliveEnd = ps.Alive
		in.Facts.NightsSurvived = ps.NightsSurvived
		in.Facts.Round1Votes = ps.Round1Votes
		in.Facts.SurvivedRound1 = ps.Alive || ps.DiedRound > 1
		in.Facts.MaxRoundStroke = maxRound
		inputs = append(inputs, in)
	}
	if len(inputs) == 0 {
		return
	}
	r.runSettle(func(ctx context.Context) map[string]economy.Summary {
		return econ.SettleMatch(ctx, ref, inputs)
	})
}

// runSettle runs a settlement in the background and delivers each summary
// to its player through the room goroutine.
func (r *room) runSettle(fn func(context.Context) map[string]economy.Summary) {
	r.h.bg.Add(1)
	go func() {
		defer r.h.bg.Done()
		ctx, cancel := context.WithTimeout(context.Background(), settleTimeout)
		defer cancel()
		res := fn(ctx)
		if len(res) == 0 {
			return
		}
		req := &callReq{reply: make(chan error, 1), fn: func(r *room, _ time.Time) error {
			r.deliverRewards(res)
			return nil
		}}
		r.post(req)
	}()
}

func (r *room) deliverRewards(res map[string]economy.Summary) {
	for _, p := range r.players {
		if p.prof == nil {
			continue
		}
		s, ok := res[p.prof.id]
		if !ok {
			continue
		}
		msg := proto.RewardMsg(s)
		p.rewards = append(p.rewards, msg)
		if s.LevelAfter != p.prof.look.Level && s.LevelAfter > 0 {
			p.prof.look.Level = s.LevelAfter
			r.dirty = true
		}
		if p.client != nil {
			p.client.send(msg)
		}
	}
}

// ---- stamps ----------------------------------------------------------------

func (r *room) openStamps(now time.Time) {
	r.stamps = map[string]map[string]string{}
	r.stampsUntil = now.Add(stampWindow)
}

func (r *room) stampsOpen() bool { return !r.stampsUntil.IsZero() }

func (r *room) handleStamp(p *player, kind, target string) string {
	if r.g == nil || r.g.Phase() != game.PhaseGameOver || !r.stampsOpen() {
		return proto.ErrBadPhase
	}
	if p.spectator || !r.g.HasPlayer(p.id) {
		return proto.ErrBadRequest
	}
	if kind != proto.StampSketch && kind != proto.StampBluff {
		return proto.ErrBadRequest
	}
	if target == p.id || !r.g.HasPlayer(target) {
		return proto.ErrBadTarget
	}
	if kind == proto.StampBluff {
		if role, _ := r.g.RoleOf(target); role != game.RoleImpostor {
			return proto.ErrBadTarget
		}
	}
	m := r.stamps[p.id]
	if m == nil {
		m = map[string]string{}
		r.stamps[p.id] = m
	}
	if m[kind] != target {
		m[kind] = target
		r.dirty = true
	}
	return ""
}

// closeStamps ends the stamp vote and pays the stamps out. Only stamps from
// players with a profile count, and only for players who stayed.
func (r *room) closeStamps() {
	if !r.stampsOpen() {
		return
	}
	r.stampsUntil = time.Time{}
	r.dirty = true
	econ := r.h.cfg.Economy
	if econ == nil {
		return
	}
	got := map[string]int{}
	for voter, kinds := range r.stamps {
		v := r.players[voter]
		if v == nil || v.prof == nil {
			continue
		}
		for _, target := range kinds {
			if t := r.players[target]; t != nil && t.prof != nil && !t.spectator {
				got[t.prof.id]++
			}
		}
	}
	if len(got) == 0 {
		return
	}
	ref := r.code + ":stamps"
	r.runSettle(func(ctx context.Context) map[string]economy.Summary {
		return econ.SettleStamps(ctx, ref, got)
	})
}

// stampsView fills the stamp tally for viewer p (nil = observer).
func (r *room) stampsView(p *player) *game.StampsView {
	if r.g == nil || r.g.Phase() != game.PhaseGameOver || r.stamps == nil {
		return nil
	}
	sv := &game.StampsView{Sketch: []game.TallyEntry{}, Bluff: []game.TallyEntry{}}
	if r.stampsOpen() {
		sv.Deadline = r.stampsUntil.UnixMilli()
	}
	counts := map[string]map[string]int{proto.StampSketch: {}, proto.StampBluff: {}}
	for _, kinds := range r.stamps {
		for k, t := range kinds {
			counts[k][t]++
		}
	}
	tally := func(m map[string]int) []game.TallyEntry {
		out := make([]game.TallyEntry, 0, len(m))
		for t, c := range m {
			out = append(out, game.TallyEntry{Target: t, Count: c})
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].Count != out[j].Count {
				return out[i].Count > out[j].Count
			}
			return out[i].Target < out[j].Target
		})
		return out
	}
	sv.Sketch, sv.Bluff = tally(counts[proto.StampSketch]), tally(counts[proto.StampBluff])
	if p != nil && len(r.stamps[p.id]) > 0 {
		sv.Mine = map[string]string{}
		for k, t := range r.stamps[p.id] {
			sv.Mine[k] = t
		}
	}
	return sv
}

// ---- reactions -------------------------------------------------------------

func (r *room) handleReact(p *player, target, sticker string, now time.Time) string {
	if r.g == nil {
		return proto.ErrBadPhase
	}
	if r.g.Phase() != game.PhaseVoting {
		return proto.ErrBadPhase
	}
	// Only living players: a ghost's sticker would be a message to the living.
	if p.spectator || !r.g.IsAlive(p.id) {
		return proto.ErrBadRequest
	}
	if !r.g.HasPlayer(target) || !economy.StickerKnown(sticker) {
		return proto.ErrBadTarget
	}
	owned := false
	if p.prof != nil {
		owned = p.prof.look.OwnsSticker(sticker)
	} else {
		for _, s := range economy.BasicStickers {
			owned = owned || s == sticker
		}
	}
	if !owned {
		return proto.ErrBadRequest
	}
	if !p.reactRL.allow(now, 1) {
		return proto.ErrRateLimited
	}
	r.broadcast(proto.ReactMsg(p.id, target, sticker))
	return ""
}
