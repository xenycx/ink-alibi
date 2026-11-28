package economy

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"testing"
)

func pngBytes(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestCustomItems(t *testing.T) {
	s := newTestService(t)
	t.Cleanup(func() { setCustomItems(nil) })
	if _, err := s.CreateCustom(ctx, CustomInput{Slot: SlotFrame, Name: "x", Price: 100, Currency: Ink}, pngBytes(t)); !errors.Is(err, ErrBadCustom) {
		t.Fatalf("frame slot: %v", err)
	}
	it, err := s.CreateCustom(ctx, CustomInput{Slot: SlotPaper, Name: "  Sakura\tpaper ", Price: 300, Currency: Ink, Rarity: "rare", Prompt: "petals"}, pngBytes(t))
	if err != nil {
		t.Fatal(err)
	}
	if !validCustomID(it.ID) || it.Name != "Sakura paper" || it.Image != CustomImageURL(it.ID) {
		t.Fatalf("item %+v", it)
	}
	if ItemByID(it.ID) == nil || !ItemByID(it.ID).buyable() {
		t.Fatal("custom item not in the live catalog")
	}
	if b, err := s.CustomImage(it.ID[len(customPrefix):]); err != nil || len(b) == 0 {
		t.Fatalf("image: %v", err)
	}
	// buy + equip it
	id := newProfile(t, s)
	setWallet(t, s, id, 1000, 0)
	if _, err := s.Buy(ctx, id, it.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Equip(ctx, id, it.ID); err != nil {
		t.Fatal(err)
	}
	if l, _ := s.Look(ctx, id); l.Paper != it.ID {
		t.Fatalf("look paper %q", l.Paper)
	}
	// owned: can't delete, can retire
	if err := s.DeleteCustom(ctx, it.ID); err == nil {
		t.Fatal("deleted an owned item")
	}
	if _, err := s.UpdateCustom(ctx, it.ID, CustomInput{Name: "Sakura", Price: 300, Currency: Ink, Hidden: true}); err != nil {
		t.Fatal(err)
	}
	if ItemByID(it.ID).buyable() {
		t.Fatal("retired item still buyable")
	}
	// reopening keeps it
	if err := s.loadCustom(ctx); err != nil || ItemByID(it.ID) == nil {
		t.Fatal("reload lost the item")
	}
	other, err := s.CreateCustom(ctx, CustomInput{Slot: SlotBadge, Name: "Crown", Price: 2, Currency: Nib}, pngBytes(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteCustom(ctx, other.ID); err != nil || ItemByID(other.ID) != nil {
		t.Fatalf("delete unowned: %v", err)
	}
}

func TestDiscordPic(t *testing.T) {
	s := newTestService(t)
	a := newProfile(t, s)
	if o, _, err := s.linkDiscord(ctx, a, "123", "a_0f0f"); err != nil || o != DiscordLinked {
		t.Fatal(o, err)
	}
	l, _ := s.Look(ctx, a)
	if l.Pic != "https://cdn.discordapp.com/avatars/123/a_0f0f.png?size=128" {
		t.Fatalf("pic %q", l.Pic)
	}
	if err := s.SetUseDiscordPic(ctx, a, false); err != nil {
		t.Fatal(err)
	}
	if l, _ := s.Look(ctx, a); l.Pic != "" {
		t.Fatal("pic shown while turned off")
	}
	if m, _ := s.Me(ctx, a); m.Pic == "" || m.UsePic {
		t.Fatalf("me %+v", m)
	}
	if DiscordPicURL("1", "../evil") != "" || validAvatarHash("ZZ") {
		t.Fatal("bad hash accepted")
	}
}
