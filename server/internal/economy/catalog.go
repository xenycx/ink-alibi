package economy

import (
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
)

// Slots a profile can equip one item in.
const (
	SlotPaper    = "paper"    // canvas paper behind the strokes
	SlotPen      = "pen"      // pen tip shown at the head of a live stroke
	SlotPalette  = "palette"  // extra 8-colour block in the toolbar
	SlotFrame    = "frame"    // border around the player's board tile
	SlotFX       = "fx"       // elimination effect on the verdict screen
	SlotStickers = "stickers" // reaction sticker pack (voting phase)
	SlotBadge    = "badge"    // level badge next to the name (earned, never sold)
	SlotTheme    = "theme"    // room theme the player applies while hosting
	SlotDeck     = "deckslot" // extra saved word-deck slot (owned, not equipped)
)

// Slots lists the equippable slots in display order.
var Slots = []string{SlotPaper, SlotPen, SlotPalette, SlotFrame, SlotFX, SlotStickers, SlotBadge, SlotTheme}

// Currencies.
const (
	Ink = "ink"
	Nib = "nib"
)

// Item is one catalog entry. The client renders items by id; the server
// owns prices, slots and ownership.
type Item struct {
	ID       string   `json:"id"`
	Slot     string   `json:"slot"`
	Price    int      `json:"price"`              // 0 with Free or Earned
	Currency string   `json:"currency,omitempty"` // ink | nib
	Rarity   string   `json:"rarity"`             // common | rare | epic | legendary
	Free     bool     `json:"free,omitempty"`     // everyone owns it
	Earned   bool     `json:"earned,omitempty"`   // only granted (level badges)
	Level    int      `json:"level,omitempty"`    // badge: level that grants it
	Block    int      `json:"block,omitempty"`    // palette: colour block 1..PaletteBlocks
	Stickers []string `json:"stickers,omitempty"` // sticker pack: its sticker ids
	Requires string   `json:"requires,omitempty"` // must own this item first
	// Custom items (made by the admin, custom.go): display name, artwork URL,
	// and Hidden = retired from the shop (owners keep and can equip it).
	Name   string `json:"name,omitempty"`
	Image  string `json:"image,omitempty"`
	Custom bool   `json:"custom,omitempty"`
	Hidden bool   `json:"hidden,omitempty"`
}

// Palette colour indices: 0..15 are the base palette; block b (1..PaletteBlocks)
// owns indices 16+8(b-1) … 16+8b-1. Kept in sync with proto.NumColors.
const (
	BaseColors    = 16
	BlockSize     = 8
	PaletteBlocks = 8
)

// PaletteBlockOf returns the block of colour index c (0 = base palette).
func PaletteBlockOf(c int) int {
	if c < BaseColors {
		return 0
	}
	return (c-BaseColors)/BlockSize + 1
}

// BasicStickers is the free sticker pack.
var BasicStickers = []string{"sus", "chef", "huh", "sweat"}

// Catalog is every item, in display order. Ids are stable forever: they are
// stored in inventories.
var Catalog = buildCatalog()

// catalogSnap is the live catalog: the built-in items plus the admin's custom
// items (custom.go), swapped atomically when custom items change.
type catalogSnap struct {
	items []Item
	byID  map[string]*Item
}

var live atomic.Pointer[catalogSnap]

// The inputs of the live catalog besides Catalog, guarded by liveMu.
var (
	liveMu        sync.Mutex
	liveCustom    []Item
	liveOverrides map[string]Override
)

func init() { setCustomItems(nil) }

// setCustomItems publishes Catalog (with overrides) + custom as the live catalog.
func setCustomItems(custom []Item) {
	liveMu.Lock()
	defer liveMu.Unlock()
	liveCustom = custom
	publishLocked()
}

// setOverrides replaces the admin's overrides of built-in items.
func setOverrides(o map[string]Override) {
	liveMu.Lock()
	defer liveMu.Unlock()
	liveOverrides = o
	publishLocked()
}

