import type { DB } from './db.js';
import type { AppRow } from './crash/store.js';

export interface AppWithStats extends AppRow {
  c24: number;
  c7: number;
  open_issues: number;
}

export function appsWithStats(db: DB, now = Date.now()): AppWithStats[] {
  return db
    .prepare(
      `SELECT a.id, a.name, a.package_name, a.archived, a.latest_version_code, a.latest_version_name, a.last_crash_at, a.created_at,
         (SELECT count(*) FROM reports r WHERE r.app_id = a.id AND r.received_at >= ?) AS c24,
         (SELECT count(*) FROM reports r WHERE r.app_id = a.id AND r.received_at >= ?) AS c7,
         (SELECT count(*) FROM issues i WHERE i.app_id = a.id AND i.status = 'open') AS open_issues
       FROM apps a ORDER BY a.archived, lower(a.name)`,
    )
    .all(now - 24 * 3600_000, now - 7 * 24 * 3600_000) as AppWithStats[];
}

export function getApp(db: DB, id: string): AppRow | undefined {
  return db
    .prepare('SELECT id, name, package_name, archived, latest_version_code, latest_version_name, last_crash_at, created_at FROM apps WHERE id = ?')
    .get(id) as AppRow | undefined;
}

/** Dense hourly crash counts for the last `days` days (optionally for one app). */
export function hourlyCounts(db: DB, days: number, appId?: string, now = Date.now()): { start: number; counts: number[] } {
  const hours = days * 24;
  const endHour = Math.floor(now / 3600_000);
  const startHour = endHour - hours + 1;
  const rows = db
    .prepare(
      `SELECT received_at / 3600000 AS h, count(*) AS n FROM reports
       WHERE received_at >= ? ${appId ? 'AND app_id = ?' : ''} GROUP BY h`,
    )
    .all(...(appId ? [startHour * 3600_000, appId] : [startHour * 3600_000])) as { h: number; n: number }[];
  const counts = new Array<number>(hours).fill(0);
  for (const r of rows) {
    const i = Math.floor(r.h) - startHour;
    if (i >= 0 && i < hours) counts[i] += r.n;
  }
  return { start: startHour * 3600_000, counts };
}

export interface FeedRow {
  id: number;
  received_at: number;
  app_id: string;
  app_name: string;
  issue_id: number;
  title: string;
  brand: string | null;
  model: string | null;
  version_name: string | null;
  android_version: string | null;
}

export function latestCrashes(db: DB, limit = 30): FeedRow[] {
  return db
    .prepare(
      `SELECT r.id, r.received_at, r.app_id, a.name AS app_name, r.issue_id, i.title, r.brand, r.model, r.version_name, r.android_version
       FROM reports r JOIN issues i ON i.id = r.issue_id JOIN apps a ON a.id = r.app_id
       ORDER BY r.received_at DESC, r.id DESC LIMIT ?`,
    )
    .all(limit) as FeedRow[];
}

// ---- dashboard stats ---------------------------------------------------------

const DAY = 24 * 3600_000;

export interface Kpis {
  c24: number;
  prev24: number;
  c7: number;
  prev7: number;
  open: number;
  regressed: number;
  new7: number;
  users7: number;
}

