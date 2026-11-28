package aidraw

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"

	"inkalibi/internal/proto"
)

// Pt is a board point (floating point until it is sent).
type Pt struct{ X, Y float64 }

// Stroke is one validated model stroke: a base colour 1..15, a size index
// 0..3 and 1..MaxStrokePoints board points.
type Stroke struct {
	Color  byte
	Size   byte
	Points []Pt
}

// Output limits.
const (
	MaxStrokes      = 40
	MaxStrokePoints = 80
	MaxColors       = 5 // distinct colours kept; extra colours become black
	DefaultSize     = 1
	colorBlack      = 1
)

// ColorNames maps colour names to base palette indices (web/src/canvas/palette.ts).
var ColorNames = map[string]byte{
	"black": 1, "white": 2, "grey": 3, "gray": 3, "red": 4, "orange": 5,
	"yellow": 6, "green": 7, "lightgreen": 7, "darkgreen": 8, "teal": 9, "cyan": 9,
	"blue": 10, "purple": 11, "violet": 11, "pink": 12, "magenta": 12, "brown": 13,
	"peach": 14, "skin": 14, "beige": 14, "navy": 15, "darkblue": 15,
}

type rawStroke struct {
	C      json.RawMessage `json:"c"`
	Color  json.RawMessage `json:"color"`
	S      json.RawMessage `json:"s"`
	Size   json.RawMessage `json:"size"`
	P      json.RawMessage `json:"p"`
	Points json.RawMessage `json:"points"`
}

// Parse extracts the JSON object from a model reply (tolerating code fences
// and prose around it), validates it and clamps every value into range.
// Strokes without a usable point are dropped; if none survive it returns
// ErrBadOutput. Drawings the model made too small (or in a 0..100 grid) are
// scaled up around the board centre.
func Parse(text string) ([]Stroke, error) {
	obj := extractJSON(text)
	if obj == "" {
		return nil, ErrBadOutput
	}
	var list []rawStroke
	var wrapped struct {
		Strokes []rawStroke `json:"strokes"`
	}
	if strings.HasPrefix(obj, "[") {
		if json.Unmarshal([]byte(obj), &list) != nil {
			return nil, ErrBadOutput
		}
	} else {
		if json.Unmarshal([]byte(obj), &wrapped) != nil {
			return nil, ErrBadOutput
		}
		list = wrapped.Strokes
	}
	out := make([]Stroke, 0, min(len(list), MaxStrokes))
	for _, rs := range list {
		if len(out) >= MaxStrokes {
			break
		}
		pts := parsePoints(firstNonEmpty(rs.P, rs.Points))
		if len(pts) == 0 {
			continue
		}
		out = append(out, Stroke{
			Color:  parseColor(firstNonEmpty(rs.C, rs.Color)),
			Size:   parseSize(firstNonEmpty(rs.S, rs.Size)),
			Points: pts,
		})
	}
	if len(out) == 0 {
		return nil, ErrBadOutput
	}
	limitColors(out)
	normalize(out)
	return out, nil
}

// extractJSON returns the outermost {...} (or [...]) of text, "" if none.
func extractJSON(text string) string {
	text = strings.TrimSpace(text)
	// Reasoning models may emit <think>…</think> first.
	if i := strings.LastIndex(text, "</think>"); i >= 0 {
		text = text[i+len("</think>"):]
	}
	open, close := strings.IndexByte(text, '{'), strings.LastIndexByte(text, '}')
	if open < 0 || close <= open {
		open, close = strings.IndexByte(text, '['), strings.LastIndexByte(text, ']')
		if open < 0 || close <= open {
			return ""
		}
	}
	return text[open : close+1]
}

func firstNonEmpty(a, b json.RawMessage) json.RawMessage {
	if len(a) > 0 && string(a) != "null" {
		return a
	}
	return b
}

