// Package store persists the small amount of durable server state:
// admin config, bans and the match history. Live rooms are never persisted.
//
// Files in the data directory (dir 0700, files 0600):
//
//	config.json    Config, rewritten atomically
//	bans.json      []Ban, rewritten atomically
//	history.jsonl  one MatchRecord per line, append-only (last 2000 kept in memory)
//	secrets.json   Secrets (admin password hash, session secret, AI key), rewritten atomically
//	packs.json     []EventPack (admin prompt packs), rewritten atomically; a corrupt file is ignored
package store

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// MaxMatches is the number of match records kept in memory.
const MaxMatches = 2000

const (
	configFile  = "config.json"
	bansFile    = "bans.json"
	historyFile = "history.jsonl"
	secretsFile = "secrets.json"
	dirPerm     = 0o700
	filePerm    = 0o600
	// maxLine bounds a single history line when loading (a match of 30 players is ~3 KiB).
	maxLine = 1 << 20
)

// Ban is an IP and/or (lowercased) name ban. Times are epoch milliseconds.
type Ban struct {
	ID        string `json:"id"`
	IP        string `json:"ip,omitempty"`
	Name      string `json:"name,omitempty"`
	Reason    string `json:"reason,omitempty"`
	CreatedAt int64  `json:"createdAt"`
	ExpiresAt int64  `json:"expiresAt"`
}

// MatchPlayer is one player's outcome in a finished match.
type MatchPlayer struct {
	Profile  string `json:"profile,omitempty"` // economy profile id ("" = guest)
	Name     string `json:"name"`
	Role     string `json:"role"`
	Alive    bool   `json:"alive"`
	Won      bool   `json:"won"`
	Infected bool   `json:"infected,omitempty"`
	Twin     bool   `json:"twin,omitempty"`
	Left     bool   `json:"left,omitempty"` // left or was kicked before the game ended
}

// MatchRecord is a finished match. Times are epoch milliseconds.
type MatchRecord struct {
	ID        string        `json:"id"`
	Code      string        `json:"code"`
	Mode      string        `json:"mode"`
	StartedAt int64         `json:"startedAt"`
	EndedAt   int64         `json:"endedAt"`
	Winner    string        `json:"winner"`
	Reason    string        `json:"reason"`
	Rounds    int           `json:"rounds"`
	Players   []MatchPlayer `json:"players"`
}

// Config is the admin-controlled server configuration.
type Config struct {
	CreationOpen bool       `json:"creationOpen"`
	AIEnabled    bool       `json:"aiEnabled"`
	AIFeatures   AIFeatures `json:"aiFeatures"`
	Announcement string     `json:"announcement"`
	Look         Look       `json:"look"`
	Economy      Economy    `json:"economy"`
	AIDraw       AIDraw     `json:"aiDraw"`
}

// AIDraw is the admin's "Draw with AI" settings. Empty values mean the
// built-in defaults (aidraw.DefaultModel / aidraw.DefaultSystemPrompt).
type AIDraw struct {
	Model        string `json:"model,omitempty"`
	SystemPrompt string `json:"systemPrompt,omitempty"`
}

// AIFeatures switches the AI features one by one (AIEnabled is the master
// switch; prompt generation itself has no separate switch). Fields are
// decoded onto DefaultAIFeatures, so a switch missing from an older
// config.json (or from a partial admin update) stays on: add new features as
// plain bool fields with a default in DefaultAIFeatures.
type AIFeatures struct {
	Clues  bool `json:"clues"`  // "clue" hint level
	Scenes bool `json:"scenes"` // AI scene prompts (aiKind "scenes")
	Judge  bool `json:"judge"`  // AI judge for the last guess
	Recap  bool `json:"recap"`  // AI match recap
	// Helpers: the host's word helpers in the lobby (suggest similar words,
	// translate the custom word list).
	Helpers bool `json:"helpers"`
	// Translate: the "Translate" action on chat messages (English ↔ Georgian).
	Translate bool `json:"translate"`
}

// DefaultAIFeatures has every feature on.
func DefaultAIFeatures() AIFeatures {
	return AIFeatures{Clues: true, Scenes: true, Judge: true, Recap: true, Helpers: true, Translate: true}
}

// Economy is the admin's economy settings (see economy.Settings).
type Economy struct {
	Enabled    bool    `json:"enabled"`
	Multiplier float64 `json:"multiplier"`
	DailyCap   int     `json:"dailyCap"`
}

