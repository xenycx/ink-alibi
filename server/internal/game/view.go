package game

// View types sent to clients inside the `state` message. Shared contract
// between internal/game, internal/hub and web/src/net/types.ts: keep the JSON
// tags in sync with the TypeScript types.

type Phase string

const (
	PhaseLobby    Phase = "lobby"
	PhaseReveal   Phase = "reveal"
	PhaseDrawing  Phase = "drawing"
	PhaseVoting   Phase = "voting"
	PhaseResult   Phase = "result"
	PhaseNight    Phase = "night"
	PhaseGameOver Phase = "gameover"
)

type Role string

const (
	RoleCrew     Role = "crew"
	RoleImpostor Role = "impostor"
)

// SharedCanvas is the canvas slot used in One Canvas mode.
const SharedCanvas = 255

type Settings struct {
	Mode          string   `json:"mode"`
	Impostors     int      `json:"impostors"`
	Lang          string   `json:"lang"`
	Categories    []string `json:"categories"`
	Custom        []string `json:"custom"`
	CustomOnly    bool     `json:"customOnly"`
	Hint          string   `json:"hint"`
	RevealOnEject bool     `json:"revealOnEject"`
	RevealSec     int      `json:"revealSec"`
	DrawSec       int      `json:"drawSec"`
	VoteSec       int      `json:"voteSec"`
	NightSec      int      `json:"nightSec"`
	ResultSec     int      `json:"resultSec"`
	TurnSec       int      `json:"turnSec"`
	Laps          int      `json:"laps"`
	MaxRounds     int      `json:"maxRounds"`
	MinPlayers    int      `json:"minPlayers"`
	MaxPlayers    int      `json:"maxPlayers"`
	AI            bool     `json:"ai"`
	AITheme       string   `json:"aiTheme"`
}

type RoomView struct {
	Code         string         `json:"code"`
	HostID       string         `json:"hostId"`
	Phase        Phase          `json:"phase"`
	Deadline     int64          `json:"deadline"`
	Round        int            `json:"round"`
	Settings     Settings       `json:"settings"`
	Players      []PlayerView   `json:"players"`
	Me           MeView         `json:"me"`
	Votes        *VotesView     `json:"votes,omitempty"`
	Result       *ResultView    `json:"result,omitempty"`
	Turn         *TurnView      `json:"turn,omitempty"`
	Night        *NightView     `json:"night,omitempty"`
	End          *EndView       `json:"end,omitempty"`
	Categories   []CategoryInfo `json:"categories"`
	Locked       bool           `json:"locked"`
	AdminHosted  bool           `json:"adminHosted"`
	AI           AIView         `json:"ai"`
	Announcement string         `json:"announcement,omitempty"`
}

type PlayerView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Slot      int    `json:"slot"`
	Connected bool   `json:"connected"`
	Alive     bool   `json:"alive"`
	Spectator bool   `json:"spectator"`
	Avatar    string `json:"avatar,omitempty"` // DiceBear seed; filled by the hub
	Role      Role   `json:"role,omitempty"`
	Voted     *bool  `json:"voted,omitempty"`
}

type MeView struct {
	ID        string `json:"id"`
	Slot      int    `json:"slot"`
	IsHost    bool   `json:"isHost"`
	Observer  bool   `json:"observer,omitempty"`
	Role      Role   `json:"role,omitempty"`
	Prompt    string `json:"prompt,omitempty"`
	Hint      string `json:"hint,omitempty"`
	Category  string `json:"category,omitempty"`
	CanDraw   bool   `json:"canDraw"`
	Vote      string `json:"vote,omitempty"`
	NightPick string `json:"nightPick,omitempty"`
}

type VotesView struct {
	Cast     int `json:"cast"`
	Eligible int `json:"eligible"`
}

type TallyEntry struct {
	Target string `json:"target"`
	Count  int    `json:"count"`
}

type ResultView struct {
	Kind          string       `json:"kind"` // "vote" | "night"
	Target        string       `json:"target,omitempty"`
	Role          Role         `json:"role,omitempty"`
	Infected      bool         `json:"infected,omitempty"`
	Tally         []TallyEntry `json:"tally,omitempty"`
	Tie           bool         `json:"tie,omitempty"`
	ImpostorsLeft int          `json:"impostorsLeft"`
}

type TurnView struct {
	ID       string   `json:"id"`
	Deadline int64    `json:"deadline"`
	Index    int      `json:"index"`
	Total    int      `json:"total"`
	Order    []string `json:"order"` // full turn order of the round (one lap)
}

type NightPickView struct {
	By     string `json:"by"`
	Target string `json:"target"`
}

type NightView struct {
	Picks []NightPickView `json:"picks"`
}

type EndRole struct {
	ID       string `json:"id"`
	Role     Role   `json:"role"`
	Twin     bool   `json:"twin,omitempty"`
	Infected bool   `json:"infected,omitempty"`
}

type EndRound struct {
	Round      int    `json:"round"`
	Prompt     string `json:"prompt"`
	TwinPrompt string `json:"twinPrompt,omitempty"`
	Category   string `json:"category"`
}

type EndView struct {
	Winner string     `json:"winner"` // "crew" | "impostors" | "none"
	Reason string     `json:"reason"`
	Roles  []EndRole  `json:"roles"`
	Rounds []EndRound `json:"rounds"`
	Awards []Award    `json:"awards"` // never nil at gameover
}

// Award ids.
const (
	AwardSharpestEye   = "sharpest_eye"
	AwardMostSuspected = "most_suspected"
	AwardMasterBluffer = "master_bluffer"
	AwardSurvivor      = "survivor"
)

// Award is one end-of-game award.
type Award struct {
	ID     string `json:"id"`
	Player string `json:"player"`
	Value  int    `json:"value"`
}

type CategoryInfo struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type AIView struct {
	Available bool   `json:"available"`
	Status    string `json:"status"` // idle | loading | ready | error
	Count     int    `json:"count"`
	Theme     string `json:"theme"`
}
