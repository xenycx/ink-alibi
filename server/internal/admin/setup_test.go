package admin

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"inkalibi/internal/ai"
	"inkalibi/internal/auth"
	"inkalibi/internal/store"
)

const (
	goodPassword = "a long admin password"
	rawKey       = "sk-SECRETKEY-0123456789-wxyz"
	envKey       = "sk-ENVKEY-9876543210-envv"
)

// senv is a first-run environment: Bootstrap on an empty data dir.
type senv struct {
	h      *handler
	ops    *fakeOps
	st     *store.Store
	gen    *ai.Generator
	code   string
	cookie *http.Cookie
	bodies []string // every response body, checked for key leaks
	mu     sync.Mutex
}

// fakeDeepSeek answers chat completions; a request with the "bad" key gets a 401
// whose body echoes the key (the admin API must still never show it).
func fakeDeepSeek(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.Header.Get("Authorization"), "BAD") {
			w.WriteHeader(401)
			io.WriteString(w, `{"error":"invalid key `+r.Header.Get("Authorization")+`"}`)
			return
		}
		content := `{"prompts":["bike","hat","owl","fish","frog"],"twins":[]}`
		b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}}}})
		w.Write(b)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newSetupEnv(t *testing.T, opts Options, envAIKey string) *senv {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return bootEnv(t, st, opts, envAIKey)
}

func bootEnv(t *testing.T, st *store.Store, opts Options, envAIKey string) *senv {
	t.Helper()
	gen := ai.New(envAIKey, "", fakeDeepSeek(t).URL, nil)
	a, err := Bootstrap(st, gen, opts)
	if err != nil {
		t.Fatal(err)
	}
	code := ""
	if b, err := os.ReadFile(filepath.Join(st.Dir(), auth.TokenFile)); err == nil {
		code = strings.TrimSpace(string(b))
	}
	ops := &fakeOps{}
	h := NewWithOptions(ops, a, st, gen, opts).(*handler)
	return &senv{h: h, ops: ops, st: st, gen: gen, code: code}
}

func withCookie(c *http.Cookie) opt { return func(r *http.Request) { r.AddCookie(c) } }

func (e *senv) do(t *testing.T, method, path, body string, opts ...opt) *httptest.ResponseRecorder {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	r := httptest.NewRequest(method, "http://game.example"+path, rd)
	r.RemoteAddr = "10.0.0.1:5555"
	if method != http.MethodGet {
		r.Header.Set("X-Admin", "1")
		r.Header.Set("Origin", "http://game.example")
	}
	for _, o := range opts {
		o(r)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, r)
	e.mu.Lock()
	e.bodies = append(e.bodies, rec.Body.String()+"\n"+strings.Join(rec.Header().Values("Set-Cookie"), "\n"))
	e.mu.Unlock()
	return rec
}

// authed adds the current admin cookie.
func (e *senv) authed() opt { return withCookie(e.cookie) }

func (e *senv) noLeaks(t *testing.T, secrets ...string) {
	t.Helper()
	for _, b := range e.bodies {
		for _, s := range secrets {
			if s != "" && strings.Contains(b, s) {
				t.Fatalf("response leaks secret %q: %s", s, b)
			}
		}
	}
}

func jsonOf(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("body %q: %v", rec.Body.String(), err)
	}
	return m
}

func setupBody(code, pw string, extra string) string {
	b, _ := json.Marshal(map[string]string{"code": code, "password": pw})
	s := string(b)
	if extra != "" {
		s = s[:len(s)-1] + "," + extra + "}"
	}
	return s
}

func cookieOf(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == auth.CookieName && c.Value != "" {
			return c
		}
	}
	t.Fatal("no admin cookie issued")
	return nil
}

