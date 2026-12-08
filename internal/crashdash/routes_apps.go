package crashdash

import (
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var packageRe = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]*(\.[a-zA-Z][a-zA-Z0-9_]*)+$`)

func validName(s string) (string, bool) {
	v := strings.TrimSpace(s)
	return v, len([]rune(v)) >= 1 && len([]rune(v)) <= 100
}

func validPackage(s string) (string, bool) {
	v := strings.TrimSpace(s)
	return v, len(v) <= 255 && packageRe.MatchString(v)
}

func appForm(csrf, action, name, pkg, submit, errMsg string) HTML {
	return H(`<form method="post" action="%s" class="stack">
    %s%s
    <label><span>%sName</span><input name="name" required maxlength="100" placeholder="My App" value="%s" /></label>
    <label><span>%sPackage %s</span>
      <input name="package_name" class="mono" required maxlength="255" placeholder="com.example.myapp" value="%s" /></label>
    <button type="submit" class="btn primary">%s%s</button>
  </form>`, action, CSRFField(csrf), errBox(errMsg), Icon("box"), name, Icon("code"),
		Tip("The applicationId from build.gradle, e.g. com.example.myapp. Debug suffixes like .debug are accepted automatically."), pkg, Icon("check"), submit)
}

func secretRow(id, ic, label, value, hint string) HTML {
	return H(`<div class="secret-row">
    <span class="secret-label">%s%s%s</span>
    <code id="%s" class="mono">%s</code>
    <button type="button" class="icon-btn copy" data-copy="%s" title="Copy" aria-label="Copy %s">%s</button>
  </div>`, Icon(ic), label, Tip(hint), id, value, id, label, Icon("copy"))
}

func (s *Server) secretsPage(appID, name, pkg, ingestKey, uploadToken string) HTML {
	prompt := AgentPrompt(PromptValues{SiteURL: s.Cfg.PublicURL, AppName: name, PackageName: pkg, AppID: appID,
		IngestKey: ingestKey, UploadToken: uploadToken, RetentionDays: s.Cfg.RetentionDays})
	return H(`
    <div class="page-head">
      <div class="ph-main"><div class="ph-title">%s<div><h1>%s</h1><span class="muted mono small">%s</span></div></div></div>
      <div class="ph-actions"><a class="btn" href="/apps/%s">Open app%s</a></div>
    </div>
    <div class="flash error">%s<span><b>Shown once.</b> Copy now — lost keys can only be rotated.</span></div>
    %s%s`, AppAvatar(appID, name, "lg"), name, pkg, appID, Icon("chevron-right"), Icon("lock"),
		Card(CardOpts{Title: "Keys", Ic: "key", Body: H("%s%s%s",
			secretRow("s-app", "box", "App ID", appID, "HTTP Basic login for ingest and mapping upload"),
			secretRow("s-ingest", "zap", "Ingest key", ingestKey, "Can only SEND crash reports. Ends up inside the APK, so treat as public-ish."),
			secretRow("s-upload", "upload", "Upload token", uploadToken, "Uploads mapping.txt files. Secret: local.properties or a CI secret, never git."))}),
		Card(CardOpts{Title: "Agent setup prompt", Ic: "sparkle",
			Tip:     "Paste into an AI coding agent (e.g. Claude Code) running inside the Android project. It adds ACRA, the settings switch, custom data, optional Crashlytics and mapping upload.",
			Actions: H(`<button type="button" class="btn primary copy" data-copy="agent-prompt">%sCopy prompt</button>`, Icon("copy")),
			Body:    H(`<textarea id="agent-prompt" class="prompt" readonly rows="18">%s</textarea>`, prompt)}))
}

type keyPair struct{ ingestKey, uploadToken, ingestHash, uploadHash string }

func newKeyPair() keyPair {
	k := keyPair{ingestKey: RandomToken(32), uploadToken: RandomToken(32)}
	k.ingestHash, k.uploadHash = SHA256Hex(k.ingestKey), SHA256Hex(k.uploadToken)
	return k
}

func (s *Server) newAppPage(csrf, name, pkg, errMsg string) HTML {
	return H(`<div class="narrow">%s</div>`, Card(CardOpts{Title: "Add app", Ic: "plus", Body: H(`<div class="steps">
      <span class="step on">%sDetails</span>%s
      <span class="step">%sKeys</span>%s
      <span class="step">%sAgent prompt</span>
    </div>%s`, Icon("box"), Icon("chevron-right", "sep"), Icon("key"), Icon("chevron-right", "sep"), Icon("sparkle"),
		appForm(csrf, "/apps", name, pkg, "Create app", errMsg))}))
}

// appHandler loads the {id} app or answers 404.
func (s *Server) appHandler(h func(http.ResponseWriter, *http.Request, *Session, *App)) http.HandlerFunc {
	return s.full(func(w http.ResponseWriter, r *http.Request, sess *Session) {
		a := GetApp(s.DB, r.PathValue("id"))
		if a == nil {
			s.notFound(w, r)
			return
		}
		h(w, r, sess, a)
	})
}

func (s *Server) appRoutes() {
	m := s.mux
	m.HandleFunc("GET /apps/new", s.full(func(w http.ResponseWriter, r *http.Request, sess *Session) {
		s.render(w, r, 200, LayoutOpts{Title: "Add app", Active: "new", Body: s.newAppPage(sess.CSRFToken, "", "", "")})
	}))

	m.HandleFunc("POST /apps", s.full(func(w http.ResponseWriter, r *http.Request, sess *Session) {
		name, okN := validName(r.PostForm.Get("name"))
		pkg, okP := validPackage(r.PostForm.Get("package_name"))
		if !okN || !okP {
			s.render(w, r, 400, LayoutOpts{Title: "Add app", Active: "new",
				Body: s.newAppPage(sess.CSRFToken, r.PostForm.Get("name"), r.PostForm.Get("package_name"), "Enter a name and a valid package name like com.example.app.")})
			return
		}
		id := RandomHex(8)
		k := newKeyPair()
		if _, err := s.DB.Exec("INSERT INTO apps (id, name, package_name, ingest_key_hash, upload_token_hash, created_at) VALUES (?, ?, ?, ?, ?, ?)",
			id, name, pkg, k.ingestHash, k.uploadHash, nowMs()); err != nil {
			s.errorPage(w, r, 500, "Internal error")
			return
		}
		Audit(s.DB, "app.created", s.ClientIP(r), map[string]any{"app": id, "name": name, "package": pkg})
		s.render(w, r, 200, LayoutOpts{Title: "App created", Active: id, Body: s.secretsPage(id, name, pkg, k.ingestKey, k.uploadToken)})
	}))

	m.HandleFunc("GET /apps/{id}", s.appHandler(s.appPage))
	m.HandleFunc("GET /apps/{id}/settings", s.appHandler(s.appSettingsPage))

	m.HandleFunc("POST /apps/{id}/rename", s.appHandler(func(w http.ResponseWriter, r *http.Request, _ *Session, a *App) {
		name, okN := validName(r.PostForm.Get("name"))
		pkg, okP := validPackage(r.PostForm.Get("package_name"))
		if !okN || !okP {
			http.Error(w, "Invalid name or package name", 400)
			return
		}
		s.DB.Exec("UPDATE apps SET name = ?, package_name = ? WHERE id = ?", name, pkg, a.ID)
		Audit(s.DB, "app.renamed", s.ClientIP(r), map[string]any{"app": a.ID, "from": a.Name, "to": name, "package": pkg})
		redirect(w, r, "/apps/"+a.ID+"/settings")
	}))

	for _, x := range []struct {
		action   string
		archived int
	}{{"archive", 1}, {"unarchive", 0}} {
		m.HandleFunc("POST /apps/{id}/"+x.action, s.appHandler(func(w http.ResponseWriter, r *http.Request, _ *Session, a *App) {
			s.DB.Exec("UPDATE apps SET archived = ? WHERE id = ?", x.archived, a.ID)
			Audit(s.DB, "app."+x.action+"d", s.ClientIP(r), map[string]any{"app": a.ID})
			redirect(w, r, "/apps/"+a.ID+"/settings")
		}))
	}

	m.HandleFunc("POST /apps/{id}/delete", s.appHandler(func(w http.ResponseWriter, r *http.Request, _ *Session, a *App) {
		if strings.TrimSpace(r.PostForm.Get("confirm")) != a.Name {
			s.render(w, r, 400, LayoutOpts{Title: "Not deleted", Active: a.ID, Body: Empty("alert", "Name did not match — nothing deleted",
				H(`<a class="btn" href="/apps/%s/settings">%sBack</a>`, a.ID, Icon("chevron-left")))})
			return
		}
		s.DB.Exec("DELETE FROM apps WHERE id = ?", a.ID) // cascades to issues, reports, mappings
		Audit(s.DB, "app.deleted", s.ClientIP(r), map[string]any{"app": a.ID, "name": a.Name})
		redirect(w, r, "/")
	}))

	oneSecret := func(a *App, label, ic, value, hint string) HTML {
		return H(`<div class="narrow">
      <div class="flash error">%s<span><b>Shown once.</b> The old one no longer works.</span></div>
      %s</div>`, Icon("lock"), Card(CardOpts{Title: "New " + label, Ic: ic, Body: H(`%s<p><a class="btn ghost" href="/apps/%s/settings">%sBack</a></p>`,
			secretRow("k", ic, label, value, hint), a.ID, Icon("chevron-left"))}))
	}

	m.HandleFunc("POST /apps/{id}/rotate-ingest", s.appHandler(func(w http.ResponseWriter, r *http.Request, _ *Session, a *App) {
		key := RandomToken(32)
		s.DB.Exec("UPDATE apps SET ingest_key_hash = ? WHERE id = ?", SHA256Hex(key), a.ID)
		Audit(s.DB, "app.ingest_key_rotated", s.ClientIP(r), map[string]any{"app": a.ID})
		s.render(w, r, 200, LayoutOpts{Title: "New ingest key", Active: a.ID, Crumbs: []Crumb{{a.Name, "/apps/" + a.ID}},
			Body: oneSecret(a, "ingest key", "zap", key, "Replace basicAuthPassword in the ACRA config and ship a new build.")})
	}))

	m.HandleFunc("POST /apps/{id}/rotate-upload", s.appHandler(func(w http.ResponseWriter, r *http.Request, _ *Session, a *App) {
		token := RandomToken(32)
		s.DB.Exec("UPDATE apps SET upload_token_hash = ? WHERE id = ?", SHA256Hex(token), a.ID)
		Audit(s.DB, "app.upload_token_rotated", s.ClientIP(r), map[string]any{"app": a.ID})
		s.render(w, r, 200, LayoutOpts{Title: "New upload token", Active: a.ID, Crumbs: []Crumb{{a.Name, "/apps/" + a.ID}},
			Body: oneSecret(a, "upload token", "upload", token, "Update crash.uploadToken in local.properties (or the CRASH_UPLOAD_TOKEN CI secret).")})
	}))

	m.HandleFunc("POST /apps/{id}/rotate-all", s.appHandler(func(w http.ResponseWriter, r *http.Request, _ *Session, a *App) {
		k := newKeyPair()
		s.DB.Exec("UPDATE apps SET ingest_key_hash = ?, upload_token_hash = ? WHERE id = ?", k.ingestHash, k.uploadHash, a.ID)
		ip := s.ClientIP(r)
		Audit(s.DB, "app.ingest_key_rotated", ip, map[string]any{"app": a.ID})
		Audit(s.DB, "app.upload_token_rotated", ip, map[string]any{"app": a.ID})
		s.render(w, r, 200, LayoutOpts{Title: "New keys", Active: a.ID, Body: s.secretsPage(a.ID, a.Name, a.PackageName, k.ingestKey, k.uploadToken)})
	}))

	m.HandleFunc("POST /apps/{id}/mappings/{vc}/delete", s.appHandler(func(w http.ResponseWriter, r *http.Request, _ *Session, a *App) {
		vc, ok := pathInt(r, "vc")
		if !ok {
			s.notFound(w, r)
			return
		}
		DeleteMapping(s.DB, a.ID, vc)
		Audit(s.DB, "mapping.deleted", s.ClientIP(r), map[string]any{"app": a.ID, "versionCode": vc})
		redirect(w, r, "/apps/"+a.ID+"/settings")
	}))
}

var (
	digitsRe = regexp.MustCompile(`^\d+$`)
	dateRe   = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
)

func likeArg(s string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(s) + "%"
}

func oneOf(v string, allowed []string, def string) string {
	for _, a := range allowed {
		if v == a {
			return v
		}
	}
	return def
}

func (s *Server) appPage(w http.ResponseWriter, r *http.Request, _ *Session, a *App) {
	db := s.DB
	q := r.URL.Query()
	status := oneOf(q.Get("status"), []string{"open", "resolved", "ignored", "all"}, "open")
	sortBy := oneOf(q.Get("sort"), []string{"newest", "events", "users"}, "newest")
	version := q.Get("version")
	if !digitsRe.MatchString(version) {
		version = ""
	}
	android := truncRunes(q.Get("android"), 20)
	dev := truncRunes(q.Get("device"), 100)
	search := truncRunes(strings.TrimSpace(q.Get("q")), 100)
	tzo, _ := strconv.Atoi(q.Get("tzo"))
	tzo = max(-900, min(900, tzo))
	dayStart := func(v string) int64 {
		if !dateRe.MatchString(v) {
			return 0
		}
		t, err := time.Parse("2006-01-02", v)
		if err != nil {
			return 0
		}
		return t.UnixMilli() - int64(tzo)*60_000
	}
	from, toStart := dayStart(q.Get("from")), dayStart(q.Get("to"))
	page := pageParam(r)

	// Everything except status, so the status tabs can show counts.
	where := []string{"i.app_id = ?"}
	args := []any{a.ID}
	if search != "" {
		where = append(where, `i.title LIKE ? ESCAPE '\'`)
		args = append(args, likeArg(search))
	}
	if version != "" {
		where = append(where, "EXISTS (SELECT 1 FROM issue_versions v WHERE v.issue_id = i.id AND v.version_code = ?)")
		args = append(args, version)
	}
	var rconds []string
	if android != "" {
		rconds = append(rconds, "r.android_version = ?")
		args = append(args, android)
	}
	if dev != "" {
		rconds = append(rconds, `(COALESCE(r.brand,'') || ' ' || COALESCE(r.model,'')) LIKE ? ESCAPE '\'`)
		args = append(args, likeArg(dev))
	}
	if from != 0 {
		rconds = append(rconds, "r.received_at >= ?")
		args = append(args, from)
	}
	if toStart != 0 {
		rconds = append(rconds, "r.received_at < ?")
		args = append(args, toStart+day)
	}
	if len(rconds) > 0 {
		where = append(where, "EXISTS (SELECT 1 FROM reports r WHERE r.issue_id = i.id AND "+strings.Join(rconds, " AND ")+")")
	}

	counts := map[string]int64{}
	if rows, err := db.Query("SELECT i.status, count(*) FROM issues i WHERE "+strings.Join(where, " AND ")+" GROUP BY i.status", args...); err == nil {
		for rows.Next() {
			var st string
			var n int64
			if rows.Scan(&st, &n) == nil {
				counts[st] = n
				counts["all"] += n
			}
		}
		rows.Close()
	}

	listWhere, listArgs := where, args
	if status != "all" {
		listWhere = append(append([]string{}, where...), "i.status = ?")
		listArgs = append(append([]any{}, args...), status)
	}
	order := map[string]string{"events": "i.event_count DESC", "users": "i.user_count DESC, i.event_count DESC", "newest": "i.last_seen DESC"}[sortBy]
	var issues []*Issue
	if rows, err := db.Query("SELECT "+prefixCols("i.", issueCols)+" FROM issues i WHERE "+strings.Join(listWhere, " AND ")+
		" ORDER BY "+order+", i.id DESC LIMIT ? OFFSET ?", append(listArgs, pageSize+1, (page-1)*pageSize)...); err == nil {
		for rows.Next() {
			if is, err := scanIssue(rows); err == nil {
				issues = append(issues, is)
			}
		}
		rows.Close()
	}
	shown := issues
	if len(shown) > pageSize {
		shown = shown[:pageSize]
	}
	ids := make([]string, len(shown))
	for i, is := range shown {
		ids[i] = strconv.FormatInt(is.ID, 10)
	}
	sparks := DailySeries(db, "issue_id", 14, ids)

	type opt struct{ value, label string }
	var versions, androids []opt
	if rows, err := db.Query(`SELECT v.version_code, MAX(v.version_name) FROM issue_versions v JOIN issues i ON i.id = v.issue_id
		WHERE i.app_id = ? GROUP BY v.version_code ORDER BY v.version_code DESC LIMIT 100`, a.ID); err == nil {
		for rows.Next() {
			var vc int64
			var vn *string
			var n = new(string)
			if rows.Scan(&vc, &n) == nil {
				vn = n
			}
			versions = append(versions, opt{strconv.FormatInt(vc, 10), fmt.Sprintf("%s (%d)", deref(vn, ""), vc)})
		}
		rows.Close()
	}
	for _, l := range labelCounts(db, "SELECT DISTINCT android_version, 0 FROM reports WHERE app_id = ? AND android_version IS NOT NULL ORDER BY 1 DESC LIMIT 50", a.ID) {
		androids = append(androids, opt{l.Label, l.Label})
	}
	devices := labelCounts(db, "SELECT DISTINCT trim(COALESCE(brand,'') || ' ' || COALESCE(model,'')), 0 FROM reports WHERE app_id = ? ORDER BY 1 LIMIT 200", a.ID)

	keep := func(extra ...string) string {
		kv := []string{"q", search, "sort", sortBy, "version", q.Get("version"), "android", q.Get("android"), "device", q.Get("device"),
			"from", q.Get("from"), "to", q.Get("to"), "tzo", q.Get("tzo")}
		return QS(append(kv, extra...)...)
	}
	filterQS := keep("status", status)
	active := 0
	for _, on := range []bool{version != "", android != "", dev != "", from != 0, toStart != 0} {
		if on {
			active++
		}
	}
	sel := func(cur, val string) HTML { return If(cur == val, " selected") }
	k := GetKpis(db, a.ID)
	tone := func(n int64, t string) string {
		if n > 0 {
			return t
		}
		return ""
	}
	tabs := [][2]string{{"open", "alert"}, {"resolved", "check-circle"}, {"ignored", "eye-off"}, {"all", "list"}}

	hidden := []HTML{}
	for _, kv := range [][2]string{{"sort", sortBy}, {"version", q.Get("version")}, {"android", q.Get("android")}, {"device", q.Get("device")},
		{"from", q.Get("from")}, {"to", q.Get("to")}, {"tzo", q.Get("tzo")}, {"status", status}} {
		if kv[1] != "" {
			hidden = append(hidden, H(`<input type="hidden" name="%s" value="%s" />`, kv[0], kv[1]))
		}
	}

	var list HTML
	if len(shown) > 0 {
		list = H(`<table class="list issues">
        <thead><tr><th>Issue</th><th class="hide-sm">14 days</th><th class="num" title="Events">%s</th><th class="num" title="Users">%s</th><th title="Last seen">%s</th></tr></thead>
        <tbody>%s</tbody></table>%s`, Icon("activity"), Icon("users"), Icon("clock"),
			Each(shown, func(i *Issue) HTML {
				return H(`<tr>
          <td>%s<div class="meta">%s <span title="First seen">%s%s</span></div></td>
          <td class="hide-sm spark-cell">%s</td>
          <td class="num"><b>%s</b></td><td class="num">%s</td>
          <td class="nowrap">%s</td></tr>`, issueTitle(i.Title, fmt.Sprintf("/issues/%d", i.ID)), StatusBadge(i.Status, i.Regressed),
					Icon("sparkle"), TimeTag(i.FirstSeen, "relative"), Sparkline(sparks[strconv.FormatInt(i.ID, 10)], ""), i.EventCount, i.UserCount,
					TimeTag(i.LastSeen, "relative"))
			}), Pager("/apps/"+a.ID+filterQS, page, len(issues) > pageSize))
	} else {
		ic, title := "search", "Nothing matches"
		if status == "open" {
			ic = "check-circle"
			if search == "" && active == 0 {
				title = "No open issues"
			}
		}
		list = Empty(ic, title, nil)
	}

	var archivedChip HTML
	if a.Archived {
		archivedChip = H(` <span class="chip">%sarchived</span>`, Icon("archive"))
	}
	var activeCount HTML
	if active > 0 {
		activeCount = H(`<span class="count">%s</span>`, active)
	}
	searchHidden := ""
	if search != "" {
		searchHidden = string(H(`<input type="hidden" name="q" value="%s" />`, search))
	}

	s.render(w, r, 200, LayoutOpts{Title: a.Name, Active: a.ID, Body: H(`
    <div class="page-head">
      <div class="ph-main"><div class="ph-title">%s<div>
        <h1>%s%s</h1>
        <div class="chips"><span class="chip mono">%s%s</span>
          <span class="chip" title="Latest version seen">%s%s</span>
          <span class="chip" title="Last crash">%s%s</span></div>
      </div></div></div>
      <div class="ph-actions"><a class="btn" href="/apps/%s/settings" title="Settings &amp; keys">%s<span class="btn-text">Settings</span></a></div>
    </div>
    <div class="stats">%s%s%s%s%s</div>
    %s
    <section class="card">
      <div class="toolbar">
        <nav class="tabs">%s</nav>
        <form method="get" action="/apps/%s" class="search">%s%s<input name="q" value="%s" placeholder="Search issues…  ( / )" data-hotkey="/" /></form>
      </div>
      <details class="filters-box"%s>
        <summary class="btn ghost sm">%sFilters%s</summary>
        <form method="get" action="/apps/%s" class="filters">
          <input type="hidden" name="tzo" value="" data-tzo />
          <input type="hidden" name="status" value="%s" />
          %s
          <label><span>%sVersion</span><select name="version"><option value="">any</option>%s</select></label>
          <label><span>%sAndroid</span><select name="android"><option value="">any</option>%s</select></label>
          <label><span>%sDevice</span><input name="device" list="devices" value="%s" maxlength="100" placeholder="any" /></label>
          <datalist id="devices">%s</datalist>
          <label><span>%sFrom</span><input type="date" name="from" value="%s" /></label>
          <label><span>%sTo</span><input type="date" name="to" value="%s" /></label>
          <label><span>%sSort</span><select name="sort">
            <option value="newest"%s>Newest</option>
            <option value="events"%s>Most events</option>
            <option value="users"%s>Most users</option>
          </select></label>
          <button type="submit" class="btn primary">%sApply</button>
          <a class="btn ghost" href="/apps/%s%s">%sClear</a>
        </form>
      </details>
      %s
    </section>`,
		AppAvatar(a.ID, a.Name, "lg"), a.Name, archivedChip, Icon("code"), a.PackageName, Icon("layers"), deref(a.LatestVersionName, "—"),
		Icon("clock"), TimePtr(a.LastCrashAt, "relative"), a.ID, Icon("sliders"),
		Stat(StatOpts{Icon: "activity", Label: "24h", Value: k.C24, Delta: PctDelta(k.C24, k.Prev24)}),
		Stat(StatOpts{Icon: "calendar", Label: "7 days", Value: k.C7, Delta: PctDelta(k.C7, k.Prev7)}),
		Stat(StatOpts{Icon: "alert", Label: "Open", Value: k.Open, Tone: tone(k.Open, "warn")}),
		Stat(StatOpts{Icon: "flag", Label: "Regressed", Value: k.Regressed, Tone: tone(k.Regressed, "bad")}),
		Stat(StatOpts{Icon: "users", Label: "Users 7d", Value: k.Users7}),
		Card(CardOpts{Title: "Crashes / day", Ic: "activity", Tip: "Last 30 days, your time zone", Body: Chart(GetHourlyCounts(db, 30, a.ID), "chart-app")}),
		Each(tabs, func(t [2]string) HTML {
			on := ""
			if status == t[0] {
				on = " on"
			}
			return H(`<a href="/apps/%s%s" class="tab%s">%s%s<span class="count">%s</span></a>`, a.ID, keep("status", t[0]), on, Icon(t[1]), t[0], counts[t[0]])
		}),
		a.ID, hidden, Icon("search"), search,
		If(active > 0, " open"), Icon("filter"), activeCount, a.ID, status, HTML(searchHidden),
		Icon("layers"), Each(versions, func(o opt) HTML {
			return H(`<option value="%s"%s>%s</option>`, o.value, sel(q.Get("version"), o.value), o.label)
		}),
		Icon("cpu"), Each(androids, func(o opt) HTML {
			return H(`<option value="%s"%s>%s</option>`, o.value, sel(q.Get("android"), o.value), o.label)
		}),
		Icon("phone"), q.Get("device"), Each(devices, func(d labelCount) HTML { return H(`<option value="%s"></option>`, d.Label) }),
		Icon("calendar"), q.Get("from"), Icon("calendar"), q.Get("to"),
		Icon("sort"), sel(sortBy, "newest"), sel(sortBy, "events"), sel(sortBy, "users"),
		Icon("check"), a.ID, QS("status", status), Icon("x"),
		list)})
}

