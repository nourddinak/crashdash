import type { FastifyInstance, FastifyReply, FastifyRequest } from 'fastify';
import QRCode from 'qrcode';
import { audit } from '../audit.js';
import {
  checkUserTotp,
  clearFailures,
  createSession,
  deleteSession,
  dummyVerify,
  enableTotp,
  getUser,
  getUserByName,
  isLocked,
  recordFailure,
  regenerateRecoveryCodes,
  remainingRecoveryCodes,
  useRecoveryCode,
  verifyPassword,
  type User,
} from '../security/auth.js';
import { decrypt, encrypt, randomToken } from '../security/crypto.js';
import { generateTotpSecret, otpauthUri, verifyTotp } from '../security/totp.js';
import type { Ctx } from '../server.js';
import { icon, tip } from '../views/components.js';
import { html, type Html } from '../views/html.js';
import { layout } from '../views/layout.js';

const GENERIC_FAIL = 'Wrong username, password or code.';
const LOCKED = 'Too many failed attempts. Try again later.';

export function setSessionCookie(ctx: Ctx, reply: FastifyReply, raw: string): void {
  reply.setCookie(ctx.cookieName, raw, { path: '/', httpOnly: true, secure: ctx.config.cookieSecure, sameSite: 'strict' });
}

export function clearSessionCookie(ctx: Ctx, reply: FastifyReply): void {
  reply.clearCookie(ctx.cookieName, { path: '/', httpOnly: true, secure: ctx.config.cookieSecure, sameSite: 'strict' });
}

function meta(req: FastifyRequest) {
  return { ip: req.ip, userAgent: String(req.headers['user-agent'] ?? '') };
}

/** Starts a "set up 2FA" session (used after first login and after a 2FA reset). */
export function startSetupSession(ctx: Ctx, req: FastifyRequest, reply: FastifyReply, userId: number): void {
  const pending = encrypt(generateTotpSecret(), ctx.config.encryptionKey);
  setSessionCookie(ctx, reply, createSession(ctx.db, userId, 'setup', meta(req), pending));
}

/** Full login: always issue a NEW session ID (prevents session fixation). */
function finishLogin(ctx: Ctx, req: FastifyRequest, reply: FastifyReply, user: User): void {
  if (req.session) deleteSession(ctx.db, req.session.id_hash);
  clearFailures(ctx.db, user.id);
  setSessionCookie(ctx, reply, createSession(ctx.db, user.id, 'full', meta(req)));
}

function page(reply: FastifyReply, title: string, body: Html, status = 200, csrf?: string) {
  return reply.code(status).type('text/html').send(layout({ title, body, csrf }));
}

function errBox(error?: string): Html | string {
  return error ? html`<div class="flash error">${icon('alert')}<span>${error}</span></div>` : '';
}

function field(ic: string, input: Html): Html {
  return html`<label class="field">${icon(ic)}${input}</label>`;
}

function loginForm(csrf: string, error?: string): Html {
  return html`<section class="auth card">
    <h1>Sign in</h1>
    ${errBox(error)}
    <form method="post" action="/login">
      <input type="hidden" name="_csrf" value="${csrf}" />
      ${field('user', html`<input name="username" autocomplete="username" required maxlength="100" autofocus placeholder="Username" aria-label="Username" />`)}
      ${field('lock', html`<input name="password" type="password" autocomplete="current-password" required maxlength="1000" placeholder="Password" aria-label="Password" />`)}
      <button type="submit" class="btn primary block">Continue${icon('chevron-right')}</button>
    </form>
  </section>`;
}

function codeForm(error?: string, csrf = ''): Html {
  return html`<section class="auth card">
    <div class="auth-icon">${icon('shield', 'big')}</div>
    <h1>Verify it’s you ${tip('Use the 6-digit code from your authenticator app, or one of your recovery codes (XXXX-XXXX-XXXX-XXXX).')}</h1>
    ${errBox(error)}
    <form method="post" action="/login/2fa">
      <input type="hidden" name="_csrf" value="${csrf}" />
      ${field('key', html`<input name="code" class="otp" inputmode="numeric" autocomplete="one-time-code" required maxlength="30" autofocus placeholder="123 456" aria-label="Code" />`)}
      <button type="submit" class="btn primary block">${icon('check')}Verify</button>
    </form>
    <form method="post" action="/logout" class="center"><input type="hidden" name="_csrf" value="${csrf}" /><button class="btn ghost sm">${icon('chevron-left')}Back</button></form>
  </section>`;
}

