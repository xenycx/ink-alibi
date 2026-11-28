package economy

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Discord linking: OAuth2 authorization-code flow with the "identify" scope.
// The Discord user id (profiles.discord_id) and avatar hash
// (profiles.discord_avatar, shown as the player's picture in rooms unless
// they turn it off) are stored; no name or e-mail. A linked Discord account works like a recovery code that never
// needs writing down: signing in with it on another device mints a device key.

const (
	discordStateTTL = 10 * time.Minute
	claimTTL        = 5 * time.Minute
	maxClaims       = 1000
)

// DiscordConfig is the OAuth application.
type DiscordConfig struct {
	ClientID     string
	ClientSecret string
}

func (c DiscordConfig) ready() bool { return c.ClientID != "" && c.ClientSecret != "" }

type discordState struct {
	key []byte // HMAC key for the OAuth state (per process: a restart voids in-flight logins)
}

func newDiscordState() *discordState {
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	return &discordState{key: k}
}

// DiscordEndpoints can be overridden in tests.
var DiscordEndpoints = struct {
	Authorize, Token, Me string
}{
	Authorize: "https://discord.com/oauth2/authorize",
	Token:     "https://discord.com/api/oauth2/token",
	Me:        "https://discord.com/api/users/@me",
}

// discordConfig: env DISCORD_CLIENT_ID / DISCORD_CLIENT_SECRET win over the
// values saved in the admin console (s.DiscordStored).
func (s *Service) discordConfig() DiscordConfig {
	c := DiscordConfig{ClientID: strings.TrimSpace(os.Getenv("DISCORD_CLIENT_ID")), ClientSecret: strings.TrimSpace(os.Getenv("DISCORD_CLIENT_SECRET"))}
	if c.ready() {
		return c
	}
	if s.DiscordStored != nil {
		return s.DiscordStored()
	}
	return DiscordConfig{}
}

// DiscordFromEnv reports whether the environment provides the Discord app.
func DiscordFromEnv() bool {
	return strings.TrimSpace(os.Getenv("DISCORD_CLIENT_ID")) != "" && strings.TrimSpace(os.Getenv("DISCORD_CLIENT_SECRET")) != ""
}

// DiscordReady reports whether Discord linking is configured.
func (s *Service) DiscordReady() bool { return s.discordConfig().ready() }

