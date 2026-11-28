package hub

import (
	"strings"
	"testing"
	"time"

	"inkalibi/internal/proto"
)

func TestBucket(t *testing.T) {
	now := time.Unix(1000, 0)
	b := newBucket(1/0.7, 4) // chat limit
	for i := range 4 {
		if !b.allow(now, 1) {
			t.Fatalf("burst message %d denied", i)
		}
	}
	if b.allow(now, 1) {
		t.Fatal("5th message in burst allowed")
	}
	if b.allow(now.Add(600*time.Millisecond), 1) {
		t.Fatal("allowed before 700 ms")
	}
	if !b.allow(now.Add(710*time.Millisecond), 1) {
		t.Fatal("denied after 700 ms")
	}
	// Time going backwards must not mint tokens.
	if b.allow(now, 1) {
		t.Fatal("clock skew minted a token")
	}
}

func TestStrokeLimiter(t *testing.T) {
	now := time.Unix(1000, 0)
	l := newStrokeLimiter()
	n := 0
	for l.allow(now, 1) {
		n++
	}
	if n != strokeFramesBurst {
		t.Fatalf("frame burst = %d, want %d", n, strokeFramesBurst)
	}
	// One second later 80 more frames are available.
	n = 0
	later := now.Add(time.Second)
	for l.allow(later, 1) {
		n++
	}
	if n != strokeFramesPerSec {
		t.Fatalf("frames after 1s = %d, want %d", n, strokeFramesPerSec)
	}
	// Points: 2500/s; a 64-point frame is denied once the budget is spent
	// without consuming a frame token.
	l = newStrokeLimiter()
	pts := 0
	for l.allow(now, 64) {
		pts += 64
	}
	if pts > strokePointsBurst || pts < strokePointsBurst-64 {
		t.Fatalf("points burst = %d", pts)
	}
	if !l.allow(now, 0) {
		t.Fatal("point-free frame denied although frame tokens remain")
	}
}

func TestIPLimiter(t *testing.T) {
	now := time.Unix(1000, 0)
	l := newIPLimiter(5/60.0, 5)
	for i := range 5 {
		if !l.allow("1.2.3.4", now) {
			t.Fatalf("creation %d denied", i)
		}
	}
	if l.allow("1.2.3.4", now) {
		t.Fatal("6th creation in a minute allowed")
	}
	if !l.allow("5.6.7.8", now) {
		t.Fatal("other IP denied")
	}
	if !l.allow("1.2.3.4", now.Add(13*time.Second)) {
		t.Fatal("not refilled after 12 s")
	}
	// Idle entries are pruned.
	if !l.allow("9.9.9.9", now.Add(10*time.Minute)) {
		t.Fatal("deny after idle")
	}
	if l.size() != 1 {
		t.Fatalf("expected pruned map, size %d", l.size())
	}
}

func TestCleanName(t *testing.T) {
	ok := map[string]string{
		"Alice":                   "Alice",
		"  Bob  ":                 "Bob",
		"a   b\t\tc":              "a b c",
		"Zoë":                     "Zoë",
		"ნინო":                    "ნინო",
		"x​y":                     "xy", // zero-width space (Cf) stripped
		"ab\x00\x07cd":            "abcd",
		"1234567890123456":        "1234567890123456",
		"‮evil":                   "evil", // bidi override stripped
		"    spaced 　 ":           "spaced",
		"emoji🎨":                  "emoji🎨",
		"\xffbad\xfeutf8":         "badutf8",
		"twelve chars long ok!":   "",
		"":                        "",
		"   ":                     "",
		"​​":                      "",
		"12345678901234567":       "",
		strings.Repeat("a", 5000): "",
	}
	for in, want := range ok {
		got, valid := cleanName(in)
		if want == "" {
			if valid {
				t.Errorf("cleanName(%q) = %q, want invalid", in, got)
			}
			continue
		}
		if !valid || got != want {
			t.Errorf("cleanName(%q) = %q,%v want %q", in, got, valid, want)
		}
	}
	if nameKey("ALICE") != nameKey("alice") {
		t.Fatal("name key not case-insensitive")
	}
}

func TestCleanText(t *testing.T) {
	if s, ok := cleanText("  hi\nthere\x00 ", 200); !ok || s != "hi there" {
		t.Fatalf("got %q %v", s, ok)
	}
	if _, ok := cleanText(strings.Repeat("я", 201), 200); ok {
		t.Fatal("201 runes accepted")
	}
	if s, ok := cleanText(strings.Repeat("я", 200), 200); !ok || len([]rune(s)) != 200 {
		t.Fatal("200 runes rejected")
	}
	if _, ok := cleanText(" \t\n", 200); ok {
		t.Fatal("blank accepted")
	}
}

func TestSettingsLimits(t *testing.T) {
	if err := checkSettingsLimits(make([]string, 500), ""); err != nil {
		t.Fatal(err)
	}
	if checkSettingsLimits(make([]string, 501), "") == nil {
		t.Fatal("501 custom prompts accepted")
	}
	if checkSettingsLimits([]string{strings.Repeat("x", 81)}, "") == nil {
		t.Fatal("81-rune prompt accepted")
	}
	if err := checkSettingsLimits([]string{"  " + strings.Repeat("x", 80) + "  "}, ""); err != nil {
		t.Fatal("80 runes + spaces rejected")
	}
	if checkSettingsLimits(nil, strings.Repeat("t", 61)) == nil {
		t.Fatal("61-rune theme accepted")
	}
}

