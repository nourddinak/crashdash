package crashdash

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// RunRetention deletes reports older than the retention period. Issues (and counters) are kept.
func RunRetention(db queryer, retentionDays int) int64 {
	now := nowMs()
	res, err := db.Exec("DELETE FROM reports WHERE received_at < ?", now-int64(retentionDays)*day)
	db.Exec("DELETE FROM audit_log WHERE at < ?", now-365*day) // audit log kept 1 year
	if err != nil {
		return 0
	}
	n, _ := res.RowsAffected()
	return n
}

var backupNameRe = regexp.MustCompile(`^crashdash-.*\.db$`)

// RunBackup writes a consistent copy of the database (safe while running) and keeps the newest `keep`.
func RunBackup(db *sql.DB, dir string, keep int) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	file := filepath.Join(dir, "crashdash-"+time.Now().Format("2006-01-02_150405")+".db")
	if _, err := os.Stat(file); err == nil {
		return file, nil // already taken this second
	}
	if _, err := db.Exec("VACUUM INTO ?", file); err != nil {
		return "", fmt.Errorf("backup failed: %w", err)
	}
	os.Chmod(file, 0o600)
	entries, _ := os.ReadDir(dir)
	var names []string
	for _, e := range entries {
		if backupNameRe.MatchString(e.Name()) {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names) // timestamped names sort chronologically
	for i := 0; i < len(names)-keep; i++ {
		os.Remove(filepath.Join(dir, names[i]))
	}
	return file, nil
}

func hasBackupToday(dir string, now time.Time) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	prefix := "crashdash-" + now.Format("2006-01-02")
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), prefix) {
			return true
		}
	}
	return false
}

// LatestBackupTime returns the newest backup's modification time in ms, or 0.
func LatestBackupTime(dir string) int64 {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	var newest int64
	for _, e := range entries {
		if backupNameRe.MatchString(e.Name()) {
			if info, err := e.Info(); err == nil && info.ModTime().UnixMilli() > newest {
				newest = info.ModTime().UnixMilli()
			}
		}
	}
	return newest
}

// StartJobs runs maintenance every 10 minutes: session cleanup, daily retention, nightly backup.
func StartJobs(ctx context.Context, db *sql.DB, cfg *Config, limits SessionLimits, log *slog.Logger) {
	lastRetentionDay := ""
	tick := func() {
		now := time.Now()
		PurgeExpiredSessions(db, limits)
		if today := now.Format("2006-01-02"); today != lastRetentionDay {
			removed := RunRetention(db, cfg.RetentionDays)
			lastRetentionDay = today
			log.Info("retention run", "removed", removed)
		}
		if now.Hour() >= cfg.BackupHour && !hasBackupToday(cfg.BackupDir, now) {
			if file, err := RunBackup(db, cfg.BackupDir, cfg.BackupKeep); err != nil {
				log.Error("nightly backup failed", "err", err)
			} else {
				log.Info("nightly backup written", "file", file)
			}
		}
	}
	go func() {
		tick()
		t := time.NewTicker(10 * time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				tick()
			}
		}
	}()
}