func (s *Server) appSettingsPage(w http.ResponseWriter, r *http.Request, sess *Session, a *App) {
	csrf := sess.CSRFToken
	type mp struct {
		vc   int64
		vn   *string
		at   int64
		size int64
	}
	var maps []mp
	if rows, err := s.DB.Query("SELECT version_code, version_name, uploaded_at, size FROM mappings WHERE app_id = ? ORDER BY version_code DESC", a.ID); err == nil {
		for rows.Next() {
			var x mp
			var n = new(string)
			if rows.Scan(&x.vc, &n, &x.at, &x.size) == nil {
				x.vn = n
				maps = append(maps, x)
			}
		}
		rows.Close()
	}
	warn := "Existing app builds will stop sending crash reports. Continue?"
	var mapBody HTML
	if len(maps) > 0 {
		mapBody = H(`<table class="list"><thead><tr><th>%s</th><th>%s</th><th class="num">%s</th><th></th></tr></thead><tbody>%s</tbody></table>`,
			Icon("layers"), Icon("clock"), Icon("database"), Each(maps, func(m mp) HTML {
				return H(`<tr><td><b>%s</b> <span class="muted">%s</span></td><td>%s</td><td class="num">%s MB</td><td class="r">%s</td></tr>`,
					m.vn, m.vc, TimeTag(m.at, "relative"), fmt.Sprintf("%.1f", float64(m.size)/1024/1024),
					IconPost(fmt.Sprintf("/apps/%s/mappings/%d/delete", a.ID, m.vc), csrf, "trash", "Delete", "ghost danger icon-only", "Delete this mapping?"))
			}))
	} else {
		mapBody = Empty("upload", "No mappings yet", "The Gradle task uploads them on release builds.")
	}
	archiveLabel, archiveBtn := "Archive", IconPost("/apps/"+a.ID+"/archive", csrf, "archive", "Archive", "", "")
	if a.Archived {
		archiveLabel, archiveBtn = "Archived — new reports rejected", IconPost("/apps/"+a.ID+"/unarchive", csrf, "rotate", "Unarchive", "", "")
	}
	s.render(w, r, 200, LayoutOpts{Title: "Settings", Active: a.ID, Crumbs: []Crumb{{a.Name, "/apps/" + a.ID}}, Body: H(`<div class="settings-grid">%s%s%s%s</div>`,
		Card(CardOpts{Title: "Details", Ic: "box", Tip: "App ID: " + a.ID, Body: appForm(csrf, "/apps/"+a.ID+"/rename", a.Name, a.PackageName, "Save", "")}),
		Card(CardOpts{Title: "Keys", Ic: "key", Tip: "Stored hashed — cannot be shown again. Rotating disables the old key immediately.", Body: H(`<div class="key-actions">
        <div class="key-row"><span>%sIngest key %s</span>%s</div>
        <div class="key-row"><span>%sUpload token</span>%s</div>
        <div class="key-row"><span>%sBoth + new agent prompt</span>%s</div>
      </div>`, Icon("zap"), Tip("Used by the app to send reports. Rotating breaks existing builds.", "alert"), IconPost("/apps/"+a.ID+"/rotate-ingest", csrf, "rotate", "Rotate", "", warn),
			Icon("upload"), IconPost("/apps/"+a.ID+"/rotate-upload", csrf, "rotate", "Rotate", "", ""),
			Icon("sparkle"), IconPost("/apps/"+a.ID+"/rotate-all", csrf, "rotate", "Rotate all", "", warn))}),
		Card(CardOpts{Title: "Mappings", Ic: "upload", Tip: "R8/ProGuard mapping.txt files uploaded per version code. Used to deobfuscate traces.", Body: mapBody}),
		Card(CardOpts{Title: "Danger zone", Ic: "alert", Cls: "danger-card", Body: H(`<div class="key-row"><span>%s%s %s</span>%s</div>
        <form method="post" action="/apps/%s/delete" class="stack" data-confirm="Delete %s and ALL its data forever?">
          %s
          <label><span>%sDelete forever %s</span>
            <input name="confirm" required autocomplete="off" placeholder="%s" /></label>
          <button type="submit" class="btn danger">%sDelete app</button>
        </form>`, Icon("archive"), archiveLabel, Tip("Archived apps reject new reports but keep all data."), archiveBtn, a.ID, a.Name, CSRFField(csrf),
			Icon("trash"), Tip("Removes the app with all issues, reports and mappings. Type the app name to confirm.", "alert"), a.Name, Icon("trash"))}),
	)})
}
