package economy

import (
	"hash/fnv"
	"slices"
)

// Bounty is one daily task. Progress counts toward Goal.
type Bounty struct {
	ID     string `json:"id"`
	Goal   int    `json:"goal"`
	Reward int    `json:"reward"` // Ink, outside the daily match cap
}

// BountyPool is every bounty; each profile gets DailyBounties of them a day.
var BountyPool = []Bounty{
	{ID: "minimalist", Goal: 1, Reward: 60}, // win as crew with < 15 strokes in every round
	{ID: "forger", Goal: 1, Reward: 80},     // impostor from the start, no vote against you in round 1, survive it
	{ID: "critic", Goal: 3, Reward: 50},     // 3 votes on impostors, any matches
	{ID: "survivor", Goal: 1, Reward: 40},   // be alive at the end of a match
	{ID: "crowd", Goal: 2, Reward: 60},      // receive 2 stamps
	{ID: "nightowl", Goal: 2, Reward: 50},   // survive 2 nights as crew
	{ID: "winner", Goal: 2, Reward: 60},     // win 2 matches
}

// DailyBounties is how many bounties a profile has each day.
const DailyBounties = 3

// MinimalistStrokes: a "minimalist" round has fewer strokes than this.
const MinimalistStrokes = 15

func bountyByID(id string) *Bounty {
	for i := range BountyPool {
		if BountyPool[i].ID == id {
			return &BountyPool[i]
		}
	}
	return nil
}

// bountiesFor deterministically picks the day's bounties for a profile.
func bountiesFor(day, profileID string) []Bounty {
	type scored struct {
		b Bounty
		h uint64
	}
	s := make([]scored, len(BountyPool))
	for i, b := range BountyPool {
		f := fnv.New64a()
		f.Write([]byte(day + "\x00" + profileID + "\x00" + b.ID))
		s[i] = scored{b, f.Sum64()}
	}
	slices.SortFunc(s, func(a, b scored) int {
		switch {
		case a.h < b.h:
			return -1
		case a.h > b.h:
			return 1
		}
		return 0
	})
	out := make([]Bounty, 0, DailyBounties)
	for _, x := range s[:DailyBounties] {
		out = append(out, x.b)
	}
	return out
}

// matchProgress is how much one match adds to bounty id.
func matchProgress(id string, f MatchFacts) int {
	switch id {
	case "minimalist":
		if f.Won && f.Role == "crew" && f.Strokes >= MinStrokes && f.MaxRoundStroke < MinimalistStrokes {
			return 1
		}
	case "forger":
		if f.StartImpostor && f.SurvivedRound1 && f.Round1Votes == 0 {
			return 1
		}
	case "critic":
		return f.CorrectVotes
	case "survivor":
		if f.AliveEnd {
			return 1
		}
	case "nightowl":
		if !f.StartImpostor {
			return f.NightsSurvived
		}
	case "winner":
		if f.Won {
			return 1
		}
	}
	return 0
}
