package crashdash

import (
	"compress/flate"
	"compress/gzip"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Hash of a random value, compared against when the app ID is unknown, so timing is the same.
var dummyKeyHash = SHA256Hex(RandomToken(32))

// authenticateApp checks HTTP Basic (app ID + secret) in constant time.
// Keys are 256-bit random values, so a fast SHA-256 is an appropriate hash here.
func (s *Server) authenticateApp(r *http.Request, upload bool) *App {
	user, pass, ok := r.BasicAuth()
	if !ok || user == "" || len(user) > 64 || len(pass) > 200 {
		return nil
	}
	app := GetApp(s.DB, user)
	expectedHex := dummyKeyHash
	if app != nil {
		expectedHex = app.IngestKeyHash
		if upload {
			expectedHex = app.UploadTokenHash
		}
	}
	expected, _ := hex.DecodeString(expectedHex)
	actual, _ := hex.DecodeString(SHA256Hex(pass))
	match := subtle.ConstantTimeCompare(expected, actual) == 1
	if app == nil || !match {
		return nil
	}
	return app
}

func tooMany(w http.ResponseWriter, retryAfter int) {
	w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
	writeJSON(w, 429, map[string]any{"error": "Rate limit exceeded"})
}

// readBody decompresses (if needed) and enforces the size limit before AND after decompression.
func readBody(w http.ResponseWriter, r *http.Request, max int64) ([]byte, error) {
	if r.ContentLength > max {
		return nil, reportErr(413, "Payload too large")
	}
	body := http.MaxBytesReader(w, r.Body, max)
	var rd io.Reader = body
	switch enc := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding"))); enc {
	case "", "identity":
	case "gzip", "x-gzip":
		zr, err := gzip.NewReader(body)
		if err != nil {
			return nil, tooLargeOr(err, "Invalid compressed body")
		}
		rd = zr
	case "deflate":
		rd = flate.NewReader(body)
	default:
		return nil, reportErr(415, "Unsupported Content-Encoding: %s", enc)
	}
	b, err := io.ReadAll(io.LimitReader(rd, max+1))
	if err != nil {
		return nil, tooLargeOr(err, "Invalid compressed body")
	}
	if int64(len(b)) > max {
		return nil, reportErr(413, "Payload too large")
	}
	if len(b) == 0 {
		return nil, reportErr(400, "Empty body")
	}
	return b, nil
}

func tooLargeOr(err error, msg string) error {
	var mbe *http.MaxBytesError
	if errors.As(err, &mbe) {
		return reportErr(413, "Payload too large")
	}
	return reportErr(400, "%s", msg)
}

func sendReportErr(w http.ResponseWriter, err error) {
	var re *ReportError
	if errors.As(err, &re) {
		writeJSON(w, re.Status, map[string]any{"error": re.Msg})
		return
	}
	writeJSON(w, 500, map[string]any{"error": "Internal error"})
}

