package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
)

// Secrets is the content of $DATA_DIR/secrets.json (mode 0600). It must never be
// logged or returned by an API: String/GoString/LogValue redact it.
type Secrets struct {
	// AdminPasswordHash is an encoded PBKDF2-SHA256 hash (auth.HashPassword).
	AdminPasswordHash string `json:"adminPasswordHash,omitempty"`
	// SessionSecret is the hex cookie HMAC key (32 random bytes); rotated on password change.
	SessionSecret string `json:"sessionSecret,omitempty"`
	// DeepseekKey / DeepseekModel are used when the matching env vars are unset.
	DeepseekKey   string `json:"deepseekKey,omitempty"`
	DeepseekModel string `json:"deepseekModel,omitempty"`
	// DiscordClientID / DiscordClientSecret are the Discord app used to link
	// player profiles (env DISCORD_CLIENT_ID / DISCORD_CLIENT_SECRET win).
	DiscordClientID     string `json:"discordClientId,omitempty"`
	DiscordClientSecret string `json:"discordClientSecret,omitempty"`
	// CFAccountID / CFAPIToken are the Cloudflare account and Workers AI token
	// used to generate custom shop item artwork (env CF_ACCOUNT_ID /
	// CF_API_TOKEN win).
	CFAccountID string `json:"cfAccountId,omitempty"`
	CFAPIToken  string `json:"cfApiToken,omitempty"`
	// SetupDoneAt is when first-run setup completed (epoch ms).
	SetupDoneAt int64 `json:"setupDoneAt,omitempty"`
}

// HasPassword reports whether first-run setup stored an admin password.
func (s Secrets) HasPassword() bool { return s.AdminPasswordHash != "" && s.SessionSecret != "" }

// String redacts the secrets (fmt %v / %s / %+v).
func (Secrets) String() string { return "store.Secrets{[redacted]}" }

// GoString redacts the secrets (fmt %#v).
func (Secrets) GoString() string { return "store.Secrets{[redacted]}" }

// LogValue redacts the secrets for log/slog.
func (Secrets) LogValue() slog.Value { return slog.StringValue("[redacted]") }

func (s *Store) loadSecrets() error {
	path := filepath.Join(s.dir, secretsFile)
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("store: read %s: %w", secretsFile, err)
	}
	var sec Secrets
	if err := json.Unmarshal(b, &sec); err != nil {
		// Never include the file content (or the JSON error, which may quote it).
		return fmt.Errorf("store: %s is not valid JSON; fix or remove it (removing it re-opens first-run setup)", path)
	}
	// Tighten permissions if someone loosened them.
	if st, err := os.Stat(path); err == nil && st.Mode().Perm()&0o077 != 0 {
		_ = os.Chmod(path, filePerm)
	}
	s.secrets = sec
	return nil
}

// Secrets returns the current secrets (zero value when secrets.json is missing).
func (s *Store) Secrets() Secrets {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.secrets
}

// SaveSecrets persists sec atomically (0600) and makes it current.
func (s *Store) SaveSecrets(sec Secrets) error {
	_, err := s.UpdateSecrets(func(cur *Secrets) { *cur = sec })
	return err
}

// UpdateSecrets applies fn to a copy of the current secrets, persists the result
// atomically and makes it current; on a write error nothing changes.
func (s *Store) UpdateSecrets(fn func(*Secrets)) (Secrets, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.secrets
	fn(&next)
	b, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return s.secrets, errors.New("store: encode secrets")
	}
	if err := writeAtomic(s.dir, secretsFile, append(b, '\n')); err != nil {
		return s.secrets, fmt.Errorf("store: save secrets: %w", err)
	}
	s.secrets = next
	return next, nil
}
