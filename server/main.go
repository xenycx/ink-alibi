// Command inkalibi serves the Ink Alibi game: static web client, WebSocket
// game server (/ws), admin API (/admin/api/) and health check (/healthz).
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"inkalibi/internal/admin"
	"inkalibi/internal/ai"
	"inkalibi/internal/economy"
	"inkalibi/internal/hub"
	"inkalibi/internal/look"
	"inkalibi/internal/ogcard"
	"inkalibi/internal/prompts"
	"inkalibi/internal/store"
	"inkalibi/webdist"
)

const (
	shutdownTimeout = 5 * time.Second
	csp             = "default-src 'self'; connect-src 'self'; img-src 'self' data: blob: https://cdn.discordapp.com; media-src 'self'; style-src 'self'; font-src 'self'; script-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"
)

// version is set at build time (-ldflags "-X main.version=…").
var version = "dev"

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: logLevel(os.Getenv("LOG_LEVEL"))}))
	slog.SetDefault(logger)
	logger.Info("starting Ink Alibi", "version", version)
	if err := run(logger); err != nil {
		logger.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func logLevel(s string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	}
	return slog.LevelInfo
}

func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envInt(log *slog.Logger, key string, def int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		log.Warn("ignoring invalid integer env", "key", key, "value", v)
		return def
	}
	return n
}

func run(log *slog.Logger) error {
	dev := os.Getenv("DEV") == "1"
	port := envOr("PORT", "8080")

	// The runtime applies GOMEMLIMIT itself; report the effective limit.
	if v := os.Getenv("GOMEMLIMIT"); v != "" {
		log.Info("memory limit", "GOMEMLIMIT", v, "bytes", debug.SetMemoryLimit(-1))
	}

	st, err := store.Open(envOr("DATA_DIR", "/data"))
	if err != nil {
		return err
	}
	log.Info("data directory", "dir", st.Dir())

	gen := ai.New(os.Getenv("DEEPSEEK_API_KEY"),
		envOr("DEEPSEEK_MODEL", "deepseek-chat"),
		envOr("DEEPSEEK_BASE_URL", "https://api.deepseek.com"),
		&http.Client{Timeout: 30 * time.Second})

	// Admin auth: ADMIN_TOKEN if set; else the password from first-run setup
	// (secrets.json); else the one-time setup code in admin-token.txt. Also applies
	// the AI key/model stored by setup when DEEPSEEK_API_KEY / DEEPSEEK_MODEL are unset.
	// Only file paths are ever logged.
	adminOpts := admin.OptionsFromEnv(dev)
	adminOpts.Logger = log
	au, err := admin.Bootstrap(st, gen, adminOpts)
	if err != nil {
		return err
	}
	log.Info("AI prompts", "available", gen.Available())

	// Custom sound packs live in $DATA_DIR/sounds.
	packs, err := look.OpenPacks(filepath.Join(st.Dir(), "sounds"))
	if err != nil {
		return err
	}

	// Player economy: $DATA_DIR/economy.db.
	economy.CleanupBackups(st.Dir())
	econ, err := economy.Open(st.Dir(), log)
	if err != nil {
		return err
	}
	defer econ.Close()
	econ.DiscordStored = func() economy.DiscordConfig {
		sec := st.Secrets()
		return economy.DiscordConfig{ClientID: sec.DiscordClientID, ClientSecret: sec.DiscordClientSecret}
	}

	lib, err := prompts.Load()
	if err != nil {
		return err
	}

	var origins []string
	for _, o := range strings.Split(os.Getenv("ALLOWED_ORIGINS"), ",") {
		if o = strings.TrimSpace(o); o != "" {
			origins = append(origins, o)
		}
	}

	h := hub.New(hub.Config{
		Lib:            lib,
		AI:             gen,
		Store:          st,
		Auth:           au,
		Sounds:         packs,
		Economy:        econ,
		AllowedOrigins: origins,
		SelfURL:        "ws://127.0.0.1:" + port + "/ws",
		Dev:            dev,
		Logger:         log,
		MaxRooms:       envInt(log, "MAX_ROOMS", hub.DefaultMaxRooms),
		MaxConns:       envInt(log, "MAX_CONNS", hub.DefaultMaxConns),
		AIMaxPerHour:   envInt(log, "AI_MAX_PER_HOUR", hub.DefaultAIMaxPerHour),
		MaxConnsPerIP:  envInt(log, "MAX_CONNS_PER_IP", hub.DefaultMaxConnsPerIP),
		MaxRoomsPerIP:  envInt(log, "MAX_ROOMS_PER_IP", hub.DefaultMaxRoomsPerIP),
	})

	econ.Settings = func() economy.Settings {
		e := h.EconomySettings()
		return economy.Settings{Enabled: e.Enabled, Multiplier: e.Multiplier, DailyCap: e.DailyCap}
	}
	econ.OnLookChange = h.ProfileLookChanged
	adminOpts.Economy = econ

	static, err := newStatic(webdist.FS, "dist")
	if err != nil {
		return err
	}
	if !static.has("index.html") {
		log.Warn("web client not built: dist/index.html missing")
	}
	cards, err := ogcard.New()
	if err != nil {
		return err
	}
	static.share = &shareMeta{dev: dev, publicURL: strings.TrimRight(strings.TrimSpace(os.Getenv("PUBLIC_URL")), "/"), cards: cards}

	mux := newMux(h, admin.NewWithOptions(h, au, st, gen, adminOpts), packs, static,
		econ.Handler(economy.HTTPOptions{Dev: dev, Logger: log}))
	mux.HandleFunc("GET /og/{file}", static.share.serveCard)

	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           securityHeaders(mux, !dev),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second, // websockets set their own deadlines after the upgrade
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", srv.Addr, "dev", dev)
		errCh <- srv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
	}
	stop()
	log.Info("shutting down")

	sctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	var wg sync.WaitGroup
	wg.Go(func() {
		if err := srv.Shutdown(sctx); err != nil {
			log.Warn("http shutdown", "err", err)
		}
	})
	wg.Go(func() {
		if err := h.Shutdown(sctx); err != nil {
			log.Warn("hub shutdown", "err", err)
		}
	})
	wg.Wait()
	log.Info("bye")
	return nil
}

