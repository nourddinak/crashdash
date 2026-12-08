import crypto from 'node:crypto';
import { loadConfig, type Config } from '../src/config.js';
import { openDb } from '../src/db.js';
import { buildApp } from '../src/server.js';
import { hashPassword } from '../src/security/auth.js';
import { decrypt, randomToken, sha256Hex } from '../src/security/crypto.js';
import { currentStep, totpAt } from '../src/security/totp.js';

export const USER = 'owner';
export const PASSWORD = 'correct horse battery staple';

export function makeApp(overrides: Partial<Config> = {}) {
  const config = loadConfig({
    encryptionKey: crypto.randomBytes(32),
    dbPath: ':memory:',
    logLevel: 'silent',
    cookieSecure: false,
    publicUrl: 'http://localhost:3000',
    trustProxy: false,
    ...overrides,
  });
  const db = openDb(':memory:');
  const { app, ctx } = buildApp(config, db);
  return { app, ctx, db, config };
}

export async function createOwner(db: ReturnType<typeof openDb>) {
  db.prepare('INSERT INTO users (username, password_hash, created_at) VALUES (?, ?, ?)').run(USER, await hashPassword(PASSWORD), Date.now());
}

type Inject = Awaited<ReturnType<ReturnType<typeof makeApp>['app']['inject']>>;

export function cookieValue(res: Inject, name: string): string | undefined {
  return res.cookies.find((c) => c.name === name)?.value;
}

export function form(data: Record<string, string>): string {
  return new URLSearchParams(data).toString();
}

export const FORM = { 'content-type': 'application/x-www-form-urlencoded' };

/** Password step. Returns the partial session cookie value. */
export async function passwordLogin(t: ReturnType<typeof makeApp>, password = PASSWORD) {
  const page = await t.app.inject({ method: 'GET', url: '/login' });
  const pre = cookieValue(page, 'pre')!;
  const res = await t.app.inject({
    method: 'POST',
    url: '/login',
    headers: FORM,
    cookies: { pre },
    payload: form({ _csrf: pre, username: USER, password }),
  });
  return { res, sid: cookieValue(res, 'sid') };
}

export function sessionRow(t: ReturnType<typeof makeApp>, sid: string) {
  return t.db.prepare('SELECT * FROM sessions WHERE id_hash = ?').get(sha256Hex(sid)) as {
    csrf_token: string;
    stage: string;
    pending_totp_enc: string | null;
  };
}

/** Full first login including 2FA setup. Returns a fully authenticated session + the TOTP secret. */
export async function fullLogin(t: ReturnType<typeof makeApp>) {
  const { sid } = await passwordLogin(t);
  const s = sessionRow(t, sid!);
  const secret = decrypt(s.pending_totp_enc!, t.config.encryptionKey);
  const res = await t.app.inject({
    method: 'POST',
    url: '/setup-2fa',
    headers: FORM,
    cookies: { sid: sid! },
    payload: form({ _csrf: s.csrf_token, code: totpAt(secret, currentStep()) }),
  });
  const full = cookieValue(res, 'sid')!;
  const codes = [...res.body.matchAll(/[A-Z2-7]{4}-[A-Z2-7]{4}-[A-Z2-7]{4}-[A-Z2-7]{4}/g)].map((m) => m[0]);
  return { sid: full, csrf: sessionRow(t, full).csrf_token, secret, recoveryCodes: codes, res };
}

export function createAppRow(t: ReturnType<typeof makeApp>, pkg = 'com.example.app') {
  const id = crypto.randomBytes(8).toString('hex');
  const ingestKey = randomToken(32);
  const uploadToken = randomToken(32);
  t.db
    .prepare('INSERT INTO apps (id, name, package_name, ingest_key_hash, upload_token_hash, created_at) VALUES (?, ?, ?, ?, ?, ?)')
    .run(id, 'Test App', pkg, sha256Hex(ingestKey), sha256Hex(uploadToken), Date.now());
  return { id, ingestKey, uploadToken, pkg };
}

export function basic(user: string, pass: string): string {
  return 'Basic ' + Buffer.from(`${user}:${pass}`).toString('base64');
}

export function acraReport(pkg: string, overrides: Record<string, unknown> = {}) {
  return {
    REPORT_ID: crypto.randomUUID(),
    APP_VERSION_CODE: 10,
    APP_VERSION_NAME: '1.0',
    PACKAGE_NAME: pkg,
    ANDROID_VERSION: '14',
    BRAND: 'samsung',
    PHONE_MODEL: 'SM-S918B',
    STACK_TRACE: `java.lang.IllegalStateException: boom\n\tat ${pkg}.Foo.bar(Foo.kt:10)\n\tat ${pkg}.Main.onCreate(Main.kt:5)\n\tat android.app.Activity.performCreate(Activity.java:1)`,
    THREAD_DETAILS: { id: 2, name: 'main' },
    USER_CRASH_DATE: new Date().toISOString(),
    CUSTOM_DATA: { one_ui: '6.1', security_patch: '2026-11-01' },
    INSTALLATION_ID: crypto.randomUUID(),
    ...overrides,
  };
}
