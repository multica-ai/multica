package auth

import (
	"strings"
	"testing"
)

func TestValidatePassword(t *testing.T) {
	cases := []struct {
		name     string
		password string
		wantErr  string
	}{
		{"too short", "1234567", ErrPasswordTooShort.Error()},
		{"minimum", "12345678", ""},
		{"multibyte runes count as characters", strings.Repeat("密", 8), ""},
		{"too many bytes", strings.Repeat("a", MaxPasswordLength+1), ErrPasswordTooLong.Error()},
		{"too many multibyte bytes", strings.Repeat("密", 25), ErrPasswordTooLong.Error()},
		{"empty", "", ErrPasswordTooShort.Error()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidatePassword(tc.password)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidatePassword(%q) = %v, want nil", tc.password, err)
				}
				return
			}
			if err == nil || err.Error() != tc.wantErr {
				t.Fatalf("ValidatePassword(%q) = %v, want %q", tc.password, err, tc.wantErr)
			}
		})
	}
}

func TestHashPasswordRoundTrip(t *testing.T) {
	const password = "correct horse battery staple"
	hash, err := HashPassword(password)
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if !VerifyPassword(hash, password) {
		t.Fatal("VerifyPassword rejected the password used to build the hash")
	}
	if VerifyPassword(hash, "wrong password") {
		t.Fatal("VerifyPassword accepted a different password")
	}
	if VerifyPassword("", password) {
		t.Fatal("VerifyPassword accepted an empty stored hash")
	}
}

func TestValidatePasswordHash(t *testing.T) {
	hash, err := HashPassword("valid-password")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if err := ValidatePasswordHash(hash); err != nil {
		t.Fatalf("ValidatePasswordHash rejected a generated hash: %v", err)
	}
	for _, invalid := range []string{"", "not-a-hash", "$2a$12$short"} {
		if err := ValidatePasswordHash(invalid); err == nil {
			t.Fatalf("ValidatePasswordHash(%q) = nil, want error", invalid)
		}
	}
}
