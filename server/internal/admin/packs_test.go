package admin

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"inkalibi/internal/ai"
	"inkalibi/internal/auth"
	"inkalibi/internal/hub"
	"inkalibi/internal/prompts"
	"inkalibi/internal/store"
)

// packEnv is the admin API on a real hub (event packs live in the hub).
func packEnv(t *testing.T, gen *ai.Generator) (*env, *hub.Hub, *prompts.Library) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	lib, err := prompts.Load()
	if err != nil {
		t.Fatal(err)
	}
	h := hub.New(hub.Config{Lib: lib, AI: gen, Store: st, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	a := auth.New(token)
	rec := httptest.NewRecorder()
	a.Issue(rec, false)
	return &env{h: NewWithOptions(h, a, st, gen, Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}), auth: a, st: st,
		cookie: rec.Result().Cookies()[0]}, h, lib
}

// fakePackAI answers prompt batches: English or Georgian words by the language asked for.
func fakePackAI(t *testing.T, failKa bool) (*ai.Generator, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, _ := io.ReadAll(r.Body)
		var req struct{ Messages []struct{ Content string } }
		_ = json.Unmarshal(body, &req)
		user := req.Messages[1].Content
		var content any
		if strings.Contains(user, "Language: ka") {
			if failKa {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			content = map[string]any{"prompts": []string{"ნიღაბი", "გოგრა", "ჩოჩორი", "cat"}, "twins": [][]string{{"ნიღაბი", "გოგრა"}}}
		} else {
			content = map[string]any{"prompts": []string{"mask", "pumpkin", "ghost", "ghost", "კატა", "www.x.com"}, "twins": [][]string{{"mask", "helmet"}, {"bat", "bat"}}}
		}
		c, _ := json.Marshal(content)
		resp, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": string(c)}}}})
		_, _ = w.Write(resp)
	}))
	t.Cleanup(srv.Close)
	return ai.New("test-key", "", srv.URL, srv.Client()), &calls
}

func TestPacksAuth(t *testing.T) {
	e, _, _ := packEnv(t, nil)
	expect(t, e.do(t, "GET", "/admin/api/packs", "", noCookie), 401, "unauthorized")
	expect(t, e.do(t, "POST", "/admin/api/packs", `{"name":"x","en":{"words":["cat"]}}`, noCookie), 401, "unauthorized")
	expect(t, e.do(t, "POST", "/admin/api/packs", `{"name":"x","en":{"words":["cat"]}}`, noXAdmin), 403, "forbidden")
	expect(t, e.do(t, "POST", "/admin/api/packs/generate", `{"theme":"halloween"}`, noCookie), 401, "unauthorized")
	expect(t, e.do(t, "POST", "/admin/api/packs/generate", `{"theme":"halloween"}`, origin("https://evil.example")), 403, "forbidden")
	expect(t, e.do(t, "PUT", "/admin/api/packs/x", `{"name":"y"}`, noXAdmin), 403, "forbidden")
	expect(t, e.do(t, "DELETE", "/admin/api/packs/x", "", noCookie), 401, "unauthorized")
	// no key: generation is unavailable
	expect(t, e.do(t, "POST", "/admin/api/packs/generate", `{"theme":"halloween"}`), 503, "ai_unavailable")
}

