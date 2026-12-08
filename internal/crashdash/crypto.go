package crashdash

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
)

var b64url = base64.RawURLEncoding

// RandomToken returns a URL-safe random token with n bytes of entropy.
func RandomToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b64url.EncodeToString(b)
}

// RandomHex returns n random bytes as hex.
func RandomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// SHA256Hex hashes a string.
func SHA256Hex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// SafeEqual compares two strings in constant time (hashing both so lengths don't leak).
func SafeEqual(a, b string) bool {
	ha, hb := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1 && len(a) == len(b)
}

// Encrypt uses AES-256-GCM. Output: "v1.<iv>.<tag>.<ciphertext>" (base64url parts) —
// the same format the Node.js version wrote, so stored secrets stay readable.
func Encrypt(plain string, key []byte) (string, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	iv := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(iv); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nil, iv, []byte(plain), nil) // ciphertext || 16-byte tag
	ct, tag := sealed[:len(sealed)-16], sealed[len(sealed)-16:]
	return strings.Join([]string{"v1", b64url.EncodeToString(iv), b64url.EncodeToString(tag), b64url.EncodeToString(ct)}, "."), nil
}

// Decrypt reverses Encrypt.
func Decrypt(blob string, key []byte) (string, error) {
	parts := strings.Split(blob, ".")
	if len(parts) != 4 || parts[0] != "v1" {
		return "", errors.New("bad ciphertext")
	}
	iv, err1 := b64url.DecodeString(parts[1])
	tag, err2 := b64url.DecodeString(parts[2])
	ct, err3 := b64url.DecodeString(parts[3])
	if err1 != nil || err2 != nil || err3 != nil {
		return "", errors.New("bad ciphertext")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	plain, err := gcm.Open(nil, iv, append(ct, tag...), nil)
	if err != nil {
		return "", errors.New("decryption failed (wrong ENCRYPTION_KEY?)")
	}
	return string(plain), nil
}
