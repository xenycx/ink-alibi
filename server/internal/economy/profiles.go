package economy

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"time"
)

const (
	maxDeviceKeys = 10 // oldest device keys beyond this are dropped
	touchEvery    = time.Hour
)

// Credential is "<profile id>.<device key>", kept in the browser's localStorage.
type Credential = string

func newProfileID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func newKey() string {
	var b [32]byte
	_, _ = rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

func hashKey(k string) string {
	s := sha256.Sum256([]byte(k))
	return hex.EncodeToString(s[:])
}

func validProfileID(id string) bool {
	if len(id) != 16 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil && strings.ToLower(id) == id
}

// splitCredential parses "<id>.<key>".
func splitCredential(c string) (id, key string, ok bool) {
	id, key, ok = strings.Cut(c, ".")
	if !ok || !validProfileID(id) || len(key) != 43 {
		return "", "", false
	}
	return id, key, true
}

// Create makes a new empty profile and returns its credential.
func (s *Service) Create(ctx context.Context) (Credential, error) {
	id, key := newProfileID(), newKey()
	now := s.now().UnixMilli()
	err := s.tx(ctx, func(t *sql.Tx) error {
		if _, err := t.ExecContext(ctx, `INSERT INTO profiles (id, created_at, seen_at) VALUES (?, ?, ?)`, id, now, now); err != nil {
			return err
		}
		_, err := t.ExecContext(ctx, `INSERT INTO profile_keys (key_hash, profile_id, kind, created_at, used_at) VALUES (?, ?, 'device', ?, ?)`,
			hashKey(key), id, now, now)
		return err
	})
	if err != nil {
		return "", err
	}
	return id + "." + key, nil
}

// Authenticate checks a credential and returns the profile id.
func (s *Service) Authenticate(ctx context.Context, cred string) (string, error) {
	id, key, ok := splitCredential(cred)
	if !ok {
		return "", ErrUnauthorized
	}
	h := hashKey(key)
	var owner, kind string
	var used int64
	err := s.db.QueryRowContext(ctx, `SELECT profile_id, kind, used_at FROM profile_keys WHERE key_hash = ?`, h).Scan(&owner, &kind, &used)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (owner != id || kind != "device")) {
		return "", ErrUnauthorized
	}
	if err != nil {
		return "", err
	}
	now := s.now()
	if now.Sub(time.UnixMilli(used)) > touchEvery {
		ms := now.UnixMilli()
		_ = s.tx(ctx, func(t *sql.Tx) error {
			if _, err := t.ExecContext(ctx, `UPDATE profile_keys SET used_at = ? WHERE key_hash = ?`, ms, h); err != nil {
				return err
			}
			_, err := t.ExecContext(ctx, `UPDATE profiles SET seen_at = ? WHERE id = ?`, ms, id)
			return err
		})
	}
	return id, nil
}

// mintDeviceKey adds a device key for id (inside t) and trims old ones.
func (s *Service) mintDeviceKey(ctx context.Context, t *sql.Tx, id string) (Credential, error) {
	key := newKey()
	now := s.now().UnixMilli()
	if _, err := t.ExecContext(ctx, `INSERT INTO profile_keys (key_hash, profile_id, kind, created_at, used_at) VALUES (?, ?, 'device', ?, ?)`,
		hashKey(key), id, now, now); err != nil {
		return "", err
	}
	if _, err := t.ExecContext(ctx, `DELETE FROM profile_keys WHERE profile_id = ? AND kind = 'device' AND key_hash NOT IN
		(SELECT key_hash FROM profile_keys WHERE profile_id = ? AND kind = 'device' ORDER BY used_at DESC LIMIT ?)`,
		id, id, maxDeviceKeys); err != nil {
		return "", err
	}
	return id + "." + key, nil
}

// ---- recovery codes --------------------------------------------------------

const codeAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ" // Crockford base32

// NewRecoveryCode replaces the profile's recovery code and returns the new
// one. Only its hash is stored, so it can be shown exactly once.
func (s *Service) NewRecoveryCode(ctx context.Context, id string) (string, error) {
	var b [20]byte
	_, _ = rand.Read(b[:])
	raw := make([]byte, 20)
	for i, x := range b {
		raw[i] = codeAlphabet[int(x)%32]
	}
	now := s.now().UnixMilli()
	err := s.tx(ctx, func(t *sql.Tx) error {
		if _, err := t.ExecContext(ctx, `DELETE FROM profile_keys WHERE profile_id = ? AND kind = 'recovery'`, id); err != nil {
			return err
		}
		_, err := t.ExecContext(ctx, `INSERT INTO profile_keys (key_hash, profile_id, kind, created_at, used_at) VALUES (?, ?, 'recovery', ?, ?)`,
			hashKey("recovery:"+string(raw)), id, now, now)
		return err
	})
	if err != nil {
		return "", err
	}
	r := string(raw)
	return "INK-" + r[0:5] + "-" + r[5:10] + "-" + r[10:15] + "-" + r[15:20], nil
}

