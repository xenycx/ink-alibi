package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func mustOpen(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return s
}

func TestOpenCreatesDirWithPerms(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "data")
	s := mustOpen(t, dir)
	if s.Dir() != dir {
		t.Fatalf("Dir = %q, want %q", s.Dir(), dir)
	}
	st, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o700 {
		t.Fatalf("dir perm = %o", st.Mode().Perm())
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Fatalf("probe file left behind: %v", entries)
	}
}

func TestConfigDefaultsAndPersist(t *testing.T) {
	dir := t.TempDir()
	s := mustOpen(t, dir)
	if c := s.Config(); !c.CreationOpen || !c.AIEnabled || c.Announcement != "" {
		t.Fatalf("defaults = %+v", c)
	}
	want := Config{CreationOpen: false, AIEnabled: true, Announcement: "Giveaway at 8!"}
	if err := s.SaveConfig(want); err != nil {
		t.Fatal(err)
	}
	if got := s.Config(); got != want {
		t.Fatalf("Config = %+v", got)
	}
	st, err := os.Stat(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("config perm = %o", st.Mode().Perm())
	}
	if got := mustOpen(t, dir).Config(); got != want {
		t.Fatalf("reloaded Config = %+v", got)
	}
	// no temp files left
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Fatalf("temp file left: %s", e.Name())
		}
	}
}

func TestConfigPartialFileKeepsDefaults(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"announcement":"hi"}`), 0o600)
	c := mustOpen(t, dir).Config()
	if !c.CreationOpen || !c.AIEnabled || c.Announcement != "hi" || c.Look != DefaultLook() {
		t.Fatalf("Config = %+v", c)
	}
	os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"look":{"animation":"lively"}}`), 0o600)
	if c := mustOpen(t, dir).Config(); c.Look.Animation != "lively" || c.Look.AvatarStyle != "thumbs" || c.Look.SoundPack != "builtin" {
		t.Fatalf("partial look: %+v", c.Look)
	}
	// AI feature switches missing from an older file (or the whole object) stay on
	if c.AIFeatures != DefaultAIFeatures() {
		t.Fatalf("features without aiFeatures: %+v", c.AIFeatures)
	}
	os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"aiFeatures":{"judge":false}}`), 0o600)
	if f := mustOpen(t, dir).Config().AIFeatures; f.Judge || !f.Clues || !f.Scenes || !f.Recap {
		t.Fatalf("partial features: %+v", f)
	}
	os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{garbage`), 0o600)
	if c := mustOpen(t, dir).Config(); c != DefaultConfig() {
		t.Fatalf("corrupt config: %+v", c)
	}
}

func TestBansExpiry(t *testing.T) {
	dir := t.TempDir()
	s := mustOpen(t, dir)
	now := time.UnixMilli(1_700_000_000_000)
	s.now = func() time.Time { return now }
	bans := []Ban{
		{ID: "a", IP: "1.2.3.4", CreatedAt: now.UnixMilli(), ExpiresAt: now.Add(time.Hour).UnixMilli()},
		{ID: "b", Name: "bob", CreatedAt: now.UnixMilli(), ExpiresAt: now.Add(-time.Second).UnixMilli()},
		{ID: "c", Name: "eve", Reason: "spam", CreatedAt: now.UnixMilli(), ExpiresAt: now.Add(2 * time.Hour).UnixMilli()},
	}
	if err := s.SaveBans(bans); err != nil {
		t.Fatal(err)
	}
	got := s.Bans()
	if len(got) != 2 || got[0].ID != "a" || got[1].ID != "c" {
		t.Fatalf("Bans = %+v", got)
	}
	now = now.Add(90 * time.Minute)
	if got := s.Bans(); len(got) != 1 || got[0].ID != "c" {
		t.Fatalf("Bans after time = %+v", got)
	}
	// persisted and reloaded
	s2 := mustOpen(t, dir)
	s2.now = func() time.Time { return time.UnixMilli(1_700_000_000_000) }
	if got := s2.Bans(); len(got) != 2 {
		t.Fatalf("reloaded Bans = %+v", got)
	}
	// json shape: omitempty on ip/name/reason
	raw, _ := os.ReadFile(filepath.Join(dir, "bans.json"))
	if strings.Contains(string(raw), `"name": ""`) || !strings.Contains(string(raw), `"expiresAt"`) {
		t.Fatalf("bans.json = %s", raw)
	}
	// mutating the returned slice does not affect the store
	got = s2.Bans()
	got[0].ID = "zzz"
	if s2.Bans()[0].ID == "zzz" {
		t.Fatal("Bans returned internal slice")
	}
}

