package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Two-step verification (MUL-11964): authenticator-app codes (TOTP, RFC 6238)
// and recovery codes.
//
// The TOTP parameters are the ones every authenticator app supports without
// asking the user anything: HMAC-SHA1, 6 digits, a 30-second step. They are
// constants rather than settings because an enrolled secret is only usable
// with the parameters it was enrolled under.

const (
	// TwoFactorSecretKeyEnv names the key that seals authenticator secrets at
	// rest. It is separate from JWT_SECRET on purpose: rotating the session
	// signing key must not invalidate everyone's authenticator.
	TwoFactorSecretKeyEnv = "MULTICA_TWO_FACTOR_SECRET_KEY"

	// TOTPDigits is the length of an authenticator code.
	TOTPDigits = 6
	// TOTPPeriod is how long one code is current.
	TOTPPeriod = 30 * time.Second

	// totpSkewSteps accepts the code of the step before and after the current
	// one, which covers a phone clock that is up to 30 seconds off and a code
	// typed just as it rolled over.
	totpSkewSteps = 1

	// totpSecretBytes is the 160-bit secret length RFC 4226 recommends.
	totpSecretBytes = 20

	totpIssuer = "Multica"

	// RecoveryCodeCount is how many recovery codes one set holds.
	RecoveryCodeCount = 10
	// recoveryCodeLength is the number of characters in a code, 5 bits each:
	// 80 bits, so the stored SHA-256 digests cannot be searched offline.
	recoveryCodeLength = 16
	recoveryCodeGroup  = 4
)

// recoveryCodeAlphabet is Crockford base32: no I, L, O or U, so a code read
// off a printout cannot be mistyped into another valid character.
const recoveryCodeAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

var totpSecretEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// ErrInvalidTOTPSecret means a stored authenticator secret is not base32.
var ErrInvalidTOTPSecret = errors.New("auth: invalid authenticator secret")

// GenerateTOTPSecret returns a new random authenticator secret in the base32
// form authenticator apps take.
func GenerateTOTPSecret() (string, error) {
	raw := make([]byte, totpSecretBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate authenticator secret: %w", err)
	}
	return totpSecretEncoding.EncodeToString(raw), nil
}

// TOTPStep is the 30-second step t falls in.
func TOTPStep(t time.Time) int64 {
	return t.Unix() / int64(TOTPPeriod/time.Second)
}

// TOTPCode computes the code of one step (RFC 6238 over RFC 4226).
func TOTPCode(secret string, step int64) (string, error) {
	key, err := totpSecretEncoding.DecodeString(strings.ToUpper(strings.TrimSpace(secret)))
	if err != nil || len(key) == 0 {
		return "", ErrInvalidTOTPSecret
	}
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], uint64(step))
	mac := hmac.New(sha1.New, key)
	mac.Write(counter[:])
	sum := mac.Sum(nil)

	// Dynamic truncation: the low nibble of the last byte picks the 31-bit
	// window the code is taken from.
	offset := sum[len(sum)-1] & 0x0f
	value := binary.BigEndian.Uint32(sum[offset:offset+4]) & 0x7fffffff
	return fmt.Sprintf("%0*d", TOTPDigits, value%1_000_000), nil
}

// MatchTOTP reports which step code belongs to at now, looking one step either
// side. ok is false when it matches none. The caller must still refuse a step
// that is not newer than the last one it accepted, or a code could be replayed
// inside its window.
func MatchTOTP(secret, code string, now time.Time) (step int64, ok bool, err error) {
	code = strings.TrimSpace(code)
	if !isDigits(code, TOTPDigits) {
		// Still validate the secret so a broken row is reported, not hidden
		// behind every malformed code.
		if _, err := TOTPCode(secret, 0); err != nil {
			return 0, false, err
		}
		return 0, false, nil
	}
	current := TOTPStep(now)
	matched := int64(-1)
	// Every candidate is computed and compared in constant time; the loop does
	// not stop at the first match.
	for candidate := current - totpSkewSteps; candidate <= current+totpSkewSteps; candidate++ {
		want, err := TOTPCode(secret, candidate)
		if err != nil {
			return 0, false, err
		}
		if subtle.ConstantTimeCompare([]byte(want), []byte(code)) == 1 {
			matched = candidate
		}
	}
	if matched < 0 {
		return 0, false, nil
	}
	return matched, true, nil
}

// TOTPURL is the otpauth:// URI an authenticator app reads from a QR code.
func TOTPURL(account, secret string) string {
	label := url.PathEscape(totpIssuer + ":" + account)
	query := url.Values{
		"secret":    {secret},
		"issuer":    {totpIssuer},
		"algorithm": {"SHA1"},
		"digits":    {fmt.Sprint(TOTPDigits)},
		"period":    {fmt.Sprint(int(TOTPPeriod / time.Second))},
	}
	return "otpauth://totp/" + label + "?" + query.Encode()
}

// GenerateRecoveryCodes returns a new set of recovery codes in display form
// (XXXX-XXXX-XXXX-XXXX).
func GenerateRecoveryCodes() ([]string, error) {
	codes := make([]string, 0, RecoveryCodeCount)
	seen := make(map[string]struct{}, RecoveryCodeCount)
	for len(codes) < RecoveryCodeCount {
		raw := make([]byte, recoveryCodeLength)
		if _, err := rand.Read(raw); err != nil {
			return nil, fmt.Errorf("generate recovery codes: %w", err)
		}
		var b strings.Builder
		for i, v := range raw {
			if i > 0 && i%recoveryCodeGroup == 0 {
				b.WriteByte('-')
			}
			// 256 is a multiple of the 32-character alphabet, so the low five
			// bits are uniform.
			b.WriteByte(recoveryCodeAlphabet[v&0x1f])
		}
		code := b.String()
		if _, dup := seen[code]; dup {
			continue
		}
		seen[code] = struct{}{}
		codes = append(codes, code)
	}
	return codes, nil
}

// NormalizeRecoveryCode reduces what a person typed to the stored form:
// separators and spaces dropped, upper case, and the look-alikes Crockford
// base32 folds together (O→0, I and L→1). It returns "" for anything that is
// not a well-formed code.
func NormalizeRecoveryCode(input string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(input) {
		switch r {
		case '-', ' ', '\t', '\n', '\r':
			continue
		case 'O':
			r = '0'
		case 'I', 'L':
			r = '1'
		}
		if r > 0x7f || !strings.ContainsRune(recoveryCodeAlphabet, r) {
			return ""
		}
		b.WriteRune(r)
	}
	if b.Len() != recoveryCodeLength {
		return ""
	}
	return b.String()
}

// HashRecoveryCode is the stored digest of a recovery code, or "" when input
// is not a well-formed code.
func HashRecoveryCode(input string) string {
	normalized := NormalizeRecoveryCode(input)
	if normalized == "" {
		return ""
	}
	return HashToken("recovery-code:" + normalized)
}

func isDigits(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
