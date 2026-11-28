package aidraw

import (
	"math"
	"math/rand/v2"
	"time"

	"inkalibi/internal/proto"
)

// Action is one frame to send At after the drawing starts.
type Action struct {
	At    time.Duration
	Frame proto.Frame
}

// Humaniser constants. The real client (web/src/canvas/input.ts) batches
// POINTS every 40 ms and drops moves under 2 units.
const (
	BatchInterval    = 40 * time.Millisecond
	MinPointDist     = 2.0
	MaxPointsPerPath = 2000 // the client splits longer strokes
	MaxTotalPoints   = 8000 // well under the hub's 20k per author and round
	maxSpeedScale    = 3.0
	maxCorrections   = 2
)

// path is a humanised stroke geometry (timing is added later).
type path struct {
	color, size byte
	pts         []Pt
	correction  bool
}

// Humanize turns model strokes into a paced frame schedule that fits in
// budget: resampled to human point spacing (~2–8 units) with wobble and
// jitter, closed shapes left slightly open or overshot, an occasional small
// correction stroke, eased speed along each stroke, 200–900 ms pauses
// between strokes and POINTS batched every 40 ms. Every point is on the
// board. If the drawing cannot fit even when sped up, trailing strokes are
// dropped (whole strokes only).
func Humanize(ss []Stroke, budget time.Duration, rng *rand.Rand) []Action {
	if len(ss) == 0 || budget <= 0 {
		return nil
	}
	paths := buildPaths(ss, rng)
	scale := 1.0
	var acts []Action
	var ends []pathEnd
	for range 4 {
		acts, ends = schedule(paths, scale, rng)
		last := ends[len(ends)-1].at
		if last <= budget || scale >= maxSpeedScale {
			break
		}
		scale = math.Min(maxSpeedScale, scale*float64(last)/float64(budget)*1.05)
	}
	// Still too long: keep whole strokes that end in time.
	cut := len(acts)
	for i := len(ends) - 1; i >= 0 && ends[i].at > budget; i-- {
		cut = ends[i].first
	}
	return acts[:cut]
}

type pathEnd struct {
	first int           // index of the path's BEGIN in the actions
	at    time.Duration // its END time
}

func buildPaths(ss []Stroke, rng *rand.Rand) []path {
	var out []path
	total, corrections := 0, 0
	for _, s := range ss {
		pts := openClosed(s.Points, rng)
		shift := Pt{uni(rng, -3, 3), uni(rng, -3, 3)}
		pts = wobble(resample(pts, rng), shift, 1, rng)
		pts = dedupe(pts)
		if len(pts) > MaxPointsPerPath {
			pts = pts[:MaxPointsPerPath]
		}
		if total+len(pts) > MaxTotalPoints {
			break
		}
		total += len(pts)
		out = append(out, path{color: s.Color, size: s.Size, pts: pts})

		if corrections < maxCorrections && len(pts) >= 20 && arcLen(pts) > 80 && rng.Float64() < 0.15 {
			if c := correction(pts, rng); len(c) >= 2 && total+len(c) <= MaxTotalPoints {
				total += len(c)
				corrections++
				out = append(out, path{color: s.Color, size: s.Size, pts: c, correction: true})
			}
		}
	}
	return out
}

// schedule times every path at speed scale (>1 = faster, shorter pauses).
func schedule(paths []path, scale float64, rng *rand.Rand) ([]Action, []pathEnd) {
	var acts []Action
	ends := make([]pathEnd, 0, len(paths))
	t := msDur(math.Max(120, uni(rng, 250, 700)/scale))
	for i, p := range paths {
		if i > 0 {
			var pause float64
			if p.correction {
				pause = uni(rng, 150, 400)
			} else {
				pause = uni(rng, 200, 900)
				if rng.Float64() < 0.12 {
					pause += uni(rng, 400, 900) // a moment to think
				}
			}
			t += msDur(math.Max(120, pause/scale))
		}
		first := len(acts)
		var end time.Duration
		acts, end = timePath(acts, p, t, scale, rng)
		ends = append(ends, pathEnd{first: first, at: end})
		t = end
	}
	return acts, ends
}

