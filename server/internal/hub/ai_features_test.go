package hub

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"inkalibi/internal/ai"
	"inkalibi/internal/game"
	"inkalibi/internal/prompts"
	"inkalibi/internal/store"
)

const fakeClue = "zzq zzq"

// fakeAI is a DeepSeek stand-in that answers by the feature its system
// prompt asks for, and counts the calls per feature.
type fakeAI struct {
	srv       *httptest.Server
	mu        sync.Mutex
	calls     map[string]int
	lastUser  map[string]string
	judgeSame atomic.Bool
	judgeFail atomic.Bool
}

func newFakeAI(t *testing.T) *fakeAI {
	t.Helper()
	f := &fakeAI{calls: map[string]int{}, lastUser: map[string]string{}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Messages []struct{ Content string } `json:"messages"`
		}
		_ = json.Unmarshal(body, &req)
		system, user := req.Messages[0].Content, req.Messages[1].Content
		var feature string
		var content any
		switch {
		case strings.Contains(system, "fill the room's list"):
			feature = "suggest"
			if strings.Contains(user, `"language":"ka`) {
				content = map[string]any{"words": []string{"გოგრა", "ნიღაბი"}}
			} else {
				content = map[string]any{"words": []string{"pumpkin", "ghost", "Mask"}}
			}
		case strings.Contains(system, "translate the list of secret words"):
			feature = "translatewords"
			if strings.Contains(user, `"to":"ka`) {
				content = map[string]any{"words": []string{"კატა", "ძაღლი"}}
			} else {
				content = map[string]any{"words": []string{"cat", "dog"}}
			}
		case strings.Contains(system, "translate one chat message"):
			feature = "translate"
			if strings.Contains(user, `"to":"ka`) {
				content = map[string]string{"text": "გამარჯობა"}
			} else {
				content = map[string]string{"text": "hello"}
			}
		case strings.Contains(system, "You write hints"):
			feature = "clues"
			var in struct{ Words []string }
			_ = json.Unmarshal([]byte(user), &in)
			var out []map[string]string
			for _, w := range in.Words {
				out = append(out, map[string]string{"word": w, "clue": fakeClue})
			}
			content = map[string]any{"clues": out}
		case strings.Contains(system, "referee"):
			feature = "judge"
			if f.judgeFail.Load() {
				f.count(feature, user)
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			content = map[string]bool{"same": f.judgeSame.Load()}
		case strings.Contains(system, "recap"):
			feature = "recap"
			content = map[string]string{"recap": "What a match. The crew won in the end!"}
		case strings.Contains(system, "SCENE"):
			feature = "scenes"
			content = map[string]any{"prompts": []map[string]string{
				{"word": "cat wearing a crown", "clue": "a royal pet"}, {"word": "sun eating ice cream", "clue": "a cold treat in the sky"},
				{"word": "robot walking a dog", "clue": "metal friend on a stroll"}, {"word": "snowman at the beach", "clue": "melting soon"},
				{"word": "owl reading a book", "clue": "a wise bird studies"}}}
		default:
			feature = "words"
			content = map[string]any{"prompts": []map[string]string{
				{"word": "ship", "clue": "sails on the sea"}, {"word": "parrot", "clue": "talking bird"}, {"word": "anchor", "clue": "holds a boat"},
				{"word": "island", "clue": "land in the sea"}, {"word": "treasure", "clue": "gold in a chest"}}}
		}
		f.count(feature, user)
		c, _ := json.Marshal(content)
		resp, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": string(c)}}}})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(resp)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAI) count(feature, user string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls[feature]++
	f.lastUser[feature] = user
}

func (f *fakeAI) n(feature string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[feature]
}

func (f *fakeAI) user(feature string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastUser[feature]
}

func (f *fakeAI) gen() *ai.Generator { return ai.New("test-key", "", f.srv.URL, f.srv.Client()) }

// roomOf runs fn on the room goroutine.
func roomOf(t *testing.T, h *Hub, code string, fn func(r *room, now time.Time)) {
	t.Helper()
	r := h.lookup(code)
	if r == nil {
		t.Fatal("room missing")
	}
	if err := r.call(func(r *room, now time.Time) error { fn(r, now); return nil }); err != nil {
		t.Fatal(err)
	}
}

// startWith saves settings (host = cs[0]) and starts the game; returns the
// reveal state of every client.
func startWith(t *testing.T, cs []*testClient, s game.Settings) []game.RoomView {
	t.Helper()
	cs[0].sendJSON(map[string]any{"t": "settings", "settings": s})
	cs[0].nextState("settings", 5*time.Second, func(v game.RoomView) bool { return v.Settings.Hint == s.Hint && v.Settings.AIRecap == s.AIRecap })
	cs[0].sendJSON(map[string]any{"t": "start"})
	out := make([]game.RoomView, len(cs))
	for i, c := range cs {
		out[i] = c.nextState("reveal", 5*time.Second, func(v game.RoomView) bool { return v.Phase == game.PhaseReveal })
	}
	return out
}

func impostorIndex(t *testing.T, vs []game.RoomView) int {
	t.Helper()
	for i, v := range vs {
		if v.Me.Role == game.RoleImpostor {
			return i
		}
	}
	t.Fatal("no impostor")
	return -1
}

func clueSettings() game.Settings {
	s := game.DefaultSettings("en")
	s.Hint = game.HintClue
	s.CustomOnly = true
	s.Custom = []string{"apple", "banana", "cherry", "grape", "melon", "lemon"}
	s.RevealSec = 3
	return s
}

func TestAIClueHint(t *testing.T) {
	f := newFakeAI(t)
	h, srv := newTestHubAI(t, f.gen())
	_, cs := threePlayers(t, srv)
	vs := startWith(t, cs, clueSettings())
	imp := impostorIndex(t, vs)
	v := cs[imp].nextState("clue", 5*time.Second, func(v game.RoomView) bool { return v.Me.Hint == fakeClue })
	if v.Phase != game.PhaseReveal {
		t.Fatalf("clue arrived in %s", v.Phase)
	}
	crew := (imp + 1) % 3
	if cv := cs[crew].nextState("crew", 5*time.Second, func(game.RoomView) bool { return true }); cv.Me.Hint != "" || cv.Me.Prompt == "" {
		t.Fatalf("crew me %+v", cv.Me)
	}
	// one call covers the current word and the ones ahead; they are cached hub-wide
	if n := f.n("clues"); n != 1 {
		t.Fatalf("clue calls %d", n)
	}
	cached := 0
	for _, w := range clueSettings().Custom {
		if c, ok := h.ai.get(aiKey(featClue, "en", w), time.Now()); ok && c.text == fakeClue {
			cached++
		}
	}
	if cached < 6 {
		t.Fatalf("cached clues %d", cached)
	}
	if !strings.Contains(f.user("clues"), "apple") {
		t.Fatalf("clue request %s", f.user("clues"))
	}
}

func TestAIClueFallback(t *testing.T) {
	check := func(t *testing.T, h *Hub, srv *httptest.Server) {
		_, cs := threePlayers(t, srv)
		vs := startWith(t, cs, clueSettings())
		v := vs[impostorIndex(t, vs)]
		var word string
		roomOf(t, h, v.Code, func(r *room, _ time.Time) { word = r.g.Pick().Prompt })
		if v.Me.Hint != prompts.Mask(word, game.HintLetters) {
			t.Fatalf("hint %q for %q", v.Me.Hint, word)
		}
		if v.AI.Features.Clues {
			t.Fatal("clues shown as available")
		}
	}
	t.Run("no AI", func(t *testing.T) {
		h, srv := newTestHub(t)
		check(t, h, srv)
	})
	t.Run("switched off", func(t *testing.T) {
		f := newFakeAI(t)
		h, srv := newTestHubAI(t, f.gen())
		feats := store.DefaultAIFeatures()
		feats.Clues = false
		h.SetAIFeatures(feats)
		check(t, h, srv)
		time.Sleep(100 * time.Millisecond)
		if f.n("clues") != 0 {
			t.Fatal("clues asked for although off")
		}
	})
}

// toGuess plays a 3-player game up to the impostor's last guess.
func toGuess(t *testing.T, h *Hub, cs []*testClient) (imp int, code string) {
	t.Helper()
	s := game.DefaultSettings("en")
	s.LastGuess = true
	s.RevealSec = 3
	vs := startWith(t, cs, s)
	imp = impostorIndex(t, vs)
	code = vs[0].Code
	skip := func() { roomOf(t, h, code, func(r *room, now time.Time) { r.g.Skip(now); r.dirty = true }) }
	skip() // reveal → drawing
	skip() // drawing → voting
	impID := vs[imp].Me.ID
	for i, c := range cs {
		target := impID
		if i == imp {
			target = game.SkipTarget
		}
		c.sendJSON(map[string]any{"t": "vote", "target": target})
	}
	cs[0].nextState("result", 5*time.Second, func(v game.RoomView) bool { return v.Phase == game.PhaseResult })
	skip() // result → guess
	cs[imp].nextState("guess", 5*time.Second, func(v game.RoomView) bool { return v.Phase == game.PhaseGuess })
	return imp, code
}

func TestAIJudge(t *testing.T) {
	f := newFakeAI(t)
	f.judgeSame.Store(true)
	h, srv := newTestHubAI(t, f.gen())
	_, cs := threePlayers(t, srv)
	imp, _ := toGuess(t, h, cs)
	cs[imp].sendJSON(map[string]any{"t": "guess", "text": "something close"})
	v := cs[imp].nextState("over", 5*time.Second, func(v game.RoomView) bool { return v.Phase == game.PhaseGameOver })
	if v.End.Reason != game.ReasonGuessed || v.Guess == nil || !v.Guess.Correct || v.Guess.Prompt == "" {
		t.Fatalf("end %+v guess %+v", v.End, v.Guess)
	}
	if f.n("judge") != 1 || !strings.Contains(f.user("judge"), "something close") {
		t.Fatalf("judge calls %d: %s", f.n("judge"), f.user("judge"))
	}
}

func TestAIJudgeHoldsAndFallsBack(t *testing.T) {
	f := newFakeAI(t)
	f.judgeFail.Store(true) // the judge errors: the guess counts as wrong
	h, srv := newTestHubAI(t, f.gen())
	_, cs := threePlayers(t, srv)
	imp, _ := toGuess(t, h, cs)
	cs[imp].sendJSON(map[string]any{"t": "guess", "text": "something close"})
	v := cs[imp].nextState("judging", 5*time.Second, func(v game.RoomView) bool { return v.Guess != nil && v.Guess.Judging })
	if v.Phase != game.PhaseGuess || v.Guess.Prompt != "" || v.Me.Prompt != "" || v.Guess.Text != "something close" {
		t.Fatalf("word leaked while judging: %+v me %+v", v.Guess, v.Me)
	}
	v = cs[imp].nextState("over", 8*time.Second, func(v game.RoomView) bool { return v.Phase == game.PhaseGameOver })
	if v.End.Reason != game.ReasonCaught || v.Guess.Correct {
		t.Fatalf("end %+v guess %+v", v.End, v.Guess)
	}
}

func TestAIJudgeOffExactOnly(t *testing.T) {
	f := newFakeAI(t)
	f.judgeSame.Store(true)
	h, srv := newTestHubAI(t, f.gen())
	feats := store.DefaultAIFeatures()
	feats.Judge = false
	h.SetAIFeatures(feats)
	_, cs := threePlayers(t, srv)
	imp, _ := toGuess(t, h, cs)
	cs[imp].sendJSON(map[string]any{"t": "guess", "text": "something close"})
	v := cs[imp].nextState("over", 5*time.Second, func(v game.RoomView) bool { return v.Phase == game.PhaseGameOver })
	if v.End.Reason != game.ReasonCaught || f.n("judge") != 0 {
		t.Fatalf("reason %s judge calls %d", v.End.Reason, f.n("judge"))
	}
}

// endByCatch ends the match with a crew win.
func endByCatch(t *testing.T, h *Hub, code string) {
	t.Helper()
	roomOf(t, h, code, func(r *room, now time.Time) {
		for _, p := range r.g.Players() {
			if p.Role == game.RoleImpostor {
				r.g.Eliminate(p.ID, now)
			}
		}
		r.observeGame(now)
	})
}

func TestAIRecap(t *testing.T) {
	f := newFakeAI(t)
	h, srv := newTestHubAI(t, f.gen())
	_, cs := threePlayers(t, srv)
	s := game.DefaultSettings("en")
	s.AIRecap = true
	vs := startWith(t, cs, s)
	endByCatch(t, h, vs[0].Code)
	v := cs[1].nextState("recap", 5*time.Second, func(v game.RoomView) bool { return v.Recap != "" })
	if v.Phase != game.PhaseGameOver || v.Recap != "What a match. The crew won in the end!" {
		t.Fatalf("recap %q in %s", v.Recap, v.Phase)
	}
	if u := f.user("recap"); !strings.Contains(u, "Host") || !strings.Contains(u, "impostors_caught") {
		t.Fatalf("recap facts %s", u)
	}
	// back in the lobby the recap is gone
	cs[0].sendJSON(map[string]any{"t": "again"})
	if v := cs[0].nextState("lobby", 5*time.Second, func(v game.RoomView) bool { return v.Phase == game.PhaseLobby }); v.Recap != "" {
		t.Fatal("recap kept in the lobby")
	}
}

func TestAIRecapGating(t *testing.T) {
	f := newFakeAI(t)
	h, srv := newTestHubAI(t, f.gen())
	// host did not opt in (the default)
	_, cs := threePlayers(t, srv)
	vs := startWith(t, cs, game.DefaultSettings("en"))
	endByCatch(t, h, vs[0].Code)
	cs[0].nextState("over", 5*time.Second, func(v game.RoomView) bool { return v.Phase == game.PhaseGameOver })
	// host opted in, admin switched it off
	feats := store.DefaultAIFeatures()
	feats.Recap = false
	h.SetAIFeatures(feats)
	_, cs2 := threePlayers(t, srv)
	s := game.DefaultSettings("en")
	s.AIRecap = true
	vs = startWith(t, cs2, s)
	endByCatch(t, h, vs[0].Code)
	v := cs2[0].nextState("over", 5*time.Second, func(v game.RoomView) bool { return v.Phase == game.PhaseGameOver })
	time.Sleep(150 * time.Millisecond)
	if f.n("recap") != 0 || v.Recap != "" || v.AI.Features.Recap {
		t.Fatalf("recap calls %d view %q features %+v", f.n("recap"), v.Recap, v.AI.Features)
	}
}

func TestAIScenes(t *testing.T) {
	f := newFakeAI(t)
	h, srv := newTestHubAI(t, f.gen())
	_, cs := threePlayers(t, srv)
	s := game.DefaultSettings("en")
	s.AI, s.AIKind, s.Hint, s.RevealSec = true, game.AIScenes, game.HintClue, 3
	cs[0].sendJSON(map[string]any{"t": "settings", "settings": s})
	cs[0].nextState("ai ready", 5*time.Second, func(v game.RoomView) bool { return v.AI.Status == aiReady })
	if f.n("scenes") != 1 || f.n("words") != 0 {
		t.Fatalf("calls %v", f.calls)
	}
	vs := startWith(t, cs, s)
	imp := impostorIndex(t, vs)
	crew := vs[(imp+1)%3]
	if !strings.Contains(crew.Me.Prompt, " ") || crew.Me.Category != aiCategoryName {
		t.Fatalf("scene prompt %q (%s)", crew.Me.Prompt, crew.Me.Category)
	}
	// AI decks bring their clues: no extra clue call for the current word
	if hint := vs[imp].Me.Hint; strings.Contains(hint, "_") || hint == "" {
		t.Fatalf("impostor hint %q", hint)
	}
	// scenes switched off: the same settings ask for single words
	feats := store.DefaultAIFeatures()
	feats.Scenes = false
	h.SetAIFeatures(feats)
	_, cs2 := threePlayers(t, srv)
	cs2[0].sendJSON(map[string]any{"t": "settings", "settings": s})
	cs2[0].nextState("ai ready", 5*time.Second, func(v game.RoomView) bool { return v.AI.Status == aiReady })
	if f.n("words") != 1 {
		t.Fatalf("calls %v", f.calls)
	}
}

func TestAIServiceBudgetAndCache(t *testing.T) {
	s := newAIService(nil, 3)
	now := time.Unix(1000, 0)
	for i := range 3 {
		if !s.reserve(now) {
			t.Fatalf("call %d refused", i)
		}
	}
	if s.reserve(now) || s.callsLastHour(now) != 3 {
		t.Fatal("budget not enforced")
	}
	if !s.reserve(now.Add(time.Hour)) {
		t.Fatal("budget not refilled after an hour")
	}
	if aiKey(featClue, "en", "Cat") != aiKey(featClue, "en", " cat ") || aiKey(featClue, "en", "cat") == aiKey(featJudge, "en", "cat") ||
		aiKey(featClue, "en", "cat") == aiKey(featClue, "ka", "cat") || promptsKey("en", "words", "x") == promptsKey("en", "scenes", "x") {
		t.Fatal("cache keys")
	}
	s.put("k", aiCached{text: "v", at: now})
	if c, ok := s.get("k", now.Add(time.Minute)); !ok || c.text != "v" {
		t.Fatal("cache miss")
	}
	if _, ok := s.get("k", now.Add(aiCacheTTL)); ok {
		t.Fatal("expired entry served")
	}
	for i := range aiCacheMax + 5 {
		s.put(string(rune('a'+i%26))+strings.Repeat("x", i), aiCached{at: now.Add(time.Duration(i) * time.Millisecond)})
	}
	if len(s.cache) > aiCacheMax {
		t.Fatalf("cache size %d", len(s.cache))
	}
	if DefaultAIMaxPerHour != 200 {
		t.Fatal("default budget")
	}
}
