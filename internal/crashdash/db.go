package crashdash

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite" // pure-Go SQLite driver (no CGO, easy cross-compiling)
)

// migrations run once each, in order, tracked by PRAGMA user_version.
// To change the schema later, append a new entry; never edit an old one.
// (The schema is identical to the earlier Node.js version, so existing databases keep working.)
var migrations = []string{`
CREATE TABLE users (
  id INTEGER PRIMARY KEY,
  username TEXT NOT NULL UNIQUE,
  password_hash TEXT NOT NULL,
  totp_secret_enc TEXT,
  totp_last_step INTEGER NOT NULL DEFAULT 0,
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
  id_hash TEXT PRIMARY KEY,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  stage TEXT NOT NULL,
  csrf_token TEXT NOT NULL,
  pending_totp_enc TEXT,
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
  id TEXT PRIMARY KEY,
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
  resolved_version_code INTEGER,
  first_seen INTEGER NOT NULL,
  last_seen INTEGER NOT NULL,
  event_count INTEGER NOT NULL DEFAULT 0,
  user_count INTEGER NOT NULL DEFAULT 0,
  notes TEXT NOT NULL DEFAULT '',
  UNIQUE (app_id, fingerprint)
);
CREATE INDEX issues_app_last ON issues(app_id, last_seen);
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
  stack_trace TEXT NOT NULL,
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
  size INTEGER NOT NULL,
  data BLOB NOT NULL,
  PRIMARY KEY (app_id, version_code)
);
`}

// OpenDB opens (and creates/migrates) the SQLite database. Use ":memory:" in tests.
//
// One connection is used for everything: SQLite allows a single writer anyway, and this
// makes transactions simple and avoids SQLITE_BUSY inside the process.
func OpenDB(path string) (*sql.DB, error) {
	dsn := "file::memory:?_pragma=foreign_keys(1)"
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, err
		}
		dsn = "file:" + filepath.ToSlash(path) +
			"?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetConnMaxIdleTime(0)
	db.SetConnMaxLifetime(0)
	if err := migrate(db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func migrate(db *sql.DB) error {
	var current int
	if err := db.QueryRow("PRAGMA user_version").Scan(&current); err != nil {
		return err
	}
	if current > len(migrations) {
		return fmt.Errorf("database schema version %d is newer than this CrashDash (%d) — update CrashDash", current, len(migrations))
	}
	for v := current; v < len(migrations); v++ {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[v]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", v+1, err)
		}
		if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", v+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// nowMs is the current time in Unix milliseconds (how all times are stored).
func nowMs() int64 { return time.Now().UnixMilli() }

// queryer is satisfied by *sql.DB and *sql.Tx.
type queryer interface {
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

// count runs a "SELECT count(*) ..." style query returning one integer.
func count(q queryer, query string, args ...any) int64 {
	var n sql.NullInt64
	if err := q.QueryRow(query, args...).Scan(&n); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0
	}
	return n.Int64
}

// inTx runs fn inside a transaction.
func inTx(db *sql.DB, fn func(tx *sql.Tx) error) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

// Nullable helpers: SQL NULL <-> Go pointer.
func nullStr(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

func nullInt(n *int64) any {
	if n == nil {
		return nil
	}
	return *n
}

func strPtr(ns sql.NullString) *string {
	if !ns.Valid {
		return nil
	}
	return &ns.String
}

func intPtr(ni sql.NullInt64) *int64 {
	if !ni.Valid {
		return nil
	}
	return &ni.Int64
}

func deref(s *string, def string) string {
	if s == nil {
		return def
	}
	return *s
}
