// Package ogcard builds the link-preview image for a room invite: the room
// card with the room code drawn in four letter tiles. The card and the tiles
// are pre-rendered PNGs; this only pastes them together, so it needs no font
// code. The image is the same for any well-formed code, whether or not the
// room exists, so it reveals nothing about live rooms.
package ogcard

import (
	"bytes"
	"embed"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"sync"
)

//go:embed assets/*.png
var assets embed.FS

// Alphabet is the room code alphabet (no I, O); it must match the hub's.
const Alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ"

// CodeLen is the room code length.
const CodeLen = 4

// Tile layout on the 1200x630 card: 130-px tiles, 20 px apart, centred under
// the "Room code" line. Each tile PNG has a 10x6 px margin for its shadow.
const (
	tileW, tileGap = 130, 20
	tileY          = 360
	centreX        = 430
	marginX        = 10
	marginY        = 6
	cacheMax       = 256
)

// Cards renders and caches room cards.
type Cards struct {
	base  *image.RGBA
	tiles map[byte]image.Image
	sem   chan struct{} // bounds concurrent encodes (CPU)

	mu    sync.Mutex
	cache map[string][]byte
	order []string
}

// New decodes the embedded images.
func New() (*Cards, error) {
	b, err := decode("assets/room.png")
	if err != nil {
		return nil, err
	}
	base := image.NewRGBA(b.Bounds())
	draw.Draw(base, base.Bounds(), b, image.Point{}, draw.Src)
	c := &Cards{base: base, tiles: map[byte]image.Image{}, sem: make(chan struct{}, 2), cache: map[string][]byte{}}
	for i := 0; i < len(Alphabet); i++ {
		t, err := decode("assets/" + string(Alphabet[i]) + ".png")
		if err != nil {
			return nil, err
		}
		c.tiles[Alphabet[i]] = t
	}
	return c, nil
}

func decode(name string) (image.Image, error) {
	f, err := assets.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		return nil, fmt.Errorf("ogcard %s: %w", name, err)
	}
	return img, nil
}

// Valid reports whether code is a well-formed room code (upper case).
func Valid(code string) bool {
	if len(code) != CodeLen {
		return false
	}
	for i := 0; i < len(code); i++ {
		if !bytes.ContainsRune([]byte(Alphabet), rune(code[i])) {
			return false
		}
	}
	return true
}

// PNG returns the card for code, which must be Valid.
func (c *Cards) PNG(code string) ([]byte, error) {
	if !Valid(code) {
		return nil, fmt.Errorf("ogcard: bad code")
	}
	c.mu.Lock()
	if b, ok := c.cache[code]; ok {
		c.mu.Unlock()
		return b, nil
	}
	c.mu.Unlock()

	c.sem <- struct{}{}
	defer func() { <-c.sem }()

	img := image.NewRGBA(c.base.Bounds())
	copy(img.Pix, c.base.Pix)
	x := centreX - (CodeLen*tileW+(CodeLen-1)*tileGap)/2
	for i := 0; i < CodeLen; i++ {
		t := c.tiles[code[i]]
		at := image.Pt(x-marginX, tileY-marginY)
		draw.Draw(img, t.Bounds().Add(at), t, image.Point{}, draw.Over)
		x += tileW + tileGap
	}
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, img); err != nil {
		return nil, err
	}
	out := buf.Bytes()

	c.mu.Lock()
	if _, ok := c.cache[code]; !ok {
		if len(c.order) >= cacheMax {
			delete(c.cache, c.order[0])
			c.order = c.order[1:]
		}
		c.cache[code] = out
		c.order = append(c.order, code)
	}
	c.mu.Unlock()
	return out, nil
}

// CacheLen is the number of cached cards (for tests).
func (c *Cards) CacheLen() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.cache)
}
