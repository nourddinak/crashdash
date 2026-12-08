package crashdash

import (
	"database/sql"
	"fmt"
	"strings"
)

const day = int64(24 * 3600_000)

type AppWithStats struct {
	App
	C24, C7, OpenIssues int64
}

func AppsWithStats(db queryer) []AppWithStats {
	now := nowMs()
	rows, err := db.Query(`SELECT `+prefixCols("a.", appCols)+`,
		  (SELECT count(*) FROM reports r WHERE r.app_id = a.id AND r.received_at >= ?),
		  (SELECT count(*) FROM reports r WHERE r.app_id = a.id AND r.received_at >= ?),
		  (SELECT count(*) FROM issues i WHERE i.app_id = a.id AND i.status = 'open')
		FROM apps a ORDER BY a.archived, lower(a.name)`, now-day, now-7*day)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []AppWithStats
	for rows.Next() {
		var x AppWithStats
		var vc, lc sql.NullInt64
		var vn sql.NullString
		if rows.Scan(&x.ID, &x.Name, &x.PackageName, &x.Archived, &vc, &vn, &lc, &x.CreatedAt, &x.IngestKeyHash, &x.UploadTokenHash,
			&x.C24, &x.C7, &x.OpenIssues) == nil {
			x.LatestVersionCode, x.LatestVersionName, x.LastCrashAt = intPtr(vc), strPtr(vn), intPtr(lc)
			out = append(out, x)
		}
	}
	return out
}

func prefixCols(prefix, cols string) string {
	parts := strings.Split(cols, ", ")
	for i, p := range parts {
		parts[i] = prefix + p
	}
	return strings.Join(parts, ", ")
}

// HourlyCounts are dense hourly crash counts for the last `days` days (optionally one app).
type HourlyCounts struct {
	Start  int64   `json:"start"`
	Counts []int64 `json:"counts"`
}

func GetHourlyCounts(db queryer, days int, appID string) HourlyCounts {
	hours := int64(days * 24)
	endHour := nowMs() / 3600_000
	startHour := endHour - hours + 1
	q := "SELECT CAST(received_at / 3600000 AS INTEGER) AS h, count(*) FROM reports WHERE received_at >= ?"
	args := []any{startHour * 3600_000}
	if appID != "" {
		q += " AND app_id = ?"
		args = append(args, appID)
	}
	counts := make([]int64, hours)
	rows, err := db.Query(q+" GROUP BY h", args...)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var h, n int64
			if rows.Scan(&h, &n) == nil {
				if i := h - startHour; i >= 0 && i < hours {
					counts[i] += n
				}
			}
		}
	}
	return HourlyCounts{Start: startHour * 3600_000, Counts: counts}
}

// DailyTotals are overall daily totals for the last `days` days (oldest first).
func DailyTotals(db queryer, days int, appID string) []int64 {
	h := GetHourlyCounts(db, days, appID)
	out := make([]int64, days)
	for i, n := range h.Counts {
		out[i/24] += n
	}
	return out
}

type FeedRow struct {
	ID             int64
	ReceivedAt     int64
	AppID, AppName string
	IssueID        int64
	Title          string
	Brand, Model   *string
	VersionName    *string
	AndroidVersion *string
}

func LatestCrashes(db queryer, limit int) []FeedRow {
	rows, err := db.Query(`SELECT r.id, r.received_at, r.app_id, a.name, r.issue_id, i.title, r.brand, r.model, r.version_name, r.android_version
		FROM reports r JOIN issues i ON i.id = r.issue_id JOIN apps a ON a.id = r.app_id
		ORDER BY r.received_at DESC, r.id DESC LIMIT ?`, limit)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []FeedRow
	for rows.Next() {
		var f FeedRow
		var b, m, vn, av sql.NullString
		if rows.Scan(&f.ID, &f.ReceivedAt, &f.AppID, &f.AppName, &f.IssueID, &f.Title, &b, &m, &vn, &av) == nil {
			f.Brand, f.Model, f.VersionName, f.AndroidVersion = strPtr(b), strPtr(m), strPtr(vn), strPtr(av)
			out = append(out, f)
		}
	}
	return out
}

type Kpis struct {
	C24, Prev24, C7, Prev7, Open, Regressed, New7, Users7 int64
}