func TestSetupHappyPath(t *testing.T) {
	e := newSetupEnv(t, Options{}, "")
	if len(e.code) < 24 {
		t.Fatalf("setup code not generated: %q", e.code)
	}
	st := jsonOf(t, e.do(t, "GET", "/admin/api/setup/status", ""))
	if st["configured"] != false || st["byEnv"] != false || st["aiFromEnv"] != false {
		t.Fatalf("status = %v", st)
	}
	// While unconfigured the setup code still works as the admin login.
	expect(t, e.do(t, "POST", "/admin/api/login", `{"token":"`+e.code+`"}`), 200, "")

	rec := e.do(t, "POST", "/admin/api/setup", setupBody(e.code, goodPassword,
		`"deepseekKey":"`+rawKey+`","deepseekModel":"deepseek-reasoner","creationOpen":false`))
	expect(t, rec, 200, "")
	e.cookie = cookieOf(t, rec)
	if !e.cookie.HttpOnly || !e.cookie.Secure || e.cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie attrs %+v", e.cookie)
	}
	expect(t, e.do(t, "GET", "/admin/api/me", "", e.authed()), 200, "")

	// persisted state
	sec := e.st.Secrets()
	if !sec.HasPassword() || sec.DeepseekKey != rawKey || sec.DeepseekModel != "deepseek-reasoner" || sec.SetupDoneAt == 0 ||
		!auth.VerifyPassword(sec.AdminPasswordHash, goodPassword) || len(sec.SessionSecret) != 64 {
		t.Fatal("secrets not stored correctly")
	}
	if fi, err := os.Stat(filepath.Join(e.st.Dir(), "secrets.json")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("secrets.json perm: %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.st.Dir(), auth.TokenFile)); !os.IsNotExist(err) {
		t.Fatal("setup code file not removed")
	}
	if e.ops.cfg[0] == nil || *e.ops.cfg[0] != false || e.ops.cfg[1] != nil {
		t.Fatalf("creationOpen not applied: %v", e.ops.cfg)
	}
	if !e.gen.Available() || e.gen.Info().Model != "deepseek-reasoner" {
		t.Fatal("AI key/model not applied")
	}

	// configured now
	st = jsonOf(t, e.do(t, "GET", "/admin/api/setup/status", ""))
	if st["configured"] != true || st["byEnv"] != false {
		t.Fatalf("status = %v", st)
	}
	expect(t, e.do(t, "POST", "/admin/api/setup", setupBody(e.code, goodPassword, "")), 409, "already_configured")
	expect(t, e.do(t, "POST", "/admin/api/setup", `{}`), 409, "already_configured")
	// setup code no longer logs in; the password does (also via the legacy "token" field)
	expect(t, e.do(t, "POST", "/admin/api/login", `{"token":"`+e.code+`"}`, ip("10.0.0.2")), 401, "bad_token")
	expect(t, e.do(t, "POST", "/admin/api/login", `{"password":"`+goodPassword+`"}`, ip("10.0.0.2")), 200, "")
	expect(t, e.do(t, "POST", "/admin/api/login", `{"token":"`+goodPassword+`"}`, ip("10.0.0.2")), 200, "")

	// server info shows only the masked key
	srv := jsonOf(t, e.do(t, "GET", "/admin/api/server", "", e.authed()))
	aiv := srv["ai"].(map[string]any)
	if srv["configured"] != true || aiv["source"] != "file" || aiv["masked"] != "sk-…wxyz" || aiv["available"] != true {
		t.Fatalf("server = %v", srv)
	}

	// restart: Bootstrap from the same data dir → password mode, key applied, no new setup code
	e2 := bootEnv(t, e.st, Options{}, "")
	if e2.code != "" {
		t.Fatal("setup code regenerated after setup")
	}
	if !e2.h.auth.HasPassword() || !e2.h.auth.Verify(reqWithCookie(e.cookie)) || !e2.gen.Available() ||
		e2.gen.Info().Model != "deepseek-reasoner" {
		t.Fatal("restart lost configuration")
	}
	e.noLeaks(t, rawKey, goodPassword, sec.SessionSecret, sec.AdminPasswordHash)
}

func reqWithCookie(c *http.Cookie) *http.Request {
	r := httptest.NewRequest("GET", "/", nil)
	r.AddCookie(c)
	return r
}

