package crashdash

import (
	"fmt"
	"net/http"
	"strings"
	"time"
)

var settingsMessages = map[string]Flash{
	"password-changed":    {"ok", "Password changed. All other sessions were logged out."},
	"sessions-revoked":    {"ok", "All other sessions were logged out."},
	"recovery-used":       {"ok", "You signed in with a recovery code. That code can no longer be used."},
	"recovery-low":        {"error", "You signed in with a recovery code and have 3 or fewer left. Generate new ones below."},
	"bad-password":        {"error", "Current password is wrong."},
	"bad-code":            {"error", "Authenticator code is wrong."},
	"weak-password":       {"error", fmt.Sprintf("New password must be at least %d characters and both fields must match.", MinPasswordLength)},
	"update-checked":      {"ok", "Checked for updates."},
	"update-check-failed": {"error", "Couldn’t reach GitHub to check for updates."},
	"update-started":      {"ok", "Update started — this page refreshes when it’s done."},
	"update-done":         {"ok", "CrashDash was updated."},
	"update-failed":       {"error", "Couldn’t start the update."},
}

// resetSessions replaces every session of the user with one fresh session for this browser.
func (s *Server) resetSessions(w http.ResponseWriter, r *http.Request, userID int64) {
	DeleteAllSessions(s.DB, userID)
	if raw, err := CreateSession(s.DB, userID, "full", s.ClientIP(r), r.UserAgent(), nil); err == nil {
		s.setSessionCookie(w, raw)
	}
}

func (s *Server) updatesCard(csrf string) HTML {
	u := s.Updates
	latest, checkedAt, lastErr := u.Latest()
	avail := u.Available()
	st := u.Status()

	latestFact := HTML("—")
	if latest != nil {
		latestFact = H(`<a href="%s" target="_blank" rel="noopener noreferrer">%s</a>`, latest.URL, latest.Tag)
	}
	checked := HTML("never")
	if !checkedAt.IsZero() {
		checked = TimeTag(checkedAt.UnixMilli(), "relative")
	}
	var errLine HTML
	if lastErr != "" {
		errLine = H(`<p class="muted small">%s%s</p>`, Icon("alert"), lastErr)
	}

	var action HTML
	switch {
	case st != nil && (st.State == "requested" || st.State == "running") && time.Since(time.Unix(st.At, 0)) < 10*time.Minute:
		action = H(`<div class="update-progress" id="update-progress" data-target="%s">%s<span id="update-msg">%s</span></div>`,
			st.To, Icon("rotate", "spin"), st.Message)
	case avail != nil && u.OneClick():
		action = H(`<form method="post" action="/settings/update" class="stack" data-confirm="Update CrashDash to %s now? It restarts and is back in about a minute. A backup is made first.">
        %s<input type="hidden" name="version" value="%s" />
        <button type="submit" class="btn primary">%sUpdate to %s</button></form>`, avail.Tag, CSRFField(csrf), avail.Tag, Icon("sparkle"), avail.Tag)
	case avail != nil:
		action = H(`<p class="small">Run this on the server to update:</p>
        <div class="secret-row"><code id="update-cmd" class="mono">sudo crashdash update</code>
        <button type="button" class="icon-btn copy" data-copy="update-cmd" title="Copy">%s</button></div>`, Icon("copy"))
	case latest != nil:
		action = H(`<p class="muted small">%sYou’re on the latest version.</p>`, Icon("check-circle"))
	}
	var lastResult HTML
	if st != nil && st.State == "failed" {
		lastResult = H(`<div class="flash error">%s<span>Last update to %s failed: %s</span></div>`, Icon("alert"), st.To, st.Message)
	} else if st != nil && st.State == "done" && st.To == s.Version {
		lastResult = H(`<div class="flash ok">%s<span>Updated to %s.</span></div>`, Icon("check-circle"), st.To)
	}
	var notes HTML
	if avail != nil && strings.TrimSpace(avail.Notes) != "" {
		notes = H(`<details class="release-notes"><summary>%sWhat’s new in %s</summary><pre class="notes">%s</pre></details>`, Icon("file"), avail.Tag, avail.Notes)
	}
	return Card(CardOpts{Title: "Updates", Ic: "sparkle", Cls: "updates-card", Tip: "New versions are published on GitHub. Checked every 6 hours.",
		Actions: IconPost("/settings/update/check", csrf, "rotate", "Check now", "ghost sm", ""),
		Body: H(`<div id="updates"></div>%s
      <div class="facts">
        <div class="fact">%s<span class="fact-label">Installed</span><span class="fact-value mono">%s</span></div>
        <div class="fact">%s<span class="fact-label">Latest</span><span class="fact-value mono">%s</span></div>
        <div class="fact">%s<span class="fact-label">Checked</span><span class="fact-value">%s</span></div>
      </div>%s%s%s`, lastResult, Icon("box"), s.Version, Icon("sparkle"), latestFact, Icon("clock"), checked, errLine, notes, action)})
}

