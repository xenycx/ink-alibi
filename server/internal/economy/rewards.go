package economy

import "math"

// Rates: every payout in one place. Ink values are before the admin multiplier.
const (
	InkFinish        = 25 // finished the match (not left)
	InkCrewWin       = 40
	InkCorrectVote   = 15 // per vote on a then-impostor (crew win or not)
	MaxCorrectVotes  = 3
	InkImpostorWin   = 75
	InkRoundSurvived = 10 // impostor, per round survived
	MaxRoundsPaid    = 5
	InkAward         = 20 // per end-of-game award won
	InkStamp         = 15 // per Best Sketch / Best Bluff stamp received
	MaxStampsPaid    = 5
	XPPerMatch       = 10
	InkPerLevel      = 50
	NibEveryNLevels  = 5
	MaxLevel         = 100
	InkSketchbook    = 150
	FeaturedCount    = 4
	FeaturedPercent  = 80 // featured items cost 80 % (20 % off)

	// Eligibility.
	MinStrokes      = 5
	MinRounds       = 2
	MinMatchSeconds = 180
	MinEligible     = 3 // profiled players in the match
	StreakForNib    = 3
)

// Reasons a match pays nothing (Summary.Ineligible).
const (
	NoPayGuest    = "guest"    // no profile
	NoPayLeft     = "left"     // left before the end
	NoPayStrokes  = "strokes"  // drew fewer than MinStrokes
	NoPayShort    = "short"    // match too short
	NoPayPlayers  = "players"  // fewer than MinEligible profiled players
	NoPayDisabled = "disabled" // economy switched off
	NoPayFrozen   = "frozen"   // profile frozen by an admin
	NoPayAdmin    = "admin"    // ended by an admin
)

// Line is one row of the reward tally. Key is an i18n suffix (reward.<key>).
type Line struct {
	Key  string `json:"key"`
	N    int    `json:"n,omitempty"` // count shown in the label (votes, rounds, level)
	Ink  int    `json:"ink,omitempty"`
	Nibs int    `json:"nibs,omitempty"`
	Item string `json:"item,omitempty"` // item unlocked by this line
}

// MatchFacts is one player's verified outcome, built by the hub from the game.
type MatchFacts struct {
	Role           string   // final role: crew | impostor
	StartImpostor  bool     // was an impostor from the start
	Won            bool     // on the winning side and still in the room
	CorrectVotes   int      // votes cast on a then-impostor
	RoundsSurvived int      // rounds completed alive
	Awards         []string // end-of-game award ids won
	AliveEnd       bool
	NightsSurvived int // nights survived as crew
	Round1Votes    int // votes received in round 1
	SurvivedRound1 bool
	Strokes        int // strokes drawn in the match
	MaxRoundStroke int // most strokes in one round
}

// matchLines computes the match payout lines (before the daily cap) and the
// XP earned. mult scales Ink; XP uses the unscaled amounts.
func matchLines(f MatchFacts, mult float64, firstWin bool) (lines []Line, xp int) {
	add := func(key string, n, ink int) {
		if ink > 0 {
			lines = append(lines, Line{Key: key, N: n, Ink: ink})
			xp += ink
		}
	}
	add("finish", 0, InkFinish)
	if f.Won {
		if f.Role == "impostor" {
			add("impostor_win", 0, InkImpostorWin)
		} else {
			add("crew_win", 0, InkCrewWin)
		}
	}
	if n := min(f.CorrectVotes, MaxCorrectVotes); n > 0 {
		add("correct_votes", n, n*InkCorrectVote)
	}
	if f.Role == "impostor" && f.Won {
		if n := min(f.RoundsSurvived, MaxRoundsPaid); n > 0 {
			add("rounds_survived", n, n*InkRoundSurvived)
		}
	}
	for _, a := range f.Awards {
		add("award."+a, 0, InkAward)
	}
	if firstWin && f.Won {
		base := 0
		for _, l := range lines {
			base += l.Ink
		}
		lines = append(lines, Line{Key: "first_win", Ink: base}) // ×2: the same again
	}
	xp += XPPerMatch
	for i := range lines {
		lines[i].Ink = scale(lines[i].Ink, mult)
	}
	return lines, xp
}

// scale applies the multiplier, rounding to the nearest whole drop.
func scale(ink int, mult float64) int {
	if mult == 1 {
		return ink
	}
	return int(math.Round(float64(ink) * mult))
}

// applyCap trims lines so their Ink sum fits room (what is left of the daily
// cap). It returns the trimmed lines plus a "capped" line when anything was cut.
func applyCap(lines []Line, room int) []Line {
	room = max(room, 0)
	total := 0
	for _, l := range lines {
		total += l.Ink
	}
	if total <= room {
		return lines
	}
	return append(lines, Line{Key: "capped", Ink: room - total})
}

// sumInk adds up the lines' Ink.
func sumInk(lines []Line) (ink, nibs int) {
	for _, l := range lines {
		ink += l.Ink
		nibs += l.Nibs
	}
	return
}

// ---- levels ----------------------------------------------------------------

// xpToNext is the XP needed to go from level to level+1.
func xpToNext(level int) int { return 100 + 25*(level-1) }

// LevelFor returns the level for a total XP and the XP into / needed for the
// next level (need = 0 at MaxLevel).
func LevelFor(xp int) (level, into, need int) {
	level = 1
	for level < MaxLevel {
		n := xpToNext(level)
		if xp < n {
			return level, xp, n
		}
		xp -= n
		level++
	}
	return MaxLevel, 0, 0
}

// levelLines are the rewards for going from level a to level b.
func levelLines(a, b int) []Line {
	var out []Line
	for l := a + 1; l <= b; l++ {
		ln := Line{Key: "level_up", N: l, Ink: InkPerLevel}
		if l%NibEveryNLevels == 0 {
			ln.Nibs = 1
			ln.Item = badgeID(l)
		}
		out = append(out, ln)
	}
	return out
}
