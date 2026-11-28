package ai

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestRuntimeKey(t *testing.T) {
	var auth, model atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth.Store(r.Header.Get("Authorization"))
		var b strings.Builder
		buf := make([]byte, 4096)
		for {
			n, err := r.Body.Read(buf)
			b.Write(buf[:n])
			if err != nil {
				break
			}
		}
		model.Store(b.String())
		w.Write([]byte(completion(`{"prompts":["cat on a bike","dog in a hat"],"twins":[]}`)))
	}))
	defer srv.Close()

	g := New("", "", srv.URL, nil)
	g.retryDelay = 0
	if g.Available() || g.KeyFromEnv() {
		t.Fatal("no key should be unavailable")
	}
	if in := g.Info(); in.Source != SourceNone || in.Masked != "" || in.Model != DefaultModel {
		t.Fatalf("info = %+v", in)
	}
	if _, _, err := g.Generate(context.Background(), "en", "", 5); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
	if err := g.SetKey("  sk-runtime-key-abcd  "); err != nil {
		t.Fatal(err)
	}
	g.SetModel("deepseek-reasoner")
	if !g.Available() {
		t.Fatal("key not applied")
	}
	in := g.Info()
	if in.Source != SourceFile || in.Masked != "sk-…abcd" || in.Model != "deepseek-reasoner" || !in.Available {
		t.Fatalf("info = %+v", in)
	}
	if _, _, err := g.Generate(context.Background(), "en", "", 5); err != nil {
		t.Fatal(err)
	}
	if auth.Load() != "Bearer sk-runtime-key-abcd" || !strings.Contains(model.Load().(string), `"deepseek-reasoner"`) {
		t.Fatalf("auth=%v", auth.Load())
	}
	g.SetModel("")
	if g.Info().Model != DefaultModel {
		t.Fatal("empty model should restore default")
	}
	if err := g.SetKey(""); err != nil || g.Available() || g.Info().Source != SourceNone {
		t.Fatal("clear failed")
	}
}

func TestEnvKeyLocked(t *testing.T) {
	g := New("sk-env-key-000000001234", "", "", nil)
	if !g.KeyFromEnv() || g.Info().Source != SourceEnv {
		t.Fatal("env key not reported")
	}
	if err := g.SetKey("other"); !errors.Is(err, ErrKeyFromEnv) {
		t.Fatalf("err = %v", err)
	}
	if err := g.SetKey(""); !errors.Is(err, ErrKeyFromEnv) || !g.Available() {
		t.Fatal("env key cleared")
	}
	if strings.Contains(g.Info().Masked, "000000001") {
		t.Fatal("mask too revealing")
	}
}

func TestMaskKey(t *testing.T) {
	for in, want := range map[string]string{"": "", "short": "…", "sk-0123456789abcdef": "sk-…cdef"} {
		if got := MaskKey(in); got != want {
			t.Errorf("MaskKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestConcurrentSetKey(t *testing.T) {
	g := New("", "", "http://127.0.0.1:1", nil)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			for j := range 200 {
				if (i+j)%2 == 0 {
					_ = g.SetKey("sk-aaaaaaaaaaaaaaaa")
				} else {
					g.SetModel("m")
				}
				_ = g.Available()
				_ = g.Info()
			}
		})
	}
	wg.Wait()
}