func (s *Server) settingsRoutes() {
	m := s.mux
	m.HandleFunc("GET /settings", s.full(s.settingsPage))

	m.HandleFunc("POST /settings/logout-all", s.full(func(w http.ResponseWriter, r *http.Request, sess *Session) {
		s.resetSessions(w, r, sess.UserID)
		Audit(s.DB, "sessions.revoked_all", s.ClientIP(r), nil)
		redirect(w, r, "/settings?m=sessions-revoked")
	}))

	m.HandleFunc("POST /settings/password", s.full(func(w http.ResponseWriter, r *http.Request, sess *Session) {
		ip := s.ClientIP(r)
		u, _ := GetUser(s.DB, sess.UserID)
		if u == nil || !VerifyPassword(u.PasswordHash, r.PostForm.Get("current")) {
			Audit(s.DB, "password.change_failed", ip, nil)
			redirect(w, r, "/settings?m=bad-password")
			return
		}
		next := r.PostForm.Get("next")
		if len(next) < MinPasswordLength || len(next) > 1000 || next != r.PostForm.Get("next2") {
			redirect(w, r, "/settings?m=weak-password")
			return
		}
		s.DB.Exec("UPDATE users SET password_hash = ? WHERE id = ?", HashPassword(next), u.ID)
		s.resetSessions(w, r, u.ID)
		Audit(s.DB, "password.changed", ip, nil)
		redirect(w, r, "/settings?m=password-changed")
	}))

	m.HandleFunc("POST /settings/recovery-codes", s.full(func(w http.ResponseWriter, r *http.Request, sess *Session) {
		ip := s.ClientIP(r)
		u, _ := GetUser(s.DB, sess.UserID)
		if u == nil || !CheckUserTOTP(s.DB, u, r.PostForm.Get("code"), s.Cfg.EncryptionKey) {
			Audit(s.DB, "2fa.recovery_regenerate_failed", ip, nil)
			redirect(w, r, "/settings?m=bad-code")
			return
		}
		codes, err := RegenerateRecoveryCodes(s.DB, u.ID)
		if err != nil {
			s.errorPage(w, r, 500, "Internal error")
			return
		}
		Audit(s.DB, "2fa.recovery_codes_regenerated", ip, nil)
		s.render(w, r, 200, LayoutOpts{Title: "Recovery codes", Body: recoveryCodesPage(codes, "/settings")})
	}))

	m.HandleFunc("POST /settings/reset-2fa", s.full(func(w http.ResponseWriter, r *http.Request, sess *Session) {
		ip := s.ClientIP(r)
		u, _ := GetUser(s.DB, sess.UserID)
		if u == nil || !VerifyPassword(u.PasswordHash, r.PostForm.Get("password")) {
			redirect(w, r, "/settings?m=bad-password")
			return
		}
		if !CheckUserTOTP(s.DB, u, r.PostForm.Get("code"), s.Cfg.EncryptionKey) {
			redirect(w, r, "/settings?m=bad-code")
			return
		}
		if err := ResetTOTP(s.DB, u.ID); err != nil {
			s.errorPage(w, r, 500, "Internal error")
			return
		}
		Audit(s.DB, "2fa.reset", ip, nil)
		if err := s.startSetupSession(w, r, u.ID); err != nil {
			s.errorPage(w, r, 500, "Internal error")
			return
		}
		redirect(w, r, "/setup-2fa")
	}))

	// ---- updates ----
	m.HandleFunc("POST /settings/update/check", s.full(func(w http.ResponseWriter, r *http.Request, _ *Session) {
		if err := s.Updates.Check(r.Context()); err != nil {
			redirect(w, r, "/settings?m=update-check-failed#updates")
			return
		}
		redirect(w, r, "/settings?m=update-checked#updates")
	}))

	m.HandleFunc("POST /settings/update", s.full(func(w http.ResponseWriter, r *http.Request, _ *Session) {
		ip := s.ClientIP(r)
		tag := strings.TrimSpace(r.PostForm.Get("version"))
		avail := s.Updates.Available()
		if avail == nil || avail.Tag != tag {
			redirect(w, r, "/settings?m=update-failed#updates")
			return
		}
		if err := s.Updates.Request(tag); err != nil {
			s.Log.Warn("update request failed", "err", err)
			Audit(s.DB, "update.request_failed", ip, map[string]any{"to": tag, "error": err.Error()})
			redirect(w, r, "/settings?m=update-failed#updates")
			return
		}
		Audit(s.DB, "update.requested", ip, map[string]any{"from": s.Version, "to": tag})
		redirect(w, r, "/settings?m=update-started#updates")
	}))

	// Polled by the settings page while an update runs.
	m.HandleFunc("GET /settings/update/status", s.full(func(w http.ResponseWriter, r *http.Request, _ *Session) {
		st := s.Updates.Status()
		writeJSON(w, 200, map[string]any{"version": s.Version, "status": st})
	}))
}

