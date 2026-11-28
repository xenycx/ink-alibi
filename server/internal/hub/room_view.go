package hub

import (
	"sort"
	"time"

	"inkalibi/internal/game"
	"inkalibi/internal/proto"
)

// categories returns the (cached) category list for the current language.
func (r *room) categories() []game.CategoryInfo {
	if ver := r.h.lib.Version(); r.cats == nil || r.catLang != r.settings.Lang || r.catVer != ver {
		cs := r.h.lib.Categories(r.settings.Lang)
		out := make([]game.CategoryInfo, 0, len(cs))
		for _, c := range cs {
			out = append(out, game.CategoryInfo{ID: c.ID, Name: c.Name, Count: c.Count, Event: c.Extra})
		}
		r.cats, r.catLang, r.catVer = out, r.settings.Lang, ver
	}
	return r.cats
}

// viewTemplate holds the viewer-independent part of the RoomView. Its slices
// are shared between viewers and must not be mutated.
func (r *room) viewTemplate() game.RoomView {
	host := r.hostID
	if r.adminHosted {
		host = ""
	}
	v := game.RoomView{
		Code:         r.code,
		HostID:       host,
		Phase:        game.PhaseLobby,
		Settings:     r.settings,
		Categories:   r.categories(),
		Locked:       r.locked,
		AdminHosted:  r.adminHosted,
		AI:           r.aiView(),
		Announcement: r.h.config().Announcement,
		Theme:        r.roomTheme(),
	}
	if r.g != nil && r.g.Phase() == game.PhaseGameOver {
		v.Recap = r.match.recap
	}
	return v
}

// basePlayers returns the player list basics ordered by slot.
func (r *room) basePlayers() []game.PlayerView {
	ps := r.sortedPlayers()
	out := make([]game.PlayerView, len(ps))
	for i, p := range ps {
		out[i] = game.PlayerView{
			ID:        p.id,
			Name:      p.name,
			Slot:      p.slot,
			Avatar:    p.avatar,
			Connected: p.client != nil,
			Alive:     !p.spectator,
			Spectator: p.spectator,
			Cos:       cosFor(p),
			Pic:       picFor(p),
		}
	}
	// Players who left mid-game stay listed (disconnected, eliminated) until
	// the lobby, so results and the gameover role reveal can name them.
	if r.g != nil {
		for _, gp := range r.g.Players() {
			if _, here := r.players[gp.ID]; here {
				continue
			}
			out = append(out, game.PlayerView{ID: gp.ID, Name: r.matchNames[gp.ID], Avatar: r.matchAvatars[gp.ID], Slot: gp.Slot})
		}
		sort.SliceStable(out, func(i, j int) bool { return out[i].Slot < out[j].Slot })
	}
	return out
}

// viewFor personalises the view for p (nil = observer god view).
func (r *room) viewFor(tmpl game.RoomView, base []game.PlayerView, p *player) game.RoomView {
	v := tmpl
	v.Players = make([]game.PlayerView, len(base))
	copy(v.Players, base)
	me := game.MeView{Slot: -1, Observer: true}
	viewer := ""
	if p != nil {
		me = game.MeView{ID: p.id, Slot: p.slot, IsHost: r.isHost(p)}
		viewer = p.id
	}
	v.Me = me
	// Custom prompts are the candidate list: only the host (who wrote them)
	// and observers see them; an impostor must not.
	if p != nil && !r.isHost(p) && len(v.Settings.Custom) > 0 {
		v.Settings.Custom = []string{}
	}
	if r.g == nil {
		v.Phase, v.Round, v.Deadline = game.PhaseLobby, 0, 0
		for i := range v.Players {
			v.Players[i].Alive = true
		}
		return v
	}
	r.g.Fill(&v, viewer)
	v.Stamps = r.stampsView(p)
	// Identity fields are the hub's; Fill must not be able to change them.
	v.Me.ID, v.Me.Slot, v.Me.IsHost, v.Me.Observer = me.ID, me.Slot, me.IsHost, me.Observer
	if p == nil || p.spectator {
		v.Me.CanDraw = false
	}
	if p != nil && p.spectator {
		v.Me.Role, v.Me.Prompt, v.Me.Hint, v.Me.Vote, v.Me.NightPick = "", "", "", "", ""
	}
	for i := range v.Players {
		if v.Players[i].Spectator {
			v.Players[i].Alive = false
		}
	}
	return v
}

// flush sends every member its personalised state if anything changed.
func (r *room) flush(now time.Time) bool {
	if !r.dirty {
		return false
	}
	r.dirty = false
	if len(r.members) == 0 && len(r.observers) == 0 {
		return true
	}
	ms := now.UnixMilli()
	tmpl, base := r.viewTemplate(), r.basePlayers()
	for c, p := range r.members {
		v := r.viewFor(tmpl, base, p)
		c.send(proto.StateMsg(ms, &v))
	}
	if len(r.observers) > 0 {
		v := r.viewFor(tmpl, base, nil)
		msg := proto.StateMsg(ms, &v)
		for c := range r.observers {
			c.send(msg)
		}
	}
	return true
}

func (r *room) summaryNow() RoomSummary {
	hostName := ""
	if p := r.players[r.hostID]; p != nil && !r.adminHosted {
		hostName = p.name
	}
	round := 0
	if r.g != nil {
		round = r.g.Round()
	}
	return RoomSummary{
		Code:        r.code,
		Phase:       r.phase(),
		Mode:        r.settings.Mode,
		Round:       round,
		Players:     len(r.players),
		Connected:   len(r.members),
		HostName:    hostName,
		Locked:      r.locked,
		AdminHosted: r.adminHosted,
		CreatedAt:   r.createdAt.UnixMilli(),
		LastActive:  r.lastActive.UnixMilli(),
	}
}

func (r *room) publishSummary(now time.Time) {
	s := r.summaryNow()
	r.summary.Store(&s)
	r.lastPublished = now
}

// detail builds the admin RoomDetail (room goroutine only).
func (r *room) detail() RoomDetail {
	tmpl, base := r.viewTemplate(), r.basePlayers()
	d := RoomDetail{
		RoomSummary: r.summaryNow(),
		Settings:    r.settings,
		View:        r.viewFor(tmpl, base, nil),
		Players:     make([]AdminPlayer, 0, len(r.players)),
		Chat:        append([]ChatEntry{}, r.chat...),
	}
	for _, p := range r.sortedPlayers() {
		ap := AdminPlayer{
			ID:        p.id,
			Name:      p.name,
			Slot:      p.slot,
			IP:        p.ip,
			Connected: p.client != nil,
			Alive:     !r.isDead(p),
			Spectator: p.spectator,
			Muted:     p.muted,
			JoinedAt:  p.joinedAt.UnixMilli(),
		}
		if r.inGame(p) {
			if role, ok := r.g.RoleOf(p.id); ok {
				ap.Role = role
			}
		}
		d.Players = append(d.Players, ap)
	}
	return d
}
