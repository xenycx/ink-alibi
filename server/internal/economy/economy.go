// Package economy is the persistent player economy: anonymous profiles,
// Ink Drops (soft currency), Golden Nibs (prestige currency), XP and levels,
// daily bounties, the cosmetics catalog, the shop and the locker.
//
// Everything lives in one SQLite file ($DATA_DIR/economy.db, WAL mode) opened
// with the pure-Go modernc.org/sqlite driver (the binary is built with
// CGO_ENABLED=0). Every change is one transaction written straight to disk:
// there is no in-memory "flush later" state that a restart could lose.
//
// Payouts are server-authoritative: the hub hands the finished match to
// SettleMatch; clients never report earnings.
package economy

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

// FileName is the database file inside the data directory.
const FileName = "economy.db"

// Errors. Code() gives the API error code.
var (
	ErrUnauthorized = codeErr("unauthorized")
	ErrNotFound     = codeErr("not_found")
	ErrDisabled     = codeErr("economy_disabled")
	ErrFrozen       = codeErr("profile_frozen")
	ErrUnknownItem  = codeErr("unknown_item")
	ErrOwned        = codeErr("already_owned")
	ErrNotOwned     = codeErr("not_owned")
	ErrNotForSale   = codeErr("not_for_sale")
	ErrPoor         = codeErr("not_enough_currency")
	ErrBadSlot      = codeErr("bad_slot")
	ErrNothingLeft  = codeErr("nothing_left")
	ErrBadRequest   = codeErr("bad_request")
	ErrBadCode      = codeErr("bad_code")
	ErrLinked       = codeErr("already_linked")
)

type codeErr string

func (e codeErr) Error() string { return "economy: " + string(e) }
func (e codeErr) Code() string  { return string(e) }

// Settings are the admin-controlled economy knobs (store.Config.Economy).
type Settings struct {
	Enabled    bool
	Multiplier float64 // scales match Ink (0.5 … 5)
	DailyCap   int     // Ink a profile can earn from matches per day
}

// DefaultSettings is a fresh server's economy.
func DefaultSettings() Settings { return Settings{Enabled: true, Multiplier: 1, DailyCap: 1500} }

// Normalize clamps out-of-range values.
func (s Settings) Normalize() Settings {
	if s.Multiplier <= 0 {
		s.Multiplier = 1
	}
	s.Multiplier = min(max(s.Multiplier, 0.5), 5)
	if s.DailyCap <= 0 {
		s.DailyCap = DefaultSettings().DailyCap
	}
	s.DailyCap = min(s.DailyCap, 100000)
	return s
}

// Service is the economy. It is safe for concurrent use.
type Service struct {
	db     *sql.DB
	path   string
	imgDir string // custom item artwork (custom.go)
	log    *slog.Logger
	now    func() time.Time

	// Settings returns the current admin settings; nil means DefaultSettings.
	Settings func() Settings

	// OnLookChange is called (outside any lock) after a profile's equipped
	// cosmetics changed, so live rooms can update. May be nil.
	OnLookChange func(profileID string, look Look)

	// DiscordStored returns the Discord app saved in the admin console
	// (env DISCORD_CLIENT_ID / DISCORD_CLIENT_SECRET win). May be nil.
	DiscordStored func() DiscordConfig

	discord *discordState

	claimMu sync.Mutex
	claims  map[string]claim // Discord login hand-off, see discord.go
}

// Open opens (creating if needed) dir/economy.db and migrates it.
func Open(dir string, log *slog.Logger) (*Service, error) {
	if log == nil {
		log = slog.Default()
	}
	path := filepath.Join(dir, FileName)
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)" +
		"&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=cache_size(-2048)" +
		"&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("economy: open: %w", err)
	}
	// One connection: SQLite has one writer anyway, and a single connection
	// keeps the page cache (and memory) to one small pool.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)
	s := &Service{db: db, path: path, imgDir: filepath.Join(dir, ImageDir), log: log, now: time.Now, claims: map[string]claim{}}
	if err := s.migrate(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := s.loadCustom(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := s.loadOverrides(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	_ = os.Chmod(path, 0o600)
	s.discord = newDiscordState()
	return s, nil
}

// Close closes the database.
func (s *Service) Close() error { return s.db.Close() }

func (s *Service) settings() Settings {
	if s.Settings == nil {
		return DefaultSettings()
	}
	return s.Settings().Normalize()
}

// Enabled reports whether the economy is switched on.
func (s *Service) Enabled() bool { return s.settings().Enabled }

// tx runs fn in a write transaction (BEGIN IMMEDIATE via _txlock).
func (s *Service) tx(ctx context.Context, fn func(*sql.Tx) error) error {
	t, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(t); err != nil {
		_ = t.Rollback()
		return err
	}
	return t.Commit()
}

// ---- days ------------------------------------------------------------------

// The economy day starts at midnight in Tbilisi (UTC+4, no DST): daily
// bounties, the shop rotation, the daily cap and first-win reset then.
var dayZone = time.FixedZone("GET", 4*60*60)

// Day returns the economy day (YYYY-MM-DD in Tbilisi) for t.
func Day(t time.Time) string { return t.In(dayZone).Format(time.DateOnly) }

// NextDay returns when the economy day after t starts.
func NextDay(t time.Time) time.Time {
	l := t.In(dayZone)
	y, m, d := l.Date()
	return time.Date(y, m, d+1, 0, 0, 0, 0, dayZone)
}

// isCode reports whether err carries an API code.
func isCode(err error) (string, bool) {
	var c interface{ Code() string }
	if errors.As(err, &c) {
		return c.Code(), true
	}
	return "", false
}