func (s *Server) settingsPage(w http.ResponseWriter, r *http.Request, sess *Session) {
	db := s.DB
	u, _ := GetUser(db, sess.UserID)
	if u == nil {
		s.errorPage(w, r, 500, "Internal error")
		return
	}
	var flash *Flash
	if f, ok := settingsMessages[r.URL.Query().Get("m")]; ok {
		flash = &f
	}
	type srow struct {
		idHash   string
		lastSeen int64
		ip, ua   string
	}
	var sessions []srow
	if rows, err := db.Query("SELECT id_hash, last_seen_at, COALESCE(ip,''), COALESCE(user_agent,'') FROM sessions WHERE user_id = ? AND stage = 'full' ORDER BY last_seen_at DESC", u.ID); err == nil {
		for rows.Next() {
			var x srow
			if rows.Scan(&x.idHash, &x.lastSeen, &x.ip, &x.ua) == nil {
				sessions = append(sessions, x)
			}
		}
		rows.Close()
	}
	csrf := sess.CSRFToken
	codesLeft := RemainingRecoveryCodes(db, u.ID)
	var nApps, nIssues, nReports, nMaps int64
	db.QueryRow(`SELECT (SELECT count(*) FROM apps), (SELECT count(*) FROM issues), (SELECT count(*) FROM reports), (SELECT count(*) FROM mappings)`).
		Scan(&nApps, &nIssues, &nReports, &nMaps)
	var pageCount, pageSz int64
	db.QueryRow("PRAGMA page_count").Scan(&pageCount)
	db.QueryRow("PRAGMA page_size").Scan(&pageSz)
	bytes := pageCount * pageSz
	dbSize := fmt.Sprintf("%d KB", (bytes+1023)/1024)
	if bytes > 1024*1024 {
		dbSize = fmt.Sprintf("%.1f MB", float64(bytes)/1024/1024)
	}
	lastBackup := HTML("none yet")
	if t := LatestBackupTime(s.Cfg.BackupDir); t > 0 {
		lastBackup = TimeTag(t, "relative")
	}
	codesCls := ""
	if codesLeft <= 3 {
		codesCls = " bad"
	}
	fact := func(ic, label string, tip HTML, v any) HTML {
		return H(`<div class="fact">%s<span class="fact-label">%s%s</span><span class="fact-value">%s</span></div>`, Icon(ic), label, tip, v)
	}

	s.render(w, r, 200, LayoutOpts{Title: "Settings", Active: "settings", Flash: flash, Body: H(`<div class="settings-grid">%s%s%s%s%s%s%s</div>`,
		Card(CardOpts{Title: "Account", Ic: "user", Body: H(`<div class="account">%s<div><strong>%s</strong><div class="chips">
        <span class="chip ok">%s2FA on</span>
        <span class="chip%s" title="Unused recovery codes">%s%s/10 codes</span>
        <span class="chip">%s%s sessions</span></div></div></div>`,
			Icon("user", "big"), u.Username, Icon("lock"), codesCls, Icon("key"), codesLeft, Icon("monitor"), len(sessions))}),
		s.updatesCard(csrf),
		Card(CardOpts{Title: "System", Ic: "database", Body: H(`<div class="facts">%s%s%s%s%s%s%s</div>`,
			fact("box", "Apps", "", nApps), fact("bug", "Issues", "", nIssues), fact("file", "Stored reports", "", nReports),
			fact("upload", "Mappings", "", nMaps), fact("database", "Database", "", dbSize),
			fact("calendar", "Retention ", Tip("Reports older than this are deleted nightly; issue counts are kept. Set RETENTION_DAYS."), fmt.Sprintf("%d days", s.Cfg.RetentionDays)),
			fact("archive", "Last backup ", Tip(fmt.Sprintf("Nightly to %s, keeps %d", s.Cfg.BackupDir, s.Cfg.BackupKeep)), lastBackup))}),
		Card(CardOpts{Title: "Sessions", Ic: "monitor", Actions: IconPost("/settings/logout-all", csrf, "logout", "Log out others", "ghost sm", ""),
			Body: H(`<table class="list"><tbody>%s</tbody></table>`, Each(sessions, func(x srow) HTML {
				ic, when := "monitor", TimeTag(x.lastSeen, "relative")
				if x.idHash == sess.IDHash {
					ic, when = "check-circle", "<b>This browser</b>"
				}
				return H(`<tr><td>%s</td><td>%s<div class="muted small ua" title="%s">%s</div></td><td class="mono muted small">%s</td></tr>`,
					Icon(ic), when, x.ua, x.ua, x.ip)
			}))}),
		Card(CardOpts{Title: "Password", Ic: "lock", Tip: fmt.Sprintf("Min %d characters. Logs out other sessions.", MinPasswordLength), Body: H(`<form method="post" action="/settings/password" class="stack">
        %s
        <input type="password" name="current" autocomplete="current-password" required placeholder="Current password" aria-label="Current password" />
        <input type="password" name="next" autocomplete="new-password" required minlength="%s" maxlength="1000" placeholder="New password" aria-label="New password" />
        <input type="password" name="next2" autocomplete="new-password" required placeholder="Repeat new password" aria-label="Repeat new password" />
        <button type="submit" class="btn">%sChange</button>
      </form>`, CSRFField(csrf), MinPasswordLength, Icon("check"))}),
		Card(CardOpts{Title: "Recovery codes", Ic: "key", Tip: "Replaces all old codes with 10 new ones.", Body: H(`<form method="post" action="/settings/recovery-codes" class="row-form">
        %s
        <input name="code" inputmode="numeric" autocomplete="one-time-code" required maxlength="10" placeholder="6-digit code" aria-label="Authenticator code" />
        <button type="submit" class="btn">%sNew codes</button>
      </form>`, CSRFField(csrf), Icon("rotate"))}),
		Card(CardOpts{Title: "Reset 2FA", Ic: "alert", Cls: "danger-card", Tip: "New phone? Logs you out everywhere and asks for a new QR scan right away.",
			Body: H(`<form method="post" action="/settings/reset-2fa" class="stack" data-confirm="Reset 2FA and set it up again now?">
        %s
        <input type="password" name="password" autocomplete="current-password" required placeholder="Current password" aria-label="Current password" />
        <input name="code" inputmode="numeric" autocomplete="one-time-code" required maxlength="10" placeholder="6-digit code" aria-label="Authenticator code" />
        <button type="submit" class="btn danger">%sReset 2FA</button>
      </form>`, CSRFField(csrf), Icon("rotate"))}),
	)})
}
