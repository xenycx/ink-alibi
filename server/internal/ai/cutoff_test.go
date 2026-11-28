package ai

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A reply cut off at max_tokens is reported as such, and Georgian calls ask
// for a bigger output budget than English ones.
func TestCutOffReplyAndGeorgianBudget(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"words\":[\"ა"},"finish_reason":"length"}]}`))
	}))
	defer srv.Close()
	g := New("sk-test", "", srv.URL, srv.Client())
	g.retryDelay = 0
	_, err := g.Suggest(context.Background(), "ka", []string{"კატა", "ძაღლი"}, false, 10)
	if err == nil || !strings.Contains(err.Error(), "cut off") {
		t.Fatalf("err = %v", err)
	}
	if en, ka := outTokens("en", 600), outTokens("ka", 600); ka != 3*en {
		t.Fatalf("budgets en=%d ka=%d", en, ka)
	}
	if outTokens("ka", 4000) != maxOutTokens {
		t.Fatalf("cap not applied")
	}
}
