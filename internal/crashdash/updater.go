package crashdash

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// How updates work
//
//   - The server asks GitHub for the latest release every 6 hours (UPDATE_CHECK=false turns it off).
//   - When a newer one exists, the sidebar shows "Update to vX.Y.Z" and Settings → Updates has a button.
//   - The button writes the wanted version to DATA_DIR/update/request. The installer set up a systemd
//     path unit that watches that file and runs `crashdash update` as root: it downloads the release,
//     checks its SHA-256, backs up the database, swaps the binary, restarts, and rolls back
//     automatically if the new version doesn't pass the health check.
//   - Progress is written to DATA_DIR/update/status.json, which the settings page polls.
//
// The web app itself never runs anything as root; it can only ask for a release tag, and the
// root-side script only installs a NEWER, checksum-verified release from the configured repository.

// ReleaseInfo describes a GitHub release.
type ReleaseInfo struct {
	Tag         string `json:"tag_name"`
	Name        string `json:"name"`
	URL         string `json:"html_url"`
	Notes       string `json:"body"`
	PublishedAt string `json:"published_at"`
}

// UpdateStatus is written by the root-side updater script.
type UpdateStatus struct {
	State   string `json:"state"` // requested | running | done | failed
	From    string `json:"from"`
	To      string `json:"to"`
	Message string `json:"message"`
	At      int64  `json:"at"` // unix seconds
}

type Updater struct {
	cfg     *Config
	current string
	log     *slog.Logger
	client  *http.Client

	mu        sync.Mutex
	latest    *ReleaseInfo
	checkedAt time.Time
	lastErr   string
}

func NewUpdater(cfg *Config, current string, log *slog.Logger) *Updater {
	return &Updater{cfg: cfg, current: current, log: log, client: &http.Client{Timeout: 15 * time.Second}}
}

var semverRe = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)$`)

// ValidTag reports whether s is a plain release tag like v1.2.3.
func ValidTag(s string) bool { return semverRe.MatchString(s) && strings.HasPrefix(s, "v") }

// NewerVersion reports whether a is a newer version than b (both like v1.2.3).
func NewerVersion(a, b string) bool {
	pa, pb := semverRe.FindStringSubmatch(a), semverRe.FindStringSubmatch(b)
	if pa == nil {
		return false
	}
	if pb == nil {
		return false // unknown current version (e.g. a dev build): don't nag
	}
	for i := 1; i <= 3; i++ {
		x, _ := strconv.Atoi(pa[i])
		y, _ := strconv.Atoi(pb[i])
		if x != y {
			return x > y
		}
	}
	return false
}

// Current is the running version.
func (u *Updater) Current() string { return u.current }

// Latest returns the last known release, when it was checked and the last error.
func (u *Updater) Latest() (*ReleaseInfo, time.Time, string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.latest, u.checkedAt, u.lastErr
}

// Available returns the latest release if it is newer than the running version.
func (u *Updater) Available() *ReleaseInfo {
	if u == nil {
		return nil
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.latest != nil && NewerVersion(u.latest.Tag, u.current) {
		return u.latest
	}
	return nil
}

// OneClick reports whether the installer's updater service is available.
func (u *Updater) OneClick() bool {
	if u.cfg.Updater != "systemd" {
		return false
	}
	st, err := os.Stat(u.dir())
	return err == nil && st.IsDir()
}

func (u *Updater) dir() string { return filepath.Join(u.cfg.DataDir, "update") }

// Check asks GitHub for the latest release.
func (u *Updater) Check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://api.github.com/repos/"+u.cfg.UpdateRepo+"/releases/latest", nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "crashdash-updater")
	res, err := u.client.Do(req)
	var info ReleaseInfo
	if err == nil {
		defer res.Body.Close()
		switch {
		case res.StatusCode == 404:
			err = errors.New("no releases published yet")
		case res.StatusCode != 200:
			err = fmt.Errorf("GitHub answered HTTP %d", res.StatusCode)
		default:
			err = json.NewDecoder(res.Body).Decode(&info)
			if err == nil && !ValidTag(info.Tag) {
				err = fmt.Errorf("unexpected release tag %q", info.Tag)
			}
		}
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.checkedAt = time.Now()
	if err != nil {
		u.lastErr = err.Error()
		return err
	}
	if len(info.Notes) > 4000 {
		info.Notes = info.Notes[:4000] + "…"
	}
	u.latest, u.lastErr = &info, ""
	return nil
}

// Start checks shortly after start-up and then every 6 hours.
func (u *Updater) Start(ctx context.Context) {
	if !u.cfg.UpdateCheck {
		return
	}
	go func() {
		t := time.NewTimer(20 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := u.Check(ctx); err != nil {
					u.log.Info("update check failed", "err", err)
				} else if a := u.Available(); a != nil {
					u.log.Info("update available", "current", u.current, "latest", a.Tag)
				}
				t.Reset(6 * time.Hour)
			}
		}
	}()
}

// Request asks the root-side updater to install tag.
func (u *Updater) Request(tag string) error {
	if !ValidTag(tag) {
		return errors.New("invalid version")
	}
	if !u.OneClick() {
		return errors.New("one-click updates are not set up on this server")
	}
	if st := u.Status(); st != nil && (st.State == "running" || st.State == "requested") && time.Since(time.Unix(st.At, 0)) < 10*time.Minute {
		return errors.New("an update is already running")
	}
	status, _ := json.Marshal(UpdateStatus{State: "requested", From: u.current, To: tag, Message: "Waiting for the updater…", At: time.Now().Unix()})
	os.WriteFile(filepath.Join(u.dir(), "status.json"), status, 0o640)
	tmp := filepath.Join(u.dir(), ".request.tmp")
	if err := os.WriteFile(tmp, []byte(tag+"\n"), 0o640); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(u.dir(), "request")) // atomic: the watcher sees the whole file
}

// Status returns the updater's progress, if any.
func (u *Updater) Status() *UpdateStatus {
	b, err := os.ReadFile(filepath.Join(u.dir(), "status.json"))
	if err != nil {
		return nil
	}
	var st UpdateStatus
	if json.Unmarshal(b, &st) != nil {
		return nil
	}
	return &st
}
