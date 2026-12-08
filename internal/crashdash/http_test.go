package crashdash

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

func gz(b []byte) []byte {
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	w.Write(b)
	w.Close()
	return buf.Bytes()
}

// ---- auth -----------------------------------------------------------------------

func TestDashboardRequiresLogin(t *testing.T) {
	a := newTestApp(t)
	res := a.do(req{method: "GET", path: "/"})
	eq(t, res.Code, 303, "status")
	eq(t, res.Header().Get("Location"), "/login", "location")
}

func TestFirstLoginForces2FASetup(t *testing.T) {
	a := newTestApp(t)
	a.createOwner()
	res, sid := a.passwordLogin(testPassword)
	eq(t, res.Header().Get("Location"), "/setup-2fa", "location")
	sc := strings.Join(res.Header().Values("Set-Cookie"), "; ")
	if !regexp.MustCompile(`(?i)HttpOnly`).MatchString(sc) || !regexp.MustCompile(`(?i)SameSite=Strict`).MatchString(sc) {
		t.Fatalf("cookie flags missing: %s", sc)
	}
	blocked := a.do(req{method: "GET", path: "/", cookies: map[string]string{"sid": sid}})
	eq(t, blocked.Header().Get("Location"), "/setup-2fa", "partial session blocked")
	setup := a.do(req{method: "GET", path: "/setup-2fa", cookies: map[string]string{"sid": sid}})
	contains(t, setup.Body.String(), "data:image/png;base64")

	full := a.fullLogin()
	eq(t, len(full.recovery), 10, "recovery codes")
	var enc string
	a.db.QueryRow("SELECT totp_secret_enc FROM users").Scan(&enc)
	if !strings.HasPrefix(enc, "v1.") {
		t.Fatalf("secret not encrypted: %q", enc)
	}
	home := a.do(req{method: "GET", path: "/", cookies: map[string]string{"sid": full.sid}})
	eq(t, home.Code, 200, "home")
	contains(t, home.Body.String(), "Overview")
}

func (a *testApp) twoFA(sid, csrf, code string) (int, string) {
	res := a.do(req{method: "POST", path: "/login/2fa", cookies: map[string]string{"sid": sid}, form: url.Values{"_csrf": {csrf}, "code": {code}}})
	return res.Code, cookie(res, "sid")
}

func TestSecondLoginTOTPAndRecovery(t *testing.T) {
	a := newTestApp(t)
	a.createOwner()
	first := a.fullLogin()

	_, sid := a.passwordLogin(testPassword)
	s := a.session(sid)
	eq(t, s.Stage, "totp", "stage")
	code, _ := a.twoFA(sid, s.CSRF, "000000")
	eq(t, code, 401, "wrong code")

	rc := first.recovery[0]
	code, newSid := a.twoFA(sid, s.CSRF, rc)
	eq(t, code, 303, "recovery code")
	if newSid == "" || newSid == sid {
		t.Fatal("session id must rotate after login")
	}
	eq(t, a.session(newSid).Stage, "full", "full stage")

	_, sid2 := a.passwordLogin(testPassword)
	c2 := a.session(sid2).CSRF
	code, _ = a.twoFA(sid2, c2, rc)
	eq(t, code, 401, "recovery code reuse")

	next := TOTPAt(first.secret, CurrentStep(time.Now())+1)
	code, _ = a.twoFA(sid2, c2, next)
	eq(t, code, 303, "next-step TOTP")
	_, sid3 := a.passwordLogin(testPassword)
	code, _ = a.twoFA(sid3, a.session(sid3).CSRF, next)
	eq(t, code, 401, "TOTP replay")
}

func TestLockout(t *testing.T) {
	a := newTestApp(t, func(c *Config) { c.LockoutThreshold = 3; c.LoginMaxPerIP = 100 })
	a.createOwner()
	for i := 0; i < 3; i++ {
		a.passwordLogin("wrong password!!")
	}
	res, _ := a.passwordLogin(testPassword)
	eq(t, res.Code, 429, "locked")
	if count(a.db, "SELECT count(*) FROM audit_log WHERE event = 'login.locked'") < 1 {
		t.Fatal("lockout not audited")
	}
}

