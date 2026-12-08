package crashdash

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// RFC 6238 TOTP (SHA-1, 6 digits, 30 s) — what Google Authenticator & co. expect.

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

const totpStep = 30

// Base32Encode encodes without padding.
func Base32Encode(b []byte) string { return b32.EncodeToString(b) }

func base32Decode(s string) ([]byte, error) {
	clean := strings.ToUpper(strings.NewReplacer(" ", "", "=", "", "\t", "", "\n", "").Replace(s))
	return b32.DecodeString(clean)
}

// GenerateTOTPSecret returns a new 160-bit secret.
func GenerateTOTPSecret() string {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return Base32Encode(b)
}

// CurrentStep is the TOTP time step for t.
func CurrentStep(t time.Time) int64 { return t.Unix() / totpStep }

// TOTPAt computes the 6-digit code for a step.
func TOTPAt(secret string, step int64) string {
	key, err := base32Decode(secret)
	if err != nil {
		return ""
	}
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], uint64(step))
	mac := hmac.New(sha1.New, key)
	mac.Write(counter[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0xf
	code := (binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff) % 1_000_000
	return fmt.Sprintf("%06d", code)
}

var sixDigits = regexp.MustCompile(`^\d{6}$`)

// VerifyTOTP checks a code within ±1 step (clock drift) and returns the matched step.
// Callers must reject steps <= the last accepted step to stop replays.
func VerifyTOTP(secret, code string, now time.Time) (int64, bool) {
	clean := strings.Join(strings.Fields(code), "")
	if !sixDigits.MatchString(clean) {
		return 0, false
	}
	cur := CurrentStep(now)
	for _, step := range []int64{cur - 1, cur, cur + 1} {
		if subtle.ConstantTimeCompare([]byte(TOTPAt(secret, step)), []byte(clean)) == 1 {
			return step, true
		}
	}
	return 0, false
}

// OTPAuthURI is the otpauth:// link encoded in the setup QR code.
func OTPAuthURI(secret, account, issuer string) string {
	label := url.PathEscape(issuer + ":" + account)
	q := url.Values{"secret": {secret}, "issuer": {issuer}, "algorithm": {"SHA1"}, "digits": {"6"}, "period": {"30"}}
	return "otpauth://totp/" + label + "?" + q.Encode()
}
