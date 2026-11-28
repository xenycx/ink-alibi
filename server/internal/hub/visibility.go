package hub

import (
	"time"

	"inkalibi/internal/game"
	"inkalibi/internal/proto"
)

// Visibility (Settings.Visibility): while a classic-style round is being
// drawn, living players may not see the other boards live. Their frames are
// still recorded; a held player gets them later in one LOG(kind=batch):
//
//	live    — never held
//	blind   — held for the first BlindSec seconds, then released and live
//	delayed — released every DelaySec seconds
//	hidden  — released when the drawing phase ends (voting shows them)
//
// heldFrom is the index (in the round log) of the first entry not yet
// released to held players; entries before it have been sent to everyone.
// A held player's own frames are never relayed back to them anyway.

// holding reports whether visibility currently holds strokes back.
func (r *room) holding(now time.Time) bool {
	if r.g == nil || r.g.Phase() != game.PhaseDrawing || r.settings.Mode == modeOneCanvas {
		return false
	}
	switch r.settings.Visibility {
	case game.VisDelayed, game.VisHidden:
		return true
	case game.VisBlind:
		return now.Before(r.roundStart.Add(game.BlindSec * time.Second))
	}
	return false
}

// held reports whether q (a member) is currently kept from the live strokes.
func (r *room) held(q *player, now time.Time) bool {
	return q != nil && r.holding(now) && r.inGame(q) && r.g.IsAlive(q.id)
}

// nextRelease is when held strokes are next released (zero = not holding).
func (r *room) nextRelease(now time.Time) time.Time {
	if !r.holding(now) {
		return time.Time{}
	}
	switch r.settings.Visibility {
	case game.VisBlind:
		return r.roundStart.Add(game.BlindSec * time.Second)
	case game.VisDelayed:
		step := game.DelaySec * time.Second
		n := now.Sub(r.roundStart)/step + 1
		return r.roundStart.Add(n * step)
	}
	return time.Time{} // hidden: released when the phase ends (observeGame)
}

// releaseHeld sends every held entry of the current round to the players
// who did not get them live (all living in-game members but the authors).
func (r *room) releaseHeld(now time.Time) {
	round := r.seenRound
	total := r.strokes.count(round)
	from := r.heldFrom
	r.heldFrom = total
	r.lastRelease = now
	if from >= total {
		return
	}
	for c, q := range r.members {
		if !r.inGame(q) || !r.g.IsAlive(q.id) {
			continue // spectators and the dead got everything live
		}
		slot := byte(q.slot)
		n := 0
		msg := r.strokes.encodeFiltered(proto.LogBatch, round, 0, func(i int, frame []byte) bool {
			ok := i >= from && len(frame) > 2 && frame[2] != slot
			if ok {
				n++
			}
			return ok
		})
		if n > 0 {
			c.sendBinary(msg)
		}
	}
}

// releaseHeldOnEnd releases everything still held when drawing ends. It
// runs as the phase changes, so holding() is already false: release to the
// same players regardless.
func (r *room) releaseHeldOnEnd(now time.Time) {
	if r.settings.Visibility == game.VisLive || r.settings.Mode == modeOneCanvas || r.g == nil {
		return
	}
	r.releaseHeld(now)
}

// tickVisibility releases held strokes when their time has come.
func (r *room) tickVisibility(now time.Time) {
	if r.g == nil || r.g.Phase() != game.PhaseDrawing || r.settings.Mode == modeOneCanvas {
		return
	}
	switch r.settings.Visibility {
	case game.VisBlind:
		if !r.holding(now) && r.heldFrom < r.strokes.count(r.seenRound) && r.lastRelease.Before(r.roundStart.Add(game.BlindSec*time.Second)) {
			r.releaseHeld(now)
		}
	case game.VisDelayed:
		step := game.DelaySec * time.Second
		if now.Sub(r.lastRelease) >= step && now.Sub(r.roundStart) >= step {
			r.releaseHeld(now)
		}
	}
}

// snapshotFor is the mid-round LOG snapshot for a (re)joining member: held
// players only get the released entries plus their own.
func (r *room) snapshotFor(p *player, now time.Time) []byte {
	round, el := r.g.Round(), msSince(r.g.RoundStart(), now)
	if !r.held(p, now) {
		return r.strokes.encode(proto.LogSnapshot, round, el)
	}
	from, slot := r.heldFrom, byte(p.slot)
	return r.strokes.encodeFiltered(proto.LogSnapshot, round, el, func(i int, frame []byte) bool {
		return i < from || (len(frame) > 2 && frame[2] == slot)
	})
}