func TestLoginRateLimitPerIP(t *testing.T) {
	a := newTestApp(t, func(c *Config) { c.LoginMaxPerIP = 2; c.LockoutThreshold = 100 })
	a.createOwner()
	a.passwordLogin("nope nope nope")
	a.passwordLogin("nope nope nope")
	res, _ := a.passwordLogin(testPassword)
	eq(t, res.Code, 429, "rate limited")
}

func TestLogoutAllRevokesOtherSessions(t *testing.T) {
	a := newTestApp(t)
	a.createOwner()
	first := a.fullLogin()
	_, sid := a.passwordLogin(testPassword)
	_, sidB := a.twoFA(sid, a.session(sid).CSRF, TOTPAt(first.secret, CurrentStep(time.Now())+1))
	if sidB == "" {
		t.Fatal("second login failed")
	}
	res := a.do(req{method: "POST", path: "/settings/logout-all", cookies: map[string]string{"sid": first.sid}, form: url.Values{"_csrf": {first.csrf}}})
	eq(t, res.Code, 303, "logout-all")
	check := a.do(req{method: "GET", path: "/", cookies: map[string]string{"sid": sidB}})
	eq(t, check.Header().Get("Location"), "/login", "other session revoked")
}

func TestIdleSessionsExpire(t *testing.T) {
	a := newTestApp(t, func(c *Config) { c.SessionIdleMinutes = 1 })
	a.createOwner()
	full := a.fullLogin()
	a.db.Exec("UPDATE sessions SET last_seen_at = last_seen_at - 120000")
	res := a.do(req{method: "GET", path: "/", cookies: map[string]string{"sid": full.sid}})
	eq(t, res.Header().Get("Location"), "/login", "expired")
}

func TestSecurityHeaders(t *testing.T) {
	a := newTestApp(t, func(c *Config) { c.PublicURL = "https://crash.example.com"; c.CookieSecure = true })
	res := a.do(req{method: "GET", path: "/login"})
	csp := res.Header().Get("Content-Security-Policy")
	contains(t, csp, "default-src 'self'")
	contains(t, csp, "frame-ancestors 'none'")
	eq(t, res.Header().Get("X-Frame-Options"), "DENY", "XFO")
	eq(t, res.Header().Get("Referrer-Policy"), "no-referrer", "referrer")
	contains(t, res.Header().Get("Strict-Transport-Security"), "max-age=")
	contains(t, strings.Join(res.Header().Values("Set-Cookie"), ";"), "__Host-pre=")
}

// ---- CSRF -------------------------------------------------------------------------

func TestLoginNeedsPreLoginToken(t *testing.T) {
	a := newTestApp(t)
	a.createOwner()
	res := a.do(req{method: "POST", path: "/login", form: url.Values{"username": {testUser}, "password": {testPassword}}})
	eq(t, res.Code, 403, "no token")
	res = a.do(req{method: "POST", path: "/login", cookies: map[string]string{"pre": strings.Repeat("a", 43)},
		form: url.Values{"_csrf": {strings.Repeat("b", 43)}, "username": {testUser}, "password": {testPassword}}})
	eq(t, res.Code, 403, "wrong token")
}

func TestDashboardPOSTsNeedCSRF(t *testing.T) {
	a := newTestApp(t)
	a.createOwner()
	s := a.fullLogin()
	f := func(csrf string) url.Values {
		v := url.Values{"name": {"X"}, "package_name": {"com.x.y"}}
		if csrf != "" {
			v.Set("_csrf", csrf)
		}
		return v
	}
	ck := map[string]string{"sid": s.sid}
	eq(t, a.do(req{method: "POST", path: "/apps", cookies: ck, form: f("")}).Code, 403, "none")
	eq(t, a.do(req{method: "POST", path: "/apps", cookies: ck, form: f("nope")}).Code, 403, "wrong")
	eq(t, a.do(req{method: "POST", path: "/apps", cookies: ck, form: f(s.csrf), headers: map[string]string{"Origin": "https://evil.example"}}).Code, 403, "cross origin")
	eq(t, a.do(req{method: "POST", path: "/apps", cookies: ck, form: f(s.csrf), headers: map[string]string{"Sec-Fetch-Site": "cross-site"}}).Code, 403, "cross site")
	eq(t, a.count("apps"), int64(0), "no app created")
	// Browsers send "Origin: null" on our own forms (Referrer-Policy: no-referrer): allowed.
	ok := a.do(req{method: "POST", path: "/apps", cookies: ck, form: f(s.csrf), headers: map[string]string{"Origin": "null", "Sec-Fetch-Site": "same-origin"}})
	eq(t, ok.Code, 200, "same origin")
	eq(t, a.count("apps"), int64(1), "app created")
}

