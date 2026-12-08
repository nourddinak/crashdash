package crashdash

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Report is one stored crash report.
type Report struct {
	ID                          int64
	AppID                       string
	IssueID                     int64
	ReportID                    *string
	ReceivedAt                  int64
	CrashAt, VersionCode        *int64
	VersionName, AndroidVersion *string
	Brand, Model, Thread        *string
	Foreground                  *int64
	InstallHash                 *string
	IsSilent                    *int64
	StackTrace, CustomData      string
}

const reportCols = "id, app_id, issue_id, report_id, received_at, crash_at, version_code, version_name, android_version, brand, model, thread, foreground, install_hash, is_silent, stack_trace, custom_data"

func scanReport(sc interface{ Scan(...any) error }) (*Report, error) {
	var r Report
	var rid, vn, av, b, m, th, ih sql.NullString
	var ca, vc, fg, sil sql.NullInt64
	if err := sc.Scan(&r.ID, &r.AppID, &r.IssueID, &rid, &r.ReceivedAt, &ca, &vc, &vn, &av, &b, &m, &th, &fg, &ih, &sil, &r.StackTrace, &r.CustomData); err != nil {
		return nil, err
	}
	r.ReportID, r.CrashAt, r.VersionCode, r.VersionName, r.AndroidVersion = strPtr(rid), intPtr(ca), intPtr(vc), strPtr(vn), strPtr(av)
	r.Brand, r.Model, r.Thread, r.Foreground, r.InstallHash, r.IsSilent = strPtr(b), strPtr(m), strPtr(th), intPtr(fg), strPtr(ih), intPtr(sil)
	return &r, nil
}

