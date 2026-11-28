package hub

import (
	"context"
	"errors"
	"io"
	"math"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"inkalibi/internal/game"
	"inkalibi/internal/look"
	"inkalibi/internal/proto"
	"inkalibi/internal/store"
)

// AdminOps is the hub API used by the admin console.
type AdminOps interface {
	Stats() Stats
	Rooms() []RoomSummary
	Room(code string) (RoomDetail, bool)
	CreateRoom(s *game.Settings, locked bool) (string, error)
	Act(code string, a AdminAction) error // errors: ErrNoRoom, ErrBadAction (wrapped with a code)
	Bans() []Ban
	AddBan(ip, name string, minutes int, reason string) Ban
	RemoveBan(id string) bool
	Announce(text string)
	SetConfig(creationOpen, aiEnabled *bool)
	AIFeatures() store.AIFeatures
	SetAIFeatures(f store.AIFeatures)

	// Event packs (admin prompt packs). Errors are *PackError values.
	EventPacks() []store.EventPack
	GenerateEventPack(ctx context.Context, theme string) (EventPackDraft, error)
	SaveEventPack(p store.EventPack) (store.EventPack, error) // ID "" creates
	DeleteEventPack(id string) error

	// Look & sound. Errors are *look.Error values.
	LookAdmin() look.Admin
	SetLook(avatarStyle, animation, soundPack *string) error
	CreateSoundPack(name string) (string, error)
	PutSound(pack, event string, data []byte) error
	// PutSoundZip streams a zip upload body to disk (never into memory) and
	// stores its sounds; see look.Packs.PutZipFrom.
	PutSoundZip(pack string, body io.Reader) (look.ZipResult, error)
	DeleteSound(pack, event string) error // event "" deletes the whole pack

	// Economy.
	EconomySettings() store.Economy
	SetEconomy(enabled *bool, multiplier *float64, dailyCap *int)
	RoomProfiles(code string) ([]string, error) // profile ids of a room's players
}

// Ban and MatchRecord are the persisted store types.
type (
	Ban         = store.Ban
	MatchRecord = store.MatchRecord
)

// Stats is GET /admin/api/stats.
type Stats struct {
	UptimeSec    int64   `json:"uptimeSec"`
	Rooms        int     `json:"rooms"`
	Players      int     `json:"players"`
	Connections  int     `json:"connections"`
	HeapMiB      float64 `json:"heapMiB"`
	RSSMiB       float64 `json:"rssMiB"`
	Goroutines   int     `json:"goroutines"`
	GamesPlayed  int64   `json:"gamesPlayed"`
	CreationOpen bool    `json:"creationOpen"`
	AIEnabled    bool    `json:"aiEnabled"`
	AIAvailable  bool    `json:"aiAvailable"`
	AICallsHour  int     `json:"aiCallsHour"`
	Announcement string  `json:"announcement"`
}

// RoomSummary is one entry of GET /admin/api/rooms.
type RoomSummary struct {
	Code        string     `json:"code"`
	Phase       game.Phase `json:"phase"`
	Mode        string     `json:"mode"`
	Round       int        `json:"round"`
	Players     int        `json:"players"`
	Connected   int        `json:"connected"`
	HostName    string     `json:"hostName"`
	Locked      bool       `json:"locked"`
	AdminHosted bool       `json:"adminHosted"`
	CreatedAt   int64      `json:"createdAt"`
	LastActive  int64      `json:"lastActive"`
}

// AdminPlayer is a player row of RoomDetail.
type AdminPlayer struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Slot      int       `json:"slot"`
	IP        string    `json:"ip"`
	Connected bool      `json:"connected"`
	Alive     bool      `json:"alive"`
	Spectator bool      `json:"spectator"`
	Role      game.Role `json:"role,omitempty"`
	Muted     bool      `json:"muted"`
	JoinedAt  int64     `json:"joinedAt"`
}

// RoomDetail is GET /admin/api/rooms/{code}. Its Players field shadows the
// summary's player count in JSON, exactly like the TS `extends`.
type RoomDetail struct {
	RoomSummary
	Settings game.Settings `json:"settings"`
	View     game.RoomView `json:"view"`
	Players  []AdminPlayer `json:"players"`
	Chat     []ChatEntry   `json:"chat"`
}

