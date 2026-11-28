package economy

import (
	"context"
	"database/sql"
	"errors"
)

// Summary is what one player gets told after a settlement (the `reward`
// message). Lines are already applied to the wallet.
type Summary struct {
	Kind        string       `json:"kind"`                 // match | stamps
	Ineligible  string       `json:"ineligible,omitempty"` // why nothing was paid (NoPay*)
	Lines       []Line       `json:"lines"`
	Ink         int          `json:"ink"`  // total Ink of the lines
	Nibs        int          `json:"nibs"` // total Nibs of the lines
	XPBefore    int          `json:"xpBefore"`
	XPAfter     int          `json:"xpAfter"`
	LevelBefore int          `json:"levelBefore"`
	LevelAfter  int          `json:"levelAfter"`
	Wallet      Wallet       `json:"wallet"`
	Bounties    []BountyView `json:"bounties,omitempty"`
}

// Wallet is a balance.
type Wallet struct {
	Ink  int `json:"ink"`
	Nibs int `json:"nibs"`
}

// profileRow is the mutable part of a profile inside a settlement.
type profileRow struct {
	ink, nibs, xp, streak, matches, wins int
	frozen                               bool
}

func loadRow(ctx context.Context, t *sql.Tx, id string) (profileRow, error) {
	var r profileRow
	var frozen int
	err := t.QueryRowContext(ctx, `SELECT ink, nibs, xp, streak, matches, wins, frozen FROM profiles WHERE id = ?`, id).
		Scan(&r.ink, &r.nibs, &r.xp, &r.streak, &r.matches, &r.wins, &frozen)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	r.frozen = frozen != 0
	return r, err
}

type dailyRow struct {
	earned                        int
	firstWin, streakNib, sweepNib bool
}

func loadDaily(ctx context.Context, t *sql.Tx, id, day string) (dailyRow, error) {
	var d dailyRow
	var fw, sn, sw int
	err := t.QueryRowContext(ctx, `SELECT earned, first_win, streak_nib, sweep_nib FROM daily WHERE profile_id = ? AND day = ?`, id, day).
		Scan(&d.earned, &fw, &sn, &sw)
	if errors.Is(err, sql.ErrNoRows) {
		return d, nil
	}
	d.firstWin, d.streakNib, d.sweepNib = fw != 0, sn != 0, sw != 0
	return d, err
}

func saveDaily(ctx context.Context, t *sql.Tx, id, day string, d dailyRow) error {
	b := func(x bool) int {
		if x {
			return 1
		}
		return 0
	}
	_, err := t.ExecContext(ctx, `INSERT INTO daily (profile_id, day, earned, first_win, streak_nib, sweep_nib) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (profile_id, day) DO UPDATE SET earned = excluded.earned, first_win = excluded.first_win,
		streak_nib = excluded.streak_nib, sweep_nib = excluded.sweep_nib`,
		id, day, d.earned, b(d.firstWin), b(d.streakNib), b(d.sweepNib))
	return err
}

// grantItem adds an item to the inventory (no-op when owned).
func grantItem(ctx context.Context, t *sql.Tx, id, item string, at int64) error {
	_, err := t.ExecContext(ctx, `INSERT OR IGNORE INTO inventory (profile_id, item_id, unlocked_at) VALUES (?, ?, ?)`, id, item, at)
	return err
}

func ledger(ctx context.Context, t *sql.Tx, id string, at int64, kind string, ink, nibs int, ref string) error {
	if ink == 0 && nibs == 0 {
		return nil
	}
	_, err := t.ExecContext(ctx, `INSERT INTO ledger (profile_id, at, kind, ink, nibs, ref) VALUES (?, ?, ?, ?, ?, ?)`, id, at, kind, ink, nibs, ref)
	return err
}