// newMux wires the HTTP routes.
func newMux(h *hub.Hub, adminAPI http.Handler, packs *look.Packs, static, econAPI http.Handler) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("/ws", h.ServeWS)
	// Public client look: avatar style, animation, active sound pack.
	mux.HandleFunc("GET /api/look", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_ = json.NewEncoder(w).Encode(h.LookView())
	})
	if econAPI != nil {
		mux.Handle("/api/", econAPI) // economy: profiles, shop, locker, Discord
	} else {
		mux.Handle("/api/", http.NotFoundHandler())
	}
	if packs != nil {
		mux.Handle("/sounds/", packs)
	} else {
		mux.Handle("/sounds/", http.NotFoundHandler())
	}
	mux.Handle("/admin/api/", adminAPI)
	mux.Handle("/", static)
	return mux
}

// securityHeaders adds the security headers to every response; HSTS is off
// in DEV (plain-HTTP localhost).
func securityHeaders(next http.Handler, hsts bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hd := w.Header()
		hd.Set("Content-Security-Policy", csp)
		hd.Set("X-Content-Type-Options", "nosniff")
		hd.Set("Referrer-Policy", "no-referrer")
		hd.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		hd.Set("Cross-Origin-Opener-Policy", "same-origin")
		hd.Set("Cross-Origin-Resource-Policy", "same-origin")
		if hsts {
			hd.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}

// staticFile is one embedded file with its pre-compressed variants.
type staticFile struct {
	name  string
	ctype string
	etag  string
	raw   []byte
	br    []byte
	gz    []byte
}

// staticHandler serves the embedded Vite build from memory.
type staticHandler struct {
	files   map[string]*staticFile
	modTime time.Time
	share   *shareMeta // nil: index.html is served as built
}

var extraTypes = map[string]string{
	".js":          "text/javascript; charset=utf-8",
	".mjs":         "text/javascript; charset=utf-8",
	".css":         "text/css; charset=utf-8",
	".html":        "text/html; charset=utf-8",
	".svg":         "image/svg+xml",
	".json":        "application/json",
	".map":         "application/json",
	".webmanifest": "application/manifest+json",
	".woff2":       "font/woff2",
	".woff":        "font/woff",
	".txt":         "text/plain; charset=utf-8",
	".wasm":        "application/wasm",
	".ico":         "image/x-icon",
	".png":         "image/png",
	".webp":        "image/webp",
	".mp3":         "audio/mpeg", // builtin sound pack (web/src/audio/sfx)
}

func contentType(name string) string {
	ext := strings.ToLower(path.Ext(name))
	if t, ok := extraTypes[ext]; ok {
		return t
	}
	if t := mime.TypeByExtension(ext); t != "" {
		return t
	}
	return "application/octet-stream"
}

func newStatic(fsys fs.FS, root string) (*staticHandler, error) {
	sub, err := fs.Sub(fsys, root)
	if err != nil {
		return nil, err
	}
	all := make(map[string][]byte)
	err = fs.WalkDir(sub, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(sub, p)
		if err != nil {
			return err
		}
		all[p] = b
		return nil
	})
	if err != nil {
		return nil, err
	}
	s := &staticHandler{files: make(map[string]*staticFile), modTime: time.Now()}
	for p, b := range all {
		if strings.HasSuffix(p, ".br") || strings.HasSuffix(p, ".gz") || path.Base(p) == ".keep" {
			continue
		}
		sum := sha256.Sum256(b)
		s.files[p] = &staticFile{
			name:  p,
			ctype: contentType(p),
			etag:  hex.EncodeToString(sum[:8]),
			raw:   b,
			br:    all[p+".br"],
			gz:    all[p+".gz"],
		}
	}
	return s, nil
}