func TestCreatedAppShowsKeysAndPrompt(t *testing.T) {
	a := newTestApp(t, func(c *Config) { c.PublicURL = "https://crash.example.com" })
	a.createOwner()
	s := a.fullLogin()
	res := a.do(req{method: "POST", path: "/apps", cookies: map[string]string{"sid": s.sid},
		form: url.Values{"name": {"My App"}, "package_name": {"com.me.app"}, "_csrf": {s.csrf}}})
	var id, hash string
	a.db.QueryRow("SELECT id, ingest_key_hash FROM apps").Scan(&id, &hash)
	body := res.Body.String()
	contains(t, body, "https://crash.example.com/api/ingest/acra")
	contains(t, body, "basicAuthLogin = &#34;"+id+"&#34;")
	contains(t, body, "Do you also want Firebase Crashlytics?")
	if strings.Contains(body, hash) {
		t.Fatal("key hash must not be shown")
	}
	eq(t, count(a.db, "SELECT count(*) FROM audit_log WHERE event = 'app.created'"), int64(1), "audited")
}

// ---- ingest -------------------------------------------------------------------------

func (a *testApp) ingest(auth string, body []byte, headers map[string]string) int {
	h := map[string]string{"Content-Type": "application/json"}
	if auth != "" {
		h["Authorization"] = auth
	}
	for k, v := range headers {
		h[k] = v
	}
	return a.do(req{method: "POST", path: "/api/ingest/acra", body: body, headers: h}).Code
}

func TestIngestRejectsBadCredentials(t *testing.T) {
	a := newTestApp(t)
	app := a.createAppRow(pkg)
	rep := mustJSON(acraReport(pkg, nil))
	eq(t, a.ingest("", rep, nil), 401, "none")
	eq(t, a.ingest(basicAuth(app.id, "wrong"), rep, nil), 401, "wrong key")
	eq(t, a.ingest(basicAuth("unknown", app.ingestKey), rep, nil), 401, "unknown app")
	eq(t, a.ingest(basicAuth(app.id, app.uploadToken), rep, nil), 401, "upload token is not an ingest key")
	eq(t, a.count("reports"), int64(0), "nothing stored")
}

func TestIngestKeyCannotOpenDashboard(t *testing.T) {
	a := newTestApp(t)
	app := a.createAppRow(pkg)
	res := a.do(req{method: "GET", path: "/", headers: map[string]string{"Authorization": basicAuth(app.id, app.ingestKey)}})
	eq(t, res.Code, 303, "redirect to login")
}

func TestIngestStoresFields(t *testing.T) {
	a := newTestApp(t)
	app := a.createAppRow(pkg)
	code := a.ingest(basicAuth(app.id, app.ingestKey), mustJSON(acraReport(pkg, map[string]any{"CUSTOM_DATA": map[string]any{"one_ui": "6.1", "foreground": "true"}})), nil)
	eq(t, code, 200, "status")
	var vc, fg int64
	var av, brand, thread, custom, install string
	err := a.db.QueryRow("SELECT version_code, android_version, brand, thread, foreground, custom_data, install_hash FROM reports").
		Scan(&vc, &av, &brand, &thread, &fg, &custom, &install)
	eq(t, err, nil, "row")
	eq(t, vc, int64(10), "version")
	eq(t, av, "14", "android")
	eq(t, brand, "samsung", "brand")
	eq(t, thread, "main", "thread")
	eq(t, fg, int64(1), "foreground")
	var cd map[string]string
	json.Unmarshal([]byte(custom), &cd)
	eq(t, cd["one_ui"], "6.1", "custom data")
	eq(t, len(install), 32, "install hash")
	var lvc, last int64
	a.db.QueryRow("SELECT latest_version_code, last_crash_at FROM apps").Scan(&lvc, &last)
	eq(t, lvc, int64(10), "latest version")
	if last <= 0 {
		t.Fatal("last_crash_at not set")
	}
}