// bountyProgress adds progress to today's bounties and returns the lines for
// bounties completed now (plus the sweep Nib when all are done).
func (s *Service) bountyProgress(ctx context.Context, t *sql.Tx, id, day string, d *dailyRow, add func(string) int) ([]Line, error) {
	views, err := s.bountyViews(ctx, t, id, day)
	if err != nil {
		return nil, err
	}
	var lines []Line
	done := 0
	for _, v := range views {
		if v.Done {
			done++
			continue
		}
		n := add(v.ID)
		if n <= 0 {
			continue
		}
		p := min(v.Progress+n, v.Goal)
		fin := p >= v.Goal
		if _, err := t.ExecContext(ctx, `INSERT INTO bounties (profile_id, day, bounty_id, progress, done) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (profile_id, day, bounty_id) DO UPDATE SET progress = excluded.progress, done = excluded.done`,
			id, day, v.ID, p, fin); err != nil {
			return nil, err
		}
		if fin {
			done++
			lines = append(lines, Line{Key: "bounty." + v.ID, Ink: v.Reward})
		}
	}
	if done >= DailyBounties && !d.sweepNib {
		d.sweepNib = true
		lines = append(lines, Line{Key: "sweep", Nibs: 1})
	}
	return lines, nil
}

// MatchInput is one player of a finished match.
type MatchInput struct {
	ProfileID  string
	Ineligible string // "" = eligible, else a NoPay* reason
	Facts      MatchFacts
}

// SettleMatch pays out a finished match. It returns a summary per profile id
// (eligible or not); players without a profile are skipped. Each profile is
// its own transaction so one failure does not cost the others.
func (s *Service) SettleMatch(ctx context.Context, ref string, players []MatchInput) map[string]Summary {
	out := make(map[string]Summary, len(players))
	set := s.settings()
	for _, p := range players {
		if p.ProfileID == "" {
			continue
		}
		reason := p.Ineligible
		if !set.Enabled {
			reason = NoPayDisabled
		}
		sum, err := s.settleOne(ctx, p.ProfileID, ref, reason, p.Facts, set)
		if err != nil {
			s.log.Error("economy: settle match", "profile", p.ProfileID, "err", err)
			continue
		}
		out[p.ProfileID] = sum
	}
	return out
}

func (s *Service) settleOne(ctx context.Context, id, ref, reason string, f MatchFacts, set Settings) (Summary, error) {
	now := s.now()
	at, day := now.UnixMilli(), Day(now)
	var sum Summary
	err := s.tx(ctx, func(t *sql.Tx) error {
		row, err := loadRow(ctx, t, id)
		if err != nil {
			return err
		}
		if row.frozen && reason == "" {
			reason = NoPayFrozen
		}
		lvl0, _, _ := LevelFor(row.xp)
		sum = Summary{Kind: "match", Ineligible: reason, Lines: []Line{}, XPBefore: row.xp, XPAfter: row.xp, LevelBefore: lvl0, LevelAfter: lvl0}
		if reason != "" {
			sum.Wallet = Wallet{row.ink, row.nibs}
			sum.Bounties, err = s.bountyViews(ctx, t, id, day)
			return err
		}
		d, err := loadDaily(ctx, t, id, day)
		if err != nil {
			return err
		}
		lines, xp := matchLines(f, set.Multiplier, !d.firstWin)
		if f.Won {
			d.firstWin = true
		}
		lines = applyCap(lines, set.DailyCap-d.earned)
		earned, _ := sumInk(lines)
		d.earned += earned

		// Streak.
		row.matches++
		if f.Won {
			row.wins++
			row.streak++
			if row.streak >= StreakForNib && !d.streakNib {
				d.streakNib = true
				lines = append(lines, Line{Key: "streak", N: row.streak, Nibs: 1})
			}
		} else {
			row.streak = 0
		}

		// Bounties (outside the cap).
		bl, err := s.bountyProgress(ctx, t, id, day, &d, func(b string) int { return matchProgress(b, f) })
		if err != nil {
			return err
		}
		lines = append(lines, bl...)

		// XP and levels.
		row.xp += xp
		lvl1, _, _ := LevelFor(row.xp)
		lines = append(lines, levelLines(lvl0, lvl1)...)

		if err := s.applyLines(ctx, t, id, at, "match", ref, &row, lines); err != nil {
			return err
		}
		if err := saveDaily(ctx, t, id, day, d); err != nil {
			return err
		}
		sum.Lines = lines
		sum.Ink, sum.Nibs = sumInk(lines)
		sum.XPAfter, sum.LevelAfter = row.xp, lvl1
		sum.Wallet = Wallet{row.ink, row.nibs}
		sum.Bounties, err = s.bountyViews(ctx, t, id, day)
		return err
	})
	return sum, err
}