func TestCodes(t *testing.T) {
	seen := map[string]bool{}
	for range 2000 {
		c := randomCode()
		if len(c) != 4 {
			t.Fatalf("bad length %q", c)
		}
		for _, r := range c {
			if !strings.ContainsRune(codeAlphabet, r) {
				t.Fatalf("bad char in %q", c)
			}
		}
		seen[c] = true
	}
	if len(seen) < 1900 {
		t.Fatalf("codes not random enough: %d distinct of 2000", len(seen))
	}
	if strings.ContainsAny(codeAlphabet, "IO") {
		t.Fatal("alphabet contains I or O")
	}
	// newCode skips taken codes and gives up eventually.
	taken := map[string]bool{}
	for range 50 {
		c, err := newCode(func(s string) bool { return taken[s] })
		if err != nil || taken[c] {
			t.Fatal("duplicate code")
		}
		taken[c] = true
	}
	if _, err := newCode(func(string) bool { return true }); err == nil {
		t.Fatal("expected exhaustion error")
	}
	if c, ok := normalizeCode(" abcd "); !ok || c != "ABCD" {
		t.Fatalf("normalize %q %v", c, ok)
	}
	for _, bad := range []string{"ABC", "ABCDE", "ABIO", "AB1D", "ÄBCD"} {
		if _, ok := normalizeCode(bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}
	if id := newPlayerID(); len(id) != 8 || strings.ToLower(id) != id {
		t.Fatalf("player id %q", id)
	}
	tok := newToken()
	if !validToken(tok) || validToken(tok[:31]) || validToken("G"+tok[1:]) {
		t.Fatalf("token %q", tok)
	}
}

func relay(t *testing.T, f proto.Frame) []byte {
	t.Helper()
	b, err := proto.EncodeRelay(f, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestStrokeStore(t *testing.T) {
	end := relay(t, proto.Frame{Op: proto.OpEnd})
	entry := proto.LogEntrySize(len(end))

	s := newStrokeStore(10*entry, 25*entry)
	if s.add(0, end) {
		t.Fatal("stored without a round")
	}
	s.startRound(1)
	for i := range 12 {
		ok := s.add(uint32(i), end)
		if ok != (i < 10) {
			t.Fatalf("frame %d stored=%v", i, ok)
		}
	}
	s.setDuration(1, 5000)
	l, err := proto.DecodeLog(s.encode(proto.LogReplay, 1, 0))
	if err != nil || len(l.Entries) != 10 || l.DurationMs != 5000 || l.Round != 1 || l.Kind != proto.LogReplay {
		t.Fatalf("round 1 log: %+v %v", l, err)
	}
	// Rounds 2 and 3 fill the room cap; round 1 (oldest) is dropped first.
	s.startRound(2)
	for range 10 {
		s.add(1, end)
	}
	s.startRound(3)
	for i := range 10 {
		if !s.add(1, end) {
			t.Fatalf("round 3 frame %d not stored", i)
		}
	}
	if s.total > 25*entry {
		t.Fatalf("total %d over cap", s.total)
	}
	if l, _ := proto.DecodeLog(s.encode(proto.LogReplay, 1, 0)); len(l.Entries) != 0 {
		t.Fatal("dropped round still replayable")
	}
	if l, _ := proto.DecodeLog(s.encode(proto.LogReplay, 2, 0)); len(l.Entries) != 10 {
		t.Fatal("round 2 lost")
	}
	// Snapshot of the running round reports at least the elapsed time.
	if l, _ := proto.DecodeLog(s.encode(proto.LogSnapshot, 3, 99999)); l.DurationMs != 99999 || len(l.Entries) != 10 {
		t.Fatalf("snapshot %+v", l)
	}
	// Frames are copied.
	buf := relay(t, proto.Frame{Op: proto.OpUndo})
	s.reset()
	s.startRound(1)
	s.add(0, buf)
	buf[0] = 99
	if l, _ := proto.DecodeLog(s.encode(proto.LogSnapshot, 1, 0)); l.Entries[0].Frame[0] != proto.OpUndo {
		t.Fatal("store aliases caller buffer")
	}
	// Restarting a round clears it.
	s.startRound(1)
	if l, _ := proto.DecodeLog(s.encode(proto.LogSnapshot, 1, 0)); len(l.Entries) != 0 {
		t.Fatal("restarted round not empty")
	}
	if len(s.rounds) != 1 {
		t.Fatal("duplicate round logs")
	}
}

func TestMsSince(t *testing.T) {
	now := time.Unix(1000, 0)
	if msSince(time.Time{}, now) != 0 || msSince(now.Add(time.Second), now) != 0 {
		t.Fatal("expected clamp to 0")
	}
	if msSince(now.Add(-1500*time.Millisecond), now) != 1500 {
		t.Fatal("bad ms")
	}
}