func queryReports(db queryer, q string, args ...any) []*Report {
	rows, err := db.Query(q, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []*Report
	for rows.Next() {
		if r, err := scanReport(rows); err == nil {
			out = append(out, r)
		}
	}
	return out
}

// splitTitle splits "pkg.SomeException: message" into class, short class name and message.
func splitTitle(title string) (cls, short, msg string) {
	cls = title
	if i := strings.Index(title, ": "); i > 0 {
		cls, msg = title[:i], title[i+2:]
	}
	short = cls[strings.LastIndex(cls, ".")+1:]
	return
}

func issueTitle(title, href string) HTML {
	cls, short, msg := splitTitle(title)
	inner := H(`<span class="ex" title="%s">%s</span>%s`, cls, short, If(msg != "", H(`<span class="msg">%s</span>`, msg)))
	if href != "" {
		return H(`<a class="issue-link" href="%s">%s</a>`, href, inner)
	}
	return H(`<span class="issue-link">%s</span>`, inner)
}

var (
	atLineRe   = regexp.MustCompile(`^\s*at `)
	atPartsRe  = regexp.MustCompile(`^(\s*at )([^(]+)(\(.*\))?$`)
	moreLineRe = regexp.MustCompile(`^\s*\.\.\. \d+ more`)
)

// highlightTrace adds classes to exception headers and frames. Text stays escaped.
func highlightTrace(text string) HTML {
	var b strings.Builder
	for _, line := range strings.Split(text, "\n") {
		switch {
		case atLineRe.MatchString(line) && atPartsRe.MatchString(line):
			m := atPartsRe.FindStringSubmatch(line)
			b.WriteString(string(H("<span class=\"fr\">%s<b>%s</b><i>%s</i></span>\n", m[1], m[2], m[3])))
		case moreLineRe.MatchString(line):
			b.WriteString(string(H("<span class=\"more\">%s</span>\n", line)))
		default:
			b.WriteString(string(H("<span class=\"hd\">%s</span>\n", line)))
		}
	}
	return HTML(b.String())
}

func (s *Server) traceBlock(r *Report) HTML {
	deob, ok := Deobfuscate(s.DB, r.AppID, r.VersionCode, r.StackTrace)
	id := fmt.Sprintf("trace-%d", r.ID)
	var chip HTML
	if ok {
		chip = H(`<span class="chip ok">%sDeobfuscated</span>`, Icon("check"))
	} else {
		vc := "?"
		if r.VersionCode != nil {
			vc = strconv.FormatInt(*r.VersionCode, 10)
		}
		chip = H(`<span class="chip">%sRaw %s</span>`, Icon("code"), Tip("No mapping uploaded for version code "+vc))
	}
	shown := r.StackTrace
	var orig HTML
	if ok {
		shown = deob
		orig = H(`<details class="orig"><summary>%sOriginal (obfuscated)</summary><pre class="trace">%s</pre></details>`, Icon("eye-off"), r.StackTrace)
	}
	return H(`<div class="trace-tools">%s
    <button type="button" class="btn ghost sm copy" data-copy="%s" title="Copy stack trace">%s<span class="btn-text">Copy</span></button>
  </div><pre class="trace" id="%s">%s</pre>%s`, chip, id, Icon("copy"), id, highlightTrace(shown), orig)
}

func feedList(rows []FeedRow) HTML {
	if len(rows) == 0 {
		return Empty("zap", "No crashes yet", "New crashes appear here instantly.")
	}
	return H(`<ul class="feed" id="feed">%s</ul>`, Each(rows, func(r FeedRow) HTML {
		dev := Device(r.Brand, r.Model)
		if dev == "" {
			dev = "?"
		}
		return H(`<li>%s<div class="feed-main">%s
        <div class="meta">%s%s %s%s %s%s</div></div>%s</li>`,
			AppAvatar(r.AppID, r.AppName, "sm"), issueTitle(r.Title, fmt.Sprintf("/issues/%d", r.IssueID)),
			Icon("phone"), dev, Icon("cpu"), deref(r.AndroidVersion, "?"), Icon("layers"), deref(r.VersionName, "?"), TimeTag(r.ReceivedAt, "relative"))
	}))
}

const pageSize = 50

func (s *Server) dashboardRoutes() {
	m := s.mux
	m.HandleFunc("GET /{$}", s.full(s.overview))
	m.HandleFunc("GET /issues/{id}", s.full(s.issuePage))
	m.HandleFunc("POST /issues/{id}/status", s.full(func(w http.ResponseWriter, r *http.Request, _ *Session) {
		id, ok := pathInt(r, "id")
		status := r.PostForm.Get("status")
		if status != "open" && status != "resolved" && status != "ignored" {
			http.Error(w, "Bad status", 400)
			return
		}
		if !ok || GetIssue(s.DB, id) == nil {
			s.notFound(w, r)
			return
		}
		SetIssueStatus(s.DB, id, status)
		redirect(w, r, fmt.Sprintf("/issues/%d", id))
	}))
	m.HandleFunc("POST /issues/{id}/notes", s.full(func(w http.ResponseWriter, r *http.Request, _ *Session) {
		id, _ := pathInt(r, "id")
		s.DB.Exec("UPDATE issues SET notes = ? WHERE id = ?", truncRunes(r.PostForm.Get("notes"), 20000), id)
		redirect(w, r, fmt.Sprintf("/issues/%d", id))
	}))
	m.HandleFunc("GET /reports/{id}", s.full(s.reportPage))
	m.HandleFunc("GET /audit", s.full(s.auditPage))
}

func (s *Server) overview(w http.ResponseWriter, r *http.Request, _ *Session) {
	db := s.DB
	k := GetKpis(db, "")
	apps := AppsWithStats(db)
	ids := make([]string, len(apps))
	for i, a := range apps {
		ids[i] = a.ID
	}
	series := DailySeries(db, "app_id", 14, ids)
	top := TopIssues(db, 7, 8, "")

	var appCards HTML
	if len(apps) > 0 {
		appCards = H(`<div class="app-grid">%s<a class="app-card add" href="/apps/new">%s<span>Add app</span></a></div>`,
			Each(apps, func(a AppWithStats) HTML {
				dim, hot := "", ""
				if a.Archived {
					dim = " dim"
				}
				if a.OpenIssues > 0 {
					hot = "hot"
				}
				return H(`<a class="app-card%s" href="/apps/%s">
          <div class="app-card-head">%s<div><strong>%s</strong><span class="muted small mono">%s</span></div>%s</div>
          %s
          <div class="app-card-stats">
            <span title="Crashes 24h">%s<b>%s</b></span>
            <span title="Crashes 7 days">%s<b>%s</b></span>
            <span title="Open issues" class="%s">%s<b>%s</b></span>
            <span title="Latest version">%s%s</span>
          </div>
          <div class="muted small">%s %s</div>
        </a>`, dim, a.ID, AppAvatar(a.ID, a.Name, ""), a.Name, a.PackageName, If(a.Archived, H(`<span class="chip">%s</span>`, Icon("archive"))),
					Sparkline(series[a.ID], ""), Icon("activity"), a.C24, Icon("calendar"), a.C7, hot, Icon("alert"), a.OpenIssues,
					Icon("layers"), deref(a.LatestVersionName, "—"), Icon("clock"), TimePtr(a.LastCrashAt, "relative"))
			}), Icon("plus", "big"))
	} else {
		appCards = Empty("box", "No apps yet", H(`<a class="btn primary" href="/apps/new">%sAdd your first app</a>`, Icon("plus")))
	}

	var topBody HTML
	if len(top) > 0 {
		topBody = H(`<ol class="top-list">%s</ol>`, Each(top, func(t TopIssue) HTML {
			return H(`<li>%s<div class="feed-main">%s<div class="meta">%s %s%s</div></div><span class="pill">%s</span></li>`,
				AppAvatar(t.AppID, t.AppName, "sm"), issueTitle(t.Title, fmt.Sprintf("/issues/%d", t.ID)), StatusBadge(t.Status, t.Regressed),
				Icon("users"), t.Users, t.Recent)
		}))
	} else {
		topBody = Empty("check-circle", "Nothing this week", nil)
	}

	tone := func(n int64, t string) string {
		if n > 0 {
			return t
		}
		return ""
	}
	s.render(w, r, 200, LayoutOpts{Title: "Overview", Active: "overview", Body: H(`
    <div class="stats">%s%s%s%s%s%s</div>
    %s
    <div class="cols">
      <div>%s</div>
      <div>%s%s</div>
    </div>`,
		Stat(StatOpts{Icon: "activity", Label: "Crashes 24h", Value: k.C24, Delta: PctDelta(k.C24, k.Prev24), Spark: DailyTotals(db, 14, ""), Hint: "Change vs the 24 hours before"}),
		Stat(StatOpts{Icon: "calendar", Label: "Crashes 7d", Value: k.C7, Delta: PctDelta(k.C7, k.Prev7), Hint: "Change vs the 7 days before"}),
		Stat(StatOpts{Icon: "alert", Label: "Open issues", Value: k.Open, Tone: tone(k.Open, "warn")}),
		Stat(StatOpts{Icon: "flag", Label: "Regressed", Value: k.Regressed, Tone: tone(k.Regressed, "bad"), Hint: "Resolved issues that came back in a newer version"}),
		Stat(StatOpts{Icon: "sparkle", Label: "New issues 7d", Value: k.New7}),
		Stat(StatOpts{Icon: "users", Label: "Users hit 7d", Value: k.Users7, Hint: "Distinct installations that crashed"}),
		Card(CardOpts{Title: "Crashes / day", Ic: "activity", Tip: "Last 30 days, in your time zone", Body: Chart(GetHourlyCounts(db, 30, ""), "chart")}),
		Card(CardOpts{Title: "Apps", Ic: "grid", Actions: H(`<a class="btn ghost sm" href="/apps/new">%s<span class="btn-text">Add</span></a>`, Icon("plus")), Body: appCards}),
		Card(CardOpts{Title: "Top issues", Ic: "trend-up", Tip: "Most events in the last 7 days", Body: topBody}),
		Card(CardOpts{Title: "Live feed", Ic: "zap", Tip: "Updates instantly as crashes arrive", Body: feedList(LatestCrashes(db, 20))}),
	)})
}

func (s *Server) issuePage(w http.ResponseWriter, r *http.Request, sess *Session) {
	db := s.DB
	id, ok := pathInt(r, "id")
	issue := GetIssue(db, id)
	if !ok || issue == nil {
		s.notFound(w, r)
		return
	}
	a := GetApp(db, issue.AppID)
	page := pageParam(r)
	latest := queryReports(db, "SELECT "+reportCols+" FROM reports WHERE issue_id = ? ORDER BY received_at DESC, id DESC LIMIT 1", id)
	events := queryReports(db, "SELECT "+reportCols+" FROM reports WHERE issue_id = ? ORDER BY received_at DESC, id DESC LIMIT ? OFFSET ?", id, pageSize+1, (page-1)*pageSize)
	stored := count(db, "SELECT count(*) FROM reports WHERE issue_id = ?", id)

	type ver struct {
		code  int64
		name  *string
		count int64
	}
	var versions []ver
	if rows, err := db.Query("SELECT version_code, version_name, count FROM issue_versions WHERE issue_id = ? ORDER BY version_code DESC", id); err == nil {
		for rows.Next() {
			var v ver
			var n sql.NullString
			if rows.Scan(&v.code, &n, &v.count) == nil {
				v.name = strPtr(n)
				versions = append(versions, v)
			}
		}
		rows.Close()
	}
	group := func(col string) []labelCount {
		return labelCounts(db, "SELECT "+col+" AS label, count(*) AS n FROM reports WHERE issue_id = ? GROUP BY label ORDER BY n DESC LIMIT 6", id)
	}
	// Custom data breakdowns, per key.
	customByKey := map[string][]labelCount{}
	var customKeys []string
	if rows, err := db.Query(`SELECT j.key, j.value, count(*) AS n FROM reports r, json_each(r.custom_data) j
		WHERE r.issue_id = ? GROUP BY j.key, j.value ORDER BY j.key, n DESC`, id); err == nil {
		for rows.Next() {
			var k string
			var v sql.NullString
			var n int64
			if rows.Scan(&k, &v, &n) != nil {
				continue
			}
			if k == "foreground" || k == "app_in_foreground" || k == "is_foreground" {
				continue // shown as "State"
			}
			if _, seen := customByKey[k]; !seen {
				customKeys = append(customKeys, k)
			}
			if len(customByKey[k]) < 6 {
				customByKey[k] = append(customByKey[k], labelCount{v.String, n})
			}
		}
		rows.Close()
	}
	sort.Strings(customKeys)

	csrf := sess.CSRFToken
	spark := DailySeries(db, "issue_id", 30, []string{strconv.FormatInt(id, 10)})[strconv.FormatInt(id, 10)]
	cls, short, msg := splitTitle(issue.Title)
	act := func(st, ic, label, c string) HTML {
		if issue.Status == st {
			return ""
		}
		return IconPost(fmt.Sprintf("/issues/%d/status", id), csrf, ic, label, c, "", "status", st)
	}
	var verNames []string
	var verRows []labelCount
	for i, v := range versions {
		name := deref(v.name, strconv.FormatInt(v.code, 10))
		verNames = append(verNames, name)
		if i < 6 {
			verRows = append(verRows, labelCount{fmt.Sprintf("%s (%d)", deref(v.name, "?"), v.code), v.count})
		}
	}
	var resolvedNote HTML
	if issue.Status == "resolved" && issue.ResolvedVersionCode != nil {
		resolvedNote = H(`<div class="flash ok">%s<span>Resolved at version code %s — reopens on a crash from a newer version.</span></div>`,
			Icon("check-circle"), *issue.ResolvedVersionCode)
	}
	var trace HTML
	if len(latest) > 0 {
		trace = s.traceBlock(latest[0])
	} else {
		trace = Empty("database", "Reports expired", "Removed by retention; counts are kept.")
	}
	shown := events
	if len(shown) > pageSize {
		shown = shown[:pageSize]
	}
	heading := msg
	if heading == "" {
		heading = short
	}
	var customBds []HTML
	for _, k := range customKeys {
		customBds = append(customBds, Breakdown(k, "box", customByKey[k], stored))
	}
	s.render(w, r, 200, LayoutOpts{Title: short, Active: a.ID, Crumbs: []Crumb{{a.Name, "/apps/" + a.ID}}, Body: H(`
    <div class="page-head">
      <div class="ph-main">
        <div class="ph-badges">%s<span class="chip mono" title="Exception class">%s</span></div>
        <h1 class="issue-h1">%s</h1>
      </div>
      <div class="ph-actions">%s%s%s</div>
    </div>
    <div class="stats">%s%s%s
      <div class="stat"><div class="stat-top"><span class="stat-icon">%s</span><span class="stat-label">First seen</span></div><div class="stat-value sm">%s</div></div>
      <div class="stat"><div class="stat-top"><span class="stat-icon">%s</span><span class="stat-label">Last seen</span></div><div class="stat-value sm">%s</div></div>
    </div>
    %s%s%s
    <div class="cols wide-left">%s%s</div>`,
		StatusBadge(issue.Status, issue.Regressed), cls, heading,
		act("resolved", "check", "Resolve", "primary"), act("open", "rotate", "Reopen", ""), act("ignored", "eye-off", "Ignore", "ghost"),
		Stat(StatOpts{Icon: "activity", Label: "Events", Value: issue.EventCount, Spark: spark}),
		Stat(StatOpts{Icon: "users", Label: "Users", Value: issue.UserCount, Hint: "Distinct installations"}),
		Stat(StatOpts{Icon: "layers", Label: "Versions", Value: len(versions), Hint: strings.Join(verNames, ", ")}),
		Icon("sparkle"), TimeTag(issue.FirstSeen, "relative"), Icon("clock"), TimeTag(issue.LastSeen, "relative"),
		resolvedNote,
		Card(CardOpts{Title: "Stack trace", Ic: "terminal", Tip: "From the latest event", Body: trace}),
		Card(CardOpts{Title: "Breakdown", Ic: "filter", Tip: fmt.Sprintf("Based on %d stored reports (app versions: all time)", stored), Body: H(`<div class="bd-grid">%s%s%s%s%s</div>`,
			Breakdown("Devices", "phone", group("COALESCE(NULLIF(trim(COALESCE(brand,'') || ' ' || COALESCE(model,'')), ''), '?')"), stored),
			Breakdown("Android", "cpu", group("COALESCE(android_version, '?')"), stored),
			Breakdown("App version", "layers", verRows, issue.EventCount),
			Breakdown("State", "monitor", group("CASE foreground WHEN 1 THEN 'foreground' WHEN 0 THEN 'background' ELSE 'unknown' END"), stored),
			customBds)}),
		Card(CardOpts{Title: "Events", Ic: "list", Tip: fmt.Sprintf("%d stored — older ones removed by retention", stored), Body: H(`<table class="list">
        <thead><tr><th>%s</th><th>%s</th><th>%s</th><th>%s</th><th></th></tr></thead>
        <tbody>%s</tbody></table>%s`, Icon("clock"), Icon("phone"), Icon("cpu"), Icon("layers"),
			Each(shown, func(x *Report) HTML {
				return H(`<tr class="rowlink"><td>%s</td><td>%s</td><td>%s</td><td>%s <span class="muted">%s</span></td>
            <td class="r"><a class="icon-btn sm" href="/reports/%s" title="Open report">%s</a></td></tr>`,
					TimeTag(x.ReceivedAt, "datetime"), Device(x.Brand, x.Model), x.AndroidVersion, x.VersionName, x.VersionCode, x.ID, Icon("chevron-right"))
			}), Pager(fmt.Sprintf("/issues/%d", id), page, len(events) > pageSize))}),
		Card(CardOpts{Title: "Notes", Ic: "pencil", Body: H(`<form method="post" action="/issues/%s/notes" class="stack">%s
        <textarea name="notes" rows="6" maxlength="20000" placeholder="Cause, fix, links…">%s</textarea>
        <button type="submit" class="btn">%sSave</button></form>`, id, CSRFField(csrf), issue.Notes, Icon("check"))}),
	)})
}

func (s *Server) reportPage(w http.ResponseWriter, r *http.Request, _ *Session) {
	id, _ := pathInt(r, "id")
	reps := queryReports(s.DB, "SELECT "+reportCols+" FROM reports WHERE id = ?", id)
	if len(reps) == 0 {
		s.notFound(w, r)
		return
	}
	rep := reps[0]
	a := GetApp(s.DB, rep.AppID)
	issue := GetIssue(s.DB, rep.IssueID)
	_, short, _ := splitTitle(issue.Title)
	custom := map[string]string{}
	json.Unmarshal([]byte(rep.CustomData), &custom)
	keys := make([]string, 0, len(custom))
	for k := range custom {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fact := func(ic, label string, v any) HTML {
		if v == nil || v == "" || v == (*string)(nil) {
			v = "—"
		}
		return H(`<div class="fact">%s<span class="fact-label">%s</span><span class="fact-value">%s</span></div>`, Icon(ic), label, v)
	}
	ver := fmt.Sprintf("%s (%s)", deref(rep.VersionName, "?"), func() string {
		if rep.VersionCode == nil {
			return "?"
		}
		return strconv.FormatInt(*rep.VersionCode, 10)
	}())
	var state, handled any
	if rep.Foreground != nil {
		state = map[bool]string{true: "foreground", false: "background"}[*rep.Foreground == 1]
	}
	if rep.IsSilent != nil {
		handled = map[bool]string{true: "yes (silent)", false: "no (crash)"}[*rep.IsSilent == 1]
	}
	var customBody HTML
	if len(keys) > 0 {
		customBody = H(`<div class="facts">%s</div>`, Each(keys, func(k string) HTML { return fact("chevron-right", k, custom[k]) }))
	} else {
		customBody = Empty("box", "None", nil)
	}
	s.render(w, r, 200, LayoutOpts{Title: fmt.Sprintf("Report #%d", rep.ID), Active: a.ID,
		Crumbs: []Crumb{{a.Name, "/apps/" + a.ID}, {short, fmt.Sprintf("/issues/%d", rep.IssueID)}},
		Body: H(`<div class="cols">%s%s</div>%s`,
			Card(CardOpts{Title: "Details", Ic: "file", Body: H(`<div class="facts">%s%s%s%s%s%s%s%s</div>`,
				fact("clock", "Received", TimeTag(rep.ReceivedAt, "datetime")), fact("calendar", "Crashed", TimePtr(rep.CrashAt, "datetime")),
				fact("layers", "Version", ver), fact("cpu", "Android", rep.AndroidVersion), fact("phone", "Device", Device(rep.Brand, rep.Model)),
				fact("list", "Thread", rep.Thread), fact("monitor", "State", state), fact("info", "Handled", handled))}),
			Card(CardOpts{Title: "Custom data", Ic: "box", Body: customBody}),
			Card(CardOpts{Title: "Stack trace", Ic: "terminal", Body: s.traceBlock(rep)}))})
}

func auditIcon(e string) string {
	switch {
	case strings.Contains(e, "fail") || strings.Contains(e, "locked") || strings.Contains(e, "rate_limited"):
		return "alert"
	case strings.HasPrefix(e, "login") || e == "logout":
		return "user"
	case strings.HasPrefix(e, "2fa") || strings.HasPrefix(e, "password") || strings.HasPrefix(e, "sessions"):
		return "lock"
	case strings.Contains(e, "key") || strings.Contains(e, "token"):
		return "key"
	case strings.HasPrefix(e, "mapping"):
		return "upload"
	case strings.HasPrefix(e, "app"):
		return "box"
	case strings.HasPrefix(e, "update"):
		return "sparkle"
	}
	return "info"
}

func (s *Server) auditPage(w http.ResponseWriter, r *http.Request, _ *Session) {
	page := pageParam(r)
	type row struct {
		at         int64
		event      string
		ip, detail sql.NullString
	}
	var rows []row
	if q, err := s.DB.Query("SELECT at, event, ip, detail FROM audit_log ORDER BY id DESC LIMIT ? OFFSET ?", 101, (page-1)*100); err == nil {
		for q.Next() {
			var x row
			if q.Scan(&x.at, &x.event, &x.ip, &x.detail) == nil {
				rows = append(rows, x)
			}
		}
		q.Close()
	}
	shown := rows
	if len(shown) > 100 {
		shown = shown[:100]
	}
	s.render(w, r, 200, LayoutOpts{Title: "Audit log", Active: "audit", Body: Card(CardOpts{Title: "Audit log", Ic: "shield",
		Tip: "Logins, 2FA, password, app, key and update changes. Kept 1 year.",
		Body: H(`<table class="list audit">
      <thead><tr><th></th><th>Event</th><th>When</th><th>IP</th><th>Details</th></tr></thead>
      <tbody>%s</tbody></table>%s`, Each(shown, func(x row) HTML {
			ic := auditIcon(x.event)
			cls := ""
			if ic == "alert" {
				cls = "warn"
			}
			return H(`<tr class="%s"><td class="ev-ic">%s</td><td class="mono">%s</td><td>%s</td><td class="mono muted">%s</td><td class="small mono muted">%s</td></tr>`,
				cls, Icon(ic), x.event, TimeTag(x.at, "datetime"), x.ip.String, x.detail.String)
		}), Pager("/audit", page, len(rows) > 100))})})
}
