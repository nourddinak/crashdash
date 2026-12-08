package crashdash

import (
	"bytes"
	"compress/gzip"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

// ---- mappings (stored gzipped in SQLite, a few parsed ones cached) ---------

type mappingCache struct {
	mu    sync.Mutex
	order []string // least recently used first
	items map[string]*Mapping
}

var mapCache = &mappingCache{items: map[string]*Mapping{}}

const mappingCacheSize = 4

func mapKey(appID string, vc int64) string { return fmt.Sprintf("%s|%d", appID, vc) }

func (c *mappingCache) get(k string) (*Mapping, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	m, ok := c.items[k]
	if ok {
		c.touch(k)
	}
	return m, ok
}

func (c *mappingCache) put(k string, m *Mapping) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.items[k] = m
	c.touch(k)
	for len(c.order) > mappingCacheSize {
		delete(c.items, c.order[0])
		c.order = c.order[1:]
	}
}

func (c *mappingCache) touch(k string) {
	for i, x := range c.order {
		if x == k {
			c.order = append(c.order[:i], c.order[i+1:]...)
			break
		}
	}
	c.order = append(c.order, k)
}

func (c *mappingCache) drop(k string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.items, k)
	for i, x := range c.order {
		if x == k {
			c.order = append(c.order[:i], c.order[i+1:]...)
			break
		}
	}
}

// ClearMappingCache empties the in-memory cache (tests).
func ClearMappingCache() {
	mapCache.mu.Lock()
	mapCache.items = map[string]*Mapping{}
	mapCache.order = nil
	mapCache.mu.Unlock()
}

// SaveMapping stores a mapping.txt (gzipped) for an app version.
func SaveMapping(db queryer, appID string, versionCode int64, versionName *string, text string) error {
	var buf bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&buf, 6)
	zw.Write([]byte(text))
	zw.Close()
	_, err := db.Exec(`INSERT INTO mappings (app_id, version_code, version_name, uploaded_at, size, data) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (app_id, version_code) DO UPDATE SET version_name = excluded.version_name,
		  uploaded_at = excluded.uploaded_at, size = excluded.size, data = excluded.data`,
		appID, versionCode, nullStr(versionName), nowMs(), len(text), buf.Bytes())
	mapCache.drop(mapKey(appID, versionCode))
	return err
}

func DeleteMapping(db queryer, appID string, versionCode int64) {
	db.Exec("DELETE FROM mappings WHERE app_id = ? AND version_code = ?", appID, versionCode)
	mapCache.drop(mapKey(appID, versionCode))
}

// GetMapping returns the parsed mapping for an app version, or nil.
func GetMapping(db queryer, appID string, versionCode *int64) *Mapping {
	if versionCode == nil {
		return nil
	}
	k := mapKey(appID, *versionCode)
	if m, ok := mapCache.get(k); ok {
		return m
	}
	var data []byte
	var m *Mapping
	if err := db.QueryRow("SELECT data FROM mappings WHERE app_id = ? AND version_code = ?", appID, *versionCode).Scan(&data); err == nil {
		if zr, err := gzip.NewReader(bytes.NewReader(data)); err == nil {
			if text, err := io.ReadAll(zr); err == nil {
				m = ParseMapping(string(text))
			}
		}
	}
	mapCache.put(k, m)
	return m
}

// Deobfuscate returns the deobfuscated trace if a mapping exists for that version, else "".
func Deobfuscate(db queryer, appID string, versionCode *int64, trace string) (string, bool) {
	if m := GetMapping(db, appID, versionCode); m != nil {
		return Retrace(trace, m), true
	}
	return "", false
}

// ---- apps / issues ------------------------------------------------------------

type App struct {
	ID                string
	Name              string
	PackageName       string
	Archived          bool
	LatestVersionCode *int64
	LatestVersionName *string
	LastCrashAt       *int64
	CreatedAt         int64
	IngestKeyHash     string
	UploadTokenHash   string
}

const appCols = "id, name, package_name, archived, latest_version_code, latest_version_name, last_crash_at, created_at, ingest_key_hash, upload_token_hash"

func scanApp(sc interface{ Scan(...any) error }) (*App, error) {
	var a App
	var vc, lc sql.NullInt64
	var vn sql.NullString
	if err := sc.Scan(&a.ID, &a.Name, &a.PackageName, &a.Archived, &vc, &vn, &lc, &a.CreatedAt, &a.IngestKeyHash, &a.UploadTokenHash); err != nil {
		return nil, err
	}
	a.LatestVersionCode, a.LatestVersionName, a.LastCrashAt = intPtr(vc), strPtr(vn), intPtr(lc)
	return &a, nil
}

