package crashdash

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

const (
	genericFail = "Wrong username, password or code."
	lockedMsg   = "Too many failed attempts. Try again later."
)

func jsonEncode(b *strings.Builder, v any) {
	x, _ := json.Marshal(v)
	b.Write(x)
}

func errBox(msg string) HTML {
	if msg == "" {
		return ""
	}
	return H(`<div class="flash error">%s<span>%s</span></div>`, Icon("alert"), msg)
}

func field(ic string, input HTML) HTML {
	return H(`<label class="field">%s%s</label>`, Icon(ic), input)
}

func loginForm(csrf, errMsg string) HTML {
	return H(`<section class="auth card">
    <h1>Sign in</h1>
    %s
    <form method="post" action="/login">
      %s
      %s
      %s
      <button type="submit" class="btn primary block">Continue%s</button>
    </form>
  </section>`, errBox(errMsg), CSRFField(csrf),
		field("user", `<input name="username" autocomplete="username" required maxlength="100" autofocus placeholder="Username" aria-label="Username" />`),
		field("lock", `<input name="password" type="password" autocomplete="current-password" required maxlength="1000" placeholder="Password" aria-label="Password" />`),
		Icon("chevron-right"))
}

func codeForm(errMsg, csrf string) HTML {
	return H(`<section class="auth card">
    <div class="auth-icon">%s</div>
    <h1>Verify it’s you %s</h1>
    %s
    <form method="post" action="/login/2fa">
      %s
      %s
      <button type="submit" class="btn primary block">%sVerify</button>
    </form>
    <form method="post" action="/logout" class="center">%s<button class="btn ghost sm">%sBack</button></form>
  </section>`, Icon("shield", "big"), Tip("Use the 6-digit code from your authenticator app, or one of your recovery codes (XXXX-XXXX-XXXX-XXXX)."),
		errBox(errMsg), CSRFField(csrf),
		field("key", `<input name="code" class="otp" inputmode="numeric" autocomplete="one-time-code" required maxlength="30" autofocus placeholder="123 456" aria-label="Code" />`),
		Icon("check"), CSRFField(csrf), Icon("chevron-left"))
}

func recoveryCodesPage(codes []string, next string) HTML {
	return H(`<section class="auth card wide">
    <div class="auth-icon">%s</div>
    <h1>Recovery codes %s</h1>
    <ol class="codes" id="recovery-codes">%s</ol>
    <div class="row">
      <button type="button" class="btn copy" data-copy="recovery-codes">%sCopy</button>
      <a class="btn primary" href="%s">%sSaved them</a>
    </div>
  </section>`, Icon("key", "big"), Tip("Each works once instead of an authenticator code. Store them in a password manager. They will not be shown again."),
		Each(codes, func(c string) HTML { return H("<li>%s</li>", c) }), Icon("copy"), next, Icon("check"))
}

// authPage renders a page without the app shell (login, 2FA).
func (s *Server) authPage(w http.ResponseWriter, status int, title string, body HTML) {
	s.html(w, status, Layout(LayoutOpts{Title: title, Body: body}))
}

// startSetupSession starts a "set up 2FA" session (after the first login and after a 2FA reset).
func (s *Server) startSetupSession(w http.ResponseWriter, r *http.Request, userID int64) error {
	pending, err := Encrypt(GenerateTOTPSecret(), s.Cfg.EncryptionKey)
	if err != nil {
		return err
	}
	raw, err := CreateSession(s.DB, userID, "setup", s.ClientIP(r), r.UserAgent(), &pending)
	if err != nil {
		return err
	}
	s.setSessionCookie(w, raw)
	return nil
}

// finishLogin always issues a NEW session ID (prevents session fixation).
func (s *Server) finishLogin(w http.ResponseWriter, r *http.Request, u *User) error {
	if sess := sessionOf(r); sess != nil {
		DeleteSession(s.DB, sess.IDHash)
	}
	ClearFailures(s.DB, u.ID)
	raw, err := CreateSession(s.DB, u.ID, "full", s.ClientIP(r), r.UserAgent(), nil)
	if err != nil {
		return err
	}
	s.setSessionCookie(w, raw)
	return nil
}

var digits6 = regexp.MustCompile(`^\d{6}$`)