func TestSetupRefusals(t *testing.T) {
	e := newSetupEnv(t, Options{}, "")
	// CSRF
	expect(t, e.do(t, "POST", "/admin/api/setup", setupBody(e.code, goodPassword, ""), noXAdmin), 403, "forbidden")
	expect(t, e.do(t, "POST", "/admin/api/setup", setupBody(e.code, goodPassword, ""), origin("https://evil.example")), 403, "forbidden")
	expect(t, e.do(t, "POST", "/admin/api/setup", setupBody(e.code, goodPassword, ""), origin("null")), 403, "forbidden")
	// bad input
	expect(t, e.do(t, "POST", "/admin/api/setup", setupBody("wrong-code-wrong-code-wrong", goodPassword, ""), ip("1.1.1.1")), 401, "bad_code")
	expect(t, e.do(t, "POST", "/admin/api/setup", setupBody("", goodPassword, ""), ip("1.1.1.1")), 401, "bad_code")
	expect(t, e.do(t, "POST", "/admin/api/setup", setupBody(e.code, "short", ""), ip("1.1.1.2")), 400, "weak_password")
	expect(t, e.do(t, "POST", "/admin/api/setup", setupBody(e.code, strings.Repeat("x", 201), ""), ip("1.1.1.2")), 400, "password_too_long")
	expect(t, e.do(t, "POST", "/admin/api/setup", setupBody(e.code, goodPassword, `"deepseekKey":"has space"`), ip("1.1.1.3")), 400, "bad_key")
	expect(t, e.do(t, "POST", "/admin/api/setup", setupBody(e.code, goodPassword, `"deepseekModel":"bad model!"`), ip("1.1.1.3")), 400, "bad_model")
	expect(t, e.do(t, "POST", "/admin/api/setup", `not json`, ip("1.1.1.3")), 400, "bad_request")
	if e.st.Secrets().HasPassword() || e.h.configured() {
		t.Fatal("refused setup changed state")
	}
	if _, err := os.Stat(filepath.Join(e.st.Dir(), auth.TokenFile)); err != nil {
		t.Fatal("setup code file removed by a refused setup")
	}
	e.noLeaks(t, e.code)
}

func TestSetupRateLimits(t *testing.T) {
	e := newSetupEnv(t, Options{}, "")
	now := time.Now()
	clock := func() time.Time { return now }
	e.h.setupIP.now, e.h.setupGlobal.now, e.h.fails.now, e.h.login.now = clock, clock, clock, clock
	e.h.setupGlobal.n = 1000 // isolate the failure cap (the attempt cap has its own test)

	// per IP: 5 / minute
	for range 5 {
		expect(t, e.do(t, "POST", "/admin/api/setup", setupBody("nope", goodPassword, ""), ip("2.2.2.2")), 401, "bad_code")
	}
	rec := e.do(t, "POST", "/admin/api/setup", setupBody(e.code, goodPassword, ""), ip("2.2.2.2"))
	expect(t, rec, 429, "rate_limited")
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("no Retry-After")
	}
	// global failures: 30 / minute across IPs (5 already used above)
	for i := range 25 {
		expect(t, e.do(t, "POST", "/admin/api/setup", setupBody("nope", goodPassword, ""), ip("3.3.3."+itoa(i/4))), 401, "bad_code")
	}
	expect(t, e.do(t, "POST", "/admin/api/setup", setupBody(e.code, goodPassword, ""), ip("4.4.4.4")), 429, "rate_limited")
	// the global failure cap also protects login
	expect(t, e.do(t, "POST", "/admin/api/login", `{"token":"`+e.code+`"}`, ip("4.4.4.5")), 429, "rate_limited")
	// window passes → the right code works
	now = now.Add(61 * time.Second)
	expect(t, e.do(t, "POST", "/admin/api/setup", setupBody(e.code, goodPassword, ""), ip("4.4.4.4")), 200, "")
}

func TestSetupGlobalAttemptLimit(t *testing.T) {
	e := newSetupEnv(t, Options{}, "")
	now := time.Now()
	e.h.setupGlobal.now = func() time.Time { return now }
	// 30 attempts in total per minute even when they don't fail the code check
	for i := range 30 {
		expect(t, e.do(t, "POST", "/admin/api/setup", setupBody(e.code, "short", ""), ip("5.5.5."+itoa(i))), 400, "weak_password")
	}
	expect(t, e.do(t, "POST", "/admin/api/setup", setupBody(e.code, goodPassword, ""), ip("5.5.6.1")), 429, "rate_limited")
}

