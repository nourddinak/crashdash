import assert from 'node:assert/strict';
import { test } from 'node:test';
import zlib from 'node:zlib';
import { acraReport, basic, createAppRow, makeApp } from './helpers.js';

function post(t: ReturnType<typeof makeApp>, auth: string | undefined, body: unknown, headers: Record<string, string> = {}) {
  return t.app.inject({
    method: 'POST',
    url: '/api/ingest/acra',
    headers: { 'content-type': 'application/json', ...(auth ? { authorization: auth } : {}), ...headers },
    payload: typeof body === 'string' || Buffer.isBuffer(body) ? body : JSON.stringify(body),
  });
}

const count = (t: ReturnType<typeof makeApp>, table: string) => (t.db.prepare(`SELECT count(*) AS n FROM ${table}`).get() as { n: number }).n;

test('ingest rejects missing and wrong credentials', async () => {
  const t = makeApp();
  const a = createAppRow(t);
  assert.equal((await post(t, undefined, acraReport(a.pkg))).statusCode, 401);
  assert.equal((await post(t, basic(a.id, 'wrong'), acraReport(a.pkg))).statusCode, 401);
  assert.equal((await post(t, basic('unknown', a.ingestKey), acraReport(a.pkg))).statusCode, 401);
  // The upload token must not work for ingest (keys are not interchangeable).
  assert.equal((await post(t, basic(a.id, a.uploadToken), acraReport(a.pkg))).statusCode, 401);
  assert.equal(count(t, 'reports'), 0);
});

test('ingest key cannot access the dashboard', async () => {
  const t = makeApp();
  const a = createAppRow(t);
  const res = await t.app.inject({ method: 'GET', url: '/', headers: { authorization: basic(a.id, a.ingestKey) } });
  assert.equal(res.statusCode, 303);
});

test('valid report is stored with its fields', async () => {
  const t = makeApp();
  const a = createAppRow(t);
  const res = await post(t, basic(a.id, a.ingestKey), acraReport(a.pkg, { CUSTOM_DATA: { one_ui: '6.1', foreground: 'true' } }));
  assert.equal(res.statusCode, 200);
  const r = t.db.prepare('SELECT * FROM reports').get() as Record<string, unknown>;
  assert.equal(r.version_code, 10);
  assert.equal(r.android_version, '14');
  assert.equal(r.brand, 'samsung');
  assert.equal(r.thread, 'main');
  assert.equal(r.foreground, 1);
  assert.equal(JSON.parse(r.custom_data as string).one_ui, '6.1');
  assert.ok(typeof r.install_hash === 'string' && (r.install_hash as string).length === 32);
  const app = t.db.prepare('SELECT latest_version_code, last_crash_at FROM apps').get() as Record<string, number>;
  assert.equal(app.latest_version_code, 10);
  assert.ok(app.last_crash_at > 0);
});

test('gzip bodies are accepted', async () => {
  const t = makeApp();
  const a = createAppRow(t);
  const gz = zlib.gzipSync(JSON.stringify(acraReport(a.pkg)));
  const res = await post(t, basic(a.id, a.ingestKey), gz, { 'content-encoding': 'gzip' });
  assert.equal(res.statusCode, 200);
  assert.equal(count(t, 'reports'), 1);
});

test('junk is rejected with clear status codes', async () => {
  const t = makeApp({ maxReportBytes: 4096 });
  const a = createAppRow(t);
  const auth = basic(a.id, a.ingestKey);
  assert.equal((await post(t, auth, '{not json')).statusCode, 400);
  assert.equal((await post(t, auth, '[1,2]')).statusCode, 400);
  assert.equal((await post(t, auth, { APP_VERSION_CODE: 1 })).statusCode, 400); // no STACK_TRACE
  assert.equal((await post(t, auth, acraReport(a.pkg, { APP_VERSION_CODE: 'abc' }))).statusCode, 400);
  assert.equal((await post(t, auth, acraReport(a.pkg), { 'content-type': 'text/plain' })).statusCode, 415);
  assert.equal((await post(t, auth, acraReport(a.pkg, { PACKAGE_NAME: 'com.evil' }))).statusCode, 422);
  assert.equal((await post(t, auth, acraReport(a.pkg, { STACK_TRACE: 'x'.repeat(10_000) }))).statusCode, 413);
  // gzip bomb: small compressed, large decompressed
  const bomb = zlib.gzipSync(JSON.stringify(acraReport(a.pkg, { STACK_TRACE: 'y'.repeat(100_000) })));
  assert.ok(bomb.length < 4096);
  assert.equal((await post(t, auth, bomb, { 'content-encoding': 'gzip' })).statusCode, 413);
  assert.equal((await post(t, auth, Buffer.from('nope'), { 'content-encoding': 'gzip' })).statusCode, 400);
  assert.equal(count(t, 'reports'), 0);
});