// GetKpis returns the headline numbers, for all apps or one app.
func GetKpis(db queryer, appID string) Kpis {
	now := nowMs()
	filter, args := "", []any{}
	if appID != "" {
		filter, args = " AND app_id = ?", []any{appID}
	}
	cnt := func(from, to int64) int64 {
		return count(db, "SELECT count(*) FROM reports WHERE received_at >= ? AND received_at < ?"+filter, append([]any{from, to}, args...)...)
	}
	var k Kpis
	var open, reg, new7 sql.NullInt64
	db.QueryRow(`SELECT sum(status = 'open'), sum(status = 'open' AND regressed = 1), sum(first_seen >= ?) FROM issues WHERE 1 = 1`+filter,
		append([]any{now - 7*day}, args...)...).Scan(&open, &reg, &new7)
	k.Open, k.Regressed, k.New7 = open.Int64, reg.Int64, new7.Int64
	k.Users7 = count(db, "SELECT count(DISTINCT install_hash) FROM reports WHERE received_at >= ? AND install_hash IS NOT NULL"+filter,
		append([]any{now - 7*day}, args...)...)
	k.C24, k.Prev24 = cnt(now-day, now+1), cnt(now-2*day, now-day)
	k.C7, k.Prev7 = cnt(now-7*day, now+1), cnt(now-14*day, now-7*day)
	return k
}

// DailySeries returns daily counts (UTC days, oldest first) grouped by app_id or issue_id. Used for sparklines.
func DailySeries(db queryer, by string, days int, keys []string) map[string][]int64 {
	out := map[string][]int64{}
	if len(keys) == 0 || (by != "app_id" && by != "issue_id") {
		return out
	}
	for _, k := range keys {
		out[k] = make([]int64, days)
	}
	endDay := nowMs() / day
	startDay := endDay - int64(days) + 1
	args := []any{startDay * day}
	for _, k := range keys {
		args = append(args, k)
	}
	q := fmt.Sprintf(`SELECT CAST(%s AS TEXT) AS k, CAST(received_at / %d AS INTEGER) AS d, count(*) FROM reports
		WHERE received_at >= ? AND CAST(%s AS TEXT) IN (%s) GROUP BY k, d`, by, day, by, strings.TrimSuffix(strings.Repeat("?,", len(keys)), ","))
	rows, err := db.Query(q, args...)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var d, n int64
		if rows.Scan(&k, &d, &n) == nil {
			if arr, ok := out[k]; ok {
				if i := d - startDay; i >= 0 && i < int64(days) {
					arr[i] += n
				}
			}
		}
	}
	return out
}

type TopIssue struct {
	ID             int64
	Title, Status  string
	Regressed      bool
	AppID, AppName string
	Recent, Users  int64
}

// TopIssues are the issues with the most events in the last `days` days.
func TopIssues(db queryer, days, limit int, appID string) []TopIssue {
	q := `SELECT i.id, i.title, i.status, i.regressed, i.app_id, a.name, i.user_count, count(r.id) AS recent
		FROM reports r JOIN issues i ON i.id = r.issue_id JOIN apps a ON a.id = i.app_id
		WHERE r.received_at >= ?`
	args := []any{nowMs() - int64(days)*day}
	if appID != "" {
		q += " AND r.app_id = ?"
		args = append(args, appID)
	}
	q += " AND i.status != 'ignored' GROUP BY i.id ORDER BY recent DESC LIMIT ?"
	rows, err := db.Query(q, append(args, limit)...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []TopIssue
	for rows.Next() {
		var t TopIssue
		if rows.Scan(&t.ID, &t.Title, &t.Status, &t.Regressed, &t.AppID, &t.AppName, &t.Users, &t.Recent) == nil {
			out = append(out, t)
		}
	}
	return out
}

type SidebarApp struct {
	ID, Name   string
	Archived   bool
	OpenIssues int64
	C24        int64
}

func SidebarApps(db queryer) []SidebarApp {
	rows, err := db.Query(`SELECT a.id, a.name, a.archived,
		  (SELECT count(*) FROM issues i WHERE i.app_id = a.id AND i.status = 'open'),
		  (SELECT count(*) FROM reports r WHERE r.app_id = a.id AND r.received_at >= ?)
		FROM apps a ORDER BY a.archived, lower(a.name)`, nowMs()-day)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []SidebarApp
	for rows.Next() {
		var s SidebarApp
		if rows.Scan(&s.ID, &s.Name, &s.Archived, &s.OpenIssues, &s.C24) == nil {
			out = append(out, s)
		}
	}
	return out
}

// labelCount is one row of a breakdown ("Pixel 8" — 12).
type labelCount struct {
	Label string
	Count int64
}

func labelCounts(db queryer, query string, args ...any) []labelCount {
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []labelCount
	for rows.Next() {
		var l sql.NullString
		var n int64
		if rows.Scan(&l, &n) == nil {
			out = append(out, labelCount{l.String, n})
		}
	}
	return out
}