func TestLoginGlobalFailureLimit(t *testing.T) {
	e := setup(t, false)
	h := e.h.(*handler)
	now := time.Now()
	h.fails.now = func() time.Time { return now }
	h.login.now = h.fails.now
	for i := range 30 {
		expect(t, e.do(t, "POST", "/admin/api/login", `{"token":"x"}`, noCookie, ip("6.6.6."+itoa(i))), 401, "bad_token")
	}
	expect(t, e.do(t, "POST", "/admin/api/login", `{"token":"`+token+`"}`, noCookie, ip("6.6.7.1")), 429, "rate_limited")
	now = now.Add(61 * time.Second)
	expect(t, e.do(t, "POST", "/admin/api/login", `{"token":"`+token+`"}`, noCookie, ip("6.6.7.1")), 200, "")
}

func itoa(i int) string { b, _ := json.Marshal(i); return string(b) }

func TestConfiguredByEnv(t *testing.T) {
	const envTok = "env-admin-token-0123456789-abcdef"
	e := newSetupEnv(t, Options{AdminToken: envTok, AIModelFromEnv: true}, envKey)
	if e.code != "" {
		t.Fatal("setup code generated although ADMIN_TOKEN is set")
	}
	st := jsonOf(t, e.do(t, "GET", "/admin/api/setup/status", ""))
	if st["configured"] != true || st["byEnv"] != true || st["aiFromEnv"] != true || st["aiModelFromEnv"] != true {
		t.Fatalf("status = %v", st)
	}
	expect(t, e.do(t, "POST", "/admin/api/setup", setupBody(envTok, goodPassword, "")), 409, "already_configured")
	rec := e.do(t, "POST", "/admin/api/login", `{"token":"`+envTok+`"}`)
	expect(t, rec, 200, "")
	e.cookie = cookieOf(t, rec)
	expect(t, e.do(t, "POST", "/admin/api/server/password", `{"current":"`+envTok+`","next":"`+goodPassword+`"}`, e.authed()), 409, "password_from_env")
	expect(t, e.do(t, "POST", "/admin/api/server/ai", `{"deepseekKey":"`+rawKey+`"}`, e.authed()), 409, "ai_from_env")
	expect(t, e.do(t, "POST", "/admin/api/server/ai", `{"deepseekKey":""}`, e.authed()), 409, "ai_from_env")
	// the model is env-managed too here
	expect(t, e.do(t, "POST", "/admin/api/server/ai", `{"deepseekModel":"m"}`, e.authed()), 409, "model_from_env")
	srv := jsonOf(t, e.do(t, "GET", "/admin/api/server", "", e.authed()))
	aiv := srv["ai"].(map[string]any)
	if srv["byEnv"] != true || aiv["source"] != "env" || aiv["masked"] != "sk-…envv" || aiv["modelFromEnv"] != true {
		t.Fatalf("server = %v", srv)
	}
	if e.gen.Info().Source != ai.SourceEnv {
		t.Fatal("env key replaced")
	}
	e.noLeaks(t, envKey, envTok, rawKey)
}

func TestEnvAIKeyWinsOverFile(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	st.SaveSecrets(store.Secrets{DeepseekKey: rawKey, DeepseekModel: "file-model"})
	e := bootEnv(t, st, Options{AIModelFromEnv: true}, envKey)
	in := e.gen.Info()
	if in.Source != ai.SourceEnv || in.Masked != ai.MaskKey(envKey) || in.Model != ai.DefaultModel {
		t.Fatalf("info = %+v", in)
	}
	// env key + file model: the model stays changeable from the console
	e3 := bootEnv(t, st, Options{}, envKey)
	if e3.gen.Info().Model != "file-model" || e3.gen.Info().Source != ai.SourceEnv {
		t.Fatalf("info = %+v", e3.gen.Info())
	}
	// without env, the file values apply
	e2 := bootEnv(t, st, Options{}, "")
	in = e2.gen.Info()
	if in.Source != ai.SourceFile || in.Masked != ai.MaskKey(rawKey) || in.Model != "file-model" {
		t.Fatalf("info = %+v", in)
	}
}

// configuredEnv runs setup and returns the env with a valid cookie.
func configuredEnv(t *testing.T) *senv {
	t.Helper()
	e := newSetupEnv(t, Options{}, "")
	rec := e.do(t, "POST", "/admin/api/setup", setupBody(e.code, goodPassword, ""))
	expect(t, rec, 200, "")
	e.cookie = cookieOf(t, rec)
	return e
}