/** Headline numbers, for all apps or one app. */
export function kpis(db: DB, appId?: string, now = Date.now()): Kpis {
  const appFilterR = appId ? 'AND app_id = ?' : '';
  const appArgs = appId ? [appId] : [];
  const count = (from: number, to: number) =>
    (db.prepare(`SELECT count(*) AS n FROM reports WHERE received_at >= ? AND received_at < ? ${appFilterR}`).get(from, to, ...appArgs) as { n: number }).n;
  const issues = db
    .prepare(
      `SELECT sum(status = 'open') AS open, sum(status = 'open' AND regressed = 1) AS regressed, sum(first_seen >= ?) AS new7
       FROM issues WHERE 1 = 1 ${appFilterR}`,
    )
    .get(now - 7 * DAY, ...appArgs) as { open: number | null; regressed: number | null; new7: number | null };
  const users7 = (
    db
      .prepare(`SELECT count(DISTINCT install_hash) AS n FROM reports WHERE received_at >= ? AND install_hash IS NOT NULL ${appFilterR}`)
      .get(now - 7 * DAY, ...appArgs) as { n: number }
  ).n;
  return {
    c24: count(now - DAY, now + 1),
    prev24: count(now - 2 * DAY, now - DAY),
    c7: count(now - 7 * DAY, now + 1),
    prev7: count(now - 14 * DAY, now - 7 * DAY),
    open: issues.open ?? 0,
    regressed: issues.regressed ?? 0,
    new7: issues.new7 ?? 0,
    users7,
  };
}

/**
 * Daily counts (UTC days) for the last `days` days, grouped by a column (app_id or issue_id).
 * Returns key -> array of `days` numbers (oldest first). Used for sparklines.
 */
export function dailySeries(db: DB, by: 'app_id' | 'issue_id', days: number, keys: (string | number)[], now = Date.now()): Map<string, number[]> {
  const out = new Map<string, number[]>();
  if (!keys.length) return out;
  for (const k of keys) out.set(String(k), new Array<number>(days).fill(0));
  const endDay = Math.floor(now / DAY);
  const startDay = endDay - days + 1;
  const rows = db
    .prepare(
      `SELECT ${by} AS k, received_at / ${DAY} AS d, count(*) AS n FROM reports
       WHERE received_at >= ? AND ${by} IN (${keys.map(() => '?').join(',')}) GROUP BY k, d`,
    )
    .all(startDay * DAY, ...keys) as { k: string | number; d: number; n: number }[];
  for (const r of rows) {
    const arr = out.get(String(r.k));
    const i = Math.floor(r.d) - startDay;
    if (arr && i >= 0 && i < days) arr[i] += r.n;
  }
  return out;
}

/** Overall daily totals for the last `days` days (oldest first). */
export function dailyTotals(db: DB, days: number, appId?: string, now = Date.now()): number[] {
  const h = hourlyCounts(db, days, appId, now);
  const out = new Array<number>(days).fill(0);
  h.counts.forEach((n, i) => (out[Math.floor(i / 24)] += n));
  return out;
}

export interface TopIssue {
  id: number;
  title: string;
  status: string;
  regressed: number;
  app_id: string;
  app_name: string;
  recent: number;
  user_count: number;
}

/** Issues with the most events in the last `days` days. */
export function topIssues(db: DB, days = 7, limit = 8, appId?: string, now = Date.now()): TopIssue[] {
  return db
    .prepare(
      `SELECT i.id, i.title, i.status, i.regressed, i.app_id, a.name AS app_name, i.user_count, count(r.id) AS recent
       FROM reports r JOIN issues i ON i.id = r.issue_id JOIN apps a ON a.id = i.app_id
       WHERE r.received_at >= ? ${appId ? 'AND r.app_id = ?' : ''} AND i.status != 'ignored'
       GROUP BY i.id ORDER BY recent DESC LIMIT ?`,
    )
    .all(now - days * DAY, ...(appId ? [appId] : []), limit) as TopIssue[];
}

export function sidebarApps(db: DB, now = Date.now()) {
  return db
    .prepare(
      `SELECT a.id, a.name, a.archived,
         (SELECT count(*) FROM issues i WHERE i.app_id = a.id AND i.status = 'open') AS open_issues,
         (SELECT count(*) FROM reports r WHERE r.app_id = a.id AND r.received_at >= ?) AS c24
       FROM apps a ORDER BY a.archived, lower(a.name)`,
    )
    .all(now - DAY) as { id: string; name: string; archived: number; open_issues: number; c24: number }[];
}
