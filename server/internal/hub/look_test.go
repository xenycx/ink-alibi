package hub

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"inkalibi/internal/game"
	"inkalibi/internal/look"
	"inkalibi/internal/store"
)

func avatarOf(v game.RoomView, id string) (string, bool) {
	for _, p := range v.Players {
		if p.ID == id {
			return p.Avatar, true
		}
	}
	return "", false
}

func helloAv(c *testClient, action, code, name, avatar string) welcome {
	c.t.Helper()
	c.sendJSON(map[string]any{"t": "hello", "v": 1, "action": action, "code": code, "name": name, "avatar": avatar})
	m := c.nextType("welcome")
	var w welcome
	if err := json.Unmarshal(m.data, &w); err != nil {
		c.t.Fatal(err)
	}
	return w
}

func TestAvatars(t *testing.T) {
	h, srv := newTestHub(t)
	host := dial(t, srv)
	wh := helloAv(host, "create", "", "Host", "Cool_Seed-1")
	two := dial(t, srv)
	w2 := helloAv(two, "join", wh.Code, "Two", "bad seed!") // invalid: ignored, default = id
	three := dial(t, srv)
	w3 := helloAv(three, "join", wh.Code, "Three", "")
	four := dial(t, srv)
	w4 := hello(four, "join", wh.Code, "Four", "")

	v := host.nextState("all four", 5*time.Second, func(v game.RoomView) bool { return len(v.Players) == 4 })
	for id, want := range map[string]string{wh.You: "Cool_Seed-1", w2.You: w2.You, w3.You: w3.You, w4.You: w4.You} {
		if got, _ := avatarOf(v, id); got != want {
			t.Fatalf("avatar of %s = %q want %q", id, got, want)
		}
	}

	// change in the lobby
	two.sendJSON(map[string]any{"t": "avatar", "seed": "Zed_2"})
	host.nextState("avatar changed", 5*time.Second, func(v game.RoomView) bool { a, _ := avatarOf(v, w2.You); return a == "Zed_2" })
	for _, bad := range []any{"", "has space", "x/y", "<svg>", "0123456789012345678901234567890123", 42} {
		two.sendJSON(map[string]any{"t": "avatar", "seed": bad})
		two.expectError("bad_request")
	}

	// kept across resume
	_ = two.conn.Close()
	two.expectClosed()
	two = dial(t, srv)
	hello(two, "resume", wh.Code, "", w2.Token)
	if a, _ := avatarOf(two.nextState("resumed", 5*time.Second, func(game.RoomView) bool { return true }), w2.You); a != "Zed_2" {
		t.Fatalf("avatar after resume = %q", a)
	}

	// in game: bad_phase; departed players keep theirs
	if err := h.Act(wh.Code, AdminAction{Type: "start"}); err != nil {
		t.Fatal(err)
	}
	host.nextState("reveal", 5*time.Second, func(v game.RoomView) bool { return v.Phase == game.PhaseReveal })
	two.sendJSON(map[string]any{"t": "avatar", "seed": "Again"})
	two.expectError("bad_phase")
	two.sendJSON(map[string]any{"t": "leave"})
	v = host.nextState("departed keeps avatar", 5*time.Second, func(v game.RoomView) bool {
		for _, p := range v.Players {
			if p.ID == w2.You {
				return !p.Connected && p.Avatar == "Zed_2"
			}
		}
		return false
	})

	// gameover carries a non-nil awards list (the leave may already have
	// decided the game)
	if v.Phase != game.PhaseGameOver {
		if err := h.Act(wh.Code, AdminAction{Type: "end"}); err != nil {
			t.Fatal(err)
		}
		v = host.nextState("gameover", 5*time.Second, func(v game.RoomView) bool { return v.Phase == game.PhaseGameOver })
	}
	if v.End == nil || v.End.Awards == nil {
		t.Fatalf("end view %+v", v.End)
	}
}

func newLookHub(t *testing.T) (*Hub, *httptest.Server) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	packs, err := look.OpenPacks(filepath.Join(st.Dir(), "sounds"))
	if err != nil {
		t.Fatal(err)
	}
	h, srv := newTestHubCfg(t, Config{
		Store: st, Sounds: packs, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		MaxConnsPerIP: 1000, MaxRoomsPerIP: 1000, ConnPerSec: 1000, ConnBurst: 1000, LookupPerSec: 1000, LookupBurst: 1000,
	})
	return h, srv
}

