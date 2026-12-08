package crashdash

import (
	"context"
	"database/sql"
	"encoding/json"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Server is the whole web app.
type Server struct {
	Cfg     *Config
	DB      *sql.DB
	Bus     *Bus
	Log     *slog.Logger
	Version string
	Updates *Updater

	limits        SessionLimits
	cookieName    string
	preCookieName string
	trusted       []*net.IPNet
	trustAll      bool

	loginIPLimiter   *RateLimiter
	ingestIPLimiter  *RateLimiter
	ingestAppLimiter *RateLimiter
	mappingLimiter   *RateLimiter

	mux *http.ServeMux
}

// NewServer wires routes. static is the public/ folder (embedded in the binary).
func NewServer(cfg *Config, db *sql.DB, log *slog.Logger, static fs.FS, version string) *Server {
	s := &Server{
		Cfg: cfg, DB: db, Bus: NewBus(), Log: log, Version: version,
		limits: SessionLimits{
			Idle:    time.Duration(cfg.SessionIdleMinutes) * time.Minute,
			Max:     time.Duration(cfg.SessionMaxHours) * time.Hour,
			Pending: 10 * time.Minute,
		},
		cookieName:       "sid",
		preCookieName:    "pre",
		loginIPLimiter:   NewRateLimiter(cfg.LoginMaxPerIP, 15*time.Minute),
		ingestIPLimiter:  NewRateLimiter(cfg.IngestPerMinIP, time.Minute),
		ingestAppLimiter: NewRateLimiter(cfg.IngestPerMinApp, time.Minute),
		mappingLimiter:   NewRateLimiter(20, time.Hour),
		mux:              http.NewServeMux(),
	}
	if cfg.CookieSecure {
		s.cookieName, s.preCookieName = "__Host-sid", "__Host-pre"
	}
	s.trusted, s.trustAll = parseTrustProxy(cfg.TrustProxy)
	s.Updates = NewUpdater(cfg, version, log)
	SetAssets(static)

	m := s.mux
	staticHandler := http.StripPrefix("/static/", http.FileServerFS(static))
	m.Handle("GET /static/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Safe to cache long: asset URLs carry a content hash (?v=...).
		w.Header().Set("Cache-Control", "public, max-age=2592000, immutable")
		staticHandler.ServeHTTP(w, r)
	}))
	m.HandleFunc("GET /healthz", s.healthz)
	m.HandleFunc("POST /api/ingest/acra", s.ingest)
	m.HandleFunc("POST /api/mapping", s.uploadMapping)

	s.authRoutes()
	s.dashboardRoutes()
	s.appRoutes()
	s.settingsRoutes()
	m.HandleFunc("GET /live", s.full(s.live))
	m.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { s.notFound(w, r) })
	return s
}

// SessionLimits exposes the session timeouts (for the maintenance jobs).
func (s *Server) SessionLimits() SessionLimits { return s.limits }

// ---- middleware -------------------------------------------------------------

type ctxKey int

const sessionKey ctxKey = 1

const csp = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; font-src 'self'; " +
	"object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