// timePath appends BEGIN, POINTS batches and END for p starting at t0.
func timePath(acts []Action, p path, t0 time.Duration, scale float64, rng *rand.Rand) ([]Action, time.Duration) {
	acts = append(acts, Action{At: t0, Frame: proto.Frame{Op: proto.OpBegin, Color: p.color, Size: p.size, Points: []proto.Point{toPoint(p.pts[0])}}})
	if len(p.pts) == 1 {
		end := t0 + BatchInterval
		return append(acts, Action{At: end, Frame: proto.Frame{Op: proto.OpEnd}}), end
	}
	speed := uni(rng, 500, 950) * scale // board units per second
	if p.correction {
		speed *= 0.7
	}
	speed = math.Min(speed, 3000)
	cum := make([]float64, len(p.pts))
	for i := 1; i < len(p.pts); i++ {
		cum[i] = cum[i-1] + dist(p.pts[i-1], p.pts[i])
	}
	total := cum[len(cum)-1]
	dur := math.Max(total/speed, 0.08) // seconds

	batch := 1
	var pending []proto.Point
	flushAt := func(k int) {
		for len(pending) > 0 {
			n := min(len(pending), proto.MaxPointsPerFrame)
			acts = append(acts, Action{At: t0 + time.Duration(k)*BatchInterval, Frame: proto.Frame{Op: proto.OpPoints, Points: pending[:n:n]}})
			pending = pending[n:]
		}
	}
	for i := 1; i < len(p.pts); i++ {
		u := 0.0
		if total > 0 {
			u = cum[i] / total
		}
		at := time.Duration(invEase(u) * dur * float64(time.Second))
		for at > time.Duration(batch)*BatchInterval {
			flushAt(batch)
			batch++
		}
		pending = append(pending, toPoint(p.pts[i]))
	}
	flushAt(batch)
	end := t0 + time.Duration(batch)*BatchInterval
	return append(acts, Action{At: end, Frame: proto.Frame{Op: proto.OpEnd}}), end
}

// ease maps time fraction to distance fraction: slow start and finish but
// never stopped (a mix of linear and a cosine ease-in/out).
func ease(x float64) float64 { return 0.55*x + 0.45*(0.5-0.5*math.Cos(math.Pi*x)) }

// invEase returns the time fraction at which distance fraction u is reached.
func invEase(u float64) float64 {
	lo, hi := 0.0, 1.0
	for range 24 {
		m := (lo + hi) / 2
		if ease(m) < u {
			lo = m
		} else {
			hi = m
		}
	}
	return (lo + hi) / 2
}

// openClosed leaves a closed shape a little open, or overshoots its start.
func openClosed(pts []Pt, rng *rand.Rand) []Pt {
	pts = append([]Pt(nil), pts...)
	if len(pts) < 4 || dist(pts[0], pts[len(pts)-1]) > 15 {
		return pts
	}
	if rng.Float64() < 0.55 {
		// stop short: trim 8–20 units off the end
		cut := uni(rng, 8, 20)
		for len(pts) > 3 && cut > 0 {
			d := dist(pts[len(pts)-2], pts[len(pts)-1])
			if d > cut {
				a, b := pts[len(pts)-2], pts[len(pts)-1]
				k := (d - cut) / d
				pts[len(pts)-1] = Pt{a.X + (b.X-a.X)*k, a.Y + (b.Y-a.Y)*k}
				break
			}
			cut -= d
			pts = pts[:len(pts)-1]
		}
		return pts
	}
	// overshoot: carry on past the start along the first segment
	d := dist(pts[0], pts[1])
	if d < 1 {
		return pts
	}
	k := math.Min(1, uni(rng, 6, 16)/d)
	return append(pts, Pt{pts[0].X + (pts[1].X-pts[0].X)*k, pts[0].Y + (pts[1].Y-pts[0].Y)*k})
}

