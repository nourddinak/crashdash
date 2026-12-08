import argon2 from 'argon2';
import crypto from 'node:crypto';
import type { DB } from '../db.js';
import { decrypt, encrypt, randomToken, sha256Hex } from './crypto.js';
import { base32Encode, verifyTotp } from './totp.js';

export interface User {
  id: number;
  username: string;
  password_hash: string;
  totp_secret_enc: string | null;
  totp_last_step: number;
  failed_logins: number;
  locked_until: number;
}

export type SessionStage = 'totp' | 'setup' | 'full';

export interface Session {
  id_hash: string;
  user_id: number;
  stage: SessionStage;
  csrf_token: string;
  pending_totp_enc: string | null;
  created_at: number;
  last_seen_at: number;
}

// argon2id parameters: OWASP's 2024 recommendation (19 MiB, t=2) raised a bit; ~50-100 ms on a small VPS.
const ARGON_OPTS = { type: argon2.argon2id, memoryCost: 64 * 1024, timeCost: 3, parallelism: 1 } as const;
export const MIN_PASSWORD_LENGTH = 12;

export function hashPassword(pw: string): Promise<string> {
  return argon2.hash(pw, ARGON_OPTS);
}

export async function verifyPassword(hash: string, pw: string): Promise<boolean> {
  try {
    return await argon2.verify(hash, pw);
  } catch {
    return false;
  }
}

// A fixed dummy hash so unknown usernames take the same time as wrong passwords.
let dummyHash: Promise<string> | null = null;
export function dummyVerify(pw: string): Promise<boolean> {
  dummyHash ??= hashPassword(randomToken(16));
  return dummyHash.then((h) => verifyPassword(h, pw));
}

export function getUserByName(db: DB, username: string): User | undefined {
  return db.prepare('SELECT * FROM users WHERE username = ?').get(username) as User | undefined;
}

export function getUser(db: DB, id: number): User | undefined {
  return db.prepare('SELECT * FROM users WHERE id = ?').get(id) as User | undefined;
}

export function getOwner(db: DB): User | undefined {
  return db.prepare('SELECT * FROM users ORDER BY id LIMIT 1').get() as User | undefined;
}

// ---- lockout ----------------------------------------------------------------

export function isLocked(user: User, now = Date.now()): boolean {
  return user.locked_until > now;
}

/** Records a failure; locks the account when the threshold is reached. Returns true if now locked. */
export function recordFailure(db: DB, user: User, threshold: number, lockMinutes: number, now = Date.now()): boolean {
  const failures = user.failed_logins + 1;
  if (failures >= threshold) {
    db.prepare('UPDATE users SET failed_logins = 0, locked_until = ? WHERE id = ?').run(now + lockMinutes * 60_000, user.id);
    return true;
  }
  db.prepare('UPDATE users SET failed_logins = ? WHERE id = ?').run(failures, user.id);
  return false;
}

export function clearFailures(db: DB, userId: number): void {
  db.prepare('UPDATE users SET failed_logins = 0, locked_until = 0 WHERE id = ?').run(userId);
}

// ---- TOTP -------------------------------------------------------------------

/** Checks a TOTP code against the user's stored secret, with replay protection. */
export function checkUserTotp(db: DB, user: User, code: string, key: Buffer): boolean {
  if (!user.totp_secret_enc) return false;
  const step = verifyTotp(decrypt(user.totp_secret_enc, key), code);
  if (step === null || step <= user.totp_last_step) return false;
  db.prepare('UPDATE users SET totp_last_step = ? WHERE id = ?').run(step, user.id);
  return true;
}

export function enableTotp(db: DB, userId: number, secret: string, step: number, key: Buffer): void {
  db.prepare('UPDATE users SET totp_secret_enc = ?, totp_last_step = ? WHERE id = ?').run(encrypt(secret, key), step, userId);
}

// ---- recovery codes ---------------------------------------------------------

function normalizeRecovery(code: string): string {
  return code.toUpperCase().replace(/[^A-Z2-7]/g, '');
}