func (s *Server) authRoutes() {
	m := s.mux

	m.HandleFunc("GET /login", func(w http.ResponseWriter, r *http.Request) {
		if sess := sessionOf(r); sess != nil && sess.Stage == "full" {
			redirect(w, r, "/")
			return
		}
		pre := ""
		if c, err := r.Cookie(s.preCookieName); err == nil && len(c.Value) == 43 {
			pre = c.Value
		} else {
			pre = RandomToken(32)
			s.setCookie(w, s.preCookieName, pre, 0)
		}
		s.authPage(w, 200, "Sign in", loginForm(pre, ""))
	})

	m.HandleFunc("POST /login", func(w http.ResponseWriter, r *http.Request) {
		ip := s.ClientIP(r)
		pre := "" // the CSRF check already required this cookie
		if c, err := r.Cookie(s.preCookieName); err == nil {
			pre = c.Value
		}
		fail := func(msg string, status int) { s.authPage(w, status, "Sign in", loginForm(pre, msg)) }
		if wait := s.loginIPLimiter.Hit(ip); wait > 0 {
			Audit(s.DB, "login.rate_limited", ip, nil)
			w.Header().Set("Retry-After", strconv.Itoa(wait))
			fail(lockedMsg, 429)
			return
		}
		username := truncRunes(strings.TrimSpace(r.PostForm.Get("username")), 100)
		password := r.PostForm.Get("password")
		if len(password) > 1000 {
			password = password[:1000]
		}
		u, _ := GetUserByName(s.DB, username)
		if u == nil {
			DummyVerify(password)
			Audit(s.DB, "login.failure", ip, map[string]any{"reason": "unknown_user"})
			fail(genericFail, 401)
			return
		}
		if u.Locked() {
			DummyVerify(password)
			Audit(s.DB, "login.failure", ip, map[string]any{"reason": "locked"})
			fail(lockedMsg, 429)
			return
		}
		if !VerifyPassword(u.PasswordHash, password) {
			locked := RecordFailure(s.DB, u, s.Cfg.LockoutThreshold, s.Cfg.LockoutMinutes)
			Audit(s.DB, "login.failure", ip, map[string]any{"reason": "password"})
			if locked {
				Audit(s.DB, "login.locked", ip, map[string]any{"minutes": s.Cfg.LockoutMinutes})
				fail(lockedMsg, 429)
			} else {
				fail(genericFail, 401)
			}
			return
		}
		// Password OK -> second factor (or 2FA setup if it isn't configured yet).
		if sess := sessionOf(r); sess != nil {
			DeleteSession(s.DB, sess.IDHash)
		}
		s.setCookie(w, s.preCookieName, "", -1)
		if u.TOTPSecretEnc != nil {
			raw, err := CreateSession(s.DB, u.ID, "totp", ip, r.UserAgent(), nil)
			if err != nil {
				s.errorPage(w, r, 500, "Internal error")
				return
			}
			s.setSessionCookie(w, raw)
			redirect(w, r, "/login/2fa")
			return
		}
		if err := s.startSetupSession(w, r, u.ID); err != nil {
			s.errorPage(w, r, 500, "Internal error")
			return
		}
		Audit(s.DB, "login.password_ok_setup_required", ip, nil)
		redirect(w, r, "/setup-2fa")
	})

	m.HandleFunc("GET /login/2fa", func(w http.ResponseWriter, r *http.Request) {
		sess := sessionOf(r)
		if sess == nil || sess.Stage != "totp" {
			redirect(w, r, "/login")
			return
		}
		s.authPage(w, 200, "Two-factor authentication", codeForm("", sess.CSRFToken))
	})

	m.HandleFunc("POST /login/2fa", func(w http.ResponseWriter, r *http.Request) {
		sess := sessionOf(r)
		if sess == nil || sess.Stage != "totp" {
			redirect(w, r, "/login")
			return
		}
		ip := s.ClientIP(r)
		u, _ := GetUser(s.DB, sess.UserID)
		fail := func(msg string, status int) {
			s.authPage(w, status, "Two-factor authentication", codeForm(msg, sess.CSRFToken))
		}
		if wait := s.loginIPLimiter.Hit(ip); wait > 0 {
			fail(lockedMsg, 429)
			return
		}
		if u == nil || u.Locked() {
			DeleteSession(s.DB, sess.IDHash)
			s.clearSessionCookie(w)
			fail(lockedMsg, 429)
			return
		}
		code := truncRunes(strings.TrimSpace(r.PostForm.Get("code")), 30)
		method := ""
		if digits6.MatchString(strings.Join(strings.Fields(code), "")) {
			if CheckUserTOTP(s.DB, u, code, s.Cfg.EncryptionKey) {
				method = "totp"
			}
		} else if UseRecoveryCode(s.DB, u.ID, code) {
			method = "recovery"
		}
		if method == "" {
			locked := RecordFailure(s.DB, u, s.Cfg.LockoutThreshold, s.Cfg.LockoutMinutes)
			Audit(s.DB, "login.failure", ip, map[string]any{"reason": "second_factor"})
			if locked {
				Audit(s.DB, "login.locked", ip, map[string]any{"minutes": s.Cfg.LockoutMinutes})
				DeleteSession(s.DB, sess.IDHash)
				s.clearSessionCookie(w)
				fail(lockedMsg, 429)
				return
			}
			fail(genericFail, 401)
			return
		}
		if err := s.finishLogin(w, r, u); err != nil {
			s.errorPage(w, r, 500, "Internal error")
			return
		}
		Audit(s.DB, "login.success", ip, map[string]any{"method": method})
		if method == "recovery" {
			left := RemainingRecoveryCodes(s.DB, u.ID)
			Audit(s.DB, "2fa.recovery_code_used", ip, map[string]any{"remaining": left})
			if left <= 3 {
				redirect(w, r, "/settings?m=recovery-low")
			} else {
				redirect(w, r, "/settings?m=recovery-used")
			}
			return
		}
		redirect(w, r, "/")
	})

	m.HandleFunc("GET /setup-2fa", func(w http.ResponseWriter, r *http.Request) {
		sess := sessionOf(r)
		if sess == nil || sess.Stage != "setup" || sess.PendingTOTPEnc == nil {
			redirect(w, r, "/login")
			return
		}
		u, _ := GetUser(s.DB, sess.UserID)
		secret, err := Decrypt(*sess.PendingTOTPEnc, s.Cfg.EncryptionKey)
		if err != nil || u == nil {
			s.errorPage(w, r, 500, "Internal error")
			return
		}
		issuer := "CrashDash (" + s.Cfg.PublicHost() + ")"
		png, err := qrcode.Encode(OTPAuthURI(secret, u.Username, issuer), qrcode.Medium, 240)
		if err != nil {
			s.errorPage(w, r, 500, "Internal error")
			return
		}
		qr := "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
		var grouped []string
		for i := 0; i < len(secret); i += 4 {
			grouped = append(grouped, secret[i:min(i+4, len(secret))])
		}
		errMsg := ""
		if r.URL.Query().Get("error") != "" {
			errMsg = "Code didn’t match — check your phone’s clock."
		}
		s.authPage(w, 200, "Set up two-factor authentication", H(`<section class="auth card">
      <div class="steps">
        <span class="step done">%sPassword</span>%s
        <span class="step on">%s2FA</span>%s
        <span class="step">%sCodes</span>
      </div>
      <h1>Scan with your authenticator %s</h1>
      <img class="qr" src="%s" alt="QR code for your authenticator app" width="220" height="220" />
      <details class="center"><summary>%sEnter key manually</summary><code class="secret" id="totp-secret">%s</code>
        <button type="button" class="icon-btn copy" data-copy="totp-secret" title="Copy key">%s</button></details>
      %s
      <form method="post" action="/setup-2fa">
        %s
        %s
        <button type="submit" class="btn primary block">%sTurn on 2FA</button>
      </form>
    </section>`, Icon("check"), Icon("chevron-right", "sep"), Icon("shield"), Icon("chevron-right", "sep"), Icon("key"),
			Tip("Google Authenticator, Aegis, 1Password or any TOTP app. 2FA is required."), qr, Icon("code"), strings.Join(grouped, " "),
			Icon("copy"), errBox(errMsg), CSRFField(sess.CSRFToken),
			field("key", `<input name="code" class="otp" inputmode="numeric" autocomplete="one-time-code" required maxlength="10" autofocus placeholder="123 456" aria-label="Code" />`),
			Icon("lock")))
	})

	m.HandleFunc("POST /setup-2fa", func(w http.ResponseWriter, r *http.Request) {
		sess := sessionOf(r)
		if sess == nil || sess.Stage != "setup" || sess.PendingTOTPEnc == nil {
			redirect(w, r, "/login")
			return
		}
		ip := s.ClientIP(r)
		if wait := s.loginIPLimiter.Hit(ip); wait > 0 {
			http.Error(w, "Too many attempts", 429)
			return
		}
		secret, err := Decrypt(*sess.PendingTOTPEnc, s.Cfg.EncryptionKey)
		if err != nil {
			s.errorPage(w, r, 500, "Internal error")
			return
		}
		step, ok := VerifyTOTP(secret, r.PostForm.Get("code"), time.Now())
		if !ok {
			redirect(w, r, "/setup-2fa?error=1")
			return
		}
		if err := EnableTOTP(s.DB, sess.UserID, secret, step, s.Cfg.EncryptionKey); err != nil {
			s.errorPage(w, r, 500, "Internal error")
			return
		}
		codes, err := RegenerateRecoveryCodes(s.DB, sess.UserID)
		if err != nil {
			s.errorPage(w, r, 500, "Internal error")
			return
		}
		Audit(s.DB, "2fa.enabled", ip, nil)
		u, _ := GetUser(s.DB, sess.UserID)
		if err := s.finishLogin(w, r, u); err != nil {
			s.errorPage(w, r, 500, "Internal error")
			return
		}
		Audit(s.DB, "login.success", ip, map[string]any{"method": "totp_setup"})
		s.authPage(w, 200, "Recovery codes", recoveryCodesPage(codes, "/"))
	})

	m.HandleFunc("POST /logout", func(w http.ResponseWriter, r *http.Request) {
		if sess := sessionOf(r); sess != nil {
			DeleteSession(s.DB, sess.IDHash)
			Audit(s.DB, "logout", s.ClientIP(r), nil)
		}
		s.clearSessionCookie(w)
		redirect(w, r, "/login")
	})
}
