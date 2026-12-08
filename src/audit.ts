import type { DB } from './db.js';

/** Writes an audit entry. `detail` must never contain secrets or report bodies. */
export function audit(db: DB, event: string, ip: string | null, detail?: Record<string, unknown>): void {
  db.prepare('INSERT INTO audit_log (at, event, ip, detail) VALUES (?, ?, ?, ?)').run(
    Date.now(),
    event,
    ip,
    detail ? JSON.stringify(detail) : null,
  );
}