func parseColor(raw json.RawMessage) byte {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		k := strings.ToLower(strings.NewReplacer(" ", "", "-", "", "_", "").Replace(strings.TrimSpace(s)))
		if c, ok := ColorNames[k]; ok {
			return c
		}
		if n, err := strconv.Atoi(k); err == nil {
			return clampColor(n)
		}
		return colorBlack
	}
	var f float64
	if json.Unmarshal(raw, &f) == nil {
		return clampColor(int(f))
	}
	return colorBlack
}

// clampColor keeps base drawing colours; the eraser (0) and anything out of
// range become black.
func clampColor(n int) byte {
	if n < 1 || n >= 16 {
		return colorBlack
	}
	return byte(n)
}

func parseSize(raw json.RawMessage) byte {
	var f float64
	if json.Unmarshal(raw, &f) != nil {
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return DefaultSize
		}
		n, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
		if err != nil {
			return DefaultSize
		}
		f = n
	}
	if math.IsNaN(f) {
		return DefaultSize
	}
	n := int(math.Round(f))
	return byte(max(0, min(proto.NumSizes-1, n)))
}

// parsePoints accepts [[x,y],...], [{"x":..,"y":..},...] or a flat
// [x,y,x,y,...] list; values are clamped to the board.
func parsePoints(raw json.RawMessage) []Pt {
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) != nil || len(items) == 0 {
		return nil
	}
	var pts []Pt
	add := func(x, y float64) {
		if len(pts) < MaxStrokePoints && finite(x) && finite(y) {
			pts = append(pts, Pt{clampF(x, proto.BoardW), clampF(y, proto.BoardH)})
		}
	}
	var flat []float64
	if json.Unmarshal(raw, &flat) == nil {
		for i := 0; i+1 < len(flat); i += 2 {
			add(flat[i], flat[i+1])
		}
		return pts
	}
	for _, it := range items {
		var pair []float64
		if json.Unmarshal(it, &pair) == nil && len(pair) >= 2 {
			add(pair[0], pair[1])
			continue
		}
		var obj struct{ X, Y *float64 }
		if json.Unmarshal(it, &obj) == nil && obj.X != nil && obj.Y != nil {
			add(*obj.X, *obj.Y)
		}
	}
	return pts
}

func finite(f float64) bool { return !math.IsNaN(f) && !math.IsInf(f, 0) }

func clampF(v, hi float64) float64 { return math.Max(0, math.Min(hi, v)) }

// limitColors keeps at most MaxColors distinct colours (first come); the
// rest are drawn in black.
func limitColors(ss []Stroke) {
	seen := map[byte]bool{colorBlack: true}
	for i := range ss {
		c := ss[i].Color
		if seen[c] {
			continue
		}
		if len(seen) >= MaxColors {
			ss[i].Color = colorBlack
			continue
		}
		seen[c] = true
	}
}

// normalize scales a drawing whose bounding box is small (e.g. the model used
// a 0..100 grid) up to about 70% of the board, centred.
func normalize(ss []Stroke) {
	minX, minY, maxX, maxY := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, s := range ss {
		for _, p := range s.Points {
			minX, maxX = math.Min(minX, p.X), math.Max(maxX, p.X)
			minY, maxY = math.Min(minY, p.Y), math.Max(maxY, p.Y)
		}
	}
	w, h := maxX-minX, maxY-minY
	if w >= 200 || h >= 160 {
		return
	}
	k := math.Min(0.7*proto.BoardW/math.Max(w, 1), 0.7*proto.BoardH/math.Max(h, 1))
	k = math.Min(k, 12)
	cx, cy := (minX+maxX)/2, (minY+maxY)/2
	for i := range ss {
		for j := range ss[i].Points {
			p := &ss[i].Points[j]
			p.X = clampF(proto.BoardW/2+(p.X-cx)*k, proto.BoardW)
			p.Y = clampF(proto.BoardH/2+(p.Y-cy)*k, proto.BoardH)
		}
	}
}