func TestPasswordChangeRotatesSessions(t *testing.T) {
	e := configuredEnv(t)
	// a second browser session
	rec := e.do(t, "POST", "/admin/api/login", `{"password":"`+goodPassword+`"}`, ip("7.7.7.7"))
	expect(t, rec, 200, "")
	other := cookieOf(t, rec)
	oldSecret := e.st.Secrets().SessionSecret

	const next = "an even longer new password"
	// refusals
	expect(t, e.do(t, "POST", "/admin/api/server/password", `{"current":"`+goodPassword+`","next":"`+next+`"}`), 401, "unauthorized")
	expect(t, e.do(t, "POST", "/admin/api/server/password", `{"current":"`+goodPassword+`","next":"`+next+`"}`, e.authed(), noXAdmin), 403, "forbidden")
	expect(t, e.do(t, "POST", "/admin/api/server/password", `{"current":"wrong password here","next":"`+next+`"}`, e.authed()), 400, "bad_password")
	expect(t, e.do(t, "POST", "/admin/api/server/password", `{"current":"`+goodPassword+`","next":"short"}`, e.authed()), 400, "weak_password")

	rec = e.do(t, "POST", "/admin/api/server/password", `{"current":"`+goodPassword+`","next":"`+next+`"}`, e.authed())
	expect(t, rec, 200, "")
	fresh := cookieOf(t, rec)
	if e.st.Secrets().SessionSecret == oldSecret {
		t.Fatal("session secret not rotated")
	}
	// old cookies are dead, the re-issued one works
	expect(t, e.do(t, "GET", "/admin/api/stats", "", e.authed()), 401, "unauthorized")
	expect(t, e.do(t, "GET", "/admin/api/stats", "", withCookie(other)), 401, "unauthorized")
	expect(t, e.do(t, "GET", "/admin/api/stats", "", withCookie(fresh)), 200, "")
	// old password is dead, new one works
	expect(t, e.do(t, "POST", "/admin/api/login", `{"password":"`+goodPassword+`"}`, ip("7.7.7.8")), 401, "bad_token")
	expect(t, e.do(t, "POST", "/admin/api/login", `{"password":"`+next+`"}`, ip("7.7.7.8")), 200, "")
	e.noLeaks(t, goodPassword, next, e.st.Secrets().SessionSecret)
}

func TestPasswordChangeRateLimited(t *testing.T) {
	e := configuredEnv(t)
	now := time.Now()
	e.h.pwIP.now = func() time.Time { return now }
	for range 5 {
		expect(t, e.do(t, "POST", "/admin/api/server/password", `{"current":"","next":"whatever whatever"}`, e.authed()), 400, "bad_password")
	}
	expect(t, e.do(t, "POST", "/admin/api/server/password", `{"current":"`+goodPassword+`","next":"whatever whatever"}`, e.authed()), 429, "rate_limited")
}

func TestPasswordChangeBeforeSetup(t *testing.T) {
	e := newSetupEnv(t, Options{}, "")
	rec := e.do(t, "POST", "/admin/api/login", `{"token":"`+e.code+`"}`)
	e.cookie = cookieOf(t, rec)
	expect(t, e.do(t, "POST", "/admin/api/server/password", `{"current":"x","next":"`+goodPassword+`"}`, e.authed()), 409, "not_configured")
}

