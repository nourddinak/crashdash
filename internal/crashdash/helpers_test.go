package crashdash

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

const (
	testUser     = "owner"
	testPassword = "correct horse battery staple"
)

type testApp struct {
	t   *testing.T
	srv *Server
	db  *sql.DB
	cfg *Config
}

// newTestApp builds a server on an in-memory database. mod can change the config first.
func newTestApp(t *testing.T, mod ...func(*Config)) *testApp {
	t.Helper()
	key := make([]byte, 32)
	rand.Read(key)
	cfg := &Config{
		PublicURL: "http://localhost:3000", Host: "127.0.0.1", Port: 3000,
		DataDir: t.TempDir(), EncryptionKey: key, CookieSecure: false, TrustProxy: "false",
		SessionIdleMinutes: 30, SessionMaxHours: 24, LoginMaxPerIP: 10, LockoutThreshold: 5, LockoutMinutes: 15,
		IngestPerMinApp: 120, IngestPerMinIP: 30, MaxReportBytes: 1 << 20, MaxMappingBytes: 150 << 20,
		RetentionDays: 90, BackupKeep: 14, BackupHour: 3, LogLevel: "error", UpdateRepo: "nourddinak/crashdash",
	}
	cfg.BackupDir = cfg.DataDir + "/backups"
	cfg.DBPath = ":memory:"
	for _, m := range mod {
		m(cfg)
	}
	db, err := OpenDB(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close(); ClearMappingCache() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	static := fstest.MapFS{"app.js": {Data: []byte("")}, "style.css": {Data: []byte("")}}
	return &testApp{t: t, srv: NewServer(cfg, db, log, static, "v1.2.3"), db: db, cfg: cfg}
}

type req struct {
	method, path string
	body         []byte
	headers      map[string]string
	cookies      map[string]string
	form         url.Values
}

func (a *testApp) do(r req) *httptest.ResponseRecorder {
	a.t.Helper()
	body := r.body
	if r.form != nil {
		body = []byte(r.form.Encode())
	}
	hr := httptest.NewRequest(r.method, r.path, bytes.NewReader(body))
	hr.RemoteAddr = "192.0.2.10:5555"
	if r.form != nil {
		hr.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, v := range r.headers {
		hr.Header.Set(k, v)
	}
	for k, v := range r.cookies {
		hr.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	w := httptest.NewRecorder()
	a.srv.ServeHTTP(w, hr)
	return w
}

func cookie(w *httptest.ResponseRecorder, name string) string {
	for _, c := range w.Result().Cookies() {
		if c.Name == name {
			return c.Value
		}
	}
	return ""
}

func (a *testApp) count(table string) int64 {
	return count(a.db, "SELECT count(*) FROM "+table)
}

func (a *testApp) createOwner() {
	a.t.Helper()
	if _, err := a.db.Exec("INSERT INTO users (username, password_hash, created_at) VALUES (?, ?, ?)", testUser, HashPassword(testPassword), nowMs()); err != nil {
		a.t.Fatal(err)
	}
}

// passwordLogin runs the password step and returns the response and the (partial) session cookie.
func (a *testApp) passwordLogin(password string) (*httptest.ResponseRecorder, string) {
	a.t.Helper()
	page := a.do(req{method: "GET", path: "/login"})
	pre := cookie(page, "pre")
	if pre == "" {
		a.t.Fatal("no pre-login cookie")
	}
	res := a.do(req{method: "POST", path: "/login", cookies: map[string]string{"pre": pre},
		form: url.Values{"_csrf": {pre}, "username": {testUser}, "password": {password}}})
	return res, cookie(res, "sid")
}

type sessionRow struct {
	CSRF, Stage string
	Pending     sql.NullString
}

func (a *testApp) session(sid string) sessionRow {
	a.t.Helper()
	var s sessionRow
	if err := a.db.QueryRow("SELECT csrf_token, stage, pending_totp_enc FROM sessions WHERE id_hash = ?", SHA256Hex(sid)).Scan(&s.CSRF, &s.Stage, &s.Pending); err != nil {
		a.t.Fatalf("session not found: %v", err)
	}
	return s
}

var recoveryRe = regexp.MustCompile(`[A-Z2-7]{4}-[A-Z2-7]{4}-[A-Z2-7]{4}-[A-Z2-7]{4}`)

type loggedIn struct {
	sid, csrf, secret string
	recovery          []string
	res               *httptest.ResponseRecorder
}

// fullLogin does the first login including 2FA setup.
func (a *testApp) fullLogin() loggedIn {
	a.t.Helper()
	_, sid := a.passwordLogin(testPassword)
	s := a.session(sid)
	secret, err := Decrypt(s.Pending.String, a.cfg.EncryptionKey)
	if err != nil {
		a.t.Fatal(err)
	}
	res := a.do(req{method: "POST", path: "/setup-2fa", cookies: map[string]string{"sid": sid},
		form: url.Values{"_csrf": {s.CSRF}, "code": {TOTPAt(secret, CurrentStep(time.Now()))}}})
	full := cookie(res, "sid")
	if full == "" {
		a.t.Fatalf("2FA setup failed: %d %s", res.Code, res.Body.String())
	}
	codes := map[string]bool{}
	var list []string
	for _, c := range recoveryRe.FindAllString(res.Body.String(), -1) {
		if !codes[c] {
			codes[c] = true
			list = append(list, c)
		}
	}
	return loggedIn{sid: full, csrf: a.session(full).CSRF, secret: secret, recovery: list, res: res}
}

type testAppRow struct{ id, ingestKey, uploadToken, pkg string }

func (a *testApp) createAppRow(pkg string) testAppRow {
	a.t.Helper()
	b := make([]byte, 8)
	rand.Read(b)
	r := testAppRow{id: hex.EncodeToString(b), ingestKey: RandomToken(32), uploadToken: RandomToken(32), pkg: pkg}
	if _, err := a.db.Exec("INSERT INTO apps (id, name, package_name, ingest_key_hash, upload_token_hash, created_at) VALUES (?, ?, ?, ?, ?, ?)",
		r.id, "Test App", pkg, SHA256Hex(r.ingestKey), SHA256Hex(r.uploadToken), nowMs()); err != nil {
		a.t.Fatal(err)
	}
	return r
}

func basicAuth(user, pass string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))
}

func uuidish() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// acraReport returns an ACRA JSON report with overrides applied.
func acraReport(pkg string, overrides map[string]any) map[string]any {
	r := map[string]any{
		"REPORT_ID": uuidish(), "APP_VERSION_CODE": 10, "APP_VERSION_NAME": "1.0", "PACKAGE_NAME": pkg,
		"ANDROID_VERSION": "14", "BRAND": "samsung", "PHONE_MODEL": "SM-S918B",
		"STACK_TRACE": "java.lang.IllegalStateException: boom\n\tat " + pkg + ".Foo.bar(Foo.kt:10)\n\tat " + pkg +
			".Main.onCreate(Main.kt:5)\n\tat android.app.Activity.performCreate(Activity.java:1)",
		"THREAD_DETAILS":  map[string]any{"id": 2, "name": "main"},
		"USER_CRASH_DATE": time.Now().UTC().Format(time.RFC3339Nano),
		"CUSTOM_DATA":     map[string]any{"one_ui": "6.1", "security_patch": "2026-11-01"},
		"INSTALLATION_ID": uuidish(),
	}
	for k, v := range overrides {
		r[k] = v
	}
	return r
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func contains(t *testing.T, body, want string) {
	t.Helper()
	if !strings.Contains(body, want) {
		t.Fatalf("body does not contain %q", want)
	}
}

func eq[T comparable](t *testing.T, got, want T, what string) {
	t.Helper()
	if got != want {
		t.Fatalf("%s: got %v, want %v", what, got, want)
	}
}