func lookOf(t *testing.T, m wsMsg) look.View {
	t.Helper()
	var s struct {
		Look look.View `json:"look"`
	}
	if err := json.Unmarshal(m.data, &s); err != nil {
		t.Fatal(err)
	}
	return s.Look
}

func TestLookSentAndBroadcast(t *testing.T) {
	h, srv := newLookHub(t)
	a := dial(t, srv)
	a.sendJSON(map[string]any{"t": "hello", "v": 1, "action": "create", "name": "Ann"})
	// welcome first, then the look
	first := a.next("first message", 5*time.Second, func(wsMsg) bool { return true })
	if first.t != "welcome" {
		t.Fatalf("first message %q", first.t)
	}
	lv := lookOf(t, a.nextType("look"))
	if lv.AvatarStyle != "thumbs" || lv.Animation != "subtle" || lv.Sounds.Pack != "builtin" || lv.Sounds.Files == nil || lv.Sounds.Version == 0 {
		t.Fatalf("initial look %+v", lv)
	}
	// a socket in another room and one that never said hello also get broadcasts
	b := dial(t, srv)
	b.sendJSON(map[string]any{"t": "hello", "v": 1, "action": "create", "name": "Ben"})
	b.nextType("look")
	idle := dial(t, srv)
	time.Sleep(50 * time.Millisecond) // let the idle socket register

	style, anim := "lorelei", "lively"
	if err := h.SetLook(&style, &anim, nil); err != nil {
		t.Fatal(err)
	}
	for _, c := range []*testClient{a, b, idle} {
		lv := lookOf(t, c.nextType("look"))
		if lv.AvatarStyle != "lorelei" || lv.Animation != "lively" {
			t.Fatalf("broadcast look %+v", lv)
		}
	}
	if got := h.cfg.Store.Config().Look; got.AvatarStyle != "lorelei" || got.Animation != "lively" {
		t.Fatalf("persisted look %+v", got)
	}

	bad := "nope"
	var le *look.Error
	if err := h.SetLook(&bad, nil, nil); !errors.As(err, &le) || le.Code != "bad_avatar_style" {
		t.Fatalf("bad style err %v", err)
	}
	if err := h.SetLook(nil, &bad, nil); !errors.Is(err, look.ErrBadAnim) {
		t.Fatalf("bad anim err %v", err)
	}
	if err := h.SetLook(nil, nil, &bad); !errors.Is(err, look.ErrUnknownPack) {
		t.Fatalf("bad pack err %v", err)
	}

	// pack changes bump the version and are broadcast
	id, err := h.CreateSoundPack("Spooky")
	if err != nil {
		t.Fatal(err)
	}
	v1 := lookOf(t, a.nextType("look")).Sounds.Version
	if err := h.PutSound(id, "join", append([]byte("OggS"), make([]byte, 16)...)); err != nil {
		t.Fatal(err)
	}
	if v2 := lookOf(t, a.nextType("look")).Sounds.Version; v2 <= v1 {
		t.Fatalf("version %d -> %d", v1, v2)
	}
	if err := h.SetLook(nil, nil, &id); err != nil {
		t.Fatal(err)
	}
	lv = lookOf(t, a.nextType("look"))
	if lv.Sounds.Pack != id || lv.Sounds.Files["join"] == "" {
		t.Fatalf("active pack look %+v", lv)
	}
	if pv := h.LookView(); pv.Sounds.Files["join"] != lv.Sounds.Files["join"] {
		t.Fatalf("public view differs: %+v", pv)
	}
	// deleting the active pack falls back to builtin
	if err := h.DeleteSound(id, ""); err != nil {
		t.Fatal(err)
	}
	lv = lookOf(t, a.nextType("look"))
	if lv.Sounds.Pack != "builtin" || len(lv.Sounds.Files) != 0 || h.cfg.Store.Config().Look.SoundPack != "builtin" {
		t.Fatalf("after delete %+v", lv)
	}
	if adm := h.LookAdmin(); len(adm.Packs) != 0 || len(adm.AvatarStyles) == 0 {
		t.Fatalf("admin look %+v", adm)
	}
}

func TestLookWithoutSounds(t *testing.T) {
	h, _ := newTestHub(t)
	if _, err := h.CreateSoundPack("x"); !errors.Is(err, look.ErrNoStorage) {
		t.Fatalf("err %v", err)
	}
	if v := h.LookView(); v.Sounds.Pack != "builtin" || v.Sounds.Files == nil {
		t.Fatalf("view %+v", v)
	}
}
