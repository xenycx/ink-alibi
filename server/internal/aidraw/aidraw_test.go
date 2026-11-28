package aidraw

import (
	"context"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"inkalibi/internal/imagegen"
	"inkalibi/internal/proto"
)

func TestParseClamps(t *testing.T) {
	text := "Sure! Here is my drawing:\n```json\n" + `{"strokes":[
		{"c":"Dark Green","s":7,"p":[[-50,20],[1200,900],[500,"x"],[300,300]]},
		{"color":0,"size":-2,"points":[{"x":10,"y":10},{"x":990,"y":740}]},
		{"c":"red","s":"2","p":[100,100,200,200,300]},
		{"c":"nope","p":[]},
		{"c":99,"s":1.4,"p":[[400,400],["bad",1]]}
	]}` + "\n```"
	ss, err := Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	if len(ss) != 4 {
		t.Fatalf("strokes = %d, want 4 (empty stroke dropped)", len(ss))
	}
	if ss[0].Color != 8 || ss[0].Size != 3 {
		t.Errorf("stroke 0 colour/size = %d/%d, want 8/3", ss[0].Color, ss[0].Size)
	}
	if p := ss[0].Points[0]; p.X != 0 || p.Y != 20 {
		t.Errorf("clamped point = %+v", p)
	}
	if p := ss[0].Points[1]; p.X != proto.BoardW || p.Y != proto.BoardH {
		t.Errorf("clamped point = %+v", p)
	}
	if len(ss[0].Points) != 3 {
		t.Errorf("bad pair not dropped: %d points", len(ss[0].Points))
	}
	if ss[1].Color != 1 || ss[1].Size != 0 {
		t.Errorf("eraser/negative size not clamped: %d/%d", ss[1].Color, ss[1].Size)
	}
	if ss[2].Color != 4 || ss[2].Size != 2 || len(ss[2].Points) != 2 {
		t.Errorf("flat list stroke = %+v", ss[2])
	}
	if ss[3].Color != 1 || ss[3].Size != 1 || len(ss[3].Points) != 1 {
		t.Errorf("out-of-range colour stroke = %+v", ss[3])
	}
	for _, s := range ss {
		for _, p := range s.Points {
			if p.X < 0 || p.X > proto.BoardW || p.Y < 0 || p.Y > proto.BoardH {
				t.Fatalf("point off board: %+v", p)
			}
		}
	}
}

func TestParseRejectsGarbage(t *testing.T) {
	for _, s := range []string{"", "no json here", `{"strokes":[]}`, `{"strokes":[{"p":[]}]}`, `{"strokes":"x"}`} {
		if _, err := Parse(s); !errors.Is(err, ErrBadOutput) {
			t.Errorf("Parse(%q) err = %v, want ErrBadOutput", s, err)
		}
	}
}

func TestParseCapsAndColours(t *testing.T) {
	type st struct {
		C string      `json:"c"`
		P [][]float64 `json:"p"`
	}
	var in struct {
		Strokes []st `json:"strokes"`
	}
	colors := []string{"red", "blue", "green", "yellow", "purple", "pink", "brown"}
	for i := range 60 {
		pts := make([][]float64, 200)
		for j := range pts {
			pts[j] = []float64{float64(100 + j*4), float64(100 + i*10)}
		}
		in.Strokes = append(in.Strokes, st{C: colors[i%len(colors)], P: pts})
	}
	b, _ := json.Marshal(in)
	ss, err := Parse(string(b))
	if err != nil {
		t.Fatal(err)
	}
	if len(ss) != MaxStrokes {
		t.Errorf("strokes = %d, want %d", len(ss), MaxStrokes)
	}
	distinct := map[byte]bool{}
	for _, s := range ss {
		if len(s.Points) > MaxStrokePoints {
			t.Fatalf("stroke has %d points", len(s.Points))
		}
		distinct[s.Color] = true
	}
	if len(distinct) > MaxColors {
		t.Errorf("%d distinct colours, want <= %d", len(distinct), MaxColors)
	}
}

func TestParseScalesTinyDrawing(t *testing.T) {
	ss, err := Parse(`{"strokes":[{"p":[[10,10],[60,10],[60,50]]}]}`)
	if err != nil {
		t.Fatal(err)
	}
	minX, maxX := 1e9, -1e9
	for _, p := range ss[0].Points {
		minX, maxX = min(minX, p.X), max(maxX, p.X)
	}
	if maxX-minX < 400 {
		t.Errorf("tiny drawing not scaled up: width %.0f", maxX-minX)
	}
}

// rateSim mirrors hub's strokeLimiter (80 frames/s burst 120, 2500 pts/s burst 2500).
type rateSim struct {
	frames, points float64
	last           time.Duration
}

func (r *rateSim) allow(at time.Duration, pts int) bool {
	dt := (at - r.last).Seconds()
	r.last = at
	r.frames = min(120, r.frames+dt*80)
	r.points = min(2500, r.points+dt*2500)
	if r.frames < 1 || r.points < float64(pts) {
		return false
	}
	r.frames--
	r.points -= float64(pts)
	return true
}

