import fs from 'node:fs';
import path from 'node:path';
import type { FastifyBaseLogger } from 'fastify';
import type { Config } from './config.js';
import type { DB } from './db.js';
import { purgeExpiredSessions, type SessionLimits } from './security/auth.js';

/** Deletes reports older than the retention period. Issues (and their counters) are kept. */
export function runRetention(db: DB, retentionDays: number, now = Date.now()): number {
  const cutoff = now - retentionDays * 24 * 3600_000;
  const n = db.prepare('DELETE FROM reports WHERE received_at < ?').run(cutoff).changes;
  db.prepare('DELETE FROM audit_log WHERE at < ?').run(now - 365 * 24 * 3600_000); // audit kept 1 year
  return n;
}

function stamp(d: Date): string {
  const p = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}_${p(d.getHours())}${p(d.getMinutes())}${p(d.getSeconds())}`;
}

/** Online backup (safe while the server is running), then prune to the newest `keep` files. */
export async function runBackup(db: DB, dir: string, keep: number, now = new Date()): Promise<string> {
  fs.mkdirSync(dir, { recursive: true, mode: 0o700 });
  const file = path.join(dir, `crashdash-${stamp(now)}.db`);
  await db.backup(file);
  fs.chmodSync(file, 0o600);
  const backups = fs
    .readdirSync(dir)
    .filter((f) => /^crashdash-.*\.db$/.test(f))
    .sort(); // timestamped names sort chronologically
  for (const old of backups.slice(0, Math.max(0, backups.length - keep))) fs.rmSync(path.join(dir, old));
  return file;
}

function hasBackupToday(dir: string, now: Date): boolean {
  if (!fs.existsSync(dir)) return false;
  const prefix = `crashdash-${stamp(now).slice(0, 10)}`;
  return fs.readdirSync(dir).some((f) => f.startsWith(prefix));
}

/** Starts the periodic maintenance loop (every 10 minutes). Returns a stop function. */
export function startJobs(db: DB, config: Config, limits: SessionLimits, log: FastifyBaseLogger): () => void {
  let lastRetentionDay = '';
  let running = false;
  const tick = async () => {
    if (running) return;
    running = true;
    try {
      const now = new Date();
      purgeExpiredSessions(db, limits);
      const today = now.toDateString();
      if (today !== lastRetentionDay) {
        const removed = runRetention(db, config.retentionDays);
        lastRetentionDay = today;
        log.info({ removed }, 'retention run');
      }
      if (now.getHours() >= config.backupHour && !hasBackupToday(config.backupDir, now)) {
        const file = await runBackup(db, config.backupDir, config.backupKeep, now);
        log.info({ file }, 'nightly backup written');
      }
    } catch (err) {
      log.error({ err }, 'maintenance job failed');
    } finally {
      running = false;
    }
  };
  void tick();
  const timer = setInterval(tick, 10 * 60_000);
  timer.unref();
  return () => clearInterval(timer);
}
