import assert from 'node:assert/strict';
import { test } from 'node:test';
import { parseAcraReport } from '../src/crash/acra.js';
import { setIssueStatus, storeReport, type AppRow } from '../src/crash/store.js';
import { fingerprint, parseStackTrace } from '../src/crash/stacktrace.js';
import { runRetention } from '../src/jobs.js';
import { acraReport, createAppRow, makeApp } from './helpers.js';

const PKG = 'com.example.app';
const trace = (line: number, extra = '') => `java.lang.IllegalStateException: boom ${extra}
\tat ${PKG}.data.Repo.load(Repo.kt:${line})
\tat ${PKG}.ui.Main.onCreate(Main.kt:${line + 7})
\tat android.app.Activity.performCreate(Activity.java:8595)`;

test('line numbers and messages do not change the fingerprint', () => {
  const a = fingerprint(trace(10, 'id=1'), PKG);
  const b = fingerprint(trace(99, 'id=2'), PKG);
  assert.equal(a.hash, b.hash);
  assert.equal(a.exceptionClass, 'java.lang.IllegalStateException');
  assert.equal(a.title, 'java.lang.IllegalStateException: boom id=1');
});

test('different exception class or app frames give different fingerprints', () => {
  const base = fingerprint(trace(10), PKG).hash;
  assert.notEqual(fingerprint(trace(10).replace('IllegalStateException', 'IllegalArgumentException'), PKG).hash, base);
  assert.notEqual(fingerprint(trace(10).replace('Repo.load', 'Repo.save'), PKG).hash, base);
});

test('framework frames below the app frames are ignored', () => {
  const a = fingerprint(trace(10), PKG).hash;
  const b = fingerprint(trace(10).replace('Activity.java:8595', 'Activity.java:9000').replace('performCreate', 'performCreate2'), PKG).hash;
  assert.equal(a, b);
});

test('root cause is used for grouping and title', () => {
  const t = `java.lang.RuntimeException: Unable to start activity ComponentInfo{x/y}: java.lang.NullPointerException
\tat android.app.ActivityThread.performLaunchActivity(ActivityThread.java:3)
Caused by: java.lang.NullPointerException: name was null
\tat ${PKG}.ui.Main.render(Main.kt:42)
\t... 5 more`;
  const sections = parseStackTrace(t);
  assert.equal(sections.length, 2);
  const fp = fingerprint(t, PKG);
  assert.equal(fp.exceptionClass, 'java.lang.NullPointerException');
  assert.equal(fp.title, 'java.lang.NullPointerException: name was null');
});

test('lambda / synthetic class suffixes are normalized', () => {
  const a = fingerprint(`java.lang.Error: x\n\tat ${PKG}.A$$ExternalSyntheticLambda3.run(Unknown Source:2)`, PKG).hash;
  const b = fingerprint(`java.lang.Error: x\n\tat ${PKG}.A$$ExternalSyntheticLambda7.run(Unknown Source:2)`, PKG).hash;
  assert.equal(a, b);
});

function store(t: ReturnType<typeof makeApp>, appId: string, versionCode: number, install = 'i1', line = 10) {
  const app = t.db.prepare('SELECT * FROM apps WHERE id = ?').get(appId) as AppRow;
  return storeReport(
    t.db,
    app,
    parseAcraReport(acraReport(PKG, { APP_VERSION_CODE: versionCode, INSTALLATION_ID: install, STACK_TRACE: trace(line) })),
  );
}

test('reports group into one issue with counts, users and versions', () => {
  const t = makeApp();
  const a = createAppRow(t, PKG);
  const r1 = store(t, a.id, 10, 'u1', 10);
  const r2 = store(t, a.id, 11, 'u1', 55);
  const r3 = store(t, a.id, 11, 'u2', 70);
  assert.ok(r1.newIssue);
  assert.ok(!r2.newIssue);
  assert.equal(r1.issueId, r3.issueId);
  const issue = t.db.prepare('SELECT * FROM issues').get() as { event_count: number; user_count: number };
  assert.equal(issue.event_count, 3);
  assert.equal(issue.user_count, 2);
  const versions = t.db.prepare('SELECT version_code, count FROM issue_versions ORDER BY version_code').all();
  assert.deepEqual(versions.map((v) => ({ ...(v as object) })), [
    { version_code: 10, count: 1 },
    { version_code: 11, count: 2 },
  ]);
});

test('resolved issue reopens as regressed only for a newer version', () => {
  const t = makeApp();
  const a = createAppRow(t, PKG);
  const { issueId } = store(t, a.id, 10);
  setIssueStatus(t.db, issueId, 'resolved');
  let issue = t.db.prepare('SELECT * FROM issues WHERE id = ?').get(issueId) as { status: string; regressed: number; resolved_version_code: number };
  assert.equal(issue.status, 'resolved');
  assert.equal(issue.resolved_version_code, 10);

  // Same (old) version: stays resolved.
  const same = store(t, a.id, 10);
  assert.equal(same.regressed, false);
  issue = t.db.prepare('SELECT * FROM issues WHERE id = ?').get(issueId) as typeof issue;
  assert.equal(issue.status, 'resolved');

  // Newer version: reopened + regressed.
  const newer = store(t, a.id, 12);
  assert.equal(newer.regressed, true);
  issue = t.db.prepare('SELECT * FROM issues WHERE id = ?').get(issueId) as typeof issue;
  assert.equal(issue.status, 'open');
  assert.equal(issue.regressed, 1);
});

test('ignored issues stay ignored', () => {
  const t = makeApp();
  const a = createAppRow(t, PKG);
  const { issueId } = store(t, a.id, 10);
  setIssueStatus(t.db, issueId, 'ignored');
  store(t, a.id, 99);
  assert.equal((t.db.prepare('SELECT status FROM issues').get() as { status: string }).status, 'ignored');
});

test('retention deletes old reports but keeps issue summaries', () => {
  const t = makeApp();
  const a = createAppRow(t, PKG);
  store(t, a.id, 10);
  t.db.prepare('UPDATE reports SET received_at = received_at - ?').run(100 * 24 * 3600_000);
  store(t, a.id, 10, 'u2');
  assert.equal(runRetention(t.db, 90), 1);
  assert.equal((t.db.prepare('SELECT count(*) AS n FROM reports').get() as { n: number }).n, 1);
  const issue = t.db.prepare('SELECT event_count, user_count FROM issues').get() as { event_count: number; user_count: number };
  assert.equal(issue.event_count, 2);
  assert.equal(issue.user_count, 2);
});
