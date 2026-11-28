package hub

import (
	"encoding/json"
	"testing"

	"inkalibi/internal/game"
)

func TestCreateSettings(t *testing.T) {
	def := game.DefaultSettings("ka")
	if got := createSettings("ka", nil); got.Lang != "ka" || got.DrawSec != def.DrawSec {
		t.Fatalf("no saved settings: %+v", got)
	}
	raw, _ := json.Marshal(map[string]any{"mode": "twins", "drawSec": 90, "custom": []string{"cat", "dog"}, "noNight": true, "blur": true})
	got := createSettings("en", raw)
	if got.Mode != "twins" || got.DrawSec != 90 || !got.NoNight || !got.Blur || len(got.Custom) != 2 {
		t.Fatalf("saved settings not applied: %+v", got)
	}
	if !got.RevealOnEject {
		t.Fatal("omitted fields keep their defaults")
	}
	if got := createSettings("en", json.RawMessage(`{"mode":"nope"}`)); got.Mode != game.ModeClassic {
		t.Fatalf("invalid settings fall back to defaults: %+v", got)
	}
	if got := createSettings("en", json.RawMessage(`not json`)); got.Mode != game.ModeClassic {
		t.Fatal("bad JSON falls back to defaults")
	}
}