func checkPlan(t *testing.T, acts []Action, budget time.Duration) {
	t.Helper()
	if len(acts) == 0 {
		t.Fatal("empty plan")
	}
	sim := &rateSim{frames: 120, points: 2500}
	open := false
	total := 0
	var prev time.Duration
	var last proto.Point
	for i, a := range acts {
		if a.At < prev {
			t.Fatalf("action %d goes back in time", i)
		}
		if a.At > budget {
			t.Fatalf("action %d at %v exceeds budget %v", i, a.At, budget)
		}
		prev = a.At
		if !sim.allow(a.At, len(a.Frame.Points)) {
			t.Fatalf("action %d at %v would be rate limited", i, a.At)
		}
		if _, err := proto.EncodeClientFrame(a.Frame); err != nil {
			t.Fatalf("action %d does not encode: %v", i, err)
		}
		for _, p := range a.Frame.Points {
			if p.X < 0 || p.X > proto.BoardW || p.Y < 0 || p.Y > proto.BoardH {
				t.Fatalf("point off board: %+v", p)
			}
		}
		switch a.Frame.Op {
		case proto.OpBegin:
			if open {
				t.Fatal("BEGIN while a stroke is open")
			}
			if c := a.Frame.Color; c < 1 || c > 15 {
				t.Fatalf("colour %d", c)
			}
			open = true
			last = a.Frame.Points[0]
			total++
		case proto.OpPoints:
			if !open {
				t.Fatal("POINTS outside a stroke")
			}
			for _, p := range a.Frame.Points {
				dx, dy := float64(p.X-last.X), float64(p.Y-last.Y)
				if d := dx*dx + dy*dy; d < MinPointDist*MinPointDist || d > 40*40 {
					t.Fatalf("point spacing %v (from %+v to %+v)", d, last, p)
				}
				last = p
			}
			total += len(a.Frame.Points)
		case proto.OpEnd:
			if !open {
				t.Fatal("END without BEGIN")
			}
			open = false
		default:
			t.Fatalf("unexpected op %d", a.Frame.Op)
		}
	}
	if open {
		t.Fatal("plan ends with an open stroke")
	}
	if total > MaxTotalPoints {
		t.Fatalf("%d points", total)
	}
}

func TestHumanizeStub(t *testing.T) {
	ss, err := Parse(StubJSON)
	if err != nil {
		t.Fatal(err)
	}
	for seed := range uint64(20) {
		rng := rand.New(rand.NewPCG(seed, 7))
		acts := Humanize(ss, 40*time.Second, rng)
		checkPlan(t, acts, 40*time.Second)
		begins := 0
		for _, a := range acts {
			if a.Frame.Op == proto.OpBegin {
				begins++
			}
		}
		if begins < len(ss) {
			t.Fatalf("seed %d: %d strokes drawn of %d", seed, begins, len(ss))
		}
		// Pauses between strokes exist: the first BEGIN is not at 0 and
		// consecutive strokes are separated.
		if acts[0].At < 120*time.Millisecond {
			t.Fatalf("first stroke starts at %v", acts[0].At)
		}
	}
}

func TestHumanizeFitsTightBudget(t *testing.T) {
	// A big drawing: 40 long strokes across the board.
	var ss []Stroke
	for i := range 40 {
		y := float64(20 + i*18)
		ss = append(ss, Stroke{Color: 1, Size: 1, Points: []Pt{{0, y}, {500, y + 5}, {1000, y}}})
	}
	for _, budget := range []time.Duration{5 * time.Second, 12 * time.Second, 30 * time.Second} {
		acts := Humanize(ss, budget, rand.New(rand.NewPCG(1, 2)))
		checkPlan(t, acts, budget)
	}
}

func TestHumanizeEdgeOfBoard(t *testing.T) {
	ss := []Stroke{
		{Color: 4, Size: 1, Points: []Pt{{0, 0}, {1000, 0}, {1000, 750}, {0, 750}, {0, 2}}},
		{Color: 1, Size: 0, Points: []Pt{{500, 375}}}, // a dot
	}
	for seed := range uint64(30) {
		checkPlan(t, Humanize(ss, 20*time.Second, rand.New(rand.NewPCG(seed, seed))), 20*time.Second)
	}
}

func TestClientDraw(t *testing.T) {
	var gotPath, gotAuth string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		resp, _ := json.Marshal(map[string]any{"success": true, "result": map[string]any{"response": StubJSON}})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(resp)
	}))
	defer srv.Close()
	old := BaseURL
	BaseURL = srv.URL + "/"
	defer func() { BaseURL = old }()

	c := &Client{HTTP: srv.Client(), Creds: func() imagegen.Creds { return imagegen.Creds{AccountID: "acc", Token: "tok"} }}
	ss, err := c.Draw(context.Background(), Request{Subject: "house", Budget: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if len(ss) == 0 {
		t.Fatal("no strokes")
	}
	if gotPath != "/acc/ai/run/"+DefaultModel || gotAuth != "Bearer tok" {
		t.Errorf("path %q auth %q", gotPath, gotAuth)
	}
	msgs, _ := gotBody["messages"].([]any)
	if len(msgs) != 2 || !strings.Contains(msgs[0].(map[string]any)["content"].(string), "NEVER write the word") {
		t.Errorf("messages = %v", msgs)
	}

	if _, err := c.Draw(context.Background(), Request{Model: "not a model"}); !errors.Is(err, ErrBadModel) {
		t.Errorf("bad model err = %v", err)
	}
	none := &Client{Creds: func() imagegen.Creds { return imagegen.Creds{} }}
	if _, err := none.Draw(context.Background(), Request{}); !errors.Is(err, ErrUnavailable) {
		t.Errorf("no creds err = %v", err)
	}
}

func TestResponseTextShapes(t *testing.T) {
	for _, raw := range []string{
		`{"result":{"response":"{\"strokes\":[]}"}}`,
		`{"result":{"response":{"strokes":[]}}}`,
		`{"result":{"choices":[{"message":{"content":"{\"strokes\":[]}"}}]}}`,
	} {
		s, err := responseText([]byte(raw))
		if err != nil || !strings.Contains(s, "strokes") {
			t.Errorf("responseText(%s) = %q, %v", raw, s, err)
		}
	}
}