func publishLocked() {
	items := make([]Item, 0, len(Catalog)+len(liveCustom))
	for _, it := range Catalog {
		if o, ok := liveOverrides[it.ID]; ok && it.overridable() {
			it.Price, it.Currency, it.Rarity, it.Hidden = o.Price, o.Currency, o.Rarity, o.Hidden
		}
		items = append(items, it)
	}
	items = append(items, liveCustom...)
	m := make(map[string]*Item, len(items))
	for i := range items {
		it := &items[i]
		if m[it.ID] != nil {
			panic("economy: duplicate catalog id " + it.ID)
		}
		m[it.ID] = it
	}
	live.Store(&catalogSnap{items: items, byID: m})
}

// Items returns every item (built-in and custom), in display order. The slice
// must not be modified.
func Items() []Item { return live.Load().items }

// ItemByID returns the item or nil.
func ItemByID(id string) *Item { return live.Load().byID[id] }

// Defaults are the free item equipped in each slot when nothing else is.
var Defaults = map[string]string{
	SlotPaper:    "paper.plain",
	SlotPen:      "pen.pencil",
	SlotPalette:  "palette.classic",
	SlotFrame:    "frame.none",
	SlotFX:       "fx.fade",
	SlotStickers: "stickers.basic",
	SlotBadge:    "badge.none",
	SlotTheme:    "theme.studio",
}

