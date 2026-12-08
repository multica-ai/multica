package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

func TestIsDevEnv(t *testing.T) {
	tests := []struct {
		appEnv string
		want   bool
	}{
		{"development", true},
		{"dev", true},
		{"local", true},
		{"test", true},
		{"DEVELOPMENT", true},
		{"  Local \t", true},
		{"", false},
		{"   ", false},
		{"production", false},
		{"PRODUCTION", false},
		{"prod", false},
		{"prd", false},
		{"staging", false},
		{"develop", false},
		{"testing", false},
	}

	for _, tt := range tests {
		if got := IsDevEnv(tt.appEnv); got != tt.want {
			t.Errorf("IsDevEnv(%q) = %v, want %v", tt.appEnv, got, tt.want)
		}
	}
}

func TestValidateJWTSecretForEnv(t *testing.T) {
	strong := "a1b2c3d4e5f60718293a4b5c6d7e8f9012a3b4c5d6e7f8091a2b3c4d5e6f70819"
	tests := []struct {
		name    string
		secret  string
		appEnv  string
		wantErr bool
	}{
		{"empty_env_rejects_empty_secret", "", "", true},
		{"empty_env_rejects_default_secret", defaultJWTSecret, "", true},
		{"prod_rejects_empty_secret", "", "prod", true},
		{"prod_rejects_default_secret", defaultJWTSecret, "prod", true},
		{"prod_rejects_compose_default", "change-me-in-production", "prod", true},
		{"production_rejects_empty_secret", "", "production", true},
		{"staging_rejects_empty_secret", "", "staging", true},
		{"empty_env_accepts_strong_secret", strong, "", false},
		{"prod_accepts_strong_secret", strong, "prod", false},
		{"development_allows_empty_secret", "", "development", false},
		{"dev_allows_default_secret", defaultJWTSecret, "dev", false},
		{"local_allows_compose_default", "change-me-in-production", "local", false},
		{"test_allows_empty_secret", "", "test", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateJWTSecretForEnv(tt.secret, tt.appEnv)
			if tt.wantErr && err == nil {
				t.Fatalf("ValidateJWTSecretForEnv(%q, %q) = nil, want error", tt.secret, tt.appEnv)
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("ValidateJWTSecretForEnv(%q, %q) = %v, want nil", tt.secret, tt.appEnv, err)
			}
		})
	}
}

func TestHashAndVerifyVerificationCode(t *testing.T) {
	t.Setenv(VerificationCodeSecretEnv, "unit-test-hmac-secret-key-0123456789abcdef")

	email := "Alice@Example.com"
	code := "482913"

	digest := HashVerificationCode(email, code)
	if len(digest) != 64 {
		t.Fatalf("expected 64-char hex digest, got %d (%q)", len(digest), digest)
	}
	if digest == code {
		t.Fatal("digest must not equal plaintext code")
	}

	plainSHA := sha256.Sum256([]byte("alice@example.com" + code))
	if digest == hex.EncodeToString(plainSHA[:]) {
		t.Fatal("digest must be keyed HMAC, not unkeyed SHA-256")
	}

	if !VerifyVerificationCodeHash("  alice@example.com ", " 482913 ", digest) {
		t.Fatal("expected normalized email and code to verify")
	}
	if VerifyVerificationCodeHash("bob@example.com", code, digest) {
		t.Fatal("digest must be bound to recipient email")
	}
	if VerifyVerificationCodeHash(email, "000000", digest) {
		t.Fatal("wrong code must not verify")
	}
	if VerifyVerificationCodeHash(email, code, "") {
		t.Fatal("empty hash must not verify")
	}
	if VerifyVerificationCodeHash(email, code, "not-hex") {
		t.Fatal("malformed hex hash must not verify")
	}

	// Rotating the dedicated server secret invalidates digests created with the previous secret.
	t.Setenv(VerificationCodeSecretEnv, "different-hmac-secret-key-fedcba9876543210")
	if VerifyVerificationCodeHash(email, code, digest) {
		t.Fatal("digest created with a different server key must not verify")
	}
}
