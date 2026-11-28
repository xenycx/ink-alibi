package game

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"inkalibi/internal/prompts"
)

// Game modes.
const (
	ModeClassic   = "classic"
	ModeOneCanvas = "onecanvas"
	ModeTwins     = "twins"
	ModeInfection = "infection"
)

// Visibility modes (Settings.Visibility): what players see of the other
// boards during the drawing phase. The hub withholds the strokes.
const (
	VisLive    = "live"    // every stroke as it is drawn
	VisBlind   = "blind"   // nothing for the first BlindSec seconds, then live
	VisDelayed = "delayed" // batches every DelaySec seconds
	VisHidden  = "hidden"  // nothing until voting
)

// Anti-copy timings.
const (
	BlindSec      = 10
	DelaySec      = 5
	GuessSec      = 20
	MaxGuessRunes = 80
	// JudgeHoldSec is the longest the guess phase waits for the AI judge.
	JudgeHoldSec = 8
)

// Hint levels (Settings.Hint). HintClue uses an AI clue per word; without one
// the impostor gets the letters hint.
const (
	HintLetters  = prompts.HintLetters
	HintLengths  = prompts.HintLengths
	HintCategory = prompts.HintCategory
	HintClue     = "clue"
)

// AI prompt kinds (Settings.AIKind).
const (
	AIWords  = "words"
	AIScenes = "scenes"
)

// Setting limits.
const (
	MaxCustomPrompts = 500
	MaxCustomRunes   = 80
	MaxAIThemeRunes  = 60
	MaxCategories    = 100
	MaxCategoryIDLen = 64
	minImpostors     = 1
	maxImpostors     = 3

	// Player limits (Settings.MinPlayers / MaxPlayers).
	PlayersFloor      = 3  // lowest allowed min/max (= game.MinPlayers)
	PlayersCeil       = 30 // highest allowed min/max (= the hub's hard cap)
	DefaultMinPlayers = 3
	DefaultMaxPlayers = 12
)

// ErrBadSettings is returned by Normalize for unknown enum values.
var ErrBadSettings = errors.New("game: invalid settings")

// DefaultSettings returns the default settings; lang falls back to "en" if invalid.
func DefaultSettings(lang string) Settings {
	if lang != "en" && lang != "ka" {
		lang = "en"
	}
	return Settings{
		Mode:          ModeClassic,
		Impostors:     1,
		MinPlayers:    DefaultMinPlayers,
		MaxPlayers:    DefaultMaxPlayers,
		Lang:          lang,
		Categories:    []string{},
		Custom:        []string{},
		CustomOnly:    false,
		Hint:          "letters",
		RevealOnEject: true,
		RevealSec:     10,
		DrawSec:       65,
		VoteSec:       35,
		NightSec:      20,
		ResultSec:     11,
		TurnSec:       10,
		Laps:          2,
		MaxRounds:     8,
		AI:            false,
		AITheme:       "",
		AIKind:        AIWords,
		Visibility:    VisLive,
	}
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// cleanText trims s, removes control characters and invalid UTF-8.
func cleanText(s string) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}

func truncRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	i := 0
	for j := range s {
		if i == n {
			return strings.TrimSpace(s[:j])
		}
		i++
	}
	return s
}