func buildCatalog() []Item {
	ink := func(id, slot string, price int, rarity string) Item {
		return Item{ID: id, Slot: slot, Price: price, Currency: Ink, Rarity: rarity}
	}
	nib := func(id, slot string, price int, rarity string) Item {
		return Item{ID: id, Slot: slot, Price: price, Currency: Nib, Rarity: rarity}
	}
	free := func(id, slot string) Item { return Item{ID: id, Slot: slot, Free: true, Rarity: "common"} }
	// Palette colours live in the web client (canvas/palette.ts PALETTE_BLOCKS);
	// the server only needs the block a palette owns.
	pal := func(it Item, block int) Item {
		it.Block = block
		return it
	}
	stick := func(it Item, ids ...string) Item {
		it.Stickers = ids
		return it
	}

	items := []Item{
		// Paper
		free("paper.plain", SlotPaper),
		ink("paper.dots", SlotPaper, 250, "common"),
		ink("paper.grid", SlotPaper, 300, "common"),
		ink("paper.sticky", SlotPaper, 300, "common"),
		ink("paper.kraft", SlotPaper, 350, "common"),
		ink("paper.blueprint", SlotPaper, 400, "rare"),
		ink("paper.parchment", SlotPaper, 400, "rare"),
		ink("paper.coffee", SlotPaper, 500, "rare"),
		ink("paper.chalk", SlotPaper, 600, "epic"),
		nib("paper.gold", SlotPaper, 3, "legendary"),

		// Pen tips
		free("pen.pencil", SlotPen),
		ink("pen.brush", SlotPen, 300, "common"),
		ink("pen.fountain", SlotPen, 300, "common"),
		ink("pen.pixel", SlotPen, 350, "rare"),
		ink("pen.spray", SlotPen, 400, "rare"),
		ink("pen.quill", SlotPen, 450, "rare"),
		nib("pen.wand", SlotPen, 2, "legendary"),

		// Palettes (8 colours each, drawn after the 16 base colours)
		free("palette.classic", SlotPalette),
		pal(ink("palette.neon", SlotPalette, 500, "rare"), 1),
		pal(ink("palette.pastel", SlotPalette, 500, "rare"), 2),
		pal(ink("palette.gameboy", SlotPalette, 400, "common"), 3),
		pal(ink("palette.oil", SlotPalette, 500, "rare"), 4),
		pal(ink("palette.sunset", SlotPalette, 450, "common"), 5),
		pal(nib("palette.gilded", SlotPalette, 2, "epic"), 6),

		// Frames
		free("frame.none", SlotFrame),
		ink("frame.doodle", SlotFrame, 300, "common"),
		ink("frame.wood", SlotFrame, 300, "common"),
		ink("frame.stitch", SlotFrame, 350, "common"),
		ink("frame.tape", SlotFrame, 400, "rare"),
		ink("frame.film", SlotFrame, 400, "rare"),
		nib("frame.baroque", SlotFrame, 3, "epic"),
		nib("frame.flame", SlotFrame, 4, "legendary"),

		// Elimination effects
		free("fx.fade", SlotFX),
		ink("fx.crumple", SlotFX, 500, "rare"),
		ink("fx.stamp", SlotFX, 500, "rare"),
		ink("fx.shredder", SlotFX, 600, "epic"),
		ink("fx.burn", SlotFX, 600, "epic"),
		nib("fx.ufo", SlotFX, 3, "legendary"),

		// Sticker packs
		stick(free("stickers.basic", SlotStickers), BasicStickers...),
		stick(ink("stickers.critic", SlotStickers, 400, "common"), "masterpiece", "abstract", "fridge", "redraw"),
		stick(ink("stickers.drama", SlotStickers, 500, "rare"), "gasp", "detective", "popcorn", "liar"),
		stick(nib("stickers.royal", SlotStickers, 2, "epic"), "crown", "gavel", "trophy", "mic"),

		// Room themes (applied by the host)
		free("theme.studio", SlotTheme),
		nib("theme.noir", SlotTheme, 4, "epic"),
		nib("theme.carnival", SlotTheme, 4, "epic"),
		nib("theme.botanical", SlotTheme, 4, "epic"),
		nib("theme.space", SlotTheme, 5, "legendary"),

		// Badges
		free("badge.none", SlotBadge),
	}
	for lvl := 5; lvl <= MaxLevel; lvl += 5 {
		rarity := "common"
		switch {
		case lvl >= 75:
			rarity = "legendary"
		case lvl >= 40:
			rarity = "epic"
		case lvl >= 20:
			rarity = "rare"
		}
		items = append(items, Item{ID: badgeID(lvl), Slot: SlotBadge, Earned: true, Level: lvl, Rarity: rarity})
	}
	// Word-deck slots: everyone has 1; each extra slot needs the previous one.
	for n := 2; n <= MaxDeckSlots; n++ {
		it := nib(fmt.Sprintf("deckslot.%d", n), SlotDeck, n-1, "rare")
		if n > 2 {
			it.Requires = fmt.Sprintf("deckslot.%d", n-1)
		}
		items = append(items, it)
	}
	return items
}

func badgeID(level int) string { return fmt.Sprintf("badge.lv%d", level) }

// MaxDeckSlots is the most saved word decks a profile can have.
const MaxDeckSlots = 5

// buyable reports whether it can be bought in the shop.
func (it *Item) buyable() bool { return !it.Free && !it.Earned && !it.Hidden && it.Price > 0 }

// sketchbookPool are the items the Mystery Sketchbook can give: Ink cosmetics.
func sketchbookPool() []*Item {
	var out []*Item
	items := Items()
	for i := range items {
		it := &items[i]
		if it.buyable() && it.Currency == Ink && it.Slot != SlotDeck {
			out = append(out, it)
		}
	}
	return out
}

// stickerOwnedBy reports whether sticker id belongs to one of the given packs.
func stickerInPacks(sticker string, packs []string) bool {
	for _, p := range packs {
		if it := ItemByID(p); it != nil && slices.Contains(it.Stickers, sticker) {
			return true
		}
	}
	return false
}

// StickerKnown reports whether id is a sticker of any pack.
func StickerKnown(id string) bool {
	items := Items()
	for i := range items {
		if slices.Contains(items[i].Stickers, id) {
			return true
		}
	}
	return false
}