func TestServerAIKeyManagement(t *testing.T) {
	e := configuredEnv(t)
	srv := jsonOf(t, e.do(t, "GET", "/admin/api/server", "", e.authed()))
	if a := srv["ai"].(map[string]any); a["available"] != false || a["source"] != "none" || a["masked"] != "" {
		t.Fatalf("ai = %v", a)
	}
	// auth + CSRF
	expect(t, e.do(t, "GET", "/admin/api/server", ""), 401, "unauthorized")
	expect(t, e.do(t, "POST", "/admin/api/server/ai", `{"deepseekKey":"`+rawKey+`"}`), 401, "unauthorized")
	expect(t, e.do(t, "POST", "/admin/api/server/ai", `{"deepseekKey":"`+rawKey+`"}`, e.authed(), origin("https://evil.example")), 403, "forbidden")
	// validation
	expect(t, e.do(t, "POST", "/admin/api/server/ai", `{}`, e.authed()), 400, "bad_request")
	expect(t, e.do(t, "POST", "/admin/api/server/ai", `{"deepseekKey":"bad key"}`, e.authed()), 400, "bad_key")
	expect(t, e.do(t, "POST", "/admin/api/server/ai", `{"deepseekModel":"<script>"}`, e.authed()), 400, "bad_model")

	// set
	rec := e.do(t, "POST", "/admin/api/server/ai", `{"deepseekKey":"`+rawKey+`","deepseekModel":"deepseek-chat"}`, e.authed())
	expect(t, rec, 200, "")
	a := jsonOf(t, rec)["ai"].(map[string]any)
	if a["available"] != true || a["source"] != "file" || a["masked"] != "sk-…wxyz" || a["model"] != "deepseek-chat" {
		t.Fatalf("ai = %v", a)
	}
	if e.st.Secrets().DeepseekKey != rawKey || !e.gen.Available() {
		t.Fatal("key not stored/applied")
	}
	// test endpoint: success
	res := jsonOf(t, e.do(t, "POST", "/admin/api/server/ai/test", "", e.authed()))
	if res["ok"] != true || res["count"].(float64) < 1 {
		t.Fatalf("test = %v", res)
	}
	// a rejected key → sanitised error (the fake upstream echoes the key in its body)
	badKey := "sk-BAD-key-that-upstream-echoes-1234"
	expect(t, e.do(t, "POST", "/admin/api/server/ai", `{"deepseekKey":"`+badKey+`"}`, e.authed()), 200, "")
	res = jsonOf(t, e.do(t, "POST", "/admin/api/server/ai/test", "", e.authed()))
	if res["ok"] != false || res["error"] != "key_rejected" {
		t.Fatalf("test = %v", res)
	}
	// clear
	rec = e.do(t, "POST", "/admin/api/server/ai", `{"deepseekKey":""}`, e.authed())
	expect(t, rec, 200, "")
	if a := jsonOf(t, rec)["ai"].(map[string]any); a["available"] != false || a["source"] != "none" {
		t.Fatalf("ai = %v", a)
	}
	if e.st.Secrets().DeepseekKey != "" || e.gen.Available() || e.st.Secrets().DeepseekModel != "deepseek-chat" {
		t.Fatal("key not cleared (or model lost)")
	}
	// 3 tests / minute (two used above)
	res = jsonOf(t, e.do(t, "POST", "/admin/api/server/ai/test", "", e.authed()))
	if res["ok"] != false || res["error"] != "no_key" {
		t.Fatalf("test = %v", res)
	}
	expect(t, e.do(t, "POST", "/admin/api/server/ai/test", "", e.authed()), 429, "rate_limited")

	e.noLeaks(t, rawKey, badKey, goodPassword)
}

func TestServerAIModelFromEnv(t *testing.T) {
	e := newSetupEnv(t, Options{AIModelFromEnv: true}, "")
	rec := e.do(t, "POST", "/admin/api/setup", setupBody(e.code, goodPassword, `"deepseekModel":"x-model"`))
	expect(t, rec, 409, "model_from_env")
	rec = e.do(t, "POST", "/admin/api/setup", setupBody(e.code, goodPassword, `"deepseekKey":"`+rawKey+`"`))
	expect(t, rec, 200, "")
	e.cookie = cookieOf(t, rec)
	expect(t, e.do(t, "POST", "/admin/api/server/ai", `{"deepseekModel":"x-model"}`, e.authed()), 409, "model_from_env")
	expect(t, e.do(t, "POST", "/admin/api/server/ai", `{"deepseekKey":""}`, e.authed()), 200, "")
	e.noLeaks(t, rawKey)
}

