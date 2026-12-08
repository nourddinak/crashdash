package crashdash

import (
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"
)

// ---- users ------------------------------------------------------------------

type User struct {
	ID            int64
	Username      string
	PasswordHash  string
	TOTPSecretEnc *string
	TOTPLastStep  int64
	FailedLogins  int64
	LockedUntil   int64
}

const userCols = "id, username, password_hash, totp_secret_enc, totp_last_step, failed_logins, locked_until"

func scanUser(row *sql.Row) (*User, error) {
	var u User
	var totp sql.NullString
	if err := row.Scan(&u.ID, &u.Username, &u.PasswordHash, &totp, &u.TOTPLastStep, &u.FailedLogins, &u.LockedUntil); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	u.TOTPSecretEnc = strPtr(totp)
	return &u, nil
}

func GetUserByName(db queryer, name string) (*User, error) {
	return scanUser(db.QueryRow("SELECT "+userCols+" FROM users WHERE username = ?", name))
}

func GetUser(db queryer, id int64) (*User, error) {
	return scanUser(db.QueryRow("SELECT "+userCols+" FROM users WHERE id = ?", id))
}

func GetOwner(db queryer) (*User, error) {
	return scanUser(db.QueryRow("SELECT " + userCols + " FROM users ORDER BY id LIMIT 1"))
}

// ---- passwords (argon2id, PHC string format) -------------------------------

// argon2id parameters: 64 MiB, 3 passes, 1 lane (~50-100 ms on a small VPS).
const (
	argonMemory  = 64 * 1024
	argonTime    = 3
	argonThreads = 1
	argonKeyLen  = 32
	// MinPasswordLength for the owner password.
	MinPasswordLength = 12
)

var argonSem = make(chan struct{}, 2) // at most 2 hashes at once (64 MiB each)

// HashPassword returns "$argon2id$v=19$m=65536,t=3,p=1$<salt>$<hash>".
func HashPassword(pw string) string {
	argonSem <- struct{}{}
	defer func() { <-argonSem }()
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		panic(err)
	}
	key := argon2.IDKey([]byte(pw), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	enc := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, argonMemory, argonTime, argonThreads,
		enc.EncodeToString(salt), enc.EncodeToString(key))
}

// VerifyPassword checks a password against a PHC-format argon2id hash
// (also hashes written by the Node.js argon2 package).
func VerifyPassword(hash, pw string) bool {
	parts := strings.Split(hash, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var version int
	var m uint32
	var t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false
	}
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil || m > 1<<20 || t > 20 || p == 0 {
		return false
	}
	enc := base64.RawStdEncoding
	salt, err1 := enc.DecodeString(parts[4])
	want, err2 := enc.DecodeString(parts[5])
	if err1 != nil || err2 != nil || len(want) == 0 {
		return false
	}
	argonSem <- struct{}{}
	got := argon2.IDKey([]byte(pw), salt, t, m, p, uint32(len(want)))
	<-argonSem
	return subtle.ConstantTimeCompare(got, want) == 1
}

var (
	dummyOnce sync.Once
	dummyHash string
)

// DummyVerify burns the same time as a real check, so unknown usernames aren't detectable by timing.
func DummyVerify(pw string) {
	dummyOnce.Do(func() { dummyHash = HashPassword(RandomToken(16)) })
	VerifyPassword(dummyHash, pw)
}

// ---- lockout ----------------------------------------------------------------

func (u *User) Locked() bool { return u.LockedUntil > nowMs() }

// RecordFailure counts a failed login; locks the account at the threshold. Returns true if now locked.
func RecordFailure(db queryer, u *User, threshold, lockMinutes int) bool {
	failures := u.FailedLogins + 1
	if failures >= int64(threshold) {
		db.Exec("UPDATE users SET failed_logins = 0, locked_until = ? WHERE id = ?", nowMs()+int64(lockMinutes)*60_000, u.ID)
		return true
	}
	db.Exec("UPDATE users SET failed_logins = ? WHERE id = ?", failures, u.ID)
	return false
}

func ClearFailures(db queryer, userID int64) {
	db.Exec("UPDATE users SET failed_logins = 0, locked_until = 0 WHERE id = ?", userID)
}

// ---- TOTP -------------------------------------------------------------------

// CheckUserTOTP verifies a code against the user's secret, with replay protection.
func CheckUserTOTP(db queryer, u *User, code string, key []byte) bool {
	if u.TOTPSecretEnc == nil {
		return false
	}
	secret, err := Decrypt(*u.TOTPSecretEnc, key)
	if err != nil {
		return false
	}
	step, ok := VerifyTOTP(secret, code, time.Now())
	if !ok || step <= u.TOTPLastStep {
		return false
	}
	db.Exec("UPDATE users SET totp_last_step = ? WHERE id = ?", step, u.ID)
	u.TOTPLastStep = step
	return true
}

func EnableTOTP(db queryer, userID int64, secret string, step int64, key []byte) error {
	enc, err := Encrypt(secret, key)
	if err != nil {
		return err
	}
	_, err = db.Exec("UPDATE users SET totp_secret_enc = ?, totp_last_step = ? WHERE id = ?", enc, step, userID)
	return err
}

// ResetTOTP removes 2FA, recovery codes and all sessions (the user sets 2FA up again at next login).
func ResetTOTP(db *sql.DB, userID int64) error {
	return inTx(db, func(tx *sql.Tx) error {
		if _, err := tx.Exec("UPDATE users SET totp_secret_enc = NULL, totp_last_step = 0 WHERE id = ?", userID); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM recovery_codes WHERE user_id = ?", userID); err != nil {
			return err
		}
		_, err := tx.Exec("DELETE FROM sessions WHERE user_id = ?", userID)
		return err
	})
}