// AdminAction is POST /admin/api/rooms/{code}/action.
type AdminAction struct {
	Type     string         `json:"type"`
	Player   string         `json:"player,omitempty"`
	Settings *game.Settings `json:"settings,omitempty"`
	Text     string         `json:"text,omitempty"`
	Minutes  int            `json:"minutes,omitempty"`
}

// Admin action errors.
var (
	ErrNoRoom    = errors.New("room_not_found")
	ErrBadAction = errors.New("bad_action")
	errTimeout   = errors.New("hub: room did not respond")
)

// ActionError is an ErrBadAction carrying a protocol error code
// (e.g. "bad_phase", "not_enough_players", "bad_target").
type ActionError struct{ code string }

func (e *ActionError) Error() string { return "bad_action: " + e.code }

// Code returns the protocol error code.
func (e *ActionError) Code() string { return e.code }

// Unwrap makes errors.Is(err, ErrBadAction) true.
func (e *ActionError) Unwrap() error { return ErrBadAction }

func badAction(code string) error { return &ActionError{code: code} }

const (
	banForever     = 10 * 365 * 24 * time.Hour
	maxReasonRunes = 200
	maxAnnounce    = 200
)

var _ AdminOps = (*Hub)(nil)

// Stats implements AdminOps.
func (h *Hub) Stats() Stats {
	now := time.Now()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	rooms := h.snapshotRooms()
	players := 0
	for _, r := range rooms {
		if s := r.summary.Load(); s != nil {
			players += s.Players
		}
	}
	conf := h.config()
	return Stats{
		UptimeSec:    int64(now.Sub(h.started).Seconds()),
		Rooms:        len(rooms),
		Players:      players,
		Connections:  int(h.conns.Load()),
		HeapMiB:      mib(ms.HeapAlloc),
		RSSMiB:       mib(readRSS()),
		Goroutines:   runtime.NumGoroutine(),
		GamesPlayed:  h.gamesPlayed.Load(),
		CreationOpen: conf.CreationOpen,
		AIEnabled:    conf.AIEnabled,
		AIAvailable:  h.ai.available(),
		AICallsHour:  h.ai.callsLastHour(now),
		Announcement: conf.Announcement,
	}
}

func mib(b uint64) float64 { return math.Round(float64(b)/(1<<20)*10) / 10 }

// readRSS returns the resident set size from /proc/self/statm (0 if unavailable).
func readRSS() uint64 {
	b, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return 0
	}
	f := strings.Fields(string(b))
	if len(f) < 2 {
		return 0
	}
	pages, err := strconv.ParseUint(f[1], 10, 64)
	if err != nil {
		return 0
	}
	return pages * uint64(os.Getpagesize())
}

// Rooms implements AdminOps (newest first).
func (h *Hub) Rooms() []RoomSummary {
	rooms := h.snapshotRooms()
	out := make([]RoomSummary, 0, len(rooms))
	for _, r := range rooms {
		if s := r.summary.Load(); s != nil {
			out = append(out, *s)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		return out[i].Code < out[j].Code
	})
	return out
}

// Room implements AdminOps.
func (h *Hub) Room(code string) (RoomDetail, bool) {
	code, ok := normalizeCode(code)
	if !ok {
		return RoomDetail{}, false
	}
	r := h.lookup(code)
	if r == nil {
		return RoomDetail{}, false
	}
	var d RoomDetail
	if err := r.call(func(r *room, _ time.Time) error { d = r.detail(); return nil }); err != nil {
		return RoomDetail{}, false
	}
	return d, true
}

// CreateRoom implements AdminOps: an admin-hosted room without members.
// Event rooms default to the hard cap of players (MaxPlayers 30) when the
// settings are omitted or leave MaxPlayers unset.
func (h *Hub) CreateRoom(s *game.Settings, locked bool) (string, error) {
	settings := game.DefaultSettings("en")
	settings.MaxPlayers = maxPlayersPerRoom
	if s != nil {
		in := *s
		if in.MaxPlayers == 0 {
			in.MaxPlayers = maxPlayersPerRoom
		}
		ns, code := normalizeSettings(in)
		if code != "" {
			return "", badAction(code)
		}
		settings = ns
	}
	r, err := h.createRoom(true, locked, settings, "")
	if err != nil {
		if errors.Is(err, errServerFull) || errors.Is(err, errClosing) {
			return "", badAction(proto.ErrServerFull)
		}
		return "", err
	}
	h.log.Info("admin created room", "room", r.code, "locked", locked)
	if settings.AI {
		_ = r.call(func(r *room, now time.Time) error { r.maybeStartAI(now, nil); return nil })
	}
	return r.code, nil
}

