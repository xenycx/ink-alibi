package admin

import (
	"bytes"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"inkalibi/internal/store"
)

// syncBuf is a goroutine-safe log sink.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func capturedOpts(opts Options) (Options, *syncBuf) {
	buf := &syncBuf{}
	opts.Logger = slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return opts, buf
}

const pendingMsg = "first-run setup pending"

// While unconfigured, each boot logs the setup code exactly once (with its
// file); after setup, and with ADMIN_TOKEN, it is never logged. Neither the
// password nor the DeepSeek key ever reach the log.
func TestSetupCodeLogged(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	// Boot 1: code generated and logged once.
	opts, log1 := capturedOpts(Options{})
	e := bootEnv(t, st, opts, "")
	out := log1.String()
	if n := strings.Count(out, pendingMsg); n != 1 {
		t.Fatalf("pending line logged %d times:\n%s", n, out)
	}
	if e.code == "" || strings.Count(out, e.code) != 1 {
		t.Fatalf("setup code not logged exactly once:\n%s", out)
	}
	if !strings.Contains(out, "level=WARN") || !strings.Contains(out, "admin-token.txt") || !strings.Contains(out, "/setup") {
		t.Fatalf("pending line lacks level/file/path:\n%s", out)
	}

	// Boot 2 (still unconfigured, same code reused): logged once again.
	opts, log2 := capturedOpts(Options{})
	e2 := bootEnv(t, st, opts, "")
	if e2.code != e.code {
		t.Fatal("setup code changed across boots")
	}
	if out := log2.String(); strings.Count(out, pendingMsg) != 1 || strings.Count(out, e.code) != 1 {
		t.Fatalf("second boot log:\n%s", out)
	}

	// Complete setup on boot 2, with a DeepSeek key.
	rec := e2.do(t, "POST", "/admin/api/setup", setupBody(e2.code, goodPassword, `"deepseekKey":"`+rawKey+`"`))
	expect(t, rec, 200, "")

	// Boot 3 (configured): no pending line, no code.
	opts, log3 := capturedOpts(Options{})
	bootEnv(t, st, opts, "")
	all := log1.String() + log2.String() + log3.String()
	if out := log3.String(); strings.Contains(out, pendingMsg) || strings.Contains(out, e.code) {
		t.Fatalf("code logged after setup:\n%s", out)
	}
	sec := st.Secrets()
	for _, s := range []string{goodPassword, rawKey, sec.SessionSecret, sec.AdminPasswordHash} {
		if strings.Contains(all, s) {
			t.Fatalf("log leaks secret %q:\n%s", s, all)
		}
	}
}

func TestSetupCodeNotLoggedWithEnvToken(t *testing.T) {
	const envTok = "env-admin-token-0123456789-abcdef"
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	opts, buf := capturedOpts(Options{AdminToken: envTok})
	bootEnv(t, st, opts, envKey)
	out := buf.String()
	if strings.Contains(out, pendingMsg) || strings.Contains(out, envTok) || strings.Contains(out, envKey) {
		t.Fatalf("env-configured boot log:\n%s", out)
	}
}
