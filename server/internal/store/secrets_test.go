package store

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSecretsPersistAndPerms(t *testing.T) {
	dir := t.TempDir()
	s := mustOpen(t, dir)
	if s.Secrets() != (Secrets{}) || s.Secrets().HasPassword() {
		t.Fatal("fresh store has secrets")
	}
	want := Secrets{AdminPasswordHash: "pbkdf2-sha256$600000$a$b", SessionSecret: "00ff", DeepseekKey: "sk-secret-value-1234",
		DeepseekModel: "deepseek-chat", SetupDoneAt: 42}
	if err := s.SaveSecrets(want); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(dir, "secrets.json"))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("perm %v %v", st.Mode(), err)
	}
	got, err := s.UpdateSecrets(func(x *Secrets) { x.DeepseekKey = "" })
	if err != nil || got.DeepseekKey != "" || got.SessionSecret != "00ff" {
		t.Fatalf("update = %v", err)
	}
	s2 := mustOpen(t, dir)
	want.DeepseekKey = ""
	if s2.Secrets() != want || !s2.Secrets().HasPassword() {
		t.Fatal("secrets not reloaded")
	}
	// no stray temp files
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Fatalf("temp file left: %s", e.Name())
		}
	}
}

func TestSecretsLoosePermsTightened(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "secrets.json")
	os.WriteFile(p, []byte(`{"deepseekKey":"k"}`), 0o644)
	os.Chmod(p, 0o644)
	s := mustOpen(t, dir)
	if s.Secrets().DeepseekKey != "k" {
		t.Fatal("not loaded")
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Fatalf("perm = %v", st.Mode().Perm())
	}
}

func TestSecretsCorruptIsError(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "secrets.json"), []byte(`{"deepseekKey":"sk-leak`), 0o600)
	_, err := Open(dir)
	if err == nil {
		t.Fatal("corrupt secrets accepted")
	}
	if strings.Contains(err.Error(), "sk-leak") {
		t.Fatal("error leaks file content")
	}
}

func TestSecretsRedactedInFormatting(t *testing.T) {
	sec := Secrets{AdminPasswordHash: "HASH", SessionSecret: "SESSION", DeepseekKey: "sk-KEY"}
	for _, f := range []string{"%v", "%+v", "%#v", "%s"} {
		out := fmt.Sprintf(f, sec)
		for _, v := range []string{"HASH", "SESSION", "sk-KEY"} {
			if strings.Contains(out, v) {
				t.Fatalf("%s leaks %s: %s", f, v, out)
			}
		}
	}
}