func TestPacksCRUD(t *testing.T) {
	e, _, lib := packEnv(t, nil)
	rec := e.do(t, "GET", "/admin/api/packs", "")
	expect(t, rec, 200, "")
	if strings.TrimSpace(rec.Body.String()) != `{"packs":[]}` {
		t.Fatalf("packs = %s", rec.Body)
	}
	// refusals
	expect(t, e.do(t, "POST", "/admin/api/packs", `{"name":"","en":{"words":["cat"]}}`), 400, "bad_name")
	expect(t, e.do(t, "POST", "/admin/api/packs", `{"name":"`+strings.Repeat("x", 33)+`","en":{"words":["cat"]}}`), 400, "bad_name")
	expect(t, e.do(t, "POST", "/admin/api/packs", `{"name":"X","theme":"`+strings.Repeat("t", 61)+`","en":{"words":["cat"]}}`), 400, "bad_theme")
	expect(t, e.do(t, "POST", "/admin/api/packs", `{"name":"X"}`), 400, "no_words")
	expect(t, e.do(t, "POST", "/admin/api/packs", `{"name":"X","en":{"words":["კატა"]}}`), 400, "bad_words")
	expect(t, e.do(t, "POST", "/admin/api/packs", `{"name":"X","ka":{"words":["cat"]}}`), 400, "bad_words")
	expect(t, e.do(t, "POST", "/admin/api/packs", `{"name":"X","en":{"words":["cat"],"twins":[["a b","a b"]]}}`), 400, "bad_words")

	body := `{"name":" Halloween  Night ","theme":"spooky","en":{"words":["mask","pumpkin"," mask ","ghost","bat","witch"],"twins":[["bat","owl"]]},"ka":{"words":["ნიღაბი"]}}`
	rec = e.do(t, "POST", "/admin/api/packs", body)
	expect(t, rec, 200, "")
	var p store.EventPack
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	if p.ID != "halloween-night" || p.Name != "Halloween Night" || len(p.EN.Words) != 5 || len(p.EN.Twins) != 1 || len(p.KA.Words) != 1 || p.CreatedAt == 0 {
		t.Fatalf("created %+v", p)
	}
	// visible in the library, as an extra category in both languages
	found := false
	for _, c := range lib.Categories("en") {
		if c.ID == "event-halloween-night" && c.Extra && c.Count == 5 && c.Name == "Halloween Night" {
			found = true
		}
	}
	if !found {
		t.Fatalf("en categories %+v", lib.Categories("en"))
	}
	// same name again: a new id
	rec = e.do(t, "POST", "/admin/api/packs", `{"name":"Halloween night","en":{"words":["x1"]}}`)
	expect(t, rec, 200, "")
	var p2 store.EventPack
	_ = json.Unmarshal(rec.Body.Bytes(), &p2)
	if p2.ID != "halloween-night-2" {
		t.Fatalf("second id %q", p2.ID)
	}
	// Georgian names get a generic id
	rec = e.do(t, "POST", "/admin/api/packs", `{"name":"ჰელოუინი","ka":{"words":["გოგრა"]}}`)
	expect(t, rec, 200, "")
	if !strings.Contains(rec.Body.String(), `"id":"pack"`) {
		t.Fatalf("georgian pack %s", rec.Body)
	}
	// rename keeps id and words
	rec = e.do(t, "PUT", "/admin/api/packs/halloween-night", `{"name":"Spooky"}`)
	expect(t, rec, 200, "")
	var p3 store.EventPack
	_ = json.Unmarshal(rec.Body.Bytes(), &p3)
	if p3.ID != "halloween-night" || p3.Name != "Spooky" || len(p3.EN.Words) != 5 || p3.CreatedAt != p.CreatedAt {
		t.Fatalf("renamed %+v", p3)
	}
	expect(t, e.do(t, "PUT", "/admin/api/packs/nope", `{"name":"y"}`), 404, "not_found")
	expect(t, e.do(t, "PUT", "/admin/api/packs/halloween-night", `{"name":""}`), 400, "bad_name")
	// persisted
	if ps := e.st.EventPacks(); len(ps) != 3 || ps[0].Name != "Spooky" {
		t.Fatalf("stored %+v", ps)
	}
	// delete
	expect(t, e.do(t, "DELETE", "/admin/api/packs/halloween-night", ""), 200, "")
	expect(t, e.do(t, "DELETE", "/admin/api/packs/halloween-night", ""), 404, "not_found")
	for _, c := range lib.Categories("en") {
		if c.ID == "event-halloween-night" {
			t.Fatal("deleted pack still in the library")
		}
	}
	if len(e.st.EventPacks()) != 2 {
		t.Fatal("delete not persisted")
	}
}

func TestPacksGenerate(t *testing.T) {
	gen, calls := fakePackAI(t, false)
	e, _, _ := packEnv(t, gen)
	expect(t, e.do(t, "POST", "/admin/api/packs/generate", `{"theme":"  "}`), 400, "bad_theme")
	rec := e.do(t, "POST", "/admin/api/packs/generate", `{"theme":"halloween"}`)
	expect(t, rec, 200, "")
	var d hub.EventPackDraft
	_ = json.Unmarshal(rec.Body.Bytes(), &d)
	if strings.Join(d.EN.Words, ",") != "mask,pumpkin,ghost" || len(d.EN.Twins) != 1 || d.Theme != "halloween" {
		t.Fatalf("en %+v", d.EN)
	}
	if strings.Join(d.KA.Words, ",") != "ნიღაბი,გოგრა,ჩოჩორი" || len(d.KA.Twins) != 1 || len(d.Failed) != 0 {
		t.Fatalf("ka %+v failed %v", d.KA, d.Failed)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls %d", calls.Load())
	}
	if len(e.st.EventPacks()) != 0 {
		t.Fatal("generate must not save")
	}
	// admin rate limit
	for range packGenPerMinute - 1 {
		e.do(t, "POST", "/admin/api/packs/generate", `{"theme":"halloween"}`)
	}
	expect(t, e.do(t, "POST", "/admin/api/packs/generate", `{"theme":"halloween"}`), 429, "rate_limited")
}

func TestPacksGeneratePartial(t *testing.T) {
	gen, _ := fakePackAI(t, true)
	e, _, _ := packEnv(t, gen)
	rec := e.do(t, "POST", "/admin/api/packs/generate", `{"theme":"halloween"}`)
	expect(t, rec, 200, "")
	var d hub.EventPackDraft
	_ = json.Unmarshal(rec.Body.Bytes(), &d)
	if len(d.EN.Words) != 3 || len(d.KA.Words) != 0 || len(d.Failed) != 1 || d.Failed[0] != "ka" {
		t.Fatalf("draft %+v", d)
	}
}
