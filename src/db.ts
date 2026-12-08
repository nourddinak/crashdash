import fs from 'node:fs';
import path from 'node:path';
import Database from 'better-sqlite3';

export type DB = Database.Database;

/**
 * Schema migrations. Each entry runs once, in order, tracked by `PRAGMA user_version`.
 * To change the schema later, append a new entry; never edit an old one.
 */
const MIGRATIONS: string[] = [
  `
  CREATE TABLE users (
    id INTEGER PRIMARY KEY,
    username TEXT NOT NULL UNIQUE,
    password_hash TEXT NOT NULL,
    totp_secret_enc TEXT,            -- AES-256-GCM encrypted, NULL until 2FA is set up
    totp_last_step INTEGER NOT NULL DEFAULT 0, -- last accepted TOTP time step (replay protection)
    failed_logins INTEGER NOT NULL DEFAULT 0,
    locked_until INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL
  );

  CREATE TABLE recovery_codes (
    id INTEGER PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    code_hash TEXT NOT NULL,
    used_at INTEGER
  );

  CREATE TABLE sessions (
    id_hash TEXT PRIMARY KEY,         -- sha256 of the cookie value; the raw ID is never stored
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    stage TEXT NOT NULL,              -- 'totp' (password ok, needs code) | 'setup' (needs 2FA setup) | 'full'
    csrf_token TEXT NOT NULL,
    pending_totp_enc TEXT,            -- secret being set up, encrypted
    created_at INTEGER NOT NULL,
    last_seen_at INTEGER NOT NULL,
    ip TEXT,
    user_agent TEXT
  );

  CREATE TABLE audit_log (
    id INTEGER PRIMARY KEY,
    at INTEGER NOT NULL,
    event TEXT NOT NULL,
    ip TEXT,
    detail TEXT
  );
  CREATE INDEX audit_at ON audit_log(at);

  CREATE TABLE apps (
    id TEXT PRIMARY KEY,              -- public app ID (HTTP Basic login for ingest)
    name TEXT NOT NULL,
    package_name TEXT NOT NULL,
    ingest_key_hash TEXT NOT NULL,
    upload_token_hash TEXT NOT NULL,
    archived INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL,
    latest_version_code INTEGER,
    latest_version_name TEXT,
    last_crash_at INTEGER
  );

  CREATE TABLE issues (
    id INTEGER PRIMARY KEY,
    app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    fingerprint TEXT NOT NULL,
    title TEXT NOT NULL,
    exception_class TEXT,
    status TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open','resolved','ignored')),
    regressed INTEGER NOT NULL DEFAULT 0,
    resolved_at INTEGER,
    resolved_version_code INTEGER,    -- newest app version known when it was resolved
    first_seen INTEGER NOT NULL,
    last_seen INTEGER NOT NULL,
    event_count INTEGER NOT NULL DEFAULT 0,
    user_count INTEGER NOT NULL DEFAULT 0,
    notes TEXT NOT NULL DEFAULT '',
    UNIQUE (app_id, fingerprint)
  );
  CREATE INDEX issues_app_last ON issues(app_id, last_seen);

  -- Kept forever (issue summaries survive report retention).
  CREATE TABLE issue_users (
    issue_id INTEGER NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
    install_hash TEXT NOT NULL,
    PRIMARY KEY (issue_id, install_hash)
  ) WITHOUT ROWID;

  CREATE TABLE issue_versions (
    issue_id INTEGER NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
    version_code INTEGER NOT NULL,
    version_name TEXT,
    count INTEGER NOT NULL DEFAULT 0,
    last_seen INTEGER NOT NULL,
    PRIMARY KEY (issue_id, version_code)
  ) WITHOUT ROWID;

  CREATE TABLE reports (
    id INTEGER PRIMARY KEY,
    app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    issue_id INTEGER NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
    report_id TEXT,
    received_at INTEGER NOT NULL,
    crash_at INTEGER,
    version_code INTEGER,
    version_name TEXT,
    android_version TEXT,
    brand TEXT,
    model TEXT,
    thread TEXT,
    foreground INTEGER,
    install_hash TEXT,
    is_silent INTEGER,
    stack_trace TEXT NOT NULL,        -- original (possibly obfuscated) trace
    custom_data TEXT NOT NULL DEFAULT '{}',
    UNIQUE (app_id, report_id)
  );
  CREATE INDEX reports_issue_time ON reports(issue_id, received_at);
  CREATE INDEX reports_app_time ON reports(app_id, received_at);
  CREATE INDEX reports_time ON reports(received_at);

  CREATE TABLE mappings (
    app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    version_code INTEGER NOT NULL,
    version_name TEXT,
    uploaded_at INTEGER NOT NULL,
    size INTEGER NOT NULL,            -- uncompressed bytes
    data BLOB NOT NULL,               -- gzip of mapping.txt
    PRIMARY KEY (app_id, version_code)
  );
  `,
];

export function openDb(file: string): DB {
  if (file !== ':memory:') fs.mkdirSync(path.dirname(file), { recursive: true });
  const db = new Database(file);
  db.pragma('journal_mode = WAL');
  db.pragma('synchronous = NORMAL');
  db.pragma('foreign_keys = ON');
  db.pragma('busy_timeout = 5000');
  migrate(db);
  return db;
}

function migrate(db: DB): void {
  const current = db.pragma('user_version', { simple: true }) as number;
  for (let v = current; v < MIGRATIONS.length; v++) {
    db.transaction(() => {
      db.exec(MIGRATIONS[v]);
      db.pragma(`user_version = ${v + 1}`);
    })();
  }
}
