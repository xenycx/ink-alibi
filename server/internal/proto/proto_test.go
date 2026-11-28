package proto

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"reflect"
	"testing"
)

func TestDecodeBeginClamps(t *testing.T) {
	b := []byte{OpBegin, 3, 2, 0, 0, 0, 0}
	binary.LittleEndian.PutUint16(b[3:], uint16(0xFFFF&-5)) // x = -5
	binary.LittleEndian.PutUint16(b[5:], 2000)              // y = 2000
	f, err := DecodeClientFrame(b)
	if err != nil {
		t.Fatal(err)
	}
	if f.Op != OpBegin || f.Color != 3 || f.Size != 2 || len(f.Points) != 1 {
		t.Fatalf("unexpected frame %+v", f)
	}
	if f.Points[0] != (Point{0, BoardH}) {
		t.Fatalf("not clamped: %+v", f.Points[0])
	}
}

func TestDecodeRejects(t *testing.T) {
	cases := map[string][]byte{
		"empty":         {},
		"unknown op":    {9},
		"log op":        {OpLog},
		"begin short":   {OpBegin, 1, 1, 0, 0, 0},
		"begin long":    {OpBegin, 1, 1, 0, 0, 0, 0, 0},
		"bad color":     {OpBegin, NumColors, 1, 0, 0, 0, 0},
		"bad size":      {OpBegin, 1, 4, 0, 0, 0, 0},
		"points n=0":    {OpPoints, 0},
		"points short":  {OpPoints, 2, 0, 0, 0, 0},
		"points n>64":   append([]byte{OpPoints, 65}, make([]byte, 65*4)...),
		"points trunc":  {OpPoints},
		"end with data": {OpEnd, 0},
		"undo data":     {OpUndo, 1},
		"clear data":    {OpClear, 1},
		"begin2 short":  {OpBegin2, 0, 0, 4, 1, 2, 3, 255, 0, 0, 0},
		"begin2 kind":   {OpBegin2, NumKinds, 0, 4, 1, 2, 3, 255, 0, 0, 0, 0},
		"begin2 flags":  {OpBegin2, 0, 1 << 7, 4, 1, 2, 3, 255, 0, 0, 0, 0},
		"begin2 w=0":    {OpBegin2, 0, 0, 0, 1, 2, 3, 255, 0, 0, 0, 0},
		"begin2 w big":  {OpBegin2, 0, 0, MaxWidth + 1, 1, 2, 3, 255, 0, 0, 0, 0},
		"points2 n=0":   {OpPoints2, 0},
		"points2 4byte": {OpPoints2, 1, 0, 0, 0, 0},
		"points2 n>64":  append([]byte{OpPoints2, 65}, make([]byte, 65*5)...),
		"fill short":    {OpFill, 1, 2, 3, 4, 5, 0, 0, 0},
		"fill long":     {OpFill, 1, 2, 3, 4, 5, 0, 0, 0, 0, 0},
	}
	for name, b := range cases {
		if _, err := DecodeClientFrame(b); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestRelayRoundTrip(t *testing.T) {
	frames := []Frame{
		{Op: OpBegin, Color: 15, Size: 3, Points: []Point{{1000, 750}}},
		{Op: OpPoints, Points: []Point{{1, 2}, {3, 4}, {999, 0}}},
		{Op: OpEnd},
		{Op: OpUndo},
		{Op: OpClear},
		{Op: OpBegin2, Kind: KindHighlighter, Flags: FlagDashed | FlagMirrorX | FlagPressure, Size: MaxWidth, RGBA: [4]byte{10, 20, 30, 128}, Points: []Point{{500, 375}}},
		{Op: OpPoints2, Points: []Point{{1, 2}, {3, 4}}, Pressure: []byte{0, 255}},
		{Op: OpFill, RGBA: [4]byte{255, 0, 0, 255}, Tol: 32, Points: []Point{{0, 750}}},
	}
	for _, f := range frames {
		cb, err := EncodeClientFrame(f)
		if err != nil {
			t.Fatal(err)
		}
		got, err := DecodeClientFrame(cb)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(normalize(got), normalize(f)) {
			t.Fatalf("client round trip: %+v != %+v", got, f)
		}
		rb, err := EncodeRelay(got, 255, 7)
		if err != nil {
			t.Fatal(err)
		}
		if rb[0] != f.Op || rb[1] != 255 || rb[2] != 7 {
			t.Fatalf("bad relay header %v", rb[:3])
		}
		if !bytes.Equal(rb[3:], cb[1:]) {
			t.Fatalf("relay payload differs from client payload")
		}
		rf, canvas, author, err := DecodeRelay(rb)
		if err != nil || canvas != 255 || author != 7 || !reflect.DeepEqual(normalize(rf), normalize(f)) {
			t.Fatalf("relay round trip: %+v %d %d %v", rf, canvas, author, err)
		}
	}
}

func normalize(f Frame) Frame {
	if len(f.Points) == 0 {
		f.Points = nil
	}
	return f
}

func TestLogRoundTrip(t *testing.T) {
	r1, _ := EncodeRelay(Frame{Op: OpBegin, Color: 1, Size: 0, Points: []Point{{5, 6}}}, 2, 2)
	r2, _ := EncodeRelay(Frame{Op: OpEnd}, 2, 2)
	entries := []LogEntry{{T: 0, Frame: r1}, {T: 1234, Frame: r2}}
	b := EncodeLog(LogReplay, 3, 60000, entries)
	if b[0] != OpLog {
		t.Fatal("op")
	}
	l, err := DecodeLog(b)
	if err != nil {
		t.Fatal(err)
	}
	if l.Kind != LogReplay || l.Round != 3 || l.DurationMs != 60000 || len(l.Entries) != 2 {
		t.Fatalf("header: %+v", l)
	}
	for i := range entries {
		if l.Entries[i].T != entries[i].T || !bytes.Equal(l.Entries[i].Frame, entries[i].Frame) {
			t.Fatalf("entry %d mismatch", i)
		}
	}
	// Empty log.
	e := EncodeLog(LogSnapshot, 1, 0, nil)
	if len(e) != LogHeaderSize {
		t.Fatalf("empty log size %d", len(e))
	}
	if l, err := DecodeLog(e); err != nil || len(l.Entries) != 0 {
		t.Fatalf("empty decode %v %v", l, err)
	}
	// Truncated / trailing garbage.
	if _, err := DecodeLog(b[:len(b)-1]); err == nil {
		t.Fatal("expected truncation error")
	}
	if _, err := DecodeLog(append(append([]byte{}, b...), 0)); err == nil {
		t.Fatal("expected trailing error")
	}
}

func TestParseClient(t *testing.T) {
	m, err := ParseClient([]byte(`{"t":"hello","v":1,"action":"join","code":"abcd","name":"Bo","settings":{"mode":"classic"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if m.T != TypeHello || m.V != 1 || m.Action != ActionJoin || m.Code != "abcd" || m.Name != "Bo" {
		t.Fatalf("%+v", m)
	}
	if !json.Valid(m.Settings) {
		t.Fatal("settings raw not kept")
	}
	for _, bad := range []string{``, `[]`, `{}`, `{"t":""}`, `{"t":5}`, `nope`} {
		if _, err := ParseClient([]byte(bad)); err == nil {
			t.Errorf("%q: expected error", bad)
		}
	}
}

func TestServerMessages(t *testing.T) {
	var m map[string]any
	if err := json.Unmarshal(ErrorMsg(ErrBadName), &m); err != nil || m["t"] != "error" || m["code"] != "bad_name" {
		t.Fatalf("error msg %v %v", m, err)
	}
	if _, ok := m["msg"]; ok {
		t.Fatal("msg should be omitted")
	}
	if string(PongMsg) != `{"t":"pong"}` || string(KickedMsg) != `{"t":"kicked"}` {
		t.Fatal("constant messages")
	}
	if string(ByeClosedMsg) != `{"t":"bye","reason":"closed"}` {
		t.Fatal(string(ByeClosedMsg))
	}
	if got := string(WelcomeMsg("", "", "ABCD", -1)); got != `{"t":"welcome","you":"","token":"","code":"ABCD","slot":-1}` {
		t.Fatal(got)
	}
	if got := string(NoticeMsg("ai_fallback", nil)); got != `{"t":"notice","key":"ai_fallback"}` {
		t.Fatal(got)
	}
}

func FuzzDecodeClientFrame(f *testing.F) {
	f.Add([]byte{OpBegin, 1, 1, 10, 0, 20, 0})
	f.Add([]byte{OpPoints, 1, 1, 0, 2, 0})
	f.Add([]byte{OpEnd})
	f.Add([]byte{OpUndo})
	f.Add([]byte{OpClear})
	f.Add([]byte{OpPoints, 64})
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, b []byte) {
		fr, err := DecodeClientFrame(b)
		if err != nil {
			return
		}
		// Valid frames re-encode to a relay frame and decode back identically.
		for _, p := range fr.Points {
			if p.X < 0 || p.X > BoardW || p.Y < 0 || p.Y > BoardH {
				t.Fatalf("unclamped point %+v", p)
			}
		}
		rb, err := EncodeRelay(fr, 1, 2)
		if err != nil {
			t.Fatalf("encode valid frame: %v", err)
		}
		back, c, a, err := DecodeRelay(rb)
		if err != nil || c != 1 || a != 2 || !reflect.DeepEqual(normalize(back), normalize(fr)) {
			t.Fatalf("relay round trip failed: %v", err)
		}
	})
}

func FuzzDecodeLog(f *testing.F) {
	f.Add(EncodeLog(LogReplay, 1, 10, []LogEntry{{T: 1, Frame: []byte{OpEnd, 1, 1}}}))
	f.Add([]byte{OpLog, 0, 0, 0, 0, 0, 0, 0, 255, 255, 255, 255})
	f.Fuzz(func(t *testing.T, b []byte) {
		l, err := DecodeLog(b)
		if err != nil {
			return
		}
		if !bytes.Equal(EncodeLog(l.Kind, l.Round, l.DurationMs, l.Entries), b) {
			t.Fatal("log re-encode mismatch")
		}
	})
}