test('debug package suffix is accepted', async () => {
  const t = makeApp();
  const a = createAppRow(t);
  const res = await post(t, basic(a.id, a.ingestKey), acraReport(a.pkg, { PACKAGE_NAME: a.pkg + '.debug' }));
  assert.equal(res.statusCode, 200);
});

test('duplicate REPORT_ID (ACRA retry) is stored once', async () => {
  const t = makeApp();
  const a = createAppRow(t);
  const rep = acraReport(a.pkg);
  assert.equal((await post(t, basic(a.id, a.ingestKey), rep)).statusCode, 200);
  assert.equal((await post(t, basic(a.id, a.ingestKey), rep)).statusCode, 200);
  assert.equal(count(t, 'reports'), 1);
  assert.equal((t.db.prepare('SELECT event_count FROM issues').get() as { event_count: number }).event_count, 1);
});

test('archived apps are refused', async () => {
  const t = makeApp();
  const a = createAppRow(t);
  t.db.prepare('UPDATE apps SET archived = 1').run();
  assert.equal((await post(t, basic(a.id, a.ingestKey), acraReport(a.pkg))).statusCode, 403);
});

test('rate limit per app', async () => {
  const t = makeApp({ ingestPerMinutePerApp: 2, ingestPerMinutePerIp: 100 });
  const a = createAppRow(t);
  const auth = basic(a.id, a.ingestKey);
  assert.equal((await post(t, auth, acraReport(a.pkg))).statusCode, 200);
  assert.equal((await post(t, auth, acraReport(a.pkg))).statusCode, 200);
  const limited = await post(t, auth, acraReport(a.pkg));
  assert.equal(limited.statusCode, 429);
  assert.ok(Number(limited.headers['retry-after']) > 0);
});

test('rate limit per IP applies before authentication', async () => {
  const t = makeApp({ ingestPerMinutePerIp: 2 });
  createAppRow(t);
  await post(t, basic('x', 'y'), {});
  await post(t, basic('x', 'y'), {});
  assert.equal((await post(t, basic('x', 'y'), {})).statusCode, 429);
});

test('mapping upload needs the upload token and stores the file', async () => {
  const t = makeApp();
  const a = createAppRow(t);
  const mapping = 'com.example.app.Foo -> a.a:\n    1:1:void bar():10:10 -> a\n';
  const up = (auth: string, url = '/api/mapping?versionCode=10&versionName=1.0', payload = mapping) =>
    t.app.inject({ method: 'POST', url, headers: { authorization: auth, 'content-type': 'text/plain' }, payload });
  assert.equal((await up(basic(a.id, a.ingestKey))).statusCode, 401, 'ingest key must not upload mappings');
  assert.equal((await up(basic(a.id, a.uploadToken), '/api/mapping')).statusCode, 400);
  assert.equal((await up(basic(a.id, a.uploadToken), undefined, 'hello world')).statusCode, 422);
  assert.equal((await up(basic(a.id, a.uploadToken))).statusCode, 200);
  assert.equal(count(t, 'mappings'), 1);
});

test('health check', async () => {
  const t = makeApp();
  const res = await t.app.inject({ method: 'GET', url: '/healthz' });
  assert.equal(res.statusCode, 200);
  assert.deepEqual(res.json(), { ok: true });
});
