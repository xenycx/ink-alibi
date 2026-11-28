package economy

import (
	"context"
	"database/sql"
	"fmt"
)

// migrations run in order; schema_version holds how many have been applied.
// Never edit an applied migration: append a new one.
var migrations = []string{
	// 1: initial schema
	`CREATE TABLE profiles (
		id           TEXT PRIMARY KEY,
		ink          INTEGER NOT NULL DEFAULT 0 CHECK (ink >= 0),
		nibs         INTEGER NOT NULL DEFAULT 0 CHECK (nibs >= 0),
		xp           INTEGER NOT NULL DEFAULT 0,
		level        INTEGER NOT NULL DEFAULT 1,
		streak       INTEGER NOT NULL DEFAULT 0,
		matches      INTEGER NOT NULL DEFAULT 0,
		wins         INTEGER NOT NULL DEFAULT 0,
		frozen       INTEGER NOT NULL DEFAULT 0,
		discord_id   TEXT UNIQUE,
		created_at   INTEGER NOT NULL,
		seen_at      INTEGER NOT NULL
	);
	CREATE TABLE profile_keys (
		key_hash    TEXT PRIMARY KEY,
		profile_id  TEXT NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
		kind        TEXT NOT NULL, -- device | recovery
		created_at  INTEGER NOT NULL,
		used_at     INTEGER NOT NULL
	);
	CREATE INDEX profile_keys_profile ON profile_keys(profile_id);
	CREATE TABLE inventory (
		profile_id  TEXT NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
		item_id     TEXT NOT NULL,
		unlocked_at INTEGER NOT NULL,
		PRIMARY KEY (profile_id, item_id)
	) WITHOUT ROWID;
	CREATE TABLE equipped (
		profile_id TEXT NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
		slot       TEXT NOT NULL,
		item_id    TEXT NOT NULL,
		PRIMARY KEY (profile_id, slot)
	) WITHOUT ROWID;
	CREATE TABLE daily (
		profile_id TEXT NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
		day        TEXT NOT NULL,
		earned     INTEGER NOT NULL DEFAULT 0,
		first_win  INTEGER NOT NULL DEFAULT 0,
		streak_nib INTEGER NOT NULL DEFAULT 0,
		sweep_nib  INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (profile_id, day)
	) WITHOUT ROWID;
	CREATE TABLE bounties (
		profile_id TEXT NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
		day        TEXT NOT NULL,
		bounty_id  TEXT NOT NULL,
		progress   INTEGER NOT NULL DEFAULT 0,
		done       INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (profile_id, day, bounty_id)
	) WITHOUT ROWID;
	CREATE TABLE ledger (
		id         INTEGER PRIMARY KEY,
		profile_id TEXT NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
		at         INTEGER NOT NULL,
		kind       TEXT NOT NULL,
		ink        INTEGER NOT NULL DEFAULT 0,
		nibs       INTEGER NOT NULL DEFAULT 0,
		ref        TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX ledger_profile ON ledger(profile_id, at);
	CREATE INDEX ledger_at ON ledger(at);
	CREATE TABLE word_decks (
		profile_id TEXT NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
		slot       INTEGER NOT NULL,
		name       TEXT NOT NULL,
		words      TEXT NOT NULL,
		PRIMARY KEY (profile_id, slot)
	) WITHOUT ROWID;`,
	// 2: Discord profile picture (avatar hash) and whether to show it in rooms
	`ALTER TABLE profiles ADD COLUMN discord_avatar TEXT;
	ALTER TABLE profiles ADD COLUMN use_discord_pic INTEGER NOT NULL DEFAULT 1;`,
	// 3: admin-made shop items (artwork in $DATA_DIR/shop-images/<id hex>)
	`CREATE TABLE custom_items (
		id         TEXT PRIMARY KEY,
		slot       TEXT NOT NULL,
		name       TEXT NOT NULL,
		price      INTEGER NOT NULL,
		currency   TEXT NOT NULL,
		rarity     TEXT NOT NULL,
		prompt     TEXT NOT NULL DEFAULT '',
		model      TEXT NOT NULL DEFAULT '',
		hidden     INTEGER NOT NULL DEFAULT 0,
		created_at INTEGER NOT NULL
	);`,
	// 4: admin overrides of built-in items (price, currency, rarity, retired)
	`CREATE TABLE item_overrides (
		id       TEXT PRIMARY KEY,
		price    INTEGER NOT NULL,
		currency TEXT NOT NULL,
		rarity   TEXT NOT NULL,
		hidden   INTEGER NOT NULL DEFAULT 0
	) WITHOUT ROWID;`,
}

func (s *Service) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_version (v INTEGER NOT NULL)`); err != nil {
		return fmt.Errorf("economy: migrate: %w", err)
	}
	var v int
	err := s.db.QueryRowContext(ctx, `SELECT v FROM schema_version`).Scan(&v)
	if err == sql.ErrNoRows {
		if _, err := s.db.ExecContext(ctx, `INSERT INTO schema_version (v) VALUES (0)`); err != nil {
			return fmt.Errorf("economy: migrate: %w", err)
		}
	} else if err != nil {
		return fmt.Errorf("economy: migrate: %w", err)
	}
	if v > len(migrations) {
		return fmt.Errorf("economy: database schema v%d is newer than this server (v%d)", v, len(migrations))
	}
	for i := v; i < len(migrations); i++ {
		err := s.tx(ctx, func(t *sql.Tx) error {
			if _, err := t.ExecContext(ctx, migrations[i]); err != nil {
				return err
			}
			_, err := t.ExecContext(ctx, `UPDATE schema_version SET v = ?`, i+1)
			return err
		})
		if err != nil {
			return fmt.Errorf("economy: migration %d: %w", i+1, err)
		}
		s.log.Info("economy schema migrated", "version", i+1)
	}
	return nil
}