// GetApp returns an app by ID, or nil.
func GetApp(db queryer, id string) *App {
	a, err := scanApp(db.QueryRow("SELECT "+appCols+" FROM apps WHERE id = ?", id))
	if err != nil {
		return nil
	}
	return a
}

type Issue struct {
	ID                  int64
	AppID               string
	Fingerprint         string
	Title               string
	ExceptionClass      *string
	Status              string // open | resolved | ignored
	Regressed           bool
	ResolvedAt          *int64
	ResolvedVersionCode *int64
	FirstSeen           int64
	LastSeen            int64
	EventCount          int64
	UserCount           int64
	Notes               string
}

const issueCols = "id, app_id, fingerprint, title, exception_class, status, regressed, resolved_at, resolved_version_code, first_seen, last_seen, event_count, user_count, notes"

func scanIssue(sc interface{ Scan(...any) error }) (*Issue, error) {
	var i Issue
	var ec sql.NullString
	var ra, rv sql.NullInt64
	if err := sc.Scan(&i.ID, &i.AppID, &i.Fingerprint, &i.Title, &ec, &i.Status, &i.Regressed, &ra, &rv, &i.FirstSeen, &i.LastSeen,
		&i.EventCount, &i.UserCount, &i.Notes); err != nil {
		return nil, err
	}
	i.ExceptionClass, i.ResolvedAt, i.ResolvedVersionCode = strPtr(ec), intPtr(ra), intPtr(rv)
	return &i, nil
}

func GetIssue(db queryer, id int64) *Issue {
	i, err := scanIssue(db.QueryRow("SELECT "+issueCols+" FROM issues WHERE id = ?", id))
	if err != nil {
		return nil
	}
	return i
}

type StoreResult struct {
	Duplicate   bool
	IssueID     int64
	ReportRowID int64
	NewIssue    bool
	Regressed   bool
	Title       string
}

