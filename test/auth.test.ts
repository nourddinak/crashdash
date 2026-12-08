import assert from 'node:assert/strict';
import { test } from 'node:test';
import { currentStep, totpAt, verifyTotp, base32Decode, base32Encode } from '../src/security/totp.js';
import { decrypt, encrypt } from '../src/security/crypto.js';
import crypto from 'node:crypto';
import { cookieValue, createOwner, form, FORM, fullLogin, makeApp, passwordLogin, sessionRow } from './helpers.js';

test('TOTP matches RFC 6238 test vector', () => {
  const secret = base32Encode(Buffer.from('12345678901234567890'));
  // RFC 6238 SHA-1, T = 59 s -> 94287082 (8 digits); our 6-digit code is the last 6 digits.
  assert.equal(totpAt(secret, Math.floor(59 / 30)), '287082');
  assert.equal(base32Decode(secret).toString(), '12345678901234567890');
  assert.equal(verifyTotp(secret, '000000', 59_000), null);
  assert.equal(verifyTotp(secret, '287082', 59_000), 1);
});

test('TOTP secret is encrypted at rest and round-trips', () => {
  const key = crypto.randomBytes(32);
  const blob = encrypt('JBSWY3DPEHPK3PXP', key);
  assert.ok(!blob.includes('JBSWY3DPEHPK3PXP'));
  assert.equal(decrypt(blob, key), 'JBSWY3DPEHPK3PXP');
  assert.throws(() => decrypt(blob, crypto.randomBytes(32)));
});

test('dashboard requires login', async () => {
  const t = makeApp();
  const res = await t.app.inject({ method: 'GET', url: '/' });
  assert.equal(res.statusCode, 303);
  assert.equal(res.headers.location, '/login');
});

test('first login forces 2FA setup, then grants a full session with secure cookie flags', async () => {
  const t = makeApp();
  await createOwner(t.db);
  const { res, sid } = await passwordLogin(t);
  assert.equal(res.headers.location, '/setup-2fa');
  const setCookie = String(res.headers['set-cookie']);
  assert.match(setCookie, /HttpOnly/i);
  assert.match(setCookie, /SameSite=Strict/i);

  // Partial session must not reach the dashboard.
  const blocked = await t.app.inject({ method: 'GET', url: '/', cookies: { sid: sid! } });
  assert.equal(blocked.headers.location, '/setup-2fa');

  const setup = await t.app.inject({ method: 'GET', url: '/setup-2fa', cookies: { sid: sid! } });
  assert.match(setup.body, /data:image\/png;base64/);

  const full = await fullLogin(t);
  assert.equal(full.recoveryCodes.length, 10);
  const user = t.db.prepare('SELECT totp_secret_enc FROM users').get() as { totp_secret_enc: string };
  assert.ok(user.totp_secret_enc.startsWith('v1.'));
  const home = await t.app.inject({ method: 'GET', url: '/', cookies: { sid: full.sid } });
  assert.equal(home.statusCode, 200);
  assert.match(home.body, /Overview/);
});

