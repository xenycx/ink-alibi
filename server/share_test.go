package main

import (
	"bytes"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"inkalibi/internal/ogcard"
)

const testIndex = `<head><meta property="og:title" content="Ink Alibi" />
<meta property="og:description" content="Everyone draws the word." />
<meta property="og:image" content="/og.png" />
<meta name="twitter:image" content="/og.png" /></head>`

func shareServer(t *testing.T, publicURL string) *httptest.Server {
	t.Helper()
	static, err := newStatic(fstest.MapFS{
		"dist/index.html": {Data: []byte(testIndex)},
		"dist/og.png":     {Data: []byte("png")},
	}, "dist")
	if err != nil {
		t.Fatal(err)
	}
	cards, err := ogcard.New()
	if err != nil {
		t.Fatal(err)
	}
	static.share = &shareMeta{publicURL: publicURL, cards: cards}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /og/{file}", static.share.serveCard)
	mux.Handle("/", static)
	srv := httptest.NewServer(securityHeaders(mux, false))
	t.Cleanup(srv.Close)
	return srv
}

func getPage(t *testing.T, url, host string) (int, http.Header, []byte) {
	t.Helper()
	req, _ := http.NewRequest("GET", url, nil)
	if host != "" {
		req.Host = host
	}
	req.Header.Set("Accept-Encoding", "br, gzip")
	res, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, res.Header, b
}

func TestShareTagsGeneric(t *testing.T) {
	srv := shareServer(t, "")
	_, _, b := getPage(t, srv.URL+"/", "inkalibi.example.com")
	s := string(b)
	if strings.Count(s, `content="https://inkalibi.example.com/og.png"`) != 2 {
		t.Fatalf("image tags not absolute:\n%s", s)
	}
	if !strings.Contains(s, `og:title" content="Ink Alibi"`) {
		t.Fatalf("title changed:\n%s", s)
	}
}

func TestShareTagsRoomInvite(t *testing.T) {
	srv := shareServer(t, "https://play.example.com/")
	for _, q := range []string{"?room=ABCD", "?room=abcd", "?room=%20AbCd%20"} {
		_, _, b := getPage(t, srv.URL+"/"+q, "")
		s := string(b)
		if strings.Count(s, `content="https://play.example.com/og/ABCD.png"`) != 2 ||
			!strings.Contains(s, `og:title" content="Join room ABCD · Ink Alibi"`) ||
			!strings.Contains(s, `join room ABCD and draw`) {
			t.Fatalf("%s: room tags missing:\n%s", q, s)
		}
	}
}

func TestShareTagsRejectBadInput(t *testing.T) {
	srv := shareServer(t, "")
	// Malformed codes (I/O are not in the alphabet, markup, wrong length) get the generic card.
	for _, q := range []string{"?room=ABCI", "?room=ABC", "?room=ABCDE", `?room=%22%3E%3Cscript%3E`} {
		_, _, b := getPage(t, srv.URL+"/"+q, "inkalibi.example.com")
		s := string(b)
		if strings.Contains(s, "/og/") || strings.Contains(s, "Join room") || strings.Contains(s, "<script") {
			t.Fatalf("%s: bad code used:\n%s", q, s)
		}
	}
	// A hostile Host header never lands in the page.
	_, _, b := getPage(t, srv.URL+"/", `evil.com"><script>`)
	if strings.Contains(string(b), "evil") || !strings.Contains(string(b), `content="/og.png"`) {
		t.Fatalf("host injected:\n%s", b)
	}
}

func TestShareCardImage(t *testing.T) {
	srv := shareServer(t, "")
	code, hd, b := getPage(t, srv.URL+"/og/abcd.png", "")
	if code != 200 || hd.Get("Content-Type") != "image/png" || hd.Get("Cross-Origin-Resource-Policy") != "cross-origin" {
		t.Fatalf("card: %d %v", code, hd)
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil || img.Bounds().Dx() != 1200 || img.Bounds().Dy() != 630 {
		t.Fatalf("card image: %v %v", err, img)
	}
	for _, p := range []string{"/og/ABCI.png", "/og/ABCD.jpg", "/og/ABC.png", "/og/ABCDE.png"} {
		if code, _, _ := getPage(t, srv.URL+p, ""); code != 404 {
			t.Fatalf("%s: %d", p, code)
		}
	}
}

func TestShareCardCacheBounded(t *testing.T) {
	c, err := ogcard.New()
	if err != nil {
		t.Fatal(err)
	}
	a := ogcard.Alphabet
	n := 0
	for i := 0; i < len(a) && n < 300; i++ {
		for j := 0; j < len(a) && n < 300; j++ {
			if _, err := c.PNG("AB" + string(a[i]) + string(a[j])); err != nil {
				t.Fatal(err)
			}
			n++
		}
	}
	if got := c.CacheLen(); got > 256 {
		t.Fatalf("cache grew to %d", got)
	}
}
