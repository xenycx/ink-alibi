package economy

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func call(t *testing.T, h http.Handler, method, path, cred, body string, hdr ...string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	r := httptest.NewRequest(method, "http://game.example"+path, strings.NewReader(body))
	if cred != "" {
		r.Header.Set("Authorization", "Profile "+cred)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	var m map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &m)
	return rec, m
}

func TestHTTPAPI(t *testing.T) {
	s := newTestService(t)
	h := s.Handler(HTTPOptions{})

	rec, m := call(t, h, "POST", "/api/profile", "", "")
	if rec.Code != 200 {
		t.Fatalf("create = %d", rec.Code)
	}
	cred := m["credential"].(string)
	if rec, _ := call(t, h, "GET", "/api/me", "", ""); rec.Code != 401 {
		t.Fatalf("anonymous me = %d", rec.Code)
	}
	rec, m = call(t, h, "GET", "/api/me", cred, "")
	if rec.Code != 200 || m["level"].(float64) != 1 || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("me = %d %v", rec.Code, m)
	}
	rec, m = call(t, h, "GET", "/api/shop", "", "")
	if rec.Code != 200 || len(m["featured"].([]any)) != FeaturedCount {
		t.Fatalf("shop = %d", rec.Code)
	}
	if rec, m := call(t, h, "POST", "/api/shop/buy", cred, `{"item":"paper.grid"}`); rec.Code != 409 || m["error"] != "not_enough_currency" {
		t.Fatalf("poor buy = %d %v", rec.Code, m)
	}
	id := strings.SplitN(cred, ".", 2)[0]
	setWallet(t, s, id, 2000, 0)
	if rec, _ := call(t, h, "POST", "/api/shop/buy", cred, `{"item":"paper.grid"}`); rec.Code != 200 {
		t.Fatalf("buy = %d", rec.Code)
	}
	if rec, _ := call(t, h, "POST", "/api/equip", cred, `{"item":"paper.grid"}`); rec.Code != 200 {
		t.Fatalf("equip = %d", rec.Code)
	}
	if rec, m := call(t, h, "POST", "/api/shop/sketchbook", cred, ``); rec.Code != 200 || m["item"] == "" {
		t.Fatalf("sketchbook = %d %v", rec.Code, m)
	}
	rec, m = call(t, h, "POST", "/api/profile/recovery", cred, "")
	code := m["code"].(string)
	rec, m = call(t, h, "POST", "/api/profile/redeem", "", `{"code":"`+code+`"}`)
	if rec.Code != 200 || !strings.HasPrefix(m["credential"].(string), id+".") {
		t.Fatalf("redeem = %d %v", rec.Code, m)
	}
	if rec, _ := call(t, h, "PUT", "/api/decks", cred, `{"slot":1,"name":"Pets","words":["cat","dog"]}`); rec.Code != 200 {
		t.Fatalf("deck = %d", rec.Code)
	}
	// Claim needs X-Ink (CSRF) and a claim cookie.
	if rec, _ := call(t, h, "POST", "/api/profile/claim", "", ""); rec.Code != 403 {
		t.Fatalf("claim w/o header = %d", rec.Code)
	}
	if rec, _ := call(t, h, "POST", "/api/profile/claim", "", "", "X-Ink", "1"); rec.Code != 404 {
		t.Fatalf("claim w/o cookie = %d", rec.Code)
	}
	tok := s.putClaim(claim{Outcome: DiscordLinked})
	if rec, m := call(t, h, "POST", "/api/profile/claim", "", "", "X-Ink", "1", "Cookie", claimCookie+"="+tok); rec.Code != 200 || m["outcome"] != DiscordLinked {
		t.Fatalf("claim = %d %v", rec.Code, m)
	}
	// Discord not configured.
	if rec, _ := call(t, h, "POST", "/api/auth/discord/start", cred, ""); rec.Code != 403 {
		t.Fatalf("discord start unconfigured = %d", rec.Code)
	}
	if rec, _ := call(t, h, "DELETE", "/api/profile", cred, ""); rec.Code != 200 {
		t.Fatal("delete")
	}
	if rec, _ := call(t, h, "GET", "/api/me", cred, ""); rec.Code != 401 {
		t.Fatal("deleted profile still authenticates")
	}
}

func TestDiscordCallbackFlow(t *testing.T) {
	s := newTestService(t)
	s.DiscordStored = func() DiscordConfig { return DiscordConfig{ClientID: "1", ClientSecret: "x"} }
	discord := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			if r.FormValue("code") != "good" {
				w.WriteHeader(400)
				return
			}
			w.Write([]byte(`{"access_token":"at","token_type":"Bearer"}`))
		case "/me":
			w.Write([]byte(`{"id":"4242"}`))
		}
	}))
	defer discord.Close()
	old := DiscordEndpoints
	DiscordEndpoints.Token, DiscordEndpoints.Me = discord.URL+"/token", discord.URL+"/me"
	defer func() { DiscordEndpoints = old }()

	h := s.Handler(HTTPOptions{Client: discord.Client()})
	_, m := call(t, h, "POST", "/api/profile", "", "")
	cred := m["credential"].(string)
	r := httptest.NewRequest("POST", "http://game.example/api/auth/discord/start", nil)
	r.Header.Set("Authorization", "Profile "+cred)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	var start struct{ URL string }
	json.Unmarshal(rec.Body.Bytes(), &start)
	nonce := rec.Result().Cookies()[0].Value
	u, err := url.Parse(start.URL)
	if err != nil {
		t.Fatal(err)
	}
	state := url.QueryEscape(u.Query().Get("state"))

	cb := httptest.NewRequest("GET", "http://game.example/api/auth/discord/callback?code=good&state="+state, nil)
	cb.AddCookie(&http.Cookie{Name: stateCookie, Value: nonce})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, cb)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("callback = %d", rec.Code)
	}
	var claimTok string
	for _, c := range rec.Result().Cookies() {
		if c.Name == claimCookie {
			claimTok = c.Value
		}
	}
	_, m = call(t, h, "POST", "/api/profile/claim", "", "", "X-Ink", "1", "Cookie", claimCookie+"="+claimTok)
	if m["outcome"] != DiscordLinked {
		t.Fatalf("outcome = %v", m)
	}
	id := strings.SplitN(cred, ".", 2)[0]
	if me, _ := s.Me(ctx, id); !me.Discord {
		t.Fatal("not linked")
	}
}