func (s *Server) securityHeaders(h http.Header) {
	h.Set("Content-Security-Policy", csp)
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=()")
	if s.Cfg.HTTPS() {
		h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
	}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	defer func() {
		if rec := recover(); rec != nil {
			s.Log.Error("request panicked", "path", r.URL.Path, "err", rec)
			s.errorPage(w, r, 500, "Internal error")
		}
	}()
	s.securityHeaders(w.Header())
	path := r.URL.Path
	isAPI := strings.HasPrefix(path, "/api/")
	if !strings.HasPrefix(path, "/static/") {
		w.Header().Set("Cache-Control", "no-store")
	}
	if !isAPI && !strings.HasPrefix(path, "/static/") && path != "/healthz" {
		if c, err := r.Cookie(s.cookieName); err == nil {
			if sess := LoadSession(s.DB, c.Value, s.limits); sess != nil {
				r = r.WithContext(context.WithValue(r.Context(), sessionKey, sess))
			}
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			if msg := s.checkCSRF(w, r); msg != "" {
				s.errorPage(w, r, 403, msg)
				return
			}
		}
	}
	start := time.Now()
	rw := &statusWriter{ResponseWriter: w, status: 200}
	s.mux.ServeHTTP(rw, r)
	// Only method, path and status are logged — never bodies, headers or credentials.
	if s.Log.Enabled(r.Context(), slog.LevelDebug) || rw.status >= 500 {
		s.Log.Info("request", "method", r.Method, "path", path, "status", rw.status, "ms", time.Since(start).Milliseconds())
	}
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// checkCSRF: every state-changing dashboard request needs the session's token (or, for the login
// form, the pre-login double-submit cookie) and must be same-origin. Returns an error message.
func (s *Server) checkCSRF(w http.ResponseWriter, r *http.Request) string {
	// Browsers send Sec-Fetch-Site on every request; reject anything not same-origin.
	// (Origin is "null" on our own forms because of Referrer-Policy: no-referrer, so "null" is allowed;
	// the token below is the real protection, this is defence in depth.)
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		return "Cross-origin request blocked."
	}
	if origin := r.Header.Get("Origin"); origin != "" && origin != "null" && origin != s.Cfg.PublicOrigin() {
		return "Cross-origin request blocked."
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	if err := r.ParseForm(); err != nil {
		return "Invalid form."
	}
	token := r.PostForm.Get("_csrf")
	if token == "" {
		return "Missing security token. Reload the page and try again."
	}
	expected := ""
	if r.URL.Path == "/login" {
		if c, err := r.Cookie(s.preCookieName); err == nil {
			expected = c.Value
		}
	} else if sess := sessionOf(r); sess != nil {
		expected = sess.CSRFToken
	}
	if expected == "" || !SafeEqual(token, expected) {
		return "Your session expired or the form is stale. Reload the page and try again."
	}
	return ""
}

func sessionOf(r *http.Request) *Session {
	s, _ := r.Context().Value(sessionKey).(*Session)
	return s
}

// full is a route guard: requires a fully authenticated (password + 2FA) session.
func (s *Server) full(h func(http.ResponseWriter, *http.Request, *Session)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sess := sessionOf(r)
		if sess != nil && sess.Stage == "full" {
			h(w, r, sess)
			return
		}
		if r.Header.Get("Accept") == "text/event-stream" {
			w.WriteHeader(401)
			return
		}
		target := "/login"
		if sess != nil && sess.Stage == "totp" {
			target = "/login/2fa"
		} else if sess != nil && sess.Stage == "setup" {
			target = "/setup-2fa"
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
	}
}

// ---- client IP (correct behind Caddy) ----------------------------------------

func parseTrustProxy(v string) ([]*net.IPNet, bool) {
	var cidrs []string
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "false", "0", "no":
		return nil, false
	case "true", "1", "yes":
		return nil, true
	case "loopback":
		cidrs = []string{"127.0.0.0/8", "::1/128"}
	case "uniquelocal":
		cidrs = []string{"127.0.0.0/8", "::1/128", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7"}
	default:
		cidrs = strings.Split(v, ",")
	}
	var nets []*net.IPNet
	for _, c := range cidrs {
		c = strings.TrimSpace(c)
		if !strings.Contains(c, "/") {
			if strings.Contains(c, ":") {
				c += "/128"
			} else {
				c += "/32"
			}
		}
		if _, n, err := net.ParseCIDR(c); err == nil {
			nets = append(nets, n)
		}
	}
	return nets, false
}

func (s *Server) isTrusted(ip net.IP) bool {
	if s.trustAll {
		return true
	}
	for _, n := range s.trusted {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// ClientIP is the real client address. X-Forwarded-For is only believed from trusted proxies.
func (s *Server) ClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	if ip == nil || !s.isTrusted(ip) {
		return host
	}
	xff := r.Header.Values("X-Forwarded-For")
	var hops []string
	for _, v := range xff {
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); p != "" {
				hops = append(hops, p)
			}
		}
	}
	// Walk from the closest hop back; the first address that isn't a trusted proxy is the client.
	for i := len(hops) - 1; i >= 0; i-- {
		hip := net.ParseIP(hops[i])
		if hip == nil {
			break
		}
		host = hip.String()
		if !s.isTrusted(hip) {
			break
		}
	}
	return host
}

// ---- responses ----------------------------------------------------------------

// render sends a full app page (sidebar, top bar).
func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, o LayoutOpts) {
	if sess := sessionOf(r); sess != nil && sess.Stage == "full" {
		o.CSRF = sess.CSRFToken
		o.Sidebar = SidebarApps(s.DB)
		o.Update = s.Updates.Available()
		o.Version = s.Version
	}
	s.html(w, status, Layout(o))
}

func (s *Server) html(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	w.Write([]byte(body))
}

func (s *Server) errorPage(w http.ResponseWriter, r *http.Request, status int, msg string) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeJSON(w, status, map[string]any{"error": msg})
		return
	}
	title := map[int]string{403: "Forbidden", 404: "Not found"}[status]
	if title == "" {
		title = "Error"
	}
	s.html(w, status, Layout(LayoutOpts{Title: title, Body: H(`<h1>%s</h1><p>%s</p><p><a href="/">Back</a></p>`, title, msg)}))
}

func (s *Server) notFound(w http.ResponseWriter, r *http.Request) {
	s.errorPage(w, r, 404, "This page doesn’t exist.")
}

func redirect(w http.ResponseWriter, r *http.Request, to string) {
	http.Redirect(w, r, to, http.StatusSeeOther)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	var one int
	if err := s.DB.QueryRow("SELECT 1").Scan(&one); err != nil {
		writeJSON(w, 503, map[string]any{"ok": false})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "version": s.Version})
}

// pathInt reads an integer path parameter.
func pathInt(r *http.Request, name string) (int64, bool) {
	n, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	return n, err == nil
}

func pageParam(r *http.Request) int {
	p, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if p < 1 {
		return 1
	}
	return p
}

func (s *Server) setCookie(w http.ResponseWriter, name, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: "/", HttpOnly: true, Secure: s.Cfg.CookieSecure,
		SameSite: http.SameSiteStrictMode, MaxAge: maxAge})
}

func (s *Server) setSessionCookie(w http.ResponseWriter, raw string) {
	s.setCookie(w, s.cookieName, raw, 0)
}
func (s *Server) clearSessionCookie(w http.ResponseWriter) { s.setCookie(w, s.cookieName, "", -1) }
