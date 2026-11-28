package main

import (
	"html"
	"net/http"
	"regexp"
	"strings"

	"inkalibi/internal/ogcard"
)

// shareMeta fills in the link-preview tags (Discord, WhatsApp, …) of the page.
// Every page points at the share card /og.png; an invite link (/?room=ABCD)
// gets its own title and a card with the room code (/og/ABCD.png). The card
// is the same whether or not the room exists, so previews leak nothing.
type shareMeta struct {
	dev       bool
	publicURL string // PUBLIC_URL without a trailing slash, or ""
	cards     *ogcard.Cards
}

var (
	hostRe   = regexp.MustCompile(`^[A-Za-z0-9.-]{1,253}(:[0-9]{1,5})?$`)
	ogDescRe = regexp.MustCompile(`property="og:description" content="[^"]*"`)
)

// base is the absolute origin for image URLs ("" when the Host is odd; the
// URL then stays relative, which crawlers may ignore but nothing breaks).
func (m *shareMeta) base(r *http.Request) string {
	if u := strings.TrimRight(m.publicURL, "/"); u != "" {
		return u
	}
	if !hostRe.MatchString(r.Host) {
		return ""
	}
	if m.dev {
		return "http://" + r.Host
	}
	return "https://" + r.Host
}

// roomParam returns the well-formed room code of an invite link, or "".
func roomParam(r *http.Request) string {
	c := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("room")))
	if !ogcard.Valid(c) {
		return ""
	}
	return c
}

// index rewrites the page's share tags for this request.
func (m *shareMeta) index(raw []byte, r *http.Request) []byte {
	code := ""
	if m.cards != nil {
		code = roomParam(r)
	}
	img := "/og.png"
	if code != "" {
		img = "/og/" + code + ".png"
	}
	s := strings.ReplaceAll(string(raw), `content="/og.png"`, `content="`+html.EscapeString(m.base(r)+img)+`"`)
	if code != "" { // code is A–Z only (checked), safe in HTML
		s = strings.Replace(s, `property="og:title" content="Ink Alibi"`,
			`property="og:title" content="Join room `+code+` · Ink Alibi"`, 1)
		s = ogDescRe.ReplaceAllLiteralString(s,
			`property="og:description" content="You're invited to a game of Ink Alibi. Tap to join room `+code+` and draw with us."`)
	}
	return []byte(s)
}

// serveCard serves GET /og/{file}: the share card of room code ABCD for
// file "ABCD.png" (any case).
func (m *shareMeta) serveCard(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("file")
	code, ok := strings.CutSuffix(strings.ToUpper(name), ".PNG")
	if !ok || m.cards == nil || !ogcard.Valid(code) {
		http.NotFound(w, r)
		return
	}
	b, err := m.cards.PNG(code)
	if err != nil {
		http.Error(w, "card unavailable", http.StatusInternalServerError)
		return
	}
	hd := w.Header()
	hd.Set("Content-Type", "image/png")
	hd.Set("Cache-Control", "public, max-age=86400")
	hd.Set("Cross-Origin-Resource-Policy", "cross-origin")
	_, _ = w.Write(b)
}