export function recoveryCodesPage(codes: string[], next: string): Html {
  return html`<section class="auth card wide">
    <div class="auth-icon">${icon('key', 'big')}</div>
    <h1>Recovery codes ${tip('Each works once instead of an authenticator code. Store them in a password manager. They will not be shown again.')}</h1>
    <ol class="codes" id="recovery-codes">${codes.map((c) => html`<li>${c}</li>`)}</ol>
    <div class="row">
      <button type="button" class="btn copy" data-copy="recovery-codes">${icon('copy')}Copy</button>
      <a class="btn primary" href="${next}">${icon('check')}Saved them</a>
    </div>
  </section>`;
}

export function authRoutes(ctx: Ctx) {
  const { db, config } = ctx;
  return async function (app: FastifyInstance) {
    app.get('/login', async (req, reply) => {
      if (req.session?.stage === 'full') return reply.redirect('/', 303);
      let pre = req.cookies[ctx.preCookieName];
      if (!pre || pre.length !== 43) {
        pre = randomToken(32);
        reply.setCookie(ctx.preCookieName, pre, { path: '/', httpOnly: true, secure: config.cookieSecure, sameSite: 'strict' });
      }
      return page(reply, 'Sign in', loginForm(pre));
    });

    app.post('/login', async (req, reply) => {
      const body = req.body as Record<string, string>;
      const pre = req.cookies[ctx.preCookieName]!;
      const fail = (msg: string, status = 401) => page(reply, 'Sign in', loginForm(pre, msg), status);

      const wait = ctx.loginIpLimiter.hit(req.ip);
      if (wait) {
        audit(db, 'login.rate_limited', req.ip);
        reply.header('Retry-After', String(wait));
        return fail(LOCKED, 429);
      }
      const username = String(body.username ?? '').trim().slice(0, 100);
      const password = String(body.password ?? '').slice(0, 1000);
      const user = getUserByName(db, username);
      if (!user) {
        await dummyVerify(password);
        audit(db, 'login.failure', req.ip, { reason: 'unknown_user' });
        return fail(GENERIC_FAIL);
      }
      if (isLocked(user)) {
        await dummyVerify(password);
        audit(db, 'login.failure', req.ip, { reason: 'locked' });
        return fail(LOCKED, 429);
      }
      if (!(await verifyPassword(user.password_hash, password))) {
        const locked = recordFailure(db, user, config.lockoutThreshold, config.lockoutMinutes);
        audit(db, 'login.failure', req.ip, { reason: 'password' });
        if (locked) audit(db, 'login.locked', req.ip, { minutes: config.lockoutMinutes });
        return fail(locked ? LOCKED : GENERIC_FAIL, locked ? 429 : 401);
      }
      // Password OK -> second factor (or 2FA setup if it isn't configured yet).
      if (req.session) deleteSession(db, req.session.id_hash);
      reply.clearCookie(ctx.preCookieName, { path: '/' });
      if (user.totp_secret_enc) {
        setSessionCookie(ctx, reply, createSession(db, user.id, 'totp', meta(req)));
        return reply.redirect('/login/2fa', 303);
      }
      startSetupSession(ctx, req, reply, user.id);
      audit(db, 'login.password_ok_setup_required', req.ip);
      return reply.redirect('/setup-2fa', 303);
    });

    app.get('/login/2fa', async (req, reply) => {
      if (req.session?.stage !== 'totp') return reply.redirect('/login', 303);
      return page(reply, 'Two-factor authentication', codeForm(undefined, req.session.csrf_token));
    });

    app.post('/login/2fa', async (req, reply) => {
      const s = req.session;
      if (s?.stage !== 'totp') return reply.redirect('/login', 303);
      const user = getUser(db, s.user_id)!;
      const fail = (msg: string, status = 401) => page(reply, 'Two-factor authentication', codeForm(msg, s.csrf_token), status);
      const wait = ctx.loginIpLimiter.hit(req.ip);
      if (wait) return fail(LOCKED, 429);
      if (isLocked(user)) {
        deleteSession(db, s.id_hash);
        clearSessionCookie(ctx, reply);
        return fail(LOCKED, 429);
      }
      const code = String((req.body as Record<string, string>).code ?? '').trim().slice(0, 30);
      let method: 'totp' | 'recovery' | null = null;
      if (/^\d{6}$/.test(code.replace(/\s/g, ''))) {
        if (checkUserTotp(db, user, code, config.encryptionKey)) method = 'totp';
      } else if (useRecoveryCode(db, user.id, code)) method = 'recovery';

      if (!method) {
        const locked = recordFailure(db, user, config.lockoutThreshold, config.lockoutMinutes);
        audit(db, 'login.failure', req.ip, { reason: 'second_factor' });
        if (locked) {
          audit(db, 'login.locked', req.ip, { minutes: config.lockoutMinutes });
          deleteSession(db, s.id_hash);
          clearSessionCookie(ctx, reply);
          return fail(LOCKED, 429);
        }
        return fail(GENERIC_FAIL);
      }
      finishLogin(ctx, req, reply, user);
      audit(db, 'login.success', req.ip, { method });
      if (method === 'recovery') {
        const left = remainingRecoveryCodes(db, user.id);
        audit(db, '2fa.recovery_code_used', req.ip, { remaining: left });
        return reply.redirect(`/settings?m=${left <= 3 ? 'recovery-low' : 'recovery-used'}`, 303);
      }
      return reply.redirect('/', 303);
    });

    app.get('/setup-2fa', async (req, reply) => {
      const s = req.session;
      if (s?.stage !== 'setup' || !s.pending_totp_enc) return reply.redirect('/login', 303);
      const user = getUser(db, s.user_id)!;
      const secret = decrypt(s.pending_totp_enc, config.encryptionKey);
      const issuer = `CrashDash (${new URL(config.publicUrl).host})`;
      const qr = await QRCode.toDataURL(otpauthUri(secret, user.username, issuer), { margin: 1, width: 240 });
      const error = (req.query as Record<string, string>).error ? 'Code didn’t match — check your phone’s clock.' : '';
      return page(
        reply,
        'Set up two-factor authentication',
        html`<section class="auth card">
          <div class="steps">
            <span class="step done">${icon('check')}Password</span>${icon('chevron-right', 'sep')}
            <span class="step on">${icon('shield')}2FA</span>${icon('chevron-right', 'sep')}
            <span class="step">${icon('key')}Codes</span>
          </div>
          <h1>Scan with your authenticator ${tip('Google Authenticator, Aegis, 1Password or any TOTP app. 2FA is required.')}</h1>
          <img class="qr" src="${qr}" alt="QR code for your authenticator app" width="220" height="220" />
          <details class="center"><summary>${icon('code')}Enter key manually</summary><code class="secret" id="totp-secret">${secret.match(/.{1,4}/g)!.join(' ')}</code>
            <button type="button" class="icon-btn copy" data-copy="totp-secret" title="Copy key">${icon('copy')}</button></details>
          ${errBox(error)}
          <form method="post" action="/setup-2fa">
            <input type="hidden" name="_csrf" value="${s.csrf_token}" />
            ${field('key', html`<input name="code" class="otp" inputmode="numeric" autocomplete="one-time-code" required maxlength="10" autofocus placeholder="123 456" aria-label="Code" />`)}
            <button type="submit" class="btn primary block">${icon('lock')}Turn on 2FA</button>
          </form>
        </section>`,
      );
    });

    app.post('/setup-2fa', async (req, reply) => {
      const s = req.session;
      if (s?.stage !== 'setup' || !s.pending_totp_enc) return reply.redirect('/login', 303);
      const wait = ctx.loginIpLimiter.hit(req.ip);
      if (wait) return reply.code(429).send('Too many attempts');
      const secret = decrypt(s.pending_totp_enc, config.encryptionKey);
      const step = verifyTotp(secret, String((req.body as Record<string, string>).code ?? ''));
      if (step === null) return reply.redirect('/setup-2fa?error=1', 303);
      enableTotp(db, s.user_id, secret, step, config.encryptionKey);
      const codes = regenerateRecoveryCodes(db, s.user_id);
      audit(db, '2fa.enabled', req.ip);
      const user = getUser(db, s.user_id)!;
      finishLogin(ctx, req, reply, user);
      audit(db, 'login.success', req.ip, { method: 'totp_setup' });
      return page(reply, 'Recovery codes', recoveryCodesPage(codes, '/'));
    });

    app.post('/logout', async (req, reply) => {
      if (req.session) {
        deleteSession(db, req.session.id_hash);
        audit(db, 'logout', req.ip);
      }
      clearSessionCookie(ctx, reply);
      return reply.redirect('/login', 303);
    });
  };
}