/**
 * Generates 10 fresh codes (80 bits each), replacing old ones. Returns the plain codes (shown once).
 * Codes are random and high-entropy, so a plain SHA-256 is enough (no need for slow argon2 here).
 */
export function regenerateRecoveryCodes(db: DB, userId: number): string[] {
  const codes = Array.from({ length: 10 }, () => {
    const raw = base32Encode(crypto.randomBytes(10)); // 16 chars
    return raw.match(/.{4}/g)!.join('-');
  });
  db.transaction(() => {
    db.prepare('DELETE FROM recovery_codes WHERE user_id = ?').run(userId);
    const ins = db.prepare('INSERT INTO recovery_codes (user_id, code_hash) VALUES (?, ?)');
    for (const c of codes) ins.run(userId, sha256Hex(normalizeRecovery(c)));
  })();
  return codes;
}

/** Consumes a recovery code if valid and unused. */
export function useRecoveryCode(db: DB, userId: number, code: string): boolean {
  const norm = normalizeRecovery(code);
  if (norm.length !== 16) return false;
  const res = db
    .prepare('UPDATE recovery_codes SET used_at = ? WHERE user_id = ? AND code_hash = ? AND used_at IS NULL')
    .run(Date.now(), userId, sha256Hex(norm));
  return res.changes === 1;
}

export function remainingRecoveryCodes(db: DB, userId: number): number {
  return (db.prepare('SELECT count(*) AS n FROM recovery_codes WHERE user_id = ? AND used_at IS NULL').get(userId) as { n: number }).n;
}

// ---- sessions ---------------------------------------------------------------

/** Creates a session and returns the raw cookie value (only its hash is stored). */
export function createSession(
  db: DB,
  userId: number,
  stage: SessionStage,
  meta: { ip: string; userAgent: string },
  pendingTotpEnc: string | null = null,
): string {
  const raw = randomToken(32);
  const now = Date.now();
  db.prepare(
    `INSERT INTO sessions (id_hash, user_id, stage, csrf_token, pending_totp_enc, created_at, last_seen_at, ip, user_agent)
     VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
  ).run(sha256Hex(raw), userId, stage, randomToken(32), pendingTotpEnc, now, now, meta.ip, meta.userAgent.slice(0, 300));
  return raw;
}

export interface SessionLimits {
  idleMs: number;
  maxMs: number;
  /** Partly-authenticated sessions (between password and 2FA) expire quickly. */
  pendingMs: number;
}

export function loadSession(db: DB, raw: string | undefined, limits: SessionLimits, now = Date.now()): Session | null {
  if (!raw || raw.length > 100) return null;
  const idHash = sha256Hex(raw);
  const s = db.prepare('SELECT * FROM sessions WHERE id_hash = ?').get(idHash) as Session | undefined;
  if (!s) return null;
  const idleLimit = s.stage === 'full' ? limits.idleMs : limits.pendingMs;
  if (now - s.last_seen_at > idleLimit || now - s.created_at > limits.maxMs) {
    db.prepare('DELETE FROM sessions WHERE id_hash = ?').run(idHash);
    return null;
  }
  // Touch at most once a minute to keep writes low.
  if (now - s.last_seen_at > 60_000) {
    db.prepare('UPDATE sessions SET last_seen_at = ? WHERE id_hash = ?').run(now, idHash);
    s.last_seen_at = now;
  }
  return s;
}

export function deleteSession(db: DB, idHash: string): void {
  db.prepare('DELETE FROM sessions WHERE id_hash = ?').run(idHash);
}

export function deleteAllSessions(db: DB, userId: number): number {
  return db.prepare('DELETE FROM sessions WHERE user_id = ?').run(userId).changes;
}

export function purgeExpiredSessions(db: DB, limits: SessionLimits, now = Date.now()): void {
  db.prepare(
    `DELETE FROM sessions WHERE created_at < ? OR (stage = 'full' AND last_seen_at < ?) OR (stage != 'full' AND last_seen_at < ?)`,
  ).run(now - limits.maxMs, now - limits.idleMs, now - limits.pendingMs);
}
