package auth

import (
	"errors"
	"net/url"
	"regexp"
	"testing"
	"time"
)

// The RFC 6238 Appendix B secret ("12345678901234567890") in base32.
const rfc6238Secret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"

func TestTOTPCodeMatchesRFC6238Vectors(t *testing.T) {
	// Appendix B lists 8-digit SHA-1 codes; a 6-digit code is their last six
	// digits.
	vectors := []struct {
		unix int64
		want string
	}{
		{59, "287082"},
		{1111111109, "081804"},
		{1111111111, "050471"},
		{1234567890, "005924"},
		{2000000000, "279037"},
		{20000000000, "353130"},
	}
	for _, v := range vectors {
		got, err := TOTPCode(rfc6238Secret, TOTPStep(time.Unix(v.unix, 0)))
		if err != nil {
			t.Fatalf("TOTPCode at %d: %v", v.unix, err)
		}
		if got != v.want {
			t.Errorf("TOTPCode at %d = %s, want %s", v.unix, got, v.want)
		}
	}
}

func TestMatchTOTPAcceptsOneStepEitherSide(t *testing.T) {
	now := time.Unix(1111111111, 0)
	current := TOTPStep(now)
	for offset := int64(-2); offset <= 2; offset++ {
		code, err := TOTPCode(rfc6238Secret, current+offset)
		if err != nil {
			t.Fatal(err)
		}
		step, ok, err := MatchTOTP(rfc6238Secret, code, now)
		if err != nil {
			t.Fatalf("offset %d: %v", offset, err)
		}
		wantOK := offset >= -1 && offset <= 1
		if ok != wantOK {
			t.Errorf("offset %d: matched = %v, want %v", offset, ok, wantOK)
		}
		if ok && step != current+offset {
			t.Errorf("offset %d: step = %d, want %d", offset, step, current+offset)
		}
	}
}

func TestMatchTOTPRejectsMalformedInput(t *testing.T) {
	now := time.Unix(1111111111, 0)
	for _, code := range []string{"", "12345", "1234567", "12345a", "０５０４７１"} {
		if _, ok, err := MatchTOTP(rfc6238Secret, code, now); ok || err != nil {
			t.Errorf("MatchTOTP(%q) = %v, %v; want no match and no error", code, ok, err)
		}
	}
	// Surrounding whitespace is what a paste adds; it is not a different code.
	if _, ok, err := MatchTOTP(rfc6238Secret, " 050471\n", now); !ok || err != nil {
		t.Errorf("a padded code should match, got %v, %v", ok, err)
	}
	// A secret that is not base32 is reported, whatever the code looks like.
	for _, code := range []string{"050471", "nope"} {
		if _, _, err := MatchTOTP("not base32!", code, now); !errors.Is(err, ErrInvalidTOTPSecret) {
			t.Errorf("MatchTOTP with a broken secret and code %q: err = %v, want ErrInvalidTOTPSecret", code, err)
		}
	}
}

func TestGenerateTOTPSecret(t *testing.T) {
	first, err := GenerateTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	second, err := GenerateTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatal("two generated secrets are equal")
	}
	raw, err := totpSecretEncoding.DecodeString(first)
	if err != nil || len(raw) != totpSecretBytes {
		t.Fatalf("secret %q decodes to %d bytes (%v), want %d", first, len(raw), err, totpSecretBytes)
	}
	if _, err := TOTPCode(first, 1); err != nil {
		t.Fatalf("a generated secret must produce codes: %v", err)
	}
}

func TestTOTPURL(t *testing.T) {
	parsed, err := url.Parse(TOTPURL("person+tag@example.com", rfc6238Secret))
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Scheme != "otpauth" || parsed.Host != "totp" {
		t.Fatalf("url = %s, want an otpauth://totp/ URI", parsed)
	}
	if parsed.Path != "/Multica:person+tag@example.com" {
		t.Errorf("label = %q", parsed.Path)
	}
	q := parsed.Query()
	want := map[string]string{
		"secret": rfc6238Secret, "issuer": "Multica", "algorithm": "SHA1", "digits": "6", "period": "30",
	}
	for key, value := range want {
		if q.Get(key) != value {
			t.Errorf("%s = %q, want %q", key, q.Get(key), value)
		}
	}
}

func TestGenerateRecoveryCodes(t *testing.T) {
	codes, err := GenerateRecoveryCodes()
	if err != nil {
		t.Fatal(err)
	}
	if len(codes) != RecoveryCodeCount {
		t.Fatalf("got %d codes, want %d", len(codes), RecoveryCodeCount)
	}
	format := regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{4}(-[0-9A-HJKMNP-TV-Z]{4}){3}$`)
	seen := map[string]bool{}
	for _, code := range codes {
		if !format.MatchString(code) {
			t.Errorf("code %q is not in XXXX-XXXX-XXXX-XXXX form", code)
		}
		if seen[code] {
			t.Errorf("code %q appears twice", code)
		}
		seen[code] = true
		if HashRecoveryCode(code) == "" {
			t.Errorf("a generated code %q must hash", code)
		}
	}
}

func TestNormalizeRecoveryCode(t *testing.T) {
	const stored = "0123456789ABCDEF"
	for _, typed := range []string{
		"0123-4567-89AB-CDEF",
		"0123456789abcdef",
		" o123 4567 89ab cdef\n",
		"OI23-4567-89AB-CDEF",
		"0l23-4567-89ab-cdef",
	} {
		if got := NormalizeRecoveryCode(typed); got != stored {
			t.Errorf("NormalizeRecoveryCode(%q) = %q, want %q", typed, got, stored)
		}
		if HashRecoveryCode(typed) != HashRecoveryCode(stored) {
			t.Errorf("%q must hash like the stored form", typed)
		}
	}
	for _, typed := range []string{
		"",
		"0123-4567-89AB-CDE",    // too short
		"0123-4567-89AB-CDEF-0", // too long
		"0123-4567-89AB-CDEU",   // U is not in the alphabet
		"0123_4567_89AB_CDEF",
		"０１２３-4567-89AB-CDEF",
	} {
		if got := NormalizeRecoveryCode(typed); got != "" {
			t.Errorf("NormalizeRecoveryCode(%q) = %q, want it refused", typed, got)
		}
		if HashRecoveryCode(typed) != "" {
			t.Errorf("HashRecoveryCode(%q) must be empty", typed)
		}
	}
}

func TestTwoFactorVerificationCodesHaveTheirOwnKey(t *testing.T) {
	t.Setenv(VerificationCodeSecretEnv, "two-factor-test-secret")
	const email, code = "user@example.com", "123456"
	setup := HashVerificationCodeFor(VerificationPurposeTwoFactor, email, code)
	if setup == HashVerificationCodeFor(VerificationPurposeLogin, email, code) ||
		setup == HashVerificationCodeFor(VerificationPurposeAccountDeletion, email, code) {
		t.Fatal("a two-step verification setup digest must differ from the other purposes'")
	}
	if !VerifyVerificationCodeHashFor(VerificationPurposeTwoFactor, email, code, setup) {
		t.Fatal("a setup code should verify under its own purpose")
	}
	if VerifyVerificationCodeHash(email, code, setup) ||
		VerifyVerificationCodeHashFor(VerificationPurposeAccountDeletion, email, code, setup) {
		t.Fatal("a setup digest must not verify as a sign-in or deletion code")
	}
}
