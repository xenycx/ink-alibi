package game

import (
	"time"

	"inkalibi/internal/prompts"
)

func ms(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

// Fill personalises view for viewer. The hub has already filled code, hostId,
// settings, categories and the player basics (id, name, slot, connected,
// spectator) plus me.id/slot/isHost. viewer "" is the admin observer (god
// view): every role, the crew prompt and the hint, night picks; canDraw false.
//
// Role visibility in players[]: self; all impostors (incl. infected) to an
// impostor viewer; players whose role was made public (ejected with
// revealOnEject, night victims, infected players – their infection is
// announced in the result); everyone at gameover and to the observer.
// Players not in the game (spectators) get alive=false and no role.
func (g *Game) Fill(view *RoomView, viewer string) {
	view.Phase = g.phase
	view.Round = g.round
	view.Deadline = ms(g.phaseEnd())

	observer := viewer == ""
	me := g.byID[viewer]
	viewerImp := me != nil && me.role == RoleImpostor
	var cur roundInfo
	if len(g.rounds) > 0 {
		cur = g.rounds[len(g.rounds)-1]
	}

	// me
	view.Me.Role, view.Me.Prompt, view.Me.Hint, view.Me.Category = "", "", "", ""
	view.Me.Vote, view.Me.NightPick, view.Me.CanDraw = "", "", false
	switch {
	case observer:
		view.Me.Observer = true
		view.Me.Prompt = cur.pick.Prompt
		view.Me.Hint = g.hint(cur)
		view.Me.Category = cur.pick.Category
	case me != nil:
		view.Me.Role = me.role
		view.Me.Category = cur.pick.Category
		switch {
		case me.role == RoleImpostor:
			view.Me.Hint = g.hint(cur)
		case cur.twin == me.ID:
			view.Me.Prompt = cur.pick.TwinPrompt
		default:
			view.Me.Prompt = cur.pick.Prompt
		}
		view.Me.CanDraw = g.canDrawState(me)
		if g.phase == PhaseVoting {
			view.Me.Vote = g.votes[me.ID]
		}
		if g.phase == PhaseNight {
			view.Me.NightPick = g.picks[me.ID]
		}
	}

	// players
	for i := range view.Players {
		pv := &view.Players[i]
		pv.Role, pv.Voted = "", nil
		p := g.byID[pv.ID]
		if p == nil {
			pv.Alive = false
			continue
		}
		pv.Alive = p.alive
		if observer || g.phase == PhaseGameOver || p == me || p.revealed ||
			(viewerImp && p.role == RoleImpostor) {
			pv.Role = p.role
		}
		if g.phase == PhaseVoting && p.alive {
			_, ok := g.votes[p.ID]
			pv.Voted = &ok
		}
	}

	view.Votes, view.Result, view.Turn, view.Night, view.End, view.Guess = nil, nil, nil, nil, nil, nil
	if gv := g.guess; gv != nil {
		v := *gv
		if g.phase == PhaseGuess {
			v.Deadline = ms(g.deadline)
		}
		view.Guess = &v
	}

	if g.phase == PhaseVoting {
		v := &VotesView{}
		for _, p := range g.players {
			if !p.alive {
				continue
			}
			_, voted := g.votes[p.ID]
			if voted {
				v.Cast++
			}
			if voted || p.connected {
				v.Eligible++
			}
		}
		view.Votes = v
	}

	if g.result != nil && (g.phase == PhaseResult || g.phase == PhaseGameOver || g.phase == PhaseGuess) {
		r := *g.result
		r.Tally = append([]TallyEntry(nil), g.result.Tally...)
		view.Result = &r
	}

	if id := g.currentDrawer(); id != "" {
		view.Turn = &TurnView{ID: id, Deadline: ms(g.turnDeadline), Index: g.turnIdx, Total: g.turnTotal, Order: append([]string(nil), g.turnOrder...)}
	}

	if g.phase == PhaseNight && (observer || viewerImp) {
		nv := &NightView{Picks: []NightPickView{}}
		for _, p := range g.players {
			if t, ok := g.picks[p.ID]; ok {
				nv.Picks = append(nv.Picks, NightPickView{By: p.ID, Target: t})
			}
		}
		view.Night = nv
	}

	if g.phase == PhaseGameOver {
		ev := &EndView{Winner: g.winner, Reason: g.reason, Roles: []EndRole{}, Rounds: []EndRound{}, Awards: append([]Award{}, g.awards...)}
		for _, p := range g.players {
			ev.Roles = append(ev.Roles, EndRole{ID: p.ID, Role: p.role, Twin: p.twinEver, Infected: p.infected})
		}
		for i, r := range g.rounds {
			ev.Rounds = append(ev.Rounds, EndRound{Round: i + 1, Prompt: r.pick.Prompt, TwinPrompt: twinPromptIf(r), Category: r.pick.Category})
		}
		view.End = ev
	}
}

func twinPromptIf(r roundInfo) string {
	if r.twin == "" {
		return ""
	}
	return r.pick.TwinPrompt
}

// hint is the impostors' hint for round r: the AI clue for the "clue" level
// (the letters hint until one is known), else the masked prompt.
func (g *Game) hint(r roundInfo) string {
	if g.cfg.Hint == HintClue {
		if r.clue != "" {
			return r.clue
		}
		return prompts.Mask(r.pick.Prompt, HintLetters)
	}
	return prompts.Mask(r.pick.Prompt, g.cfg.Hint)
}