// DefaultEconomy is a fresh server's economy: on, ×1, 1500 Ink a day.
func DefaultEconomy() Economy { return Economy{Enabled: true, Multiplier: 1, DailyCap: 1500} }

// Look is the admin-chosen client presentation. Values are
// validated by internal/look; unknown values fall back to DefaultLook.
type Look struct {
	AvatarStyle string `json:"avatarStyle"`
	Animation   string `json:"animation"` // off | subtle | lively
	SoundPack   string `json:"soundPack"` // "builtin" or a pack id
}

// DefaultLook is the look of a fresh server.
func DefaultLook() Look {
	return Look{AvatarStyle: "thumbs", Animation: "subtle", SoundPack: "builtin"}
}

// DefaultConfig is used when config.json is missing or unreadable.
func DefaultConfig() Config {
	return Config{CreationOpen: true, AIEnabled: true, AIFeatures: DefaultAIFeatures(), Look: DefaultLook(), Economy: DefaultEconomy()}
}

// Store is goroutine-safe.
type Store struct {
	dir string
	now func() time.Time

	mu      sync.Mutex // guards everything below and serialises file writes
	config  Config
	bans    []Ban
	matches []MatchRecord // oldest first, len <= MaxMatches
	secrets Secrets
	packs   []EventPack
	// histNeedsNL is true when history.jsonl does not end with '\n'
	// (e.g. a torn trailing line after a crash); the next append starts a new line.
	histNeedsNL bool
}

// Open prepares dir (creating it with 0700) and loads the persisted state.
// If dir cannot be created or written to, it falls back to ./data.
// Missing files are not an error; corrupt config/bans files fall back to defaults
// and corrupt history lines are skipped.
func Open(dir string) (*Store, error) {
	if dir == "" {
		dir = "./data"
	}
	used := dir
	if err := ensureWritable(dir); err != nil {
		fallback := "./data"
		if filepath.Clean(dir) == filepath.Clean(fallback) {
			return nil, fmt.Errorf("store: data dir %q not writable: %w", dir, err)
		}
		if err2 := ensureWritable(fallback); err2 != nil {
			return nil, fmt.Errorf("store: data dir %q not writable (%v) and fallback %q failed: %w", dir, err, fallback, err2)
		}
		used = fallback
	}
	if abs, err := filepath.Abs(used); err == nil {
		used = abs
	}
	s := &Store{dir: used, now: time.Now, config: DefaultConfig()}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

func ensureWritable(dir string) error {
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".probe-*")
	if err != nil {
		return err
	}
	name := f.Name()
	f.Close()
	return os.Remove(name)
}

// Dir returns the absolute data directory actually in use.
func (s *Store) Dir() string { return s.dir }

