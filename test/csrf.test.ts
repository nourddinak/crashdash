import assert from 'node:assert/strict';
import { test } from 'node:test';
import { createOwner, form, FORM, fullLogin, makeApp, USER, PASSWORD } from './helpers.js';

test('login POST without the pre-login CSRF token is rejected', async () => {
  const t = makeApp();
  await createOwner(t.db);
  const res = await t.app.inject({ method: 'POST', url: '/login', headers: FORM, payload: form({ username: USER, password: PASSWORD }) });
  assert.equal(res.statusCode, 403);
  const wrong = await t.app.inject({
    method: 'POST',
    url: '/login',
    headers: FORM,
    cookies: { pre: 'a'.repeat(43) },
    payload: form({ _csrf: 'b'.repeat(43), username: USER, password: PASSWORD }),
  });
  assert.equal(wrong.statusCode, 403);
});

test('dashboard POSTs need the session CSRF token', async () => {
  const t = makeApp();
  await createOwner(t.db);
  const s = await fullLogin(t);
  const payload = { name: 'X', package_name: 'com.x.y' };

  const none = await t.app.inject({ method: 'POST', url: '/apps', headers: FORM, cookies: { sid: s.sid }, payload: form(payload) });
  assert.equal(none.statusCode, 403);
  const wrong = await t.app.inject({ method: 'POST', url: '/apps', headers: FORM, cookies: { sid: s.sid }, payload: form({ ...payload, _csrf: 'nope' }) });
  assert.equal(wrong.statusCode, 403);
  const crossOrigin = await t.app.inject({
    method: 'POST',
    url: '/apps',
    headers: { ...FORM, origin: 'https://evil.example' },
    cookies: { sid: s.sid },
    payload: form({ ...payload, _csrf: s.csrf }),
  });
  assert.equal(crossOrigin.statusCode, 403);
  const crossSite = await t.app.inject({
    method: 'POST',
    url: '/apps',
    headers: { ...FORM, 'sec-fetch-site': 'cross-site' },
    cookies: { sid: s.sid },
    payload: form({ ...payload, _csrf: s.csrf }),
  });
  assert.equal(crossSite.statusCode, 403);
  assert.equal((t.db.prepare('SELECT count(*) AS n FROM apps').get() as { n: number }).n, 0);

  // Real browsers send "Origin: null" on our own forms (Referrer-Policy: no-referrer) — must be allowed.
  const ok = await t.app.inject({
    method: 'POST',
    url: '/apps',
    headers: { ...FORM, origin: 'null', 'sec-fetch-site': 'same-origin' },
    cookies: { sid: s.sid },
    payload: form({ ...payload, _csrf: s.csrf }),
  });
  assert.equal(ok.statusCode, 200);
  assert.equal((t.db.prepare('SELECT count(*) AS n FROM apps').get() as { n: number }).n, 1);
});

test('created app page shows keys once and a filled-in agent prompt', async () => {
  const t = makeApp({ publicUrl: 'https://crash.example.com' });
  await createOwner(t.db);
  const s = await fullLogin(t);
  const res = await t.app.inject({
    method: 'POST',
    url: '/apps',
    headers: FORM,
    cookies: { sid: s.sid },
    payload: form({ name: 'My App', package_name: 'com.me.app', _csrf: s.csrf }),
  });
  const appRow = t.db.prepare('SELECT id, ingest_key_hash FROM apps').get() as { id: string; ingest_key_hash: string };
  assert.match(res.body, /https:\/\/crash\.example\.com\/api\/ingest\/acra/);
  assert.match(res.body, new RegExp(`basicAuthLogin = &quot;${appRow.id}&quot;`));
  assert.match(res.body, /Do you also want Firebase Crashlytics\?/);
  assert.ok(!res.body.includes(appRow.ingest_key_hash), 'hash must not be shown');
  assert.equal(
    (t.db.prepare("SELECT count(*) AS n FROM audit_log WHERE event = 'app.created'").get() as { n: number }).n,
    1,
  );
});