// normalizeCode turns user input into the 20 code characters, or "".
func normalizeCode(in string) string {
	in = strings.ToUpper(in)
	in = strings.TrimPrefix(strings.TrimSpace(in), "INK")
	var b strings.Builder
	for _, r := range in {
		switch {
		case r == 'O':
			r = '0'
		case r == 'I' || r == 'L':
			r = '1'
		case r == 'U':
			r = 'V'
		}
		if strings.ContainsRune(codeAlphabet, r) {
			b.WriteRune(r)
		} else if r != '-' && r != ' ' {
			return ""
		}
	}
	if b.Len() != 20 {
		return ""
	}
	return b.String()
}

// Redeem signs this device into the profile owning the recovery code and
// returns a new device credential. The code keeps working until replaced.
func (s *Service) Redeem(ctx context.Context, code string) (Credential, error) {
	n := normalizeCode(code)
	if n == "" {
		return "", ErrBadCode
	}
	var cred Credential
	err := s.tx(ctx, func(t *sql.Tx) error {
		var id string
		err := t.QueryRowContext(ctx, `SELECT profile_id FROM profile_keys WHERE key_hash = ? AND kind = 'recovery'`,
			hashKey("recovery:"+n)).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrBadCode
		}
		if err != nil {
			return err
		}
		cred, err = s.mintDeviceKey(ctx, t, id)
		return err
	})
	return cred, err
}

// Delete removes a profile and everything it owns.
func (s *Service) Delete(ctx context.Context, id string) error {
	return s.tx(ctx, func(t *sql.Tx) error {
		_, err := t.ExecContext(ctx, `DELETE FROM profiles WHERE id = ?`, id)
		return err
	})
}

// ---- reading ---------------------------------------------------------------

// Look is what a live room needs about a profile: its equipped cosmetics.
type Look struct {
	Paper    string
	Pen      string
	Frame    string
	FX       string
	Badge    string
	Theme    string
	Stickers string // equipped sticker pack
	Palette  int    // colour block (0 = base only)
	Level    int
	Packs    []string // every owned sticker pack (reactions)
	Pic      string   // Discord picture URL ("" = none or turned off)
}

type queryer interface {
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
}

func owned(ctx context.Context, q queryer, id string) (map[string]bool, error) {
	rows, err := q.QueryContext(ctx, `SELECT item_id FROM inventory WHERE profile_id = ?`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]bool{}
	for rows.Next() {
		var it string
		if err := rows.Scan(&it); err != nil {
			return nil, err
		}
		m[it] = true
	}
	return m, rows.Err()
}