// Normalize clamps every number to its range, trims/dedupes lists and text,
// and validates enums. Empty enum strings are replaced by their defaults
// (mode classic, lang en, hint letters, aiKind words); any other unknown value
// returns ErrBadSettings. Slices are never nil in the result.
//
// Custom prompts: trimmed, control chars removed, entries outside 1..80 runes
// dropped (not truncated), deduplicated case-insensitively (first spelling
// kept), at most 500 kept. Without Phrases an entry containing whitespace
// (more than one word) is dropped; with Phrases inner whitespace is collapsed
// to single spaces. Categories: trimmed, empty/overlong ids dropped,
// deduplicated, at most 100. AITheme: cleaned and truncated to 60 runes.
//
// MinPlayers/MaxPlayers: 0 (field omitted by an older client) means the
// default (3 / 12); both are clamped to 3..30 and MaxPlayers is raised to
// MinPlayers when below it.
func (s Settings) Normalize() (Settings, error) {
	out := s
	switch out.Mode {
	case "":
		out.Mode = ModeClassic
	case ModeClassic, ModeOneCanvas, ModeTwins, ModeInfection:
	default:
		return s, ErrBadSettings
	}
	switch out.Lang {
	case "":
		out.Lang = "en"
	case "en", "ka":
	default:
		return s, ErrBadSettings
	}
	switch out.Hint {
	case "":
		out.Hint = HintLetters
	case HintLetters, HintLengths, HintCategory, HintClue:
	default:
		return s, ErrBadSettings
	}
	switch out.AIKind {
	case "":
		out.AIKind = AIWords
	case AIWords, AIScenes:
	default:
		return s, ErrBadSettings
	}
	switch out.Visibility {
	case "":
		out.Visibility = VisLive
	case VisLive, VisBlind, VisDelayed, VisHidden:
	default:
		return s, ErrBadSettings
	}
	if out.Mode == ModeOneCanvas {
		// one shared board drawn in turns: everyone must see it
		out.Visibility, out.Blur = VisLive, false
	}
	if !out.RevealOnEject {
		// a guess would reveal that the ejected player was an impostor
		out.LastGuess = false
	}
	out.Impostors = clamp(out.Impostors, minImpostors, maxImpostors)
	out.RevealSec = clamp(out.RevealSec, 3, 15)
	out.DrawSec = clamp(out.DrawSec, 20, 180)
	out.VoteSec = clamp(out.VoteSec, 10, 120)
	out.NightSec = clamp(out.NightSec, 5, 60)
	out.ResultSec = clamp(out.ResultSec, 3, 15)
	out.TurnSec = clamp(out.TurnSec, 3, 20)
	out.Laps = clamp(out.Laps, 1, 5)
	out.MaxRounds = clamp(out.MaxRounds, 3, 15)
	if out.MinPlayers == 0 {
		out.MinPlayers = DefaultMinPlayers
	}
	if out.MaxPlayers == 0 {
		out.MaxPlayers = DefaultMaxPlayers
	}
	out.MinPlayers = clamp(out.MinPlayers, PlayersFloor, PlayersCeil)
	out.MaxPlayers = clamp(out.MaxPlayers, PlayersFloor, PlayersCeil)
	if out.MaxPlayers < out.MinPlayers {
		out.MaxPlayers = out.MinPlayers
	}

	cats := make([]string, 0, len(s.Categories))
	seenCat := make(map[string]bool)
	for _, c := range s.Categories {
		c = cleanText(c)
		if c == "" || len(c) > MaxCategoryIDLen || seenCat[c] {
			continue
		}
		seenCat[c] = true
		cats = append(cats, c)
		if len(cats) == MaxCategories {
			break
		}
	}
	out.Categories = cats

	custom := make([]string, 0, min(len(s.Custom), MaxCustomPrompts))
	seen := make(map[string]bool)
	for _, p := range s.Custom {
		if s.Phrases {
			// phrases allowed: any run of whitespace becomes one space
			p = strings.Join(strings.Fields(p), " ")
		} else if strings.ContainsFunc(strings.TrimSpace(p), unicode.IsSpace) {
			// one word each: a phrase (inner whitespace, tabs and newlines
			// included) is dropped before cleanText could glue its words together
			continue
		}
		p = cleanText(p)
		n := utf8.RuneCountInString(p)
		if n < 1 || n > MaxCustomRunes {
			continue
		}
		k := strings.ToLower(p)
		if seen[k] {
			continue
		}
		seen[k] = true
		custom = append(custom, p)
		if len(custom) == MaxCustomPrompts {
			break
		}
	}
	out.Custom = custom

	out.AITheme = truncRunes(cleanText(s.AITheme), MaxAIThemeRunes)
	return out, nil
}
