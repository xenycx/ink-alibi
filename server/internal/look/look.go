// Package look holds the admin-controlled client presentation: avatar style, animation level and sound packs. It validates look
// settings and avatar seeds, builds the LookView sent to clients, and stores
// and serves custom sound packs.
package look

import (
	"slices"

	"inkalibi/internal/store"
)

// AvatarStyles are the bundled DiceBear style ids the server accepts, in
// display order. It mirrors AVATAR_STYLES in web/src/net/types.ts: this is
// the ONLY Go copy — change both together.
var AvatarStyles = []string{"thumbs", "lorelei", "notionists", "open-peeps", "pixel-art"}

// Animations are the allowed animation levels.
var Animations = []string{"off", "subtle", "lively"}

// SoundEvents mirrors SOUND_EVENTS in web/src/net/types.ts.
var SoundEvents = []string{"join", "leave", "start", "reveal", "tick", "drawEnd", "vote",
	"eliminated", "night", "turn", "chat", "win", "lose", "click"}

// Builtin is the reserved id of the synthesised (client-side) sound pack.
const Builtin = "builtin"

// MaxSeed is the maximum avatar seed length.
const MaxSeed = 32

// ValidSeed reports whether s is a valid avatar seed: 1–32 chars [A-Za-z0-9_-].
func ValidSeed(s string) bool {
	if len(s) == 0 || len(s) > MaxSeed {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// ValidStyle reports whether s is a bundled avatar style id.
func ValidStyle(s string) bool { return slices.Contains(AvatarStyles, s) }

// ValidAnimation reports whether s is an animation level.
func ValidAnimation(s string) bool { return slices.Contains(Animations, s) }

// ValidEvent reports whether s is a sound event.
func ValidEvent(s string) bool { return slices.Contains(SoundEvents, s) }

// SoundsView is LookView.sounds.
type SoundsView struct {
	Pack    string            `json:"pack"`
	Version int64             `json:"version"`
	Files   map[string]string `json:"files"` // event → URL; empty for builtin
}

// View is the LookView sent to clients (GET /api/look and the `look` message).
type View struct {
	AvatarStyle string     `json:"avatarStyle"`
	Animation   string     `json:"animation"`
	Sounds      SoundsView `json:"sounds"`
}

// PackInfo describes a stored sound pack (admin).
type PackInfo struct {
	ID    string            `json:"id"`
	Name  string            `json:"name"`
	Files []string          `json:"files"` // events that have a file, in SoundEvents order
	Bytes int64             `json:"bytes"`
	URLs  map[string]string `json:"urls"` // event → versioned URL (admin previews)
}

// Admin is GET /admin/api/look.
type Admin struct {
	Look         View       `json:"look"`
	AvatarStyles []string   `json:"avatarStyles"`
	Packs        []PackInfo `json:"packs"`
}

// Normalize replaces every invalid field of l with its default. A sound pack
// that does not exist (packs may be nil) becomes "builtin".
func Normalize(l store.Look, packs *Packs) store.Look {
	def := store.DefaultLook()
	if !ValidStyle(l.AvatarStyle) {
		l.AvatarStyle = def.AvatarStyle
	}
	if !ValidAnimation(l.Animation) {
		l.Animation = def.Animation
	}
	if l.SoundPack != Builtin && (packs == nil || !packs.Has(l.SoundPack)) {
		l.SoundPack = Builtin
	}
	return l
}

// BuildView returns the client LookView for l (packs may be nil).
func BuildView(l store.Look, packs *Packs) View {
	l = Normalize(l, packs)
	v := View{AvatarStyle: l.AvatarStyle, Animation: l.Animation,
		Sounds: SoundsView{Pack: l.SoundPack, Files: map[string]string{}}}
	if packs != nil {
		v.Sounds.Version, v.Sounds.Files = packs.urls(l.SoundPack)
	}
	return v
}

// BuildAdmin returns the admin view.
func BuildAdmin(l store.Look, packs *Packs) Admin {
	a := Admin{Look: BuildView(l, packs), AvatarStyles: slices.Clone(AvatarStyles), Packs: []PackInfo{}}
	if packs != nil {
		a.Packs = packs.List()
	}
	return a
}