func TestIngestGzip(t *testing.T) {
	a := newTestApp(t)
	app := a.createAppRow(pkg)
	eq(t, a.ingest(basicAuth(app.id, app.ingestKey), gz(mustJSON(acraReport(pkg, nil))), map[string]string{"Content-Encoding": "gzip"}), 200, "gzip")
	eq(t, a.count("reports"), int64(1), "stored")
}

func TestIngestJunk(t *testing.T) {
	a := newTestApp(t, func(c *Config) { c.MaxReportBytes = 4096 })
	app := a.createAppRow(pkg)
	auth := basicAuth(app.id, app.ingestKey)
	eq(t, a.ingest(auth, []byte("{not json"), nil), 400, "bad json")
	eq(t, a.ingest(auth, []byte("[1,2]"), nil), 400, "array")
	eq(t, a.ingest(auth, mustJSON(map[string]any{"APP_VERSION_CODE": 1}), nil), 400, "no trace")
	eq(t, a.ingest(auth, mustJSON(acraReport(pkg, map[string]any{"APP_VERSION_CODE": "abc"})), nil), 400, "bad version")
	eq(t, a.ingest(auth, mustJSON(acraReport(pkg, nil)), map[string]string{"Content-Type": "text/plain"}), 415, "content type")
	eq(t, a.ingest(auth, mustJSON(acraReport(pkg, map[string]any{"PACKAGE_NAME": "com.evil"})), nil), 422, "wrong package")
	eq(t, a.ingest(auth, mustJSON(acraReport(pkg, map[string]any{"STACK_TRACE": strings.Repeat("x", 10_000)})), nil), 413, "too big")
	bomb := gz(mustJSON(acraReport(pkg, map[string]any{"STACK_TRACE": strings.Repeat("y", 100_000)})))
	if len(bomb) >= 4096 {
		t.Fatal("bomb too big")
	}
	eq(t, a.ingest(auth, bomb, map[string]string{"Content-Encoding": "gzip"}), 413, "gzip bomb")
	eq(t, a.ingest(auth, []byte("nope"), map[string]string{"Content-Encoding": "gzip"}), 400, "bad gzip")
	eq(t, a.count("reports"), int64(0), "nothing stored")
}

func TestIngestDebugSuffix(t *testing.T) {
	a := newTestApp(t)
	app := a.createAppRow(pkg)
	eq(t, a.ingest(basicAuth(app.id, app.ingestKey), mustJSON(acraReport(pkg, map[string]any{"PACKAGE_NAME": pkg + ".debug"})), nil), 200, "debug")
}

func TestIngestDedupe(t *testing.T) {
	a := newTestApp(t)
	app := a.createAppRow(pkg)
	rep := mustJSON(acraReport(pkg, nil))
	eq(t, a.ingest(basicAuth(app.id, app.ingestKey), rep, nil), 200, "first")
	eq(t, a.ingest(basicAuth(app.id, app.ingestKey), rep, nil), 200, "retry")
	eq(t, a.count("reports"), int64(1), "stored once")
	eq(t, count(a.db, "SELECT event_count FROM issues"), int64(1), "event count")
}

func TestIngestArchivedRefused(t *testing.T) {
	a := newTestApp(t)
	app := a.createAppRow(pkg)
	a.db.Exec("UPDATE apps SET archived = 1")
	eq(t, a.ingest(basicAuth(app.id, app.ingestKey), mustJSON(acraReport(pkg, nil)), nil), 403, "archived")
}

func TestIngestRateLimitPerApp(t *testing.T) {
	a := newTestApp(t, func(c *Config) { c.IngestPerMinApp = 2; c.IngestPerMinIP = 100 })
	app := a.createAppRow(pkg)
	auth := basicAuth(app.id, app.ingestKey)
	eq(t, a.ingest(auth, mustJSON(acraReport(pkg, nil)), nil), 200, "1")
	eq(t, a.ingest(auth, mustJSON(acraReport(pkg, nil)), nil), 200, "2")
	res := a.do(req{method: "POST", path: "/api/ingest/acra", body: mustJSON(acraReport(pkg, nil)),
		headers: map[string]string{"Content-Type": "application/json", "Authorization": auth}})
	eq(t, res.Code, 429, "3")
	if n, _ := strconv.Atoi(res.Header().Get("Retry-After")); n <= 0 {
		t.Fatal("Retry-After missing")
	}
}

