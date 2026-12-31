package auth

import (
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
)

// VerificationCodeSecretEnv optionally configures a dedicated server-side key
// for HMAC-SHA256 verification code digests. When unset, a domain-separated
// 32-byte key is derived from JWT_SECRET via HKDF-SHA256 so existing
// deployments require no additional secret to roll out safely.
const VerificationCodeSecretEnv = "MULTICA_VERIFICATION_CODE_SECRET"

// Verification code purposes. A code is stored, rate-limited and redeemed
// within one purpose only, and its digest is keyed per purpose, so a sign-in
// code can never confirm an account deletion even if the rows were mixed up.
const (
	VerificationPurposeLogin           = "login"
	VerificationPurposeAccountDeletion = "account_deletion"
	// VerificationPurposeTwoFactor confirms the account email before
	// two-step verification is turned on (MUL-11964).
	VerificationPurposeTwoFactor = "two_factor"
)

const (
	verificationCodeHKDFInfo                = "multica:verification-code-hmac:v1"
	accountDeletionVerificationCodeHKDFInfo = "multica:verification-code-hmac:account-deletion:v1"
	twoFactorVerificationCodeHKDFInfo       = "multica:verification-code-hmac:two-factor:v1"
)

func verificationCodeHMACKey() []byte {
	return verificationCodeHMACKeyFor(verificationCodeHKDFInfo)
}

func verificationCodeHMACKeyFor(info string) []byte {
	var root []byte
	if dedicated := strings.TrimSpace(os.Getenv(VerificationCodeSecretEnv)); dedicated != "" {
		root = []byte(dedicated)
	} else {
		root = JWTSecret()
	}
	key, err := hkdf.Key(sha256.New, root, nil, info, sha256.Size)
	if err != nil {
		// hkdf.Key only errors if requested length exceeds 255*HashLen (8160 bytes for SHA-256).
		panic("auth: derive verification code HMAC key: " + err.Error())
	}
	return key
}

// HashVerificationCode computes the keyed HMAC-SHA256 hex digest for a
// verification code bound to its normalized recipient email.
func HashVerificationCode(email, code string) string {
	return hashVerificationCodeWithKey(verificationCodeHMACKey(), email, code)
}

func hashVerificationCodeWithKey(key []byte, email, code string) string {
	normalizedEmail := strings.ToLower(strings.TrimSpace(email))
	trimmedCode := strings.TrimSpace(code)

	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(normalizedEmail))
	mac.Write([]byte{0})
	mac.Write([]byte(trimmedCode))
	return hex.EncodeToString(mac.Sum(nil))
}

// HashVerificationCodeFor is HashVerificationCode under the key of purpose.
// Sign-in codes keep the original key, so codes issued before purposes
// existed still verify.
func HashVerificationCodeFor(purpose, email, code string) string {
	switch purpose {
	case VerificationPurposeAccountDeletion:
		return hashVerificationCodeWithKey(verificationCodeHMACKeyFor(accountDeletionVerificationCodeHKDFInfo), email, code)
	case VerificationPurposeTwoFactor:
		return hashVerificationCodeWithKey(verificationCodeHMACKeyFor(twoFactorVerificationCodeHKDFInfo), email, code)
	}
	return HashVerificationCode(email, code)
}

// VerifyVerificationCodeHash checks code against a stored HMAC-SHA256 hex
// digest in constant time.
func VerifyVerificationCodeHash(email, code, expectedHash string) bool {
	return VerifyVerificationCodeHashFor(VerificationPurposeLogin, email, code, expectedHash)
}

// VerifyVerificationCodeHashFor checks a code of the given purpose against a
// stored digest in constant time.
func VerifyVerificationCodeHashFor(purpose, email, code, expectedHash string) bool {
	expected, err := hex.DecodeString(strings.TrimSpace(expectedHash))
	if err != nil || len(expected) != sha256.Size {
		return false
	}
	actual, err := hex.DecodeString(HashVerificationCodeFor(purpose, email, code))
	if err != nil || len(actual) != sha256.Size {
		return false
	}
	return hmac.Equal(actual, expected)
}
