package admin

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"inkalibi/internal/economy"
)

func setupEcon(t *testing.T) (*env, *economy.Service) {
	t.Helper()
	e := setup(t, false)
	econ, err := economy.Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { econ.Close() })
	e.h = NewWithOptions(e.ops, e.auth, e.st, nil, Options{Economy: econ})
	return e, econ
}

func TestEconomyAdmin(t *testing.T) {
	// Without an economy the routes answer 404.
	e0 := setup(t, false)
	expect(t, e0.do(t, "GET", "/admin/api/economy", ""), 404, "economy_unavailable")

	e, econ := setupEcon(t)
	ctx := context.Background()
	cred, _ := econ.Create(ctx)
	id := strings.SplitN(cred, ".", 2)[0]

	rec := e.do(t, "GET", "/admin/api/economy", "")
	expect(t, rec, 200, "")
	var v econView
	json.Unmarshal(rec.Body.Bytes(), &v)
	if v.Stats.Profiles != 1 || v.Discord.Ready {
		t.Fatalf("view = %+v", v)
	}
	expect(t, e.do(t, "POST", "/admin/api/economy", `{"multiplier":9}`), 400, "bad_multiplier")
	expect(t, e.do(t, "POST", "/admin/api/economy", `{"enabled":false,"multiplier":2,"dailyCap":500}`), 200, "")
	if s := e.ops.econ; s.Enabled || s.Multiplier != 2 || s.DailyCap != 500 {
		t.Fatalf("settings = %+v", s)
	}
	// Not admin: refused.
	expect(t, e.do(t, "GET", "/admin/api/economy", "", noCookie), 401, "unauthorized")

	expect(t, e.do(t, "POST", "/admin/api/economy/profiles/"+id+"/grant", `{"ink":300,"nibs":2,"note":"event"}`), 200, "")
	rec = e.do(t, "GET", "/admin/api/economy/profiles/"+id, "")
	expect(t, rec, 200, "")
	var p economy.AdminProfile
	json.Unmarshal(rec.Body.Bytes(), &p)
	if p.Ink != 300 || p.Nibs != 2 || len(p.Ledger) != 1 {
		t.Fatalf("profile = %+v", p)
	}
	expect(t, e.do(t, "GET", "/admin/api/economy/profiles/zzzz", ""), 404, "not_found")
	expect(t, e.do(t, "POST", "/admin/api/economy/profiles/"+id+"/freeze", `{"frozen":true}`), 200, "")
	if me, _ := econ.Me(ctx, id); !me.Frozen {
		t.Fatal("not frozen")
	}

	// Room grant.
	e.ops.profiles = map[string][]string{"ABCD": {id}}
	rec = e.do(t, "POST", "/admin/api/rooms/ABCD/grant", `{"nibs":1}`)
	expect(t, rec, 200, "")
	if !strings.Contains(rec.Body.String(), `"granted":1`) {
		t.Fatalf("room grant = %s", rec.Body)
	}
	expect(t, e.do(t, "POST", "/admin/api/rooms/WXYZ/grant", `{"nibs":1}`), 404, "room_not_found")

	// Discord app is saved in secrets.
	expect(t, e.do(t, "POST", "/admin/api/economy/discord", `{"clientId":"abc","clientSecret":"s"}`), 400, "bad_client_id")
	expect(t, e.do(t, "POST", "/admin/api/economy/discord", `{"clientId":"123","clientSecret":"s"}`), 200, "")
	if sec := e.st.Secrets(); sec.DiscordClientID != "123" || sec.DiscordClientSecret != "s" {
		t.Fatal("discord app not saved")
	}

	rec = e.do(t, "GET", "/admin/api/economy/backup", "")
	if rec.Code != 200 || !strings.HasPrefix(rec.Body.String(), "SQLite format 3") {
		t.Fatalf("backup = %d", rec.Code)
	}
}

func TestBuiltinItemsAdmin(t *testing.T) {
	e, _ := setupEcon(t)
	t.Cleanup(func() {
		e.do(t, "DELETE", "/admin/api/economy/builtin/frame.wood", "")
	})
	rec := e.do(t, "GET", "/admin/api/economy/builtin", "")
	expect(t, rec, 200, "")
	if !strings.Contains(rec.Body.String(), `"frame.wood"`) || strings.Contains(rec.Body.String(), `"paper.plain"`) {
		t.Fatalf("builtin list: %s", rec.Body.String())
	}
	expect(t, e.do(t, "PUT", "/admin/api/economy/builtin/paper.plain", `{"price":10,"currency":"ink"}`), 400, "not_overridable")
	expect(t, e.do(t, "PUT", "/admin/api/economy/builtin/nope", `{"price":10,"currency":"ink"}`), 404, "")
	rec = e.do(t, "PUT", "/admin/api/economy/builtin/frame.wood", `{"price":999,"currency":"ink","rarity":"rare","hidden":true}`)
	expect(t, rec, 200, "")
	var b economy.BuiltinItem
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil || b.Price != 999 || !b.Hidden || !b.Overridden {
		t.Fatalf("set: %+v %v", b, err)
	}
	if it := economy.ItemByID("frame.wood"); it.Price != 999 || !it.Hidden {
		t.Fatalf("live %+v", it)
	}
	expect(t, e.do(t, "DELETE", "/admin/api/economy/builtin/frame.wood", ""), 200, "")
	if it := economy.ItemByID("frame.wood"); it.Price != 300 || it.Hidden {
		t.Fatalf("after reset %+v", it)
	}
}