// applyLines writes the lines' currency, items and the profile row.
func (s *Service) applyLines(ctx context.Context, t *sql.Tx, id string, at int64, kind, ref string, row *profileRow, lines []Line) error {
	ink, nibs := sumInk(lines)
	row.ink = max(row.ink+ink, 0)
	row.nibs = max(row.nibs+nibs, 0)
	for _, l := range lines {
		if l.Item != "" {
			if err := grantItem(ctx, t, id, l.Item, at); err != nil {
				return err
			}
		}
	}
	if _, err := t.ExecContext(ctx, `UPDATE profiles SET ink = ?, nibs = ?, xp = ?, streak = ?, matches = ?, wins = ?, seen_at = ? WHERE id = ?`,
		row.ink, row.nibs, row.xp, row.streak, row.matches, row.wins, at, id); err != nil {
		return err
	}
	return ledger(ctx, t, id, at, kind, ink, nibs, ref)
}

// SettleStamps pays stamps received after a match (Best Sketch / Best Bluff).
// stamps maps profile id → stamps received. Stamps count toward the daily
// cap and the "crowd" bounty and give XP like match Ink.
func (s *Service) SettleStamps(ctx context.Context, ref string, stamps map[string]int) map[string]Summary {
	out := make(map[string]Summary, len(stamps))
	set := s.settings()
	if !set.Enabled {
		return out
	}
	for id, n := range stamps {
		if n <= 0 {
			continue
		}
		sum, err := s.settleStampsOne(ctx, id, ref, min(n, MaxStampsPaid), set)
		if err != nil {
			s.log.Error("economy: settle stamps", "profile", id, "err", err)
			continue
		}
		out[id] = sum
	}
	return out
}

func (s *Service) settleStampsOne(ctx context.Context, id, ref string, n int, set Settings) (Summary, error) {
	now := s.now()
	at, day := now.UnixMilli(), Day(now)
	var sum Summary
	err := s.tx(ctx, func(t *sql.Tx) error {
		row, err := loadRow(ctx, t, id)
		if err != nil {
			return err
		}
		lvl0, _, _ := LevelFor(row.xp)
		sum = Summary{Kind: "stamps", Lines: []Line{}, XPBefore: row.xp, XPAfter: row.xp, LevelBefore: lvl0, LevelAfter: lvl0,
			Wallet: Wallet{row.ink, row.nibs}}
		if row.frozen {
			sum.Ineligible = NoPayFrozen
			return nil
		}
		d, err := loadDaily(ctx, t, id, day)
		if err != nil {
			return err
		}
		base := n * InkStamp
		lines := applyCap([]Line{{Key: "stamps", N: n, Ink: scale(base, set.Multiplier)}}, set.DailyCap-d.earned)
		earned, _ := sumInk(lines)
		d.earned += earned
		bl, err := s.bountyProgress(ctx, t, id, day, &d, func(b string) int {
			if b == "crowd" {
				return n
			}
			return 0
		})
		if err != nil {
			return err
		}
		lines = append(lines, bl...)
		row.xp += base
		lvl1, _, _ := LevelFor(row.xp)
		lines = append(lines, levelLines(lvl0, lvl1)...)
		if err := s.applyLines(ctx, t, id, at, "stamps", ref, &row, lines); err != nil {
			return err
		}
		if err := saveDaily(ctx, t, id, day, d); err != nil {
			return err
		}
		sum.Lines = lines
		sum.Ink, sum.Nibs = sumInk(lines)
		sum.XPAfter, sum.LevelAfter = row.xp, lvl1
		sum.Wallet = Wallet{row.ink, row.nibs}
		sum.Bounties, err = s.bountyViews(ctx, t, id, day)
		return err
	})
	return sum, err
}
