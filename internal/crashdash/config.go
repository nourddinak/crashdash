package crashdash

import (
	"bufio"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Config holds every setting. All values come from environment variables (see .env.example).
type Config struct {
	PublicURL          string // e.g. https://crash.example.com (no trailing slash)
	Host               string
	Port               int
	DataDir            string
	DBPath             string
	BackupDir          string
	EncryptionKey      []byte // 32 bytes, AES-256-GCM key for TOTP secrets
	CookieSecure       bool
	TrustProxy         string // "loopback", "uniquelocal", "true", "false" or a comma-separated CIDR list
	SessionIdleMinutes int
	SessionMaxHours    int
	LoginMaxPerIP      int
	LockoutThreshold   int
	LockoutMinutes     int
	IngestPerMinApp    int
	IngestPerMinIP     int
	MaxReportBytes     int64
	MaxMappingBytes    int64
	RetentionDays      int
	BackupKeep         int
	BackupHour         int
	LogLevel           string
	// Updates
	UpdateRepo  string // GitHub "owner/name" whose releases are checked
	UpdateCheck bool   // check GitHub for new releases
	Updater     string // "systemd" when the installer's one-click updater is available
}

// LoadEnvFile sets variables from a KEY=VALUE file. Existing environment variables win.
// A missing file is not an error.
func LoadEnvFile(path string) error {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
			v = v[1 : len(v)-1]
		}
		if _, exists := os.LookupEnv(k); !exists {
			os.Setenv(k, v)
		}
	}
	return sc.Err()
}

func envInt(name string, def, min int) (int, error) {
	raw := os.Getenv(name)
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < min {
		return 0, fmt.Errorf("%s must be an integer >= %d", name, min)
	}
	return n, nil
}

func envBool(name string, def bool) bool {
	switch strings.ToLower(os.Getenv(name)) {
	case "":
		return def
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func envStr(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

// ParseEncryptionKey decodes ENCRYPTION_KEY (32 bytes, base64).
func ParseEncryptionKey(raw string) ([]byte, error) {
	if raw == "" {
		return nil, errors.New("ENCRYPTION_KEY is not set. Generate one with:  openssl rand -base64 32")
	}
	key, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		key, err = base64.RawStdEncoding.DecodeString(raw)
	}
	if err != nil || len(key) != 32 {
		return nil, errors.New("ENCRYPTION_KEY must be 32 bytes, base64-encoded")
	}
	return key, nil
}

// LoadConfig reads the configuration from the environment.
func LoadConfig() (*Config, error) {
	c := &Config{}
	var err error
	ints := []struct {
		dst      *int
		name     string
		def, min int
	}{
		{&c.Port, "PORT", 3000, 1},
		{&c.SessionIdleMinutes, "SESSION_IDLE_MINUTES", 30, 1},
		{&c.SessionMaxHours, "SESSION_MAX_HOURS", 24, 1},
		{&c.LoginMaxPerIP, "LOGIN_MAX_PER_IP", 10, 1},
		{&c.LockoutThreshold, "LOCKOUT_THRESHOLD", 5, 1},
		{&c.LockoutMinutes, "LOCKOUT_MINUTES", 15, 1},
		{&c.IngestPerMinApp, "INGEST_PER_MINUTE_PER_APP", 120, 1},
		{&c.IngestPerMinIP, "INGEST_PER_MINUTE_PER_IP", 30, 1},
		{&c.RetentionDays, "RETENTION_DAYS", 90, 1},
		{&c.BackupKeep, "BACKUP_KEEP", 14, 1},
		{&c.BackupHour, "BACKUP_HOUR", 3, 0},
	}
	for _, i := range ints {
		if *i.dst, err = envInt(i.name, i.def, i.min); err != nil {
			return nil, err
		}
	}
	maxReport, err := envInt("MAX_REPORT_BYTES", 1024*1024, 1024)
	if err != nil {
		return nil, err
	}
	maxMapping, err := envInt("MAX_MAPPING_BYTES", 150*1024*1024, 1024)
	if err != nil {
		return nil, err
	}
	c.MaxReportBytes, c.MaxMappingBytes = int64(maxReport), int64(maxMapping)

	c.PublicURL = strings.TrimRight(envStr("PUBLIC_URL", "http://localhost:3000"), "/")
	if u, err := url.Parse(c.PublicURL); err != nil || u.Host == "" {
		return nil, errors.New("PUBLIC_URL must be a full URL like https://crash.example.com")
	}
	c.Host = envStr("HOST", "127.0.0.1")
	if c.DataDir, err = filepath.Abs(envStr("DATA_DIR", "./data")); err != nil {
		return nil, err
	}
	c.DBPath = filepath.Join(c.DataDir, "crashdash.db")
	if c.BackupDir, err = filepath.Abs(envStr("BACKUP_DIR", filepath.Join(c.DataDir, "backups"))); err != nil {
		return nil, err
	}
	if c.EncryptionKey, err = ParseEncryptionKey(os.Getenv("ENCRYPTION_KEY")); err != nil {
		return nil, err
	}
	c.CookieSecure = envBool("COOKIE_SECURE", true)
	c.TrustProxy = envStr("TRUST_PROXY", "loopback")
	c.LogLevel = envStr("LOG_LEVEL", "info")
	c.UpdateRepo = envStr("UPDATE_REPO", "nourddinak/crashdash")
	c.UpdateCheck = envBool("UPDATE_CHECK", true)
	c.Updater = os.Getenv("UPDATER")
	return c, nil
}

// HTTPS reports whether the dashboard is served over https (enables HSTS).
func (c *Config) HTTPS() bool { return strings.HasPrefix(c.PublicURL, "https://") }

// PublicOrigin is scheme://host of PUBLIC_URL.
func (c *Config) PublicOrigin() string {
	u, _ := url.Parse(c.PublicURL)
	return u.Scheme + "://" + u.Host
}

// PublicHost is the host part of PUBLIC_URL.
func (c *Config) PublicHost() string {
	u, _ := url.Parse(c.PublicURL)
	return u.Host
}
