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

const verificationCodeHKDFInfo = "multica:verification-code-hmac:v1"

func verificationCodeHMACKey() []byte {
	var root []byte
	if dedicated := strings.TrimSpace(os.Getenv(VerificationCodeSecretEnv)); dedicated != "" {
		root = []byte(dedicated)
	} else {
		root = JWTSecret()
	}
	key, err := hkdf.Key(sha256.New, root, nil, verificationCodeHKDFInfo, sha256.Size)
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

// VerifyVerificationCodeHash checks code against a stored HMAC-SHA256 hex
// digest in constant time.
func VerifyVerificationCodeHash(email, code, expectedHash string) bool {
	expected, err := hex.DecodeString(strings.TrimSpace(expectedHash))
	if err != nil || len(expected) != sha256.Size {
		return false
	}
	actual, err := hex.DecodeString(HashVerificationCode(email, code))
	if err != nil || len(actual) != sha256.Size {
		return false
	}
	return hmac.Equal(actual, expected)
}