// ingest: POST /api/ingest/acra — authenticated and rate-limited BEFORE the body is read.
func (s *Server) ingest(w http.ResponseWriter, r *http.Request) {
	ip := s.ClientIP(r)
	if wait := s.ingestIPLimiter.Hit(ip); wait > 0 {
		tooMany(w, wait)
		return
	}
	app := s.authenticateApp(r, false)
	if app == nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="ingest"`)
		writeJSON(w, 401, map[string]any{"error": "Invalid credentials"})
		return
	}
	if app.Archived {
		writeJSON(w, 403, map[string]any{"error": "App is archived"})
		return
	}
	if wait := s.ingestAppLimiter.Hit(app.ID); wait > 0 {
		tooMany(w, wait)
		return
	}
	if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		writeJSON(w, 415, map[string]any{"error": "Content-Type must be application/json"})
		return
	}
	body, err := readBody(w, r, s.Cfg.MaxReportBytes)
	if err != nil {
		sendReportErr(w, err)
		return
	}
	rep, err := ParseACRAReport(body, time.Now())
	if err != nil {
		sendReportErr(w, err)
		return
	}
	// Allow suffixed variants (e.g. com.example.app.debug) but nothing else.
	if p := rep.PackageName; p != nil && *p != app.PackageName && !strings.HasPrefix(*p, app.PackageName+".") {
		writeJSON(w, 422, map[string]any{"error": "PACKAGE_NAME does not match this app"})
		return
	}
	res, err := StoreReport(s.DB, app, rep)
	if err != nil {
		s.Log.Error("storing report failed", "app", app.ID, "err", err)
		writeJSON(w, 500, map[string]any{"error": "Internal error"})
		return
	}
	if !res.Duplicate {
		version := deref(rep.VersionName, "")
		if version == "" && rep.VersionCode != nil {
			version = strconv.FormatInt(*rep.VersionCode, 10)
		}
		s.Bus.Publish(CrashEvent{AppID: app.ID, AppName: app.Name, IssueID: res.IssueID, ReportID: res.ReportRowID, Title: res.Title,
			NewIssue: res.NewIssue, Regressed: res.Regressed, Device: Device(rep.Brand, rep.Model), Version: version, At: nowMs()})
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// uploadMapping: POST /api/mapping?versionCode=N&versionName=X — R8/ProGuard mapping.txt.
func (s *Server) uploadMapping(w http.ResponseWriter, r *http.Request) {
	ip := s.ClientIP(r)
	if wait := s.ingestIPLimiter.Hit("map|" + ip); wait > 0 {
		tooMany(w, wait)
		return
	}
	app := s.authenticateApp(r, true)
	if app == nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="mapping"`)
		writeJSON(w, 401, map[string]any{"error": "Invalid credentials"})
		return
	}
	if app.Archived {
		writeJSON(w, 403, map[string]any{"error": "App is archived"})
		return
	}
	if wait := s.mappingLimiter.Hit(app.ID); wait > 0 {
		tooMany(w, wait)
		return
	}
	q := r.URL.Query()
	vc, err := strconv.ParseInt(q.Get("versionCode"), 10, 64)
	if err != nil || vc < 0 || vc > 2_100_000_000 {
		writeJSON(w, 400, map[string]any{"error": "versionCode query parameter (integer) is required"})
		return
	}
	var vn *string
	if v := q.Get("versionName"); v != "" {
		v = truncRunes(v, 100)
		vn = &v
	}
	body, err := readBody(w, r, s.Cfg.MaxMappingBytes)
	if err != nil {
		sendReportErr(w, err)
		return
	}
	text := string(body)
	if !LooksLikeMapping(text) {
		writeJSON(w, 422, map[string]any{"error": "Body does not look like an R8/ProGuard mapping.txt"})
		return
	}
	if err := SaveMapping(s.DB, app.ID, vc, vn, text); err != nil {
		s.Log.Error("saving mapping failed", "app", app.ID, "err", err)
		writeJSON(w, 500, map[string]any{"error": "Internal error"})
		return
	}
	Audit(s.DB, "mapping.uploaded", ip, map[string]any{"app": app.ID, "versionCode": vc, "bytes": len(text)})
	writeJSON(w, 200, map[string]any{"ok": true, "versionCode": vc})
}

// live: GET /live — Server-Sent Events stream of new crashes.
// The stream doesn't count as activity: the session still expires after the idle timeout,
// and the stream is closed when that happens (checked on every heartbeat).
func (s *Server) live(w http.ResponseWriter, r *http.Request, sess *Session) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", 500)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(200)
	fmt.Fprint(w, "retry: 5000\n\n")
	flusher.Flush()

	ch := s.Bus.Subscribe()
	defer s.Bus.Unsubscribe(ch)
	heartbeat := time.NewTicker(25 * time.Second)
	defer heartbeat.Stop()
	valid := func() bool {
		var last, created int64
		if s.DB.QueryRow("SELECT last_seen_at, created_at FROM sessions WHERE id_hash = ?", sess.IDHash).Scan(&last, &created) != nil {
			return false
		}
		now := nowMs()
		return now-last <= s.limits.Idle.Milliseconds() && now-created <= s.limits.Max.Milliseconds()
	}
	enc := func(e CrashEvent) string {
		var b strings.Builder
		jsonEncode(&b, e)
		return b.String()
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case e := <-ch:
			fmt.Fprintf(w, "event: crash\ndata: %s\n\n", enc(e))
			flusher.Flush()
		case <-heartbeat.C:
			if !valid() {
				fmt.Fprint(w, "event: logout\ndata: {}\n\n")
				flusher.Flush()
				return
			}
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}
