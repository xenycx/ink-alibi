package hub

import (
	"time"

	"inkalibi/internal/game"
	"inkalibi/internal/proto"
)

// handleStroke validates a decoded stroke frame against the game state,
// relays it to everyone but the author and records it in the round log.
func (r *room) handleStroke(c *client, f proto.Frame, now time.Time) {
	p := r.members[c]
	if p == nil || !r.inGame(p) {
		return
	}
	g := r.g
	if p.strokeRound != r.seenRound {
		p.strokeRound, p.points, p.fills, p.open = r.seenRound, 0, 0, false
	}
	canvas := g.Canvas(p.id)
	if canvas < 0 || canvas > 255 {
		return
	}
	switch f.Op {
	case proto.OpEnd:
		// Closing an open stroke is always allowed, even right after the
		// player's turn ended, so other boards never keep a dangling stroke.
		if !p.open {
			return
		}
		p.open = false
	default:
		if !g.CanDraw(p.id, now) {
			p.open = false
			return
		}
		switch f.Op {
		case proto.OpBegin:
			if p.points >= maxPointsPerAuthor || !colorAllowed(p, f.Color) {
				p.open = false
				return
			}
			p.points++
			p.open = true
			p.pressure = false
			r.countStroke(p)
		case proto.OpBegin2:
			if p.points >= maxPointsPerAuthor {
				p.open = false
				return
			}
			p.points++
			p.open = true
			p.pressure = f.Flags&proto.FlagPressure != 0
			r.countStroke(p)
		case proto.OpFill:
			// A fill is a self-contained item: it never opens a stroke.
			if p.open || p.fills >= maxFillsPerAuthor || p.points+fillPointCost > maxPointsPerAuthor {
				return
			}
			p.fills++
			p.points += fillPointCost
			r.countStroke(p)
		case proto.OpPoints, proto.OpPoints2:
			// The point flavour must match how the stroke was begun.
			if !p.open || p.pressure != (f.Op == proto.OpPoints2) {
				return
			}
			remaining := maxPointsPerAuthor - p.points
			if remaining <= 0 {
				return
			}
			if len(f.Points) > remaining {
				f.Points = f.Points[:remaining]
				if f.Pressure != nil {
					f.Pressure = f.Pressure[:remaining]
				}
			}
			p.points += len(f.Points)
		case proto.OpClear:
			if canvas == game.SharedCanvas || r.settings.Mode == modeOneCanvas {
				return
			}
			p.open = false
		case proto.OpUndo:
			p.open = false
		}
	}
	frame, err := proto.EncodeRelay(f, byte(canvas), byte(p.slot))
	if err != nil {
		return
	}
	r.strokes.add(msSince(g.RoundStart(), now), frame)
	for oc, q := range r.members {
		if q != p && !r.held(q, now) {
			oc.sendBinary(frame)
		}
	}
	for oc := range r.observers {
		oc.sendBinary(frame)
	}
}

// countStroke credits p with a begun stroke (economy rewards).
func (r *room) countStroke(p *player) {
	p.matchStrokes++
	if p.roundStrokes != nil {
		p.roundStrokes[r.seenRound]++
	}
}
