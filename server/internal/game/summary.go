package game

// MatchSummary is the per-player outcome of a finished match, used by the
// hub to pay out the economy. Only meaningful at gameover.
type MatchSummary struct {
	Winner  string
	Reason  string
	Rounds  int
	Players []PlayerSummary // in New order
}

// PlayerSummary is one player's verified match facts.
type PlayerSummary struct {
	ID             string
	Role           Role // final role (an infected player ends as impostor)
	StartRole      Role
	Alive          bool
	Won            bool // on the winning side (the hub also checks the player stayed)
	DiedRound      int  // 0 = alive at the end
	RoundsSurvived int  // rounds completed alive
	VotesCast      int  // counted votes on players (skip excluded)
	CorrectVotes   int  // votes cast on a then-impostor
	VotesReceived  int
	Round1Votes    int // votes received in round 1
	NightsSurvived int // nights survived while crew
	Awards         []string
}

// Summary returns the match summary.
func (g *Game) Summary() MatchSummary {
	ms := MatchSummary{Winner: g.winner, Reason: g.reason, Rounds: g.round}
	cast := map[string]int{}
	correct := map[string]int{}
	received := map[string]int{}
	round1 := map[string]int{}
	for _, v := range g.voteLog {
		cast[v.voter]++
		received[v.target]++
		if v.targetRole == RoleImpostor {
			correct[v.voter]++
		}
		if v.round == 1 {
			round1[v.target]++
		}
	}
	awards := map[string][]string{}
	for _, a := range g.awards {
		awards[a.Player] = append(awards[a.Player], a.ID)
	}
	for _, p := range g.players {
		survived := g.round
		if !p.alive {
			survived = max(p.diedRound-1, 0)
		} else if g.phase != PhaseGameOver {
			survived = max(g.round-1, 0)
		}
		won := (g.winner == WinnerCrew && p.role == RoleCrew) || (g.winner == WinnerImpostors && p.role == RoleImpostor)
		ms.Players = append(ms.Players, PlayerSummary{
			ID: p.ID, Role: p.role, StartRole: p.startRole, Alive: p.alive, Won: won,
			DiedRound: p.diedRound, RoundsSurvived: survived,
			VotesCast: cast[p.ID], CorrectVotes: correct[p.ID], VotesReceived: received[p.ID],
			Round1Votes: round1[p.ID], NightsSurvived: p.nights, Awards: awards[p.ID],
		})
	}
	return ms
}