// Act implements AdminOps. Every action runs inside the room goroutine.
func (h *Hub) Act(code string, a AdminAction) error {
	code, ok := normalizeCode(code)
	if !ok {
		return ErrNoRoom
	}
	r := h.lookup(code)
	if r == nil {
		return ErrNoRoom
	}
	if a.Type == "ban" {
		// The ban is recorded inside the room action, before the kick, so a
		// call that times out on the caller's side still bans (and persists)
		// whenever the action eventually runs.
		return r.call(func(r *room, now time.Time) error {
			p := r.players[a.Player]
			if p == nil {
				return badAction(proto.ErrBadTarget)
			}
			r.h.AddBan(p.ip, p.name, a.Minutes, a.Text)
			r.log.Info("admin banned player", "player", p.id)
			r.kick(p, now)
			return nil
		})
	}
	return r.call(func(r *room, now time.Time) error { return r.adminAct(a, now) })
}

// adminAct runs in the room goroutine.
func (r *room) adminAct(a AdminAction, now time.Time) error {
	target := func() (*player, error) {
		p := r.players[a.Player]
		if p == nil {
			return nil, badAction(proto.ErrBadTarget)
		}
		return p, nil
	}
	codeErr := func(code string) error {
		if code == "" {
			return nil
		}
		return badAction(code)
	}
	r.log.Info("admin action", "type", a.Type, "player", a.Player)
	switch a.Type {
	case "close":
		r.byeAll(proto.ByeClosedMsg)
		r.closed = true
	case "lock", "unlock":
		r.locked = a.Type == "lock"
		r.dirty = true
	case "start":
		return codeErr(r.startGame(now))
	case "skip":
		if r.g == nil || r.g.Phase() == game.PhaseGameOver {
			return badAction(proto.ErrBadPhase)
		}
		r.g.Skip(now)
		r.dirty = true
		r.broadcastNotice("admin_skip", nil)
	case "end":
		if r.g == nil || r.g.Phase() == game.PhaseGameOver {
			return badAction(proto.ErrBadPhase)
		}
		r.g.ForceEnd(now)
		r.dirty = true
	case "again":
		return codeErr(r.again(now))
	case "settings":
		if a.Settings == nil {
			return badAction(proto.ErrBadRequest)
		}
		return codeErr(r.setSettings(*a.Settings, now, nil))
	case "host":
		if r.adminHosted {
			return badAction(proto.ErrBadRequest)
		}
		p, err := target()
		if err != nil {
			return err
		}
		r.hostID = p.id
		r.dirty = true
	case "kick":
		p, err := target()
		if err != nil {
			return err
		}
		r.kick(p, now)
	case "mute", "unmute":
		p, err := target()
		if err != nil {
			return err
		}
		p.muted = a.Type == "mute"
	case "rename":
		p, err := target()
		if err != nil {
			return err
		}
		name, ok := cleanName(a.Text)
		if !ok {
			return badAction(proto.ErrBadName)
		}
		for _, q := range r.players {
			if q != p && nameKey(q.name) == nameKey(name) {
				return badAction(proto.ErrNameTaken)
			}
		}
		p.name = name
		if r.matchNames != nil && r.matchNames[p.id] != "" {
			r.matchNames[p.id] = name
		}
		r.dirty = true
	case "notice":
		text, ok := cleanText(a.Text, maxNoticeRunes)
		if !ok {
			return badAction(proto.ErrBadRequest)
		}
		r.broadcastNotice("admin_message", map[string]any{"text": text})
	default:
		return badAction(proto.ErrBadRequest)
	}
	return nil
}

// Bans implements AdminOps (active bans only).
func (h *Hub) Bans() []Ban {
	now := time.Now().UnixMilli()
	h.confMu.RLock()
	defer h.confMu.RUnlock()
	out := make([]Ban, 0, len(h.bans))
	for _, b := range h.bans {
		if b.ExpiresAt > now {
			out = append(out, b)
		}
	}
	return out
}

func truncRunes(s string, n int) string {
	s = strings.TrimSpace(strings.ToValidUTF8(s, ""))
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:n]))
}

