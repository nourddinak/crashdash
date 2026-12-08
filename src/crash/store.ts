import type { DB } from '../db.js';
import type { ParsedReport } from './acra.js';
import { getMapping } from './mappings.js';
import { retrace } from './retrace.js';
import { fingerprint } from './stacktrace.js';

export interface AppRow {
  id: string;
  name: string;
  package_name: string;
  archived: number;
  latest_version_code: number | null;
  latest_version_name: string | null;
  last_crash_at: number | null;
  created_at: number;
}

export interface IssueRow {
  id: number;
  app_id: string;
  fingerprint: string;
  title: string;
  exception_class: string | null;
  status: 'open' | 'resolved' | 'ignored';
  regressed: number;
  resolved_at: number | null;
  resolved_version_code: number | null;
  first_seen: number;
  last_seen: number;
  event_count: number;
  user_count: number;
  notes: string;
}

export interface StoreResult {
  duplicate: boolean;
  issueId: number;
  reportRowId: number | null;
  newIssue: boolean;
  regressed: boolean;
  title: string;
}

/**
 * Stores one report and updates its issue, in a single transaction.
 * - Grouping uses the deobfuscated trace when a mapping for that version is already uploaded,
 *   so the same bug in different (differently obfuscated) builds lands in one issue.
 * - A resolved issue that gets a crash from a version NEWER than the one current at resolve time
 *   is reopened and flagged "regressed". Crashes from old versions don't reopen it.
 */
export function storeReport(db: DB, app: AppRow, r: ParsedReport, now = Date.now()): StoreResult {
  return db.transaction((): StoreResult => {
    if (r.reportId) {
      const dup = db.prepare('SELECT id, issue_id FROM reports WHERE app_id = ? AND report_id = ?').get(app.id, r.reportId) as
        | { id: number; issue_id: number }
        | undefined;
      if (dup) return { duplicate: true, issueId: dup.issue_id, reportRowId: dup.id, newIssue: false, regressed: false, title: '' };
    }

    const mapping = getMapping(db, app.id, r.versionCode);
    const traceForGrouping = mapping ? retrace(r.stackTrace, mapping) : r.stackTrace;
    const fp = fingerprint(traceForGrouping, app.package_name);

    let issue = db.prepare('SELECT * FROM issues WHERE app_id = ? AND fingerprint = ?').get(app.id, fp.hash) as IssueRow | undefined;
    let newIssue = false;
    let regressed = false;
    if (!issue) {
      const info = db
        .prepare(
          `INSERT INTO issues (app_id, fingerprint, title, exception_class, first_seen, last_seen) VALUES (?, ?, ?, ?, ?, ?)`,
        )
        .run(app.id, fp.hash, fp.title, fp.exceptionClass, now, now);
      issue = db.prepare('SELECT * FROM issues WHERE id = ?').get(info.lastInsertRowid) as IssueRow;
      newIssue = true;
    } else if (
      issue.status === 'resolved' &&
      r.versionCode !== null &&
      (issue.resolved_version_code === null || r.versionCode > issue.resolved_version_code)
    ) {
      db.prepare(`UPDATE issues SET status = 'open', regressed = 1, resolved_at = NULL WHERE id = ?`).run(issue.id);
      regressed = true;
    }

    let userInc = 0;
    if (r.installHash) {
      userInc = db.prepare('INSERT OR IGNORE INTO issue_users (issue_id, install_hash) VALUES (?, ?)').run(issue.id, r.installHash).changes;
    }
    db.prepare('UPDATE issues SET event_count = event_count + 1, user_count = user_count + ?, last_seen = MAX(last_seen, ?) WHERE id = ?').run(
      userInc,
      now,
      issue.id,
    );
    if (r.versionCode !== null) {
      db.prepare(
        `INSERT INTO issue_versions (issue_id, version_code, version_name, count, last_seen) VALUES (?, ?, ?, 1, ?)
         ON CONFLICT (issue_id, version_code) DO UPDATE SET count = count + 1, last_seen = excluded.last_seen,
           version_name = COALESCE(excluded.version_name, version_name)`,
      ).run(issue.id, r.versionCode, r.versionName, now);
    }

    const info = db
      .prepare(
        `INSERT INTO reports (app_id, issue_id, report_id, received_at, crash_at, version_code, version_name, android_version,
           brand, model, thread, foreground, install_hash, is_silent, stack_trace, custom_data)
         VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
      )
      .run(
        app.id,
        issue.id,
        r.reportId,
        now,
        r.crashAt,
        r.versionCode,
        r.versionName,
        r.androidVersion,
        r.brand,
        r.model,
        r.thread,
        r.foreground === null ? null : r.foreground ? 1 : 0,
        r.installHash,
        r.isSilent === null ? null : r.isSilent ? 1 : 0,
        r.stackTrace,
        JSON.stringify(r.customData),
      );

    const newerVersion = r.versionCode !== null && (app.latest_version_code === null || r.versionCode >= app.latest_version_code);
    db.prepare(
      `UPDATE apps SET last_crash_at = MAX(COALESCE(last_crash_at, 0), ?),
         latest_version_code = CASE WHEN ? THEN ? ELSE latest_version_code END,
         latest_version_name = CASE WHEN ? THEN ? ELSE latest_version_name END
       WHERE id = ?`,
    ).run(now, newerVersion ? 1 : 0, r.versionCode, newerVersion ? 1 : 0, r.versionName, app.id);

    return { duplicate: false, issueId: issue.id, reportRowId: Number(info.lastInsertRowid), newIssue, regressed, title: issue.title };
  })();
}

/** Changes an issue's status. Resolving remembers the newest version currently known for the app. */
export function setIssueStatus(db: DB, issueId: number, status: IssueRow['status']): void {
  if (status === 'resolved') {
    db.prepare(
      `UPDATE issues SET status = 'resolved', regressed = 0, resolved_at = ?,
         resolved_version_code = (SELECT MAX(v) FROM (
             SELECT latest_version_code AS v FROM apps WHERE apps.id = issues.app_id
             UNION ALL SELECT MAX(version_code) FROM issue_versions WHERE issue_id = issues.id))
       WHERE id = ?`,
    ).run(Date.now(), issueId);
  } else {
    db.prepare(`UPDATE issues SET status = ?, resolved_at = NULL, regressed = CASE WHEN ? = 'open' THEN regressed ELSE 0 END WHERE id = ?`).run(
      status,
      status,
      issueId,
    );
  }
}