// StoreReport stores one report and updates its issue, in a single transaction.
//   - Grouping uses the deobfuscated trace when a mapping for that version is already uploaded,
//     so the same bug in different (differently obfuscated) builds lands in one issue.
//   - A resolved issue that gets a crash from a version NEWER than the one current at resolve time
//     is reopened and flagged "regressed". Crashes from old versions don't reopen it.
func StoreReport(db *sql.DB, app *App, r *ParsedReport) (*StoreResult, error) {
	now := nowMs()
	// Load the mapping before the transaction (the DB has a single connection).
	trace := r.StackTrace
	if m := GetMapping(db, app.ID, r.VersionCode); m != nil {
		trace = Retrace(r.StackTrace, m)
	}
	fp := ComputeFingerprint(trace, app.PackageName)

	res := &StoreResult{}
	err := inTx(db, func(tx *sql.Tx) error {
		if r.ReportID != nil {
			err := tx.QueryRow("SELECT id, issue_id FROM reports WHERE app_id = ? AND report_id = ?", app.ID, *r.ReportID).Scan(&res.ReportRowID, &res.IssueID)
			if err == nil {
				res.Duplicate = true
				return nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}

		issue, err := scanIssue(tx.QueryRow("SELECT "+issueCols+" FROM issues WHERE app_id = ? AND fingerprint = ?", app.ID, fp.Hash))
		if errors.Is(err, sql.ErrNoRows) {
			ins, err := tx.Exec("INSERT INTO issues (app_id, fingerprint, title, exception_class, first_seen, last_seen) VALUES (?, ?, ?, ?, ?, ?)",
				app.ID, fp.Hash, fp.Title, fp.ExceptionClass, now, now)
			if err != nil {
				return err
			}
			id, _ := ins.LastInsertId()
			issue = &Issue{ID: id, Title: fp.Title}
			res.NewIssue = true
		} else if err != nil {
			return err
		} else if issue.Status == "resolved" && r.VersionCode != nil &&
			(issue.ResolvedVersionCode == nil || *r.VersionCode > *issue.ResolvedVersionCode) {
			if _, err := tx.Exec("UPDATE issues SET status = 'open', regressed = 1, resolved_at = NULL WHERE id = ?", issue.ID); err != nil {
				return err
			}
			res.Regressed = true
		}
		res.IssueID, res.Title = issue.ID, issue.Title

		var userInc int64
		if r.InstallHash != nil {
			x, err := tx.Exec("INSERT OR IGNORE INTO issue_users (issue_id, install_hash) VALUES (?, ?)", issue.ID, *r.InstallHash)
			if err != nil {
				return err
			}
			userInc, _ = x.RowsAffected()
		}
		if _, err := tx.Exec("UPDATE issues SET event_count = event_count + 1, user_count = user_count + ?, last_seen = MAX(last_seen, ?) WHERE id = ?",
			userInc, now, issue.ID); err != nil {
			return err
		}
		if r.VersionCode != nil {
			if _, err := tx.Exec(`INSERT INTO issue_versions (issue_id, version_code, version_name, count, last_seen) VALUES (?, ?, ?, 1, ?)
				ON CONFLICT (issue_id, version_code) DO UPDATE SET count = count + 1, last_seen = excluded.last_seen,
				  version_name = COALESCE(excluded.version_name, version_name)`, issue.ID, *r.VersionCode, nullStr(r.VersionName), now); err != nil {
				return err
			}
		}

		custom, _ := json.Marshal(r.CustomData)
		var fg, silent any
		if r.Foreground != nil {
			fg = boolInt(*r.Foreground)
		}
		if r.IsSilent != nil {
			silent = boolInt(*r.IsSilent)
		}
		ins, err := tx.Exec(`INSERT INTO reports (app_id, issue_id, report_id, received_at, crash_at, version_code, version_name, android_version,
			  brand, model, thread, foreground, install_hash, is_silent, stack_trace, custom_data)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			app.ID, issue.ID, nullStr(r.ReportID), now, nullInt(r.CrashAt), nullInt(r.VersionCode), nullStr(r.VersionName), nullStr(r.AndroidVersion),
			nullStr(r.Brand), nullStr(r.Model), nullStr(r.Thread), fg, nullStr(r.InstallHash), silent, r.StackTrace, string(custom))
		if err != nil {
			return err
		}
		res.ReportRowID, _ = ins.LastInsertId()

		newer := r.VersionCode != nil && (app.LatestVersionCode == nil || *r.VersionCode >= *app.LatestVersionCode)
		_, err = tx.Exec(`UPDATE apps SET last_crash_at = MAX(COALESCE(last_crash_at, 0), ?),
			  latest_version_code = CASE WHEN ? THEN ? ELSE latest_version_code END,
			  latest_version_name = CASE WHEN ? THEN ? ELSE latest_version_name END
			WHERE id = ?`, now, boolInt(newer), nullInt(r.VersionCode), boolInt(newer), nullStr(r.VersionName), app.ID)
		return err
	})
	return res, err
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// SetIssueStatus changes an issue's status. Resolving remembers the newest version currently known.
func SetIssueStatus(db queryer, issueID int64, status string) error {
	if status == "resolved" {
		_, err := db.Exec(`UPDATE issues SET status = 'resolved', regressed = 0, resolved_at = ?,
			  resolved_version_code = (SELECT MAX(v) FROM (
			    SELECT latest_version_code AS v FROM apps WHERE apps.id = issues.app_id
			    UNION ALL SELECT MAX(version_code) FROM issue_versions WHERE issue_id = issues.id))
			WHERE id = ?`, nowMs(), issueID)
		return err
	}
	_, err := db.Exec("UPDATE issues SET status = ?, resolved_at = NULL, regressed = CASE WHEN ? = 'open' THEN regressed ELSE 0 END WHERE id = ?",
		status, status, issueID)
	return err
}

// ---- live events (Server-Sent Events) ---------------------------------------

// CrashEvent is pushed to open dashboards when a report arrives.
type CrashEvent struct {
	AppID     string `json:"appId"`
	AppName   string `json:"appName"`
	IssueID   int64  `json:"issueId"`
	ReportID  int64  `json:"reportId"`
	Title     string `json:"title"`
	NewIssue  bool   `json:"newIssue"`
	Regressed bool   `json:"regressed"`
	Device    string `json:"device"`
	Version   string `json:"version"`
	At        int64  `json:"at"`
}

// Bus is an in-process pub/sub for the live dashboard.
type Bus struct {
	mu   sync.Mutex
	subs map[chan CrashEvent]struct{}
}

func NewBus() *Bus { return &Bus{subs: map[chan CrashEvent]struct{}{}} }

func (b *Bus) Subscribe() chan CrashEvent {
	ch := make(chan CrashEvent, 32)
	b.mu.Lock()
	b.subs[ch] = struct{}{}
	b.mu.Unlock()
	return ch
}

func (b *Bus) Unsubscribe(ch chan CrashEvent) {
	b.mu.Lock()
	delete(b.subs, ch)
	b.mu.Unlock()
}

// Publish never blocks: a slow listener just misses events.
func (b *Bus) Publish(e CrashEvent) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.subs {
		select {
		case ch <- e:
		default:
		}
	}
}