// updateBans applies fn to the ban list and persists the result. Saves are
// serialised so the file always reflects the latest list.
func (h *Hub) updateBans(fn func(bans []Ban) []Ban) {
	h.saveMu.Lock()
	defer h.saveMu.Unlock()
	now := time.Now().UnixMilli()
	h.confMu.Lock()
	keep := h.bans[:0:0]
	for _, b := range h.bans {
		if b.ExpiresAt > now {
			keep = append(keep, b)
		}
	}
	h.bans = fn(keep)
	list := append([]Ban(nil), h.bans...)
	h.confMu.Unlock()
	if st := h.cfg.Store; st != nil {
		if err := st.SaveBans(list); err != nil {
			h.log.Error("save bans", "err", err)
		}
	}
}

// AddBan implements AdminOps. minutes <= 0 bans for 10 years.
func (h *Hub) AddBan(ip, name string, minutes int, reason string) Ban {
	now := time.Now()
	d := banForever
	if minutes > 0 {
		d = min(time.Duration(minutes)*time.Minute, banForever)
	}
	b := Ban{
		ID:        randHex(8),
		IP:        strings.TrimSpace(ip),
		Name:      nameKey(strings.TrimSpace(name)),
		Reason:    truncRunes(reason, maxReasonRunes),
		CreatedAt: now.UnixMilli(),
		ExpiresAt: now.Add(d).UnixMilli(),
	}
	h.updateBans(func(bans []Ban) []Ban { return append(bans, b) })
	h.log.Info("ban added", "id", b.ID, "minutes", minutes)
	return b
}

// RemoveBan implements AdminOps.
func (h *Hub) RemoveBan(id string) bool {
	found := false
	h.updateBans(func(bans []Ban) []Ban {
		out := bans[:0]
		for _, b := range bans {
			if b.ID == id {
				found = true
				continue
			}
			out = append(out, b)
		}
		return out
	})
	return found
}

// updateConfig applies fn to the admin config and persists it.
func (h *Hub) updateConfig(fn func(c *store.Config)) {
	h.saveMu.Lock()
	defer h.saveMu.Unlock()
	h.confMu.Lock()
	fn(&h.conf)
	c := h.conf
	h.confMu.Unlock()
	if st := h.cfg.Store; st != nil {
		if err := st.SaveConfig(c); err != nil {
			h.log.Error("save config", "err", err)
		}
	}
}

// Announce implements AdminOps: persist, broadcast to every socket and
// refresh every room's state.
func (h *Hub) Announce(text string) {
	text = truncRunes(text, maxAnnounce)
	h.updateConfig(func(c *store.Config) { c.Announcement = text })
	h.broadcastAll(proto.AnnounceMsg(text))
	h.nudgeRooms()
}

// SetConfig implements AdminOps.
func (h *Hub) SetConfig(creationOpen, aiEnabled *bool) {
	h.updateConfig(func(c *store.Config) {
		if creationOpen != nil {
			c.CreationOpen = *creationOpen
		}
		if aiEnabled != nil {
			c.AIEnabled = *aiEnabled
		}
	})
	h.nudgeRooms()
}

// AIFeatures implements AdminOps: the admin's AI feature switches.
func (h *Hub) AIFeatures() store.AIFeatures { return h.config().AIFeatures }

// SetAIFeatures implements AdminOps: persist the switches and refresh every
// room (lobbies show which AI options exist). Running features finish; new
// requests follow the switches.
func (h *Hub) SetAIFeatures(f store.AIFeatures) {
	h.updateConfig(func(c *store.Config) { c.AIFeatures = f })
	h.nudgeRooms()
}

// EconomySettings returns the economy settings.
func (h *Hub) EconomySettings() store.Economy { return h.config().Economy }

// SetEconomy changes the economy settings (nil = unchanged).
func (h *Hub) SetEconomy(enabled *bool, multiplier *float64, dailyCap *int) {
	h.updateConfig(func(c *store.Config) {
		if enabled != nil {
			c.Economy.Enabled = *enabled
		}
		if multiplier != nil {
			c.Economy.Multiplier = *multiplier
		}
		if dailyCap != nil {
			c.Economy.DailyCap = *dailyCap
		}
	})
}

// nudgeRooms asks every room to re-send state (best effort, never blocks).
func (h *Hub) nudgeRooms() {
	for _, r := range h.snapshotRooms() {
		select {
		case r.in <- nudgeEv{}:
		default:
		}
	}
}
