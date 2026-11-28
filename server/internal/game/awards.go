package game

import "sort"

// voteRec is one vote that counted in a round's tally (skip votes and votes
// dropped before resolution are not recorded).
type voteRec struct {
	round      int
	voter      string
	target     string
	targetRole Role // the target's role when the vote was resolved
}

// computeAwards derives the end-of-game awards from the whole match. Every award is
// deterministic: ties go to the player with the lower slot. The result is
// never nil; awards without a qualifying player are left out. Order:
// sharpest_eye, most_suspected, master_bluffer, survivor.
//
// Definitions (votes = votes counted in a vote tally, "skip" excluded):
//   - "crew member" = final role crew (an infected player ends as impostor).
//   - sharpest_eye: crew member with the most votes cast on players who were
//     impostors at that moment; value = that count (≥ 1).
//   - most_suspected: crew member with the most votes received; value = votes (≥ 1).
//   - master_bluffer: final-role impostor (incl. infected) alive at the end
//     with the fewest votes received while an impostor; if no impostor is
//     alive, the impostor who died in the latest round. value = votes
//     received while an impostor.
//   - survivor: crew member alive at the end who received no vote all match;
//     value = rounds played.
func (g *Game) computeAwards() []Award {
	out := []Award{}
	received := make(map[string]int)      // all votes received
	receivedAsImp := make(map[string]int) // votes received while an impostor
	eye := make(map[string]int)           // votes cast on a then-impostor
	for _, v := range g.voteLog {
		received[v.target]++
		if v.targetRole == RoleImpostor {
			receivedAsImp[v.target]++
			eye[v.voter]++
		}
	}

	ps := append([]*player(nil), g.players...)
	sort.SliceStable(ps, func(i, j int) bool { return ps[i].Slot < ps[j].Slot })

	// pick returns the first (lowest slot) candidate with the best score;
	// better(a, b) reports whether score a beats score b strictly.
	pick := func(ok func(*player) bool, score func(*player) int, better func(a, b int) bool) (*player, int) {
		var best *player
		bs := 0
		for _, p := range ps {
			if !ok(p) {
				continue
			}
			s := score(p)
			if best == nil || better(s, bs) {
				best, bs = p, s
			}
		}
		return best, bs
	}
	more := func(a, b int) bool { return a > b }
	fewer := func(a, b int) bool { return a < b }
	crew := func(p *player) bool { return p.role == RoleCrew }

	if p, n := pick(crew, func(p *player) int { return eye[p.ID] }, more); p != nil && n >= 1 {
		out = append(out, Award{ID: AwardSharpestEye, Player: p.ID, Value: n})
	}
	if p, n := pick(crew, func(p *player) int { return received[p.ID] }, more); p != nil && n >= 1 {
		out = append(out, Award{ID: AwardMostSuspected, Player: p.ID, Value: n})
	}

	aliveImp := func(p *player) bool { return p.role == RoleImpostor && p.alive }
	if p, _ := pick(aliveImp, func(p *player) int { return receivedAsImp[p.ID] }, fewer); p != nil {
		out = append(out, Award{ID: AwardMasterBluffer, Player: p.ID, Value: receivedAsImp[p.ID]})
	} else if p, _ := pick(func(p *player) bool { return p.role == RoleImpostor },
		func(p *player) int { return p.diedRound }, more); p != nil {
		out = append(out, Award{ID: AwardMasterBluffer, Player: p.ID, Value: receivedAsImp[p.ID]})
	}

	for _, p := range ps {
		if p.role == RoleCrew && p.alive && received[p.ID] == 0 {
			out = append(out, Award{ID: AwardSurvivor, Player: p.ID, Value: g.round})
			break
		}
	}
	return out
}