func (s *staticHandler) has(name string) bool { return s.files[name] != nil }

// acceptsEncoding reports whether the Accept-Encoding header allows enc (q > 0).
func acceptsEncoding(header, enc string) bool {
	for _, part := range strings.Split(header, ",") {
		fields := strings.Split(part, ";")
		if !strings.EqualFold(strings.TrimSpace(fields[0]), enc) {
			continue
		}
		for _, f := range fields[1:] {
			f = strings.TrimSpace(f)
			if q, ok := strings.CutPrefix(f, "q="); ok {
				if v, err := strconv.ParseFloat(q, 64); err == nil && v <= 0 {
					return false
				}
			}
		}
		return true
	}
	return false
}

func (s *staticHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	clean := path.Clean("/" + r.URL.Path)
	name := strings.TrimPrefix(clean, "/")
	switch {
	case clean == "/admin":
		name = "admin.html"
	case clean == "/setup":
		name = "setup.html"
	case name == "":
		name = "index.html"
	}
	f := s.files[name]
	if f == nil {
		// Missing assets and file-like paths are real 404s; anything else is a
		// client-side route and gets the SPA shell.
		if strings.HasPrefix(clean, "/assets/") || path.Ext(name) != "" || clean == "/ws" || strings.HasPrefix(clean, "/admin/api") {
			http.NotFound(w, r)
			return
		}
		f = s.files["index.html"]
		if f == nil {
			http.NotFound(w, r)
			return
		}
	}

	hd := w.Header()
	hd.Set("Content-Type", f.ctype)
	hd.Add("Vary", "Accept-Encoding")
	switch {
	case strings.HasPrefix(f.name, "assets/"):
		hd.Set("Cache-Control", "public, max-age=31536000, immutable")
	case strings.HasSuffix(f.name, ".html"):
		hd.Set("Cache-Control", "no-cache")
	default:
		hd.Set("Cache-Control", "public, max-age=3600")
	}

	if f.name == "og.png" {
		hd.Set("Cross-Origin-Resource-Policy", "cross-origin") // link-preview crawlers
	}
	if f.name == "index.html" && s.share != nil {
		// Share tags differ per host and invite code: serve uncompressed (2 KB).
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(s.share.index(f.raw, r)))
		return
	}

	body, etag := f.raw, f.etag
	ae := r.Header.Get("Accept-Encoding")
	switch {
	case f.br != nil && acceptsEncoding(ae, "br"):
		body, etag = f.br, f.etag+"-br"
		hd.Set("Content-Encoding", "br")
	case f.gz != nil && acceptsEncoding(ae, "gzip"):
		body, etag = f.gz, f.etag+"-gz"
		hd.Set("Content-Encoding", "gzip")
	}
	hd.Set("ETag", `"`+etag+`"`)
	// ServeContent handles If-None-Match / Range / HEAD.
	http.ServeContent(w, r, "", s.modTime, bytes.NewReader(body))
}