func equippedMap(ctx context.Context, q queryer, id string) (map[string]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT slot, item_id FROM equipped WHERE profile_id = ?`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]string{}
	for _, sl := range Slots {
		m[sl] = Defaults[sl]
	}
	for rows.Next() {
		var sl, it string
		if err := rows.Scan(&sl, &it); err != nil {
			return nil, err
		}
		if x := ItemByID(it); x != nil && x.Slot == sl {
			m[sl] = it
		}
	}
	return m, rows.Err()
}

// Look returns the equipped cosmetics of a profile.
func (s *Service) Look(ctx context.Context, id string) (Look, error) {
	return s.lookTx(ctx, s.db, id)
}

func (s *Service) lookTx(ctx context.Context, q queryer, id string) (Look, error) {
	var xp, usePic int
	var did, dav sql.NullString
	if err := q.QueryRowContext(ctx, `SELECT xp, discord_id, discord_avatar, use_discord_pic FROM profiles WHERE id = ?`, id).Scan(&xp, &did, &dav, &usePic); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Look{}, ErrNotFound
		}
		return Look{}, err
	}
	eq, err := equippedMap(ctx, q, id)
	if err != nil {
		return Look{}, err
	}
	inv, err := owned(ctx, q, id)
	if err != nil {
		return Look{}, err
	}
	lvl, _, _ := LevelFor(xp)
	l := Look{
		Paper: eq[SlotPaper], Pen: eq[SlotPen], Frame: eq[SlotFrame], FX: eq[SlotFX],
		Badge: eq[SlotBadge], Theme: eq[SlotTheme], Stickers: eq[SlotStickers], Level: lvl,
	}
	if p := ItemByID(eq[SlotPalette]); p != nil {
		l.Palette = p.Block
	}
	if usePic != 0 {
		l.Pic = DiscordPicURL(did.String, dav.String)
	}
	l.Packs = []string{"stickers.basic"}
	items := Items()
	for i := range items {
		if it := &items[i]; it.Slot == SlotStickers && !it.Free && inv[it.ID] {
			l.Packs = append(l.Packs, it.ID)
		}
	}
	return l, nil
}

// OwnsSticker reports whether a look's packs include sticker.
func (l Look) OwnsSticker(sticker string) bool { return stickerInPacks(sticker, l.Packs) }

// BountyView is one of today's bounties.
type BountyView struct {
	Bounty
	Progress int  `json:"progress"`
	Done     bool `json:"done"`
}

// Me is GET /api/me.
type Me struct {
	ID        string            `json:"id"`
	Ink       int               `json:"ink"`
	Nibs      int               `json:"nibs"`
	XP        int               `json:"xp"`
	Level     int               `json:"level"`
	XPInto    int               `json:"xpInto"`
	XPNeed    int               `json:"xpNeed"`
	Streak    int               `json:"streak"`
	Matches   int               `json:"matches"`
	Wins      int               `json:"wins"`
	Frozen    bool              `json:"frozen,omitempty"`
	Discord   bool              `json:"discord"`
	Pic       string            `json:"pic,omitempty"` // Discord picture URL (even when turned off for rooms)
	UsePic    bool              `json:"usePic"`        // show the Discord picture in rooms
	Owned     []string          `json:"owned"`
	Equipped  map[string]string `json:"equipped"`
	Bounties  []BountyView      `json:"bounties"`
	Day       string            `json:"day"`
	NextDay   int64             `json:"nextDay"` // epoch ms the day (bounties, shop) rolls over
	Earned    int               `json:"earned"`  // match Ink earned today
	DailyCap  int               `json:"dailyCap"`
	FirstWin  bool              `json:"firstWin"` // today's first-win bonus still available
	DeckSlots int               `json:"deckSlots"`
	CreatedAt int64             `json:"createdAt"`
}

// Me returns the profile overview.
func (s *Service) Me(ctx context.Context, id string) (Me, error) {
	now := s.now()
	day := Day(now)
	m := Me{ID: id, Day: day, NextDay: NextDay(now).UnixMilli(), DailyCap: s.settings().DailyCap}
	var frozen int
	var discord, dav sql.NullString
	var usePic int
	err := s.db.QueryRowContext(ctx, `SELECT ink, nibs, xp, streak, matches, wins, frozen, discord_id, discord_avatar, use_discord_pic, created_at FROM profiles WHERE id = ?`, id).
		Scan(&m.Ink, &m.Nibs, &m.XP, &m.Streak, &m.Matches, &m.Wins, &frozen, &discord, &dav, &usePic, &m.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Me{}, ErrNotFound
	}
	if err != nil {
		return Me{}, err
	}
	m.Frozen, m.Discord = frozen != 0, discord.Valid
	m.Pic, m.UsePic = DiscordPicURL(discord.String, dav.String), usePic != 0
	m.Level, m.XPInto, m.XPNeed = LevelFor(m.XP)
	inv, err := owned(ctx, s.db, id)
	if err != nil {
		return Me{}, err
	}
	m.Owned = []string{}
	m.DeckSlots = 1
	items := Items()
	for i := range items {
		it := &items[i]
		if it.Free || inv[it.ID] {
			m.Owned = append(m.Owned, it.ID)
			if it.Slot == SlotDeck {
				m.DeckSlots++
			}
		}
	}
	if m.Equipped, err = equippedMap(ctx, s.db, id); err != nil {
		return Me{}, err
	}
	var firstWin int
	err = s.db.QueryRowContext(ctx, `SELECT earned, first_win FROM daily WHERE profile_id = ? AND day = ?`, id, day).Scan(&m.Earned, &firstWin)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Me{}, err
	}
	m.FirstWin = firstWin == 0
	m.Bounties, err = s.bountyViews(ctx, s.db, id, day)
	return m, err
}

func (s *Service) bountyViews(ctx context.Context, q queryer, id, day string) ([]BountyView, error) {
	rows, err := q.QueryContext(ctx, `SELECT bounty_id, progress, done FROM bounties WHERE profile_id = ? AND day = ?`, id, day)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	prog := map[string][2]int{}
	for rows.Next() {
		var b string
		var p, d int
		if err := rows.Scan(&b, &p, &d); err != nil {
			return nil, err
		}
		prog[b] = [2]int{p, d}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []BountyView{}
	for _, b := range bountiesFor(day, id) {
		p := prog[b.ID]
		out = append(out, BountyView{Bounty: b, Progress: min(p[0], b.Goal), Done: p[1] != 0})
	}
	return out, nil
}
