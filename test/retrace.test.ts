import assert from 'node:assert/strict';
import { test } from 'node:test';
import { parseAcraReport } from '../src/crash/acra.js';
import { deobfuscate, saveMapping } from '../src/crash/mappings.js';
import { looksLikeMapping, parseMapping, retrace } from '../src/crash/retrace.js';
import { storeReport, type AppRow } from '../src/crash/store.js';
import { acraReport, createAppRow, makeApp } from './helpers.js';

const MAPPING = `# compiler: R8
# pg_map_id: abc
com.example.app.data.Repository -> a.b:
# {"id":"sourceFile","fileName":"Repository.kt"}
    java.lang.String name -> a
    1:4:void load(int):20:23 -> a
    5:5:java.lang.String com.example.app.util.Strings.clean(java.lang.String):7:7 -> a
    5:5:void load(int):30 -> a
    void save() -> b
    void delete() -> c
    void reset() -> c
com.example.app.ui.MainActivity -> com.example.app.ui.MainActivity:
# {"id":"sourceFile","fileName":"MainActivity.kt"}
    1:1:void onCreate(android.os.Bundle):15:15 -> onCreate
com.example.app.util.Strings -> a.c:
# {"id":"sourceFile","fileName":"Strings.kt"}
com.example.app.BadThing -> a.d:
`;

const OBF = `a.d: something broke
\tat a.b.a(SourceFile:3)
\tat a.b.a(SourceFile:5)
\tat a.b.b(SourceFile)
\tat a.b.c(SourceFile:1)
\tat com.example.app.ui.MainActivity.onCreate(SourceFile:1)
\tat android.app.Activity.performCreate(Activity.java:8595)
Caused by: a.d: inner`;

test('looksLikeMapping', () => {
  assert.ok(looksLikeMapping(MAPPING));
  assert.ok(!looksLikeMapping('just some text\nnothing here'));
});

test('retrace maps classes, methods, lines, inlined frames and source files', () => {
  const out = retrace(OBF, parseMapping(MAPPING)).split('\n');
  assert.equal(out[0], 'com.example.app.BadThing: something broke');
  assert.equal(out[1], '\tat com.example.app.data.Repository.load(Repository.kt:22)'); // 20 + (3 - 1)
  // inlined: callee first, then the outer method
  assert.equal(out[2], '\tat com.example.app.util.Strings.clean(Strings.kt:7)');
  assert.equal(out[3], '\tat com.example.app.data.Repository.load(Repository.kt:30)');
  assert.equal(out[4], '\tat com.example.app.data.Repository.save(Repository.kt)');
  // ambiguous without matching line info: both candidates listed
  assert.match(out[5], /Repository\.delete \| reset/);
  assert.equal(out[6], '\tat com.example.app.ui.MainActivity.onCreate(MainActivity.kt:15)');
  assert.equal(out[7], '\tat android.app.Activity.performCreate(Activity.java:8595)'); // untouched
  assert.equal(out[8], 'Caused by: com.example.app.BadThing: inner');
});

test('mapping is used for display and for grouping across builds', () => {
  const t = makeApp();
  const a = createAppRow(t, 'com.example.app');
  saveMapping(t.db, a.id, 10, '1.0', MAPPING);
  // Build 11 obfuscated the same code differently.
  const MAPPING_11 = MAPPING.replace(/-> a\.b:/, '-> z.q:').replace(/-> a\.d:/, '-> z.r:');
  saveMapping(t.db, a.id, 11, '1.1', MAPPING_11);

  assert.match(deobfuscate(t.db, a.id, 10, OBF)!, /Repository\.load/);
  assert.equal(deobfuscate(t.db, a.id, 99, OBF), null);

  const app = t.db.prepare('SELECT * FROM apps').get() as AppRow;
  const r10 = storeReport(t.db, app, parseAcraReport(acraReport(a.pkg, { APP_VERSION_CODE: 10, STACK_TRACE: OBF })));
  const obf11 = OBF.replace(/a\.b\./g, 'z.q.').replace(/a\.d:/g, 'z.r:');
  const r11 = storeReport(t.db, app, parseAcraReport(acraReport(a.pkg, { APP_VERSION_CODE: 11, STACK_TRACE: obf11 })));
  assert.equal(r10.issueId, r11.issueId, 'same bug in differently obfuscated builds should be one issue');
  const issue = t.db.prepare('SELECT title FROM issues').get() as { title: string };
  assert.equal(issue.title, 'com.example.app.BadThing: inner');
  // Original trace is stored unchanged.
  const stored = t.db.prepare('SELECT stack_trace FROM reports WHERE version_code = 11').get() as { stack_trace: string };
  assert.equal(stored.stack_trace, obf11);
});