func match(i int) MatchRecord {
	return MatchRecord{
		ID: fmt.Sprintf("m%d", i), Code: "ABCD", Mode: "classic",
		StartedAt: int64(i) * 1000, EndedAt: int64(i)*1000 + 500,
		Winner: "crew", Reason: "impostors_caught", Rounds: 3,
		Players: []MatchPlayer{{Name: "ann", Role: "crew", Alive: true, Won: true}, {Name: "bo", Role: "impostor", Twin: false, Infected: true}},
	}
}

func TestHistoryAppendAndReload(t *testing.T) {
	dir := t.TempDir()
	s := mustOpen(t, dir)
	for i := 1; i <= 5; i++ {
		if err := s.AppendMatch(match(i)); err != nil {
			t.Fatal(err)
		}
	}
	got := s.Matches(3)
	if len(got) != 3 || got[0].ID != "m5" || got[2].ID != "m3" {
		t.Fatalf("Matches(3) = %v", ids(got))
	}
	if all := s.Matches(0); len(all) != 5 {
		t.Fatalf("Matches(0) len = %d", len(all))
	}
	st, _ := os.Stat(filepath.Join(dir, "history.jsonl"))
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("history perm = %o", st.Mode().Perm())
	}
	s2 := mustOpen(t, dir)
	got = s2.Matches(100)
	if len(got) != 5 || got[0].ID != "m5" || !got[0].Players[1].Infected {
		t.Fatalf("reloaded = %v", ids(got))
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "history.jsonl"))
	if strings.Contains(string(raw), `"twin":false`) {
		t.Fatal("twin should be omitempty")
	}
}

func TestHistoryCorruptTrailingLine(t *testing.T) {
	dir := t.TempDir()
	var sb strings.Builder
	for i := 1; i <= 3; i++ {
		b, _ := json.Marshal(match(i))
		sb.Write(b)
		sb.WriteByte('\n')
	}
	sb.WriteString(`{"id":"m4","code":"AB`) // torn write, no newline
	os.WriteFile(filepath.Join(dir, "history.jsonl"), []byte(sb.String()), 0o600)

	s := mustOpen(t, dir)
	if got := s.Matches(10); len(got) != 3 || got[0].ID != "m3" {
		t.Fatalf("Matches = %v", ids(got))
	}
	if err := s.AppendMatch(match(9)); err != nil {
		t.Fatal(err)
	}
	s2 := mustOpen(t, dir)
	got := s2.Matches(10)
	if len(got) != 4 || got[0].ID != "m9" {
		t.Fatalf("after append+reload = %v", ids(got))
	}
}

func TestHistoryKeepsLast2000(t *testing.T) {
	dir := t.TempDir()
	var sb strings.Builder
	for i := 1; i <= MaxMatches+50; i++ {
		b, _ := json.Marshal(match(i))
		sb.Write(b)
		sb.WriteByte('\n')
	}
	os.WriteFile(filepath.Join(dir, "history.jsonl"), []byte(sb.String()), 0o600)
	s := mustOpen(t, dir)
	all := s.Matches(0)
	if len(all) != MaxMatches || all[0].ID != fmt.Sprintf("m%d", MaxMatches+50) || all[len(all)-1].ID != "m51" {
		t.Fatalf("len=%d first=%s last=%s", len(all), all[0].ID, all[len(all)-1].ID)
	}
	s.AppendMatch(match(99999))
	all = s.Matches(0)
	if len(all) != MaxMatches || all[0].ID != "m99999" || all[len(all)-1].ID != "m52" {
		t.Fatalf("after append len=%d first=%s last=%s", len(all), all[0].ID, all[len(all)-1].ID)
	}
}

func TestOpenFallsBackWhenNotWritable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write anywhere")
	}
	base := t.TempDir()
	ro := filepath.Join(base, "ro")
	os.Mkdir(ro, 0o500)
	t.Cleanup(func() { os.Chmod(ro, 0o700) })
	t.Chdir(base)
	s, err := Open(filepath.Join(ro, "data"))
	if err != nil {
		t.Fatal(err)
	}
	want, _ := filepath.Abs("./data")
	if s.Dir() != want {
		t.Fatalf("Dir = %q, want %q", s.Dir(), want)
	}
}

func TestConcurrent(t *testing.T) {
	s := mustOpen(t, t.TempDir())
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				s.AppendMatch(match(i*100 + j))
				s.Matches(5)
				s.SaveConfig(Config{CreationOpen: j%2 == 0})
				s.Config()
				s.SaveBans([]Ban{{ID: "x", ExpiresAt: time.Now().Add(time.Hour).UnixMilli()}})
				s.Bans()
			}
		}(i)
	}
	wg.Wait()
	if n := len(s.Matches(0)); n != 80 {
		t.Fatalf("matches = %d", n)
	}
}

func ids(ms []MatchRecord) []string {
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = m.ID
	}
	return out
}