func (d *discordState) sign(payload string) string {
	m := hmac.New(sha256.New, d.key)
	m.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// DiscordStart returns the Discord authorize URL for profile id and the nonce
// the caller must keep in a cookie (it binds the callback to this browser).
func (s *Service) DiscordStart(id, redirectURI string) (authURL, nonce string, err error) {
	c := s.discordConfig()
	if !c.ready() {
		return "", "", ErrDisabled
	}
	nb := make([]byte, 16)
	_, _ = rand.Read(nb)
	nonce = hex.EncodeToString(nb)
	exp := s.now().Add(discordStateTTL).Unix()
	payload := id + "." + strconv.FormatInt(exp, 10) + "." + nonce
	state := payload + "." + s.discord.sign(payload)
	q := url.Values{
		"response_type": {"code"},
		"client_id":     {c.ClientID},
		"scope":         {"identify"},
		"state":         {state},
		"redirect_uri":  {redirectURI},
		"prompt":        {"none"},
	}
	return DiscordEndpoints.Authorize + "?" + q.Encode(), nonce, nil
}

// checkState verifies the state and returns its profile id.
func (s *Service) checkState(state, nonce string) (string, bool) {
	parts := strings.Split(state, ".")
	if len(parts) != 4 || nonce == "" {
		return "", false
	}
	payload := strings.Join(parts[:3], ".")
	if !hmac.Equal([]byte(s.discord.sign(payload)), []byte(parts[3])) {
		return "", false
	}
	exp, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || s.now().Unix() > exp {
		return "", false
	}
	if !hmac.Equal([]byte(parts[2]), []byte(nonce)) || !validProfileID(parts[0]) {
		return "", false
	}
	return parts[0], true
}

// Discord outcomes (claim.Outcome).
const (
	DiscordLinked   = "linked"   // this profile is now linked
	DiscordSwitched = "switched" // this device is now signed into the profile already linked to that account
	DiscordSame     = "same"     // already linked to this profile
	DiscordTaken    = "taken"    // this profile is linked to a different Discord account
	DiscordFailed   = "failed"
)

type claim struct {
	Outcome string
	Cred    Credential // switched: the new device credential
	exp     time.Time
}

// DiscordFinish completes the callback and returns a one-time claim token
// for the browser (the credential never appears in a URL).
func (s *Service) DiscordFinish(ctx context.Context, client *http.Client, code, state, nonce, redirectURI string) string {
	outcome, cred := DiscordFailed, ""
	id, ok := s.checkState(state, nonce)
	if ok && code != "" {
		did, avatar, err := s.discordUser(ctx, client, code, redirectURI)
		if err != nil {
			s.log.Warn("discord: exchange failed", "err", err)
		} else {
			outcome, cred, err = s.linkDiscord(ctx, id, did, avatar)
			if err != nil {
				s.log.Error("discord: link", "err", err)
				outcome, cred = DiscordFailed, ""
			} else if outcome == DiscordLinked || outcome == DiscordSame {
				s.lookChanged(ctx, id) // the picture shows in rooms the player is already in
			}
		}
	}
	return s.putClaim(claim{Outcome: outcome, Cred: cred})
}

func (s *Service) discordUser(ctx context.Context, client *http.Client, code, redirectURI string) (string, string, error) {
	c := s.discordConfig()
	form := url.Values{
		"grant_type":   {"authorization_code"},
		"code":         {code},
		"redirect_uri": {redirectURI},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, DiscordEndpoints.Token, strings.NewReader(form.Encode()))
	if err != nil {
		return "", "", err
	}
	req.SetBasicAuth(url.QueryEscape(c.ClientID), url.QueryEscape(c.ClientSecret))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var tok struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
	}
	if err := doJSON(client, req, &tok); err != nil {
		return "", "", fmt.Errorf("token: %w", err)
	}
	if tok.AccessToken == "" {
		return "", "", errors.New("token: empty")
	}
	req, err = http.NewRequestWithContext(ctx, http.MethodGet, DiscordEndpoints.Me, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	var me struct {
		ID     string `json:"id"`
		Avatar string `json:"avatar"`
	}
	if err := doJSON(client, req, &me); err != nil {
		return "", "", fmt.Errorf("me: %w", err)
	}
	if me.ID == "" || len(me.ID) > 32 {
		return "", "", errors.New("me: bad id")
	}
	for _, r := range me.ID {
		if r < '0' || r > '9' {
			return "", "", errors.New("me: bad id")
		}
	}
	if !validAvatarHash(me.Avatar) {
		me.Avatar = ""
	}
	return me.ID, me.Avatar, nil
}

func doJSON(client *http.Client, req *http.Request, v any) error {
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return json.Unmarshal(body, v)
}

// linkDiscord links discord id did to profile id, or (when did already
// belongs to another profile) signs this device into that profile.
func (s *Service) linkDiscord(ctx context.Context, id, did, avatar string) (string, Credential, error) {
	var pic any
	if avatar != "" {
		pic = avatar
	}
	outcome, cred := "", ""
	err := s.tx(ctx, func(t *sql.Tx) error {
		var mine sql.NullString
		if err := t.QueryRowContext(ctx, `SELECT discord_id FROM profiles WHERE id = ?`, id).Scan(&mine); err != nil {
			return err
		}
		var other string
		err := t.QueryRowContext(ctx, `SELECT id FROM profiles WHERE discord_id = ?`, did).Scan(&other)
		switch {
		case err == nil && other == id:
			outcome = DiscordSame
			_, err = t.ExecContext(ctx, `UPDATE profiles SET discord_avatar = ? WHERE id = ?`, pic, id)
			return err
		case err == nil:
			// The account belongs to another profile: sign this device into it.
			if _, e := t.ExecContext(ctx, `UPDATE profiles SET discord_avatar = ? WHERE id = ?`, pic, other); e != nil {
				return e
			}
			var e error
			cred, e = s.mintDeviceKey(ctx, t, other)
			outcome = DiscordSwitched
			return e
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		if mine.Valid {
			outcome = DiscordTaken
			return nil
		}
		_, err = t.ExecContext(ctx, `UPDATE profiles SET discord_id = ?, discord_avatar = ? WHERE id = ?`, did, pic, id)
		outcome = DiscordLinked
		return err
	})
	return outcome, cred, err
}

// UnlinkDiscord removes the link.
func (s *Service) UnlinkDiscord(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE profiles SET discord_id = NULL, discord_avatar = NULL WHERE id = ?`, id)
	if err == nil {
		s.lookChanged(ctx, id)
	}
	return err
}

// SetUseDiscordPic turns showing the Discord picture in rooms on or off.
func (s *Service) SetUseDiscordPic(ctx context.Context, id string, on bool) error {
	v := 0
	if on {
		v = 1
	}
	_, err := s.db.ExecContext(ctx, `UPDATE profiles SET use_discord_pic = ? WHERE id = ?`, v, id)
	if err == nil {
		s.lookChanged(ctx, id)
	}
	return err
}

// validAvatarHash: Discord avatar hashes are hex, animated ones prefixed "a_".
func validAvatarHash(h string) bool {
	h = strings.TrimPrefix(h, "a_")
	if h == "" || len(h) > 64 {
		return false
	}
	for _, r := range h {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}

// DiscordPicURL is the CDN URL of a Discord avatar (static PNG, 128 px).
func DiscordPicURL(did, hash string) string {
	if did == "" || !validAvatarHash(hash) {
		return ""
	}
	return "https://cdn.discordapp.com/avatars/" + did + "/" + hash + ".png?size=128"
}

func (s *Service) putClaim(c claim) string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	tok := base64.RawURLEncoding.EncodeToString(b)
	c.exp = s.now().Add(claimTTL)
	s.claimMu.Lock()
	defer s.claimMu.Unlock()
	now := s.now()
	for k, v := range s.claims {
		if now.After(v.exp) {
			delete(s.claims, k)
		}
	}
	if len(s.claims) >= maxClaims {
		for k := range s.claims {
			delete(s.claims, k)
			break
		}
	}
	s.claims[tok] = c
	return tok
}

// TakeClaim returns and forgets the claim for tok.
func (s *Service) TakeClaim(tok string) (outcome string, cred Credential, ok bool) {
	s.claimMu.Lock()
	defer s.claimMu.Unlock()
	c, found := s.claims[tok]
	delete(s.claims, tok)
	if !found || s.now().After(c.exp) {
		return "", "", false
	}
	return c.Outcome, c.Cred, true
}
