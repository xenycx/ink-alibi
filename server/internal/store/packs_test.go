package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testPack(id string) EventPack {
	return EventPack{ID: id, Name: "Halloween", Theme: "spooky", CreatedAt: 1, UpdatedAt: 2,
		EN: PackWords{Words: []string{"mask", "pumpkin"}, Twins: [][2]string{{"bat", "owl"}}},
		KA: PackWords{Words: []string{"ნიღაბი"}}}
}

func TestEventPacksPersist(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.EventPacks()) != 0 {
		t.Fatal("fresh store has packs")
	}
	if err := s.SaveEventPacks([]EventPack{testPack("halloween"), testPack("winter")}); err != nil {
		t.Fatal(err)
	}
	got := s.EventPacks()
	got[0].EN.Words[0] = "changed" // a copy
	s2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ps := s2.EventPacks()
	if len(ps) != 2 || ps[0].ID != "halloween" || ps[0].EN.Words[0] != "mask" || ps[0].EN.Twins[0] != [2]string{"bat", "owl"} ||
		ps[1].KA.Words[0] != "ნიღაბი" || ps[0].KA.Twins == nil {
		t.Fatalf("reloaded %+v", ps)
	}
	if st, err := os.Stat(filepath.Join(dir, packsFile)); err != nil || st.Mode().Perm() != filePerm {
		t.Fatalf("file %v %v", st, err)
	}
	// refusals leave the file alone
	bad := testPack("halloween")
	if err := s2.SaveEventPacks([]EventPack{bad, bad}); err == nil {
		t.Fatal("duplicate ids saved")
	}
	for _, mut := range []func(p *EventPack){
		func(p *EventPack) { p.ID = "Bad ID" },
		func(p *EventPack) { p.Name = "" },
		func(p *EventPack) { p.Name = strings.Repeat("n", MaxPackNameRunes+1) },
		func(p *EventPack) { p.Theme = strings.Repeat("t", MaxPackThemeRunes+1) },
		func(p *EventPack) { p.EN.Words = append(p.EN.Words, "Mask") },
		func(p *EventPack) { p.EN.Words = append(p.EN.Words, " x") },
		func(p *EventPack) { p.EN.Words = append(p.EN.Words, strings.Repeat("w", MaxPackWordRunes+1)) },
		func(p *EventPack) { p.EN.Twins = append(p.EN.Twins, [2]string{"a", "A"}) },
		func(p *EventPack) { p.EN.Words, p.KA.Words = nil, nil },
	} {
		p := testPack("x")
		mut(&p)
		if ValidateEventPack(p) == nil {
			t.Errorf("invalid pack accepted: %+v", p)
		}
	}
	if len(s2.EventPacks()) != 2 {
		t.Fatal("refused save changed the packs")
	}
}

func TestEventPacksCorruptIgnored(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, packsFile), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("corrupt packs.json must not fail Open: %v", err)
	}
	if len(s.EventPacks()) != 0 {
		t.Fatal("packs from a corrupt file")
	}
	// one invalid pack in a readable file: only that pack is skipped
	raw := `[{"id":"ok","name":"OK","en":{"words":["cat"]}},{"id":"BAD","name":"x","en":{"words":["cat"]}},{"id":"ok","name":"dup","en":{"words":["dog"]}}]`
	if err := os.WriteFile(filepath.Join(dir, packsFile), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if ps := s.EventPacks(); len(ps) != 1 || ps[0].ID != "ok" || ps[0].Name != "OK" {
		t.Fatalf("packs %+v", ps)
	}
}

func TestAIFeaturesDefaultsForOldConfig(t *testing.T) {
	dir := t.TempDir()
	// a config.json from before the helpers/translate switches existed
	if err := os.WriteFile(filepath.Join(dir, configFile), []byte(`{"creationOpen":true,"aiEnabled":true,"aiFeatures":{"clues":false,"scenes":true,"judge":true,"recap":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	f := s.Config().AIFeatures
	if f.Clues || !f.Helpers || !f.Translate {
		t.Fatalf("features %+v", f)
	}
}