func TestSetupWithEnvAIKeyRefusesKey(t *testing.T) {
	e := newSetupEnv(t, Options{}, envKey)
	expect(t, e.do(t, "POST", "/admin/api/setup", setupBody(e.code, goodPassword, `"deepseekKey":"`+rawKey+`"`)), 409, "ai_from_env")
	rec := e.do(t, "POST", "/admin/api/setup", setupBody(e.code, goodPassword, `"deepseekKey":""`))
	expect(t, rec, 200, "")
	e.cookie = cookieOf(t, rec)
	if e.gen.Info().Source != ai.SourceEnv {
		t.Fatal("env key lost")
	}
	// key locked by env, model still changeable
	expect(t, e.do(t, "POST", "/admin/api/server/ai", `{"deepseekKey":"`+rawKey+`","deepseekModel":"m2"}`, e.authed()), 409, "ai_from_env")
	expect(t, e.do(t, "POST", "/admin/api/server/ai", `{"deepseekModel":"m2"}`, e.authed()), 200, "")
	if e.gen.Info().Model != "m2" || e.st.Secrets().DeepseekModel != "m2" {
		t.Fatal("model not applied")
	}
	e.noLeaks(t, envKey, rawKey)
}

func TestAIErrorCode(t *testing.T) {
	for msg, want := range map[string]string{
		"ai: generate (en): upstream status 401": "key_rejected",
		"ai: generate (en): upstream status 402": "insufficient_balance",
		"ai: generate (en): upstream status 503": "upstream_503",
		"ai: generate (en): request: dial tcp":   "network",
		"ai: generate (en): content JSON: x":     "bad_response",
		"something else":                         "failed",
	} {
		if got := aiErrorCode(errString(msg)); got != want {
			t.Errorf("%q → %q, want %q", msg, got, want)
		}
	}
	if aiErrorCode(ai.ErrUnavailable) != "no_key" {
		t.Error("ErrUnavailable")
	}
}

type errString string

func (e errString) Error() string { return string(e) }

func TestSetupEconomyAndDiscord(t *testing.T) {
	e := newSetupEnv(t, Options{}, "")
	st := jsonOf(t, e.do(t, "GET", "/admin/api/setup/status", ""))
	if st["discordFromEnv"] != false {
		t.Fatalf("status = %v", st)
	}
	expect(t, e.do(t, "POST", "/admin/api/setup", setupBody(e.code, goodPassword, `"discordClientId":"abc","discordClientSecret":"s"`), ip("4.4.4.1")), 400, "bad_client_id")
	expect(t, e.do(t, "POST", "/admin/api/setup", setupBody(e.code, goodPassword, `"discordClientId":"123"`), ip("4.4.4.1")), 400, "bad_client_secret")
	rec := e.do(t, "POST", "/admin/api/setup", setupBody(e.code, goodPassword,
		`"discordClientId":"1234567890","discordClientSecret":"dsecret","economyEnabled":false`), ip("4.4.4.2"))
	expect(t, rec, 200, "")
	if sec := e.st.Secrets(); sec.DiscordClientID != "1234567890" || sec.DiscordClientSecret != "dsecret" {
		t.Fatal("discord app not stored")
	}
	if e.ops.econ.Enabled {
		t.Fatal("economy not switched off")
	}
	e.noLeaks(t, "dsecret")
}

func TestServerAIFeatures(t *testing.T) {
	e := configuredEnv(t)
	srv := jsonOf(t, e.do(t, "GET", "/admin/api/server", "", e.authed()))
	if f := srv["aiFeatures"].(map[string]any); f["clues"] != true || f["scenes"] != true || f["judge"] != true || f["recap"] != true ||
		f["helpers"] != true || f["translate"] != true {
		t.Fatalf("default features %v", f)
	}
	expect(t, e.do(t, "POST", "/admin/api/server/ai/features", `{"judge":false}`), 401, "unauthorized")
	expect(t, e.do(t, "POST", "/admin/api/server/ai/features", `{"judge":"no"}`, e.authed()), 400, "bad_request")
	rec := e.do(t, "POST", "/admin/api/server/ai/features", `{"judge":false}`, e.authed())
	expect(t, rec, 200, "")
	// only the named switch changes
	if f := jsonOf(t, rec)["aiFeatures"].(map[string]any); f["judge"] != false || f["clues"] != true || f["recap"] != true || f["translate"] != true {
		t.Fatalf("features %v", f)
	}
	if f := jsonOf(t, e.do(t, "GET", "/admin/api/server", "", e.authed()))["aiFeatures"].(map[string]any); f["judge"] != false {
		t.Fatalf("not kept: %v", f)
	}
}
