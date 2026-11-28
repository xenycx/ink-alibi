package game

import "testing"

func TestNormalizePlayerLimits(t *testing.T) {
	cases := []struct {
		name             string
		min, max         int
		wantMin, wantMax int
	}{
		{"omitted (old client)", 0, 0, 3, 12},
		{"min only omitted", 0, 20, 3, 20},
		{"max only omitted", 5, 0, 5, 12},
		{"max omitted below min", 15, 0, 15, 15},
		{"in range", 4, 10, 4, 10},
		{"below floor", 1, 2, 3, 3},
		{"negative", -5, -1, 3, 3},
		{"above ceiling", 31, 99, 30, 30},
		{"max below min raised", 10, 5, 10, 10},
		{"equal", 7, 7, 7, 7},
		{"full range", 3, 30, 3, 30},
	}
	for _, c := range cases {
		s := DefaultSettings("en")
		s.MinPlayers, s.MaxPlayers = c.min, c.max
		n, err := s.Normalize()
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if n.MinPlayers != c.wantMin || n.MaxPlayers != c.wantMax {
			t.Errorf("%s: got %d..%d, want %d..%d", c.name, n.MinPlayers, n.MaxPlayers, c.wantMin, c.wantMax)
		}
	}
	d := DefaultSettings("ka")
	if d.MinPlayers != 3 || d.MaxPlayers != 12 {
		t.Fatalf("defaults %d..%d", d.MinPlayers, d.MaxPlayers)
	}
	if n, _ := d.Normalize(); n.MinPlayers != 3 || n.MaxPlayers != 12 {
		t.Fatalf("normalized defaults %d..%d", n.MinPlayers, n.MaxPlayers)
	}
}