// ---- recovery codes ---------------------------------------------------------

var notRecoveryChar = regexp.MustCompile(`[^A-Z2-7]`)

func normalizeRecovery(code string) string {
	return notRecoveryChar.ReplaceAllString(strings.ToUpper(code), "")
}

// RegenerateRecoveryCodes replaces the user's codes with 10 new ones (80 bits each) and returns them.
// They are random and high-entropy, so a plain SHA-256 is enough to store them.
func RegenerateRecoveryCodes(db *sql.DB, userID int64) ([]string, error) {
	codes := make([]string, 10)
	for i := range codes {
		b := make([]byte, 10)
		rand.Read(b)
		raw := Base32Encode(b) // 16 chars
		codes[i] = raw[0:4] + "-" + raw[4:8] + "-" + raw[8:12] + "-" + raw[12:16]
	}
	err := inTx(db, func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM recovery_codes WHERE user_id = ?", userID); err != nil {
			return err
		}
		for _, c := range codes {
			if _, err := tx.Exec("INSERT INTO recovery_codes (user_id, code_hash) VALUES (?, ?)", userID, SHA256Hex(normalizeRecovery(c))); err != nil {
				return err
			}
		}
		return nil
	})
	return codes, err
}

// UseRecoveryCode consumes a code if it is valid and unused.
func UseRecoveryCode(db queryer, userID int64, code string) bool {
	norm := normalizeRecovery(code)
	if len(norm) != 16 {
		return false
	}
	res, err := db.Exec("UPDATE recovery_codes SET used_at = ? WHERE user_id = ? AND code_hash = ? AND used_at IS NULL", nowMs(), userID, SHA256Hex(norm))
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n == 1
}

func RemainingRecoveryCodes(db queryer, userID int64) int64 {
	return count(db, "SELECT count(*) FROM recovery_codes WHERE user_id = ? AND used_at IS NULL", userID)
}

// ---- sessions ---------------------------------------------------------------

// Session stages: "totp" (password ok, needs code), "setup" (needs 2FA setup), "full".
type Session struct {
	IDHash         string
	UserID         int64
	Stage          string
	CSRFToken      string
	PendingTOTPEnc *string
	CreatedAt      int64
	LastSeenAt     int64
}

type SessionLimits struct {
	Idle    time.Duration
	Max     time.Duration
	Pending time.Duration // half-logged-in sessions expire quickly
}

// CreateSession stores a session and returns the raw cookie value (only its hash is stored).
func CreateSession(db queryer, userID int64, stage, ip, userAgent string, pendingTOTPEnc *string) (string, error) {
	raw := RandomToken(32)
	now := nowMs()
	if len(userAgent) > 300 {
		userAgent = userAgent[:300]
	}
	_, err := db.Exec(`INSERT INTO sessions (id_hash, user_id, stage, csrf_token, pending_totp_enc, created_at, last_seen_at, ip, user_agent)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, SHA256Hex(raw), userID, stage, RandomToken(32), nullStr(pendingTOTPEnc), now, now, ip, userAgent)
	return raw, err
}

// LoadSession returns the valid session for a cookie value, or nil.
func LoadSession(db queryer, raw string, l SessionLimits) *Session {
	if raw == "" || len(raw) > 100 {
		return nil
	}
	idHash := SHA256Hex(raw)
	var s Session
	var pending sql.NullString
	err := db.QueryRow("SELECT id_hash, user_id, stage, csrf_token, pending_totp_enc, created_at, last_seen_at FROM sessions WHERE id_hash = ?", idHash).
		Scan(&s.IDHash, &s.UserID, &s.Stage, &s.CSRFToken, &pending, &s.CreatedAt, &s.LastSeenAt)
	if err != nil {
		return nil
	}
	s.PendingTOTPEnc = strPtr(pending)
	now := nowMs()
	idle := l.Idle
	if s.Stage != "full" {
		idle = l.Pending
	}
	if now-s.LastSeenAt > idle.Milliseconds() || now-s.CreatedAt > l.Max.Milliseconds() {
		db.Exec("DELETE FROM sessions WHERE id_hash = ?", idHash)
		return nil
	}
	// Touch at most once a minute to keep writes low.
	if now-s.LastSeenAt > 60_000 {
		db.Exec("UPDATE sessions SET last_seen_at = ? WHERE id_hash = ?", now, idHash)
		s.LastSeenAt = now
	}
	return &s
}

func DeleteSession(db queryer, idHash string) {
	db.Exec("DELETE FROM sessions WHERE id_hash = ?", idHash)
}

func DeleteAllSessions(db queryer, userID int64) {
	db.Exec("DELETE FROM sessions WHERE user_id = ?", userID)
}

func PurgeExpiredSessions(db queryer, l SessionLimits) {
	now := nowMs()
	db.Exec(`DELETE FROM sessions WHERE created_at < ? OR (stage = 'full' AND last_seen_at < ?) OR (stage != 'full' AND last_seen_at < ?)`,
		now-l.Max.Milliseconds(), now-l.Idle.Milliseconds(), now-l.Pending.Milliseconds())
}

// ---- audit log --------------------------------------------------------------

// Audit writes an audit entry. detail must never contain secrets or report bodies.
func Audit(db queryer, event, ip string, detail map[string]any) {
	var d any
	if detail != nil {
		b, _ := json.Marshal(detail)
		d = string(b)
	}
	var ipv any
	if ip != "" {
		ipv = ip
	}
	db.Exec("INSERT INTO audit_log (at, event, ip, detail) VALUES (?, ?, ?, ?)", nowMs(), event, ipv, d)
}
