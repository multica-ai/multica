package auth

import (
	"errors"
	"fmt"
	"sync"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

const (
	// passwordHashCost is the bcrypt cost for local passwords. It matches the
	// cost operators are told to use when pre-generating a bootstrap hash.
	passwordHashCost = 12
	// MinPasswordLength is measured in characters; MaxPasswordLength in bytes
	// because bcrypt refuses inputs longer than 72 bytes.
	MinPasswordLength = 8
	MaxPasswordLength = 72
)

var (
	ErrPasswordTooShort = fmt.Errorf("password must be at least %d characters", MinPasswordLength)
	ErrPasswordTooLong  = fmt.Errorf("password must be at most %d bytes", MaxPasswordLength)
)

// ValidatePassword enforces the local-password policy shared by registration,
// password setup, and bootstrap. Unknown servers never see this rule; it exists
// so the UI, handler, and hash helper reject the same inputs.
func ValidatePassword(password string) error {
	if utf8.RuneCountInString(password) < MinPasswordLength {
		return ErrPasswordTooShort
	}
	if len(password) > MaxPasswordLength {
		return ErrPasswordTooLong
	}
	return nil
}

// HashPassword returns a bcrypt hash suitable for user.password_hash.
func HashPassword(password string) (string, error) {
	if err := ValidatePassword(password); err != nil {
		return "", err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), passwordHashCost)
	if err != nil {
		return "", err
	}
	return string(hash), nil
}

// VerifyPassword reports whether password matches a stored bcrypt hash. An
// empty hash (email-code / Google accounts) never matches.
func VerifyPassword(hash, password string) bool {
	if hash == "" {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// dummyPasswordHash supplies a real bcrypt hash so a failed sign-in against an
// unknown email costs the same comparison as a known one. It is generated lazily
// once; the value is not a credential.
var dummyPasswordHash = sync.OnceValue(func() []byte {
	hash, err := bcrypt.GenerateFromPassword([]byte("multica-dummy-password"), passwordHashCost)
	if err != nil {
		return nil
	}
	return hash
})

// BurnPasswordComparison spends one bcrypt comparison without revealing
// whether the account exists or has a password.
func BurnPasswordComparison(password string) {
	if hash := dummyPasswordHash(); hash != nil {
		_ = bcrypt.CompareHashAndPassword(hash, []byte(password))
	}
}

// ValidatePasswordHash checks an operator-supplied hash before it is stored
// during bootstrap, so a malformed value fails at boot with a clear message
// instead of locking the operator out on their first sign-in.
func ValidatePasswordHash(hash string) error {
	_, err := bcrypt.Cost([]byte(hash))
	if err != nil {
		return errors.New("invalid bcrypt password hash")
	}
	return nil
}