// resample walks the polyline at human point spacing (steps of 2.5–7.5 units).
func resample(pts []Pt, rng *rand.Rand) []Pt {
	if len(pts) < 2 {
		return append([]Pt(nil), pts...)
	}
	out := []Pt{pts[0]}
	next := uni(rng, 2.5, 7.5)
	walked := 0.0
	for i := 1; i < len(pts); i++ {
		a, b := pts[i-1], pts[i]
		seg := dist(a, b)
		for seg > 0 && walked+seg >= next {
			k := (next - walked) / seg
			a = Pt{a.X + (b.X-a.X)*k, a.Y + (b.Y-a.Y)*k}
			seg = dist(a, b)
			out = append(out, a)
			walked = 0
			next = uni(rng, 2.5, 7.5)
		}
		walked += seg
	}
	if last := pts[len(pts)-1]; dist(out[len(out)-1], last) >= 1 {
		out = append(out, last)
	}
	return out
}

// wobble adds a slow random-walk drift (a shaky hand, ±~3 units) plus fine
// jitter, offset by shift, scaled by amp; points stay on the board.
func wobble(pts []Pt, shift Pt, amp float64, rng *rand.Rand) []Pt {
	var dx, dy, vx, vy float64
	out := make([]Pt, len(pts))
	for i, p := range pts {
		vx = vx*0.8 + rng.NormFloat64()*0.35
		vy = vy*0.8 + rng.NormFloat64()*0.35
		dx = math.Max(-3, math.Min(3, dx*0.92+vx))
		dy = math.Max(-3, math.Min(3, dy*0.92+vy))
		out[i] = Pt{
			clampF(p.X+shift.X+amp*(dx+uni(rng, -0.6, 0.6)), proto.BoardW),
			clampF(p.Y+shift.Y+amp*(dy+uni(rng, -0.6, 0.6)), proto.BoardH),
		}
	}
	return out
}

// dedupe drops points closer than MinPointDist to the previous kept point
// (in integer board coordinates, as they will be sent).
func dedupe(pts []Pt) []Pt {
	if len(pts) == 0 {
		return pts
	}
	out := []Pt{pts[0]}
	for _, p := range pts[1:] {
		if dist(toPt(toPoint(out[len(out)-1])), toPt(toPoint(p))) >= MinPointDist {
			out = append(out, p)
		}
	}
	return out
}

// correction is a short retrace of a 20–45 unit piece of pts, slightly
// offset, the way people touch up a line.
func correction(pts []Pt, rng *rand.Rand) []Pt {
	want := uni(rng, 20, 45)
	start := rng.IntN(len(pts) / 2)
	seg := []Pt{pts[start]}
	l := 0.0
	for i := start + 1; i < len(pts) && l < want; i++ {
		l += dist(pts[i-1], pts[i])
		seg = append(seg, pts[i])
	}
	off := Pt{uni(rng, -3.5, 3.5), uni(rng, -3.5, 3.5)}
	return dedupe(wobble(seg, off, 0.5, rng))
}

func toPoint(p Pt) proto.Point {
	return proto.Point{X: int16(math.Round(clampF(p.X, proto.BoardW))), Y: int16(math.Round(clampF(p.Y, proto.BoardH)))}
}

func toPt(p proto.Point) Pt { return Pt{float64(p.X), float64(p.Y)} }

func dist(a, b Pt) float64 { return math.Hypot(b.X-a.X, b.Y-a.Y) }

func arcLen(pts []Pt) float64 {
	l := 0.0
	for i := 1; i < len(pts); i++ {
		l += dist(pts[i-1], pts[i])
	}
	return l
}

func uni(rng *rand.Rand, lo, hi float64) float64 { return lo + rng.Float64()*(hi-lo) }

func msDur(ms float64) time.Duration { return time.Duration(ms * float64(time.Millisecond)) }
