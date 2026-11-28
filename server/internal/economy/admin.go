package economy

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Stats is the admin overview.
type Stats struct {
	Profiles     int     `json:"profiles"`
	Active7d     int     `json:"active7d"`
	InkTotal     int64   `json:"inkTotal"`
	NibsTotal    int64   `json:"nibsTotal"`
	InkToday     int64   `json:"inkToday"`   // Ink paid out today (matches, stamps, bounties, levels)
	SpentToday   int64   `json:"spentToday"` // Ink spent today
	Frozen       int     `json:"frozen"`
	Linked       int     `json:"linked"` // profiles with Discord
	DBBytes      int64   `json:"dbBytes"`
	Enabled      bool    `json:"enabled"`
	Multiplier   float64 `json:"multiplier"`
	DailyCap     int     `json:"dailyCap"`
	DiscordReady bool    `json:"discordReady"`
}

// Stats returns the economy totals.
func (s *Service) Stats(ctx context.Context) (Stats, error) {
	now := s.now()
	set := s.settings()
	st := Stats{Enabled: set.Enabled, Multiplier: set.Multiplier, DailyCap: set.DailyCap, DiscordReady: s.discordConfig().ready()}
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(ink),0), COALESCE(SUM(nibs),0),
		COALESCE(SUM(frozen != 0),0), COALESCE(SUM(discord_id IS NOT NULL),0), COALESCE(SUM(seen_at >= ?),0) FROM profiles`,
		now.Add(-7*24*time.Hour).UnixMilli()).
		Scan(&st.Profiles, &st.InkTotal, &st.NibsTotal, &st.Frozen, &st.Linked, &st.Active7d)
	if err != nil {
		return st, err
	}
	start := NextDay(now).Add(-24 * time.Hour).UnixMilli()
	err = s.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(CASE WHEN ink > 0 THEN ink END),0), COALESCE(-SUM(CASE WHEN ink < 0 AND kind IN ('buy','sketchbook') THEN ink END),0)
		FROM ledger WHERE at >= ?`, start).Scan(&st.InkToday, &st.SpentToday)
	if fi, e := os.Stat(s.path); e == nil {
		st.DBBytes = fi.Size()
	}
	return st, err
}

// AdminProfile is one profile as the admin sees it.
type AdminProfile struct {
	Me
	Ledger []LedgerEntry `json:"ledger"`
}

// LedgerEntry is one ledger row.
type LedgerEntry struct {
	At   int64  `json:"at"`
	Kind string `json:"kind"`
	Ink  int    `json:"ink"`
	Nibs int    `json:"nibs"`
	Ref  string `json:"ref"`
}

// AdminProfile returns a profile with its last ledger entries.
func (s *Service) AdminProfile(ctx context.Context, id string) (AdminProfile, error) {
	id = strings.ToLower(strings.TrimSpace(id))
	if !validProfileID(id) {
		return AdminProfile{}, ErrNotFound
	}
	me, err := s.Me(ctx, id)
	if err != nil {
		return AdminProfile{}, err
	}
	ap := AdminProfile{Me: me, Ledger: []LedgerEntry{}}
	rows, err := s.db.QueryContext(ctx, `SELECT at, kind, ink, nibs, ref FROM ledger WHERE profile_id = ? ORDER BY id DESC LIMIT 50`, id)
	if err != nil {
		return ap, err
	}
	defer rows.Close()
	for rows.Next() {
		var e LedgerEntry
		if err := rows.Scan(&e.At, &e.Kind, &e.Ink, &e.Nibs, &e.Ref); err != nil {
			return ap, err
		}
		ap.Ledger = append(ap.Ledger, e)
	}
	return ap, rows.Err()
}

// Grant adds (or with negative values removes) currency; balances never go
// below zero. note is kept in the ledger.
func (s *Service) Grant(ctx context.Context, id string, ink, nibs int, note string) (Wallet, error) {
	if ink < -1_000_000 || ink > 1_000_000 || nibs < -10_000 || nibs > 10_000 {
		return Wallet{}, ErrBadRequest
	}
	at := s.now().UnixMilli()
	var w Wallet
	err := s.tx(ctx, func(t *sql.Tx) error {
		row, err := loadRow(ctx, t, id)
		if err != nil {
			return err
		}
		di, dn := max(ink, -row.ink), max(nibs, -row.nibs)
		row.ink += di
		row.nibs += dn
		if err := saveWallet(ctx, t, id, row); err != nil {
			return err
		}
		w = Wallet{row.ink, row.nibs}
		return ledger(ctx, t, id, at, "admin", di, dn, truncate(note, 80))
	})
	return w, err
}

// GrantMany grants nibs/ink to several profiles (room events); returns how many got it.
func (s *Service) GrantMany(ctx context.Context, ids []string, ink, nibs int, note string) int {
	n := 0
	for _, id := range ids {
		if _, err := s.Grant(ctx, id, ink, nibs, note); err == nil {
			n++
		} else if !errors.Is(err, ErrNotFound) {
			s.log.Error("economy: grant", "profile", id, "err", err)
		}
	}
	return n
}

// SetFrozen freezes (no earning, no buying) or unfreezes a profile.
func (s *Service) SetFrozen(ctx context.Context, id string, frozen bool) error {
	res, err := s.db.ExecContext(ctx, `UPDATE profiles SET frozen = ? WHERE id = ?`, frozen, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Backup writes a consistent copy of the database to w. The copy is made
// with VACUUM INTO next to the database (the data volume, not RAM-backed /tmp).
func (s *Service) Backup(ctx context.Context, w io.Writer) error {
	dir := filepath.Dir(s.path)
	tmp := filepath.Join(dir, fmt.Sprintf(".backup-%d.db", s.now().UnixNano()))
	defer os.Remove(tmp)
	if _, err := s.db.ExecContext(ctx, `VACUUM INTO ?`, tmp); err != nil {
		return err
	}
	f, err := os.Open(tmp)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(w, f)
	return err
}

// CleanupBackups removes leftovers from an interrupted backup.
func CleanupBackups(dir string) {
	m, _ := filepath.Glob(filepath.Join(dir, ".backup-*.db"))
	for _, p := range m {
		_ = os.Remove(p)
	}
}

func truncate(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > n {
		r = r[:n]
	}
	return string(r)
}
