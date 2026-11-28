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
	PhaseGuess    Phase = "guess" // the voted-out impostor's last guess (Settings.LastGuess)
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
	AIKind        string   `json:"aiKind"`  // AI prompts: "words" | "scenes"
	AIRecap       bool     `json:"aiRecap"` // AI match recap at gameover (sends player names to the AI provider)
	Phrases       bool     `json:"phrases"` // custom words may be phrases (contain spaces)
	// Anti-copy: what players see of the others' boards while drawing
	// (live | blind | delayed | hidden, enforced by the hub), a client-side
	// blur of the others' boards, and the impostor's last guess when voted out.
	Visibility string `json:"visibility"`
	Blur       bool   `json:"blur"`
	LastGuess  bool   `json:"lastGuess"`
	// NoNight skips the night phase: impostors never eliminate anyone, the
	// round goes straight from the vote result to the next drawing.
	NoNight bool `json:"noNight"`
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
	Guess        *GuessView     `json:"guess,omitempty"`  // guess phase (and the result after it)
	Theme        string         `json:"theme,omitempty"`  // host's room theme (economy item id; "" = default)
	Stamps       *StampsView    `json:"stamps,omitempty"` // gameover only
	Recap        string         `json:"recap,omitempty"`  // AI match recap, gameover only (filled by the hub)
}

type PlayerView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Slot      int    `json:"slot"`
	Connected bool   `json:"connected"`
	Alive     bool   `json:"alive"`
	Spectator bool   `json:"spectator"`
	Avatar    string `json:"avatar,omitempty"` // DiceBear seed; filled by the hub
	Pic       string `json:"pic,omitempty"`    // Discord picture URL (linked profile); filled by the hub
	Role      Role   `json:"role,omitempty"`
	Voted     *bool  `json:"voted,omitempty"`
	Cos       *Cos   `json:"cos,omitempty"` // equipped cosmetics; filled by the hub, nil = all defaults
}

// Cos is a player's equipped cosmetics (economy item ids; "" = the default).
type Cos struct {
	Paper   string `json:"paper,omitempty"`
	Pen     string `json:"pen,omitempty"`
	Frame   string `json:"frame,omitempty"`
	FX      string `json:"fx,omitempty"`
	Badge   string `json:"badge,omitempty"`
	Palette int    `json:"palette,omitempty"` // extra colour block (0 = none)
	Level   int    `json:"level,omitempty"`
}

// StampsView is the post-game Best Sketch / Best Bluff vote (filled by the hub).
type StampsView struct {
	Deadline int64             `json:"deadline"` // 0 once closed
	Sketch   []TallyEntry      `json:"sketch"`
	Bluff    []TallyEntry      `json:"bluff"`
	Mine     map[string]string `json:"mine,omitempty"` // kind -> target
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

// GuessView is the voted-out impostor's last guess at the crew's word.
// During the guess phase only By and Deadline are set; once made, the
// result stays in the view until the next round starts.
type GuessView struct {
	By       string `json:"by"`
	Deadline int64  `json:"deadline,omitempty"`
	Done     bool   `json:"done,omitempty"`
	Text     string `json:"text,omitempty"` // "" = no guess in time
	Correct  bool   `json:"correct,omitempty"`
	Judging  bool   `json:"judging,omitempty"` // the AI judge is checking Text (Deadline = the judge's limit)
	Prompt   string `json:"prompt,omitempty"`  // the crew word, shown once the guess is done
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
	Event bool   `json:"event,omitempty"` // an admin event pack (id "event-<slug>")
}

type AIView struct {
	Available bool       `json:"available"`
	Status    string     `json:"status"` // idle | loading | ready | error
	Count     int        `json:"count"`
	Theme     string     `json:"theme"`
	Features  AIFeatures `json:"features"` // which AI features work right now (filled by the hub)
}

// AIFeatures tells clients which AI features are usable (key set, AI on and
// the feature switched on by the admin). Off ⇒ the feature falls back quietly.
type AIFeatures struct {
	Clues  bool `json:"clues"`
	Scenes bool `json:"scenes"`
	Judge  bool `json:"judge"`
	Recap  bool `json:"recap"`
	// Helpers: the host's lobby word helpers (aiwords); Translate: chat translation.
	Helpers   bool `json:"helpers"`
	Translate bool `json:"translate"`
}