func (s *Store) load() error {
	// config.json
	if b, err := os.ReadFile(filepath.Join(s.dir, configFile)); err == nil {
		c := DefaultConfig()
		if json.Unmarshal(b, &c) == nil {
			s.config = c
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("store: read config: %w", err)
	}
	// bans.json
	if b, err := os.ReadFile(filepath.Join(s.dir, bansFile)); err == nil {
		var bans []Ban
		if json.Unmarshal(b, &bans) == nil {
			s.bans = bans
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("store: read bans: %w", err)
	}
	// secrets.json — a corrupt file is a hard error: silently treating it as
	// "unconfigured" would reopen first-run setup.
	if err := s.loadSecrets(); err != nil {
		return err
	}
	// packs.json — never fatal: a corrupt file or pack is skipped with a log line
	s.loadPacks()
	// history.jsonl
	return s.loadHistory()
}

func (s *Store) loadHistory() error {
	f, err := os.Open(filepath.Join(s.dir, historyFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("store: open history: %w", err)
	}
	defer f.Close()

	// Keep a ring of the last MaxMatches non-empty lines.
	ring := make([][]byte, 0, 64)
	start := 0
	r := bufio.NewReaderSize(f, 64<<10)
	var last byte
	for {
		line, err := r.ReadSlice('\n')
		if len(line) > 0 {
			last = line[len(line)-1]
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			// Overlong line: accumulate it fully (bounded by maxLine) or skip it.
			buf := append([]byte(nil), line...)
			for errors.Is(err, bufio.ErrBufferFull) {
				line, err = r.ReadSlice('\n')
				if len(line) > 0 {
					last = line[len(line)-1]
				}
				if len(buf) <= maxLine {
					buf = append(buf, line...)
				}
			}
			if len(buf) > maxLine {
				buf = nil
			}
			line = buf
		}
		if t := bytes.TrimSpace(line); len(t) > 0 {
			cp := append([]byte(nil), t...)
			if len(ring) < MaxMatches {
				ring = append(ring, cp)
			} else {
				ring[start] = cp
				start = (start + 1) % MaxMatches
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			return fmt.Errorf("store: read history: %w", err)
		}
	}
	if st, err := f.Stat(); err == nil && st.Size() > 0 && last != '\n' {
		s.histNeedsNL = true
	}
	s.matches = make([]MatchRecord, 0, len(ring))
	for i := range ring {
		line := ring[(start+i)%len(ring)]
		var m MatchRecord
		if json.Unmarshal(line, &m) != nil {
			continue // corrupt (typically a torn trailing line): skip
		}
		s.matches = append(s.matches, m)
	}
	return nil
}

// Config returns the current configuration.
func (s *Store) Config() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.config
}

// SaveConfig persists c atomically and makes it current.
func (s *Store) SaveConfig(c Config) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return fmt.Errorf("store: encode config: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := writeAtomic(s.dir, configFile, append(b, '\n')); err != nil {
		return fmt.Errorf("store: save config: %w", err)
	}
	s.config = c
	return nil
}

// Bans returns a copy of the bans that have not expired yet.
func (s *Store) Bans() []Ban {
	now := s.now().UnixMilli()
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Ban, 0, len(s.bans))
	for _, b := range s.bans {
		if b.ExpiresAt > now {
			out = append(out, b)
		}
	}
	return out
}

// SaveBans replaces the ban list (expired entries are dropped) and persists it atomically.
func (s *Store) SaveBans(bans []Ban) error {
	now := s.now().UnixMilli()
	keep := make([]Ban, 0, len(bans))
	for _, b := range bans {
		if b.ExpiresAt > now {
			keep = append(keep, b)
		}
	}
	b, err := json.MarshalIndent(keep, "", "  ")
	if err != nil {
		return fmt.Errorf("store: encode bans: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := writeAtomic(s.dir, bansFile, append(b, '\n')); err != nil {
		return fmt.Errorf("store: save bans: %w", err)
	}
	s.bans = keep
	return nil
}

// AppendMatch appends m to history.jsonl (fsynced) and to the in-memory list.
func (s *Store) AppendMatch(m MatchRecord) error {
	b, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("store: encode match: %w", err)
	}
	b = append(b, '\n')
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.histNeedsNL {
		b = append([]byte{'\n'}, b...)
	}
	f, err := os.OpenFile(filepath.Join(s.dir, historyFile), os.O_WRONLY|os.O_APPEND|os.O_CREATE, filePerm)
	if err != nil {
		return fmt.Errorf("store: open history: %w", err)
	}
	_, werr := f.Write(b)
	serr := f.Sync()
	cerr := f.Close()
	if err := errors.Join(werr, serr, cerr); err != nil {
		return fmt.Errorf("store: append history: %w", err)
	}
	s.histNeedsNL = false
	s.matches = append(s.matches, m)
	if len(s.matches) > MaxMatches {
		n := copy(s.matches, s.matches[len(s.matches)-MaxMatches:])
		clear(s.matches[n:])
		s.matches = s.matches[:n]
	}
	return nil
}

// Matches returns up to limit records, newest first. limit <= 0 means all kept records.
func (s *Store) Matches(limit int) []MatchRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.matches)
	if limit <= 0 || limit > n {
		limit = n
	}
	out := make([]MatchRecord, 0, limit)
	for i := n - 1; i >= 0 && len(out) < limit; i-- {
		m := s.matches[i]
		m.Players = append([]MatchPlayer(nil), m.Players...)
		out = append(out, m)
	}
	return out
}

// writeAtomic writes data to dir/name via a temp file + fsync + rename + dir fsync.
func writeAtomic(dir, name string, data []byte) (err error) {
	f, err := os.CreateTemp(dir, "."+name+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() {
		if err != nil {
			f.Close()
			os.Remove(tmp)
		}
	}()
	if err = f.Chmod(filePerm); err != nil {
		return err
	}
	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmp, filepath.Join(dir, name)); err != nil {
		return err
	}
	if d, derr := os.Open(dir); derr == nil {
		_ = d.Sync() // best effort: not supported on every platform
		d.Close()
	}
	return nil
}