func TestIngestRateLimitPerIPBeforeAuth(t *testing.T) {
	a := newTestApp(t, func(c *Config) { c.IngestPerMinIP = 2 })
	a.createAppRow(pkg)
	a.ingest(basicAuth("x", "y"), []byte("{}"), nil)
	a.ingest(basicAuth("x", "y"), []byte("{}"), nil)
	eq(t, a.ingest(basicAuth("x", "y"), []byte("{}"), nil), 429, "limited")
}

func TestMappingUpload(t *testing.T) {
	a := newTestApp(t)
	app := a.createAppRow(pkg)
	mapping := "com.example.app.Foo -> a.a:\n    1:1:void bar():10:10 -> a\n"
	up := func(auth, path, body string) int {
		return a.do(req{method: "POST", path: path, body: []byte(body), headers: map[string]string{"Authorization": auth, "Content-Type": "text/plain"}}).Code
	}
	q := "/api/mapping?versionCode=10&versionName=1.0"
	eq(t, up(basicAuth(app.id, app.ingestKey), q, mapping), 401, "ingest key can't upload")
	eq(t, up(basicAuth(app.id, app.uploadToken), "/api/mapping", mapping), 400, "no version")
	eq(t, up(basicAuth(app.id, app.uploadToken), q, "hello world"), 422, "not a mapping")
	eq(t, up(basicAuth(app.id, app.uploadToken), q, mapping), 200, "ok")
	eq(t, a.count("mappings"), int64(1), "stored")
}

func TestHealthz(t *testing.T) {
	a := newTestApp(t)
	res := a.do(req{method: "GET", path: "/healthz"})
	eq(t, res.Code, 200, "status")
	eq(t, strings.TrimSpace(res.Body.String()), `{"ok":true,"version":"v1.2.3"}`, "body")
}

// ---- updates ---------------------------------------------------------------------------

func TestUpdateRequest(t *testing.T) {
	a := newTestApp(t, func(c *Config) { c.Updater = "systemd" })
	a.createOwner()
	s := a.fullLogin()
	dir := filepath.Join(a.cfg.DataDir, "update")
	post := func(tag string) int {
		return a.do(req{method: "POST", path: "/settings/update", cookies: map[string]string{"sid": s.sid},
			form: url.Values{"_csrf": {s.csrf}, "version": {tag}}}).Code
	}
	// No update dir: one-click updates are not set up, nothing is written.
	post("v9.0.0")
	if _, err := os.Stat(filepath.Join(dir, "request")); err == nil {
		t.Fatal("request written without the updater being installed")
	}
	os.MkdirAll(dir, 0o700)
	// Pretend GitHub reported a newer release.
	a.srv.Updates.mu.Lock()
	a.srv.Updates.latest = &ReleaseInfo{Tag: "v9.0.0"}
	a.srv.Updates.mu.Unlock()

	settings := a.do(req{method: "GET", path: "/settings", cookies: map[string]string{"sid": s.sid}})
	contains(t, settings.Body.String(), "Update to v9.0.0")

	eq(t, post("v9.0.0"), 303, "request")
	b, err := os.ReadFile(filepath.Join(dir, "request"))
	eq(t, err, nil, "request file")
	eq(t, strings.TrimSpace(string(b)), "v9.0.0", "requested tag")
	st := a.srv.Updates.Status()
	if st == nil || st.State != "requested" || st.To != "v9.0.0" || st.From != "v1.2.3" {
		t.Fatalf("bad status %+v", st)
	}
	status := a.do(req{method: "GET", path: "/settings/update/status", cookies: map[string]string{"sid": s.sid}})
	contains(t, status.Body.String(), `"version":"v1.2.3"`)
	contains(t, status.Body.String(), `"state":"requested"`)

	// Status is for logged-in users only.
	eq(t, a.do(req{method: "GET", path: "/settings/update/status"}).Code, 303, "anonymous status")
	if err := a.srv.Updates.Request("v1.0.0;rm -rf /"); err == nil {
		t.Fatal("junk tag accepted")
	}
}