test('second login needs a TOTP code; wrong code fails, recovery code works once', async () => {
  const t = makeApp();
  await createOwner(t.db);
  const first = await fullLogin(t);

  const { sid } = await passwordLogin(t);
  assert.equal(sessionRow(t, sid!).stage, 'totp');
  const csrf = sessionRow(t, sid!).csrf_token;
  const bad = await t.app.inject({ method: 'POST', url: '/login/2fa', headers: FORM, cookies: { sid: sid! }, payload: form({ _csrf: csrf, code: '000000' }) });
  assert.equal(bad.statusCode, 401);

  const rc = first.recoveryCodes[0];
  const ok = await t.app.inject({ method: 'POST', url: '/login/2fa', headers: FORM, cookies: { sid: sid! }, payload: form({ _csrf: csrf, code: rc }) });
  assert.equal(ok.statusCode, 303);
  const newSid = cookieValue(ok, 'sid')!;
  assert.notEqual(newSid, sid, 'session id must rotate after login');
  assert.equal(sessionRow(t, newSid).stage, 'full');

  // Same recovery code again is rejected.
  const again = await passwordLogin(t);
  const c2 = sessionRow(t, again.sid!).csrf_token;
  const reuse = await t.app.inject({ method: 'POST', url: '/login/2fa', headers: FORM, cookies: { sid: again.sid! }, payload: form({ _csrf: c2, code: rc }) });
  assert.equal(reuse.statusCode, 401);

  // A valid (next-step) TOTP code works; replaying it fails.
  const code = totpAt(first.secret, currentStep() + 1);
  const totpOk = await t.app.inject({ method: 'POST', url: '/login/2fa', headers: FORM, cookies: { sid: again.sid! }, payload: form({ _csrf: c2, code }) });
  assert.equal(totpOk.statusCode, 303);
  const third = await passwordLogin(t);
  const c3 = sessionRow(t, third.sid!).csrf_token;
  const replay = await t.app.inject({ method: 'POST', url: '/login/2fa', headers: FORM, cookies: { sid: third.sid! }, payload: form({ _csrf: c3, code }) });
  assert.equal(replay.statusCode, 401);
});

test('account locks after repeated wrong passwords, even with the right password', async () => {
  const t = makeApp({ lockoutThreshold: 3, loginMaxPerIpPer15Min: 100 });
  await createOwner(t.db);
  for (let i = 0; i < 3; i++) await passwordLogin(t, 'wrong password!!');
  const { res } = await passwordLogin(t);
  assert.equal(res.statusCode, 429);
  assert.ok((t.db.prepare("SELECT count(*) AS n FROM audit_log WHERE event = 'login.locked'").get() as { n: number }).n >= 1);
});

test('per-IP login rate limit', async () => {
  const t = makeApp({ loginMaxPerIpPer15Min: 2, lockoutThreshold: 100 });
  await createOwner(t.db);
  await passwordLogin(t, 'nope nope nope');
  await passwordLogin(t, 'nope nope nope');
  const { res } = await passwordLogin(t);
  assert.equal(res.statusCode, 429);
});

test('logout all sessions revokes other sessions', async () => {
  const t = makeApp();
  await createOwner(t.db);
  const a = await fullLogin(t);
  const { sid } = await passwordLogin(t);
  const csrf = sessionRow(t, sid!).csrf_token;
  const b = await t.app.inject({
    method: 'POST',
    url: '/login/2fa',
    headers: FORM,
    cookies: { sid: sid! },
    payload: form({ _csrf: csrf, code: totpAt(a.secret, currentStep() + 1) }),
  });
  const sidB = cookieValue(b, 'sid')!;
  const res = await t.app.inject({ method: 'POST', url: '/settings/logout-all', headers: FORM, cookies: { sid: a.sid }, payload: form({ _csrf: a.csrf }) });
  assert.equal(res.statusCode, 303);
  const check = await t.app.inject({ method: 'GET', url: '/', cookies: { sid: sidB } });
  assert.equal(check.headers.location, '/login');
});

test('idle sessions expire', async () => {
  const t = makeApp({ sessionIdleMinutes: 1 });
  await createOwner(t.db);
  const a = await fullLogin(t);
  t.db.prepare('UPDATE sessions SET last_seen_at = last_seen_at - 120000').run();
  const res = await t.app.inject({ method: 'GET', url: '/', cookies: { sid: a.sid } });
  assert.equal(res.headers.location, '/login');
});

test('security headers are set', async () => {
  const t = makeApp({ publicUrl: 'https://crash.example.com' });
  const res = await t.app.inject({ method: 'GET', url: '/login' });
  assert.match(String(res.headers['content-security-policy']), /default-src 'self'/);
  assert.match(String(res.headers['content-security-policy']), /frame-ancestors 'none'/);
  assert.equal(res.headers['x-frame-options'], 'DENY');
  assert.equal(res.headers['referrer-policy'], 'no-referrer');
  assert.match(String(res.headers['strict-transport-security']), /max-age=/);
});
