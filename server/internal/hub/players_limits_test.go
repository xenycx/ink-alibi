package hub

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"inkalibi/internal/game"
	"inkalibi/internal/proto"
)

func setLimits(t *testing.T, host *testClient, lo, hi int) {
	t.Helper()
	s := game.DefaultSettings("en")
	s.MinPlayers, s.MaxPlayers = lo, hi
	host.sendJSON(map[string]any{"t": "settings", "settings": s})
	host.nextState("limits applied", 5*time.Second, func(v game.RoomView) bool {
		return v.Settings.MinPlayers == lo && v.Settings.MaxPlayers == hi
	})
}

// Joins past settings.MaxPlayers get room_full; lowering the limit below the
// current count kicks no one, it only refuses new joins; raising it reopens.
func TestMaxPlayersLimit(t *testing.T) {
	_, srv := newTestHub(t)
	code, cs := threePlayers(t, srv)
	host := cs[0]
	setLimits(t, host, 3, 4)
	hello(dial(t, srv), "join", code, "Four", "")
	host.nextState("four joined", 5*time.Second, func(v game.RoomView) bool { return len(v.Players) == 4 })
	helloErr(dial(t, srv), "join", code, "Five", proto.ErrRoomFull)

	// Lower below the current count: everyone stays.
	setLimits(t, host, 3, 3)
	v := cs[1].nextState("lowered", 5*time.Second, func(v game.RoomView) bool { return v.Settings.MaxPlayers == 3 })
	if len(v.Players) != 4 {
		t.Fatalf("lowering max changed the roster: %d players", len(v.Players))
	}
	helloErr(dial(t, srv), "join", code, "Five", proto.ErrRoomFull)
	host.expectNoBinary(100 * time.Millisecond)

	// Raise again: joins reopen.
	setLimits(t, host, 3, 5)
	hello(dial(t, srv), "join", code, "Five", "")
	host.nextState("five joined", 5*time.Second, func(v game.RoomView) bool { return len(v.Players) == 5 })
}

// Spectators joining mid-game count toward MaxPlayers.
func TestMaxPlayersCountsSpectators(t *testing.T) {
	_, srv := newTestHub(t)
	code, cs := threePlayers(t, srv)
	host := cs[0]
	setLimits(t, host, 3, 4)
	host.sendJSON(map[string]any{"t": "start"})
	host.nextState("started", 5*time.Second, func(v game.RoomView) bool { return v.Phase != game.PhaseLobby })
	hello(dial(t, srv), "join", code, "Watcher", "")
	helloErr(dial(t, srv), "join", code, "Late", proto.ErrRoomFull)
}

// Start needs at least settings.MinPlayers connected non-spectators.
func TestMinPlayersBlocksStart(t *testing.T) {
	_, srv := newTestHub(t)
	code, cs := threePlayers(t, srv)
	host := cs[0]
	setLimits(t, host, 4, 12)
	host.sendJSON(map[string]any{"t": "start"})
	host.expectError(proto.ErrNotEnoughPlayers)
	hello(dial(t, srv), "join", code, "Four", "")
	host.nextState("four joined", 5*time.Second, func(v game.RoomView) bool { return len(v.Players) == 4 })
	host.sendJSON(map[string]any{"t": "start"})
	host.nextState("started", 5*time.Second, func(v game.RoomView) bool { return v.Phase != game.PhaseLobby })
}

// Admin event rooms default to 30 players; admin start honours MinPlayers.
func TestAdminRoomPlayerLimits(t *testing.T) {
	h, srv := newTestHub(t)
	code, err := h.CreateRoom(nil, false)
	if err != nil {
		t.Fatal(err)
	}
	d, _ := h.Room(code)
	if d.Settings.MaxPlayers != 30 || d.Settings.MinPlayers != 3 {
		t.Fatalf("admin room limits %d..%d", d.Settings.MinPlayers, d.Settings.MaxPlayers)
	}
	// Settings given without maxPlayers (older console) still default to 30.
	code2, err := h.CreateRoom(&game.Settings{Mode: game.ModeClassic}, false)
	if err != nil {
		t.Fatal(err)
	}
	if d2, _ := h.Room(code2); d2.Settings.MaxPlayers != 30 {
		t.Fatalf("admin room with settings: max %d", d2.Settings.MaxPlayers)
	}
	// Explicit settings are honoured.
	code3, err := h.CreateRoom(&game.Settings{MinPlayers: 4, MaxPlayers: 6}, false)
	if err != nil {
		t.Fatal(err)
	}
	if d3, _ := h.Room(code3); d3.Settings.MinPlayers != 4 || d3.Settings.MaxPlayers != 6 {
		t.Fatalf("explicit limits %d..%d", d3.Settings.MinPlayers, d3.Settings.MaxPlayers)
	}

	// 30 join, the 31st is refused.
	for i := range 30 {
		hello(dial(t, srv), "join", code, fmt.Sprintf("P%02d", i), "")
	}
	helloErr(dial(t, srv), "join", code, "P30", proto.ErrRoomFull)

	// Admin start below MinPlayers: not_enough_players.
	for i := range 3 {
		hello(dial(t, srv), "join", code3, fmt.Sprintf("Q%d", i), "")
	}
	err = h.Act(code3, AdminAction{Type: "start"})
	var ae interface{ Code() string }
	if !errors.As(err, &ae) || ae.Code() != proto.ErrNotEnoughPlayers {
		t.Fatalf("admin start below min: %v", err)
	}
	hello(dial(t, srv), "join", code3, "Q3", "")
	if err := h.Act(code3, AdminAction{Type: "start"}); err != nil {
		t.Fatalf("admin start at min: %v", err)
	}
}
