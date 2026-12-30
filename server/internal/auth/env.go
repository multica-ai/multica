package auth

import (
	"os"
	"strings"
)

// IsDevEnv reports whether appEnv is explicitly one of the allowlisted local
// or test environments ("development", "dev", "local", "test"). Every other
// value — including empty, "production", "prod", "staging", or typos — is
// treated as production so unsafe dev fallbacks fail closed.
func IsDevEnv(appEnv string) bool {
	switch strings.ToLower(strings.TrimSpace(appEnv)) {
	case "development", "dev", "local", "test":
		return true
	default:
		return false
	}
}

// IsProductionEnv reports whether the current process's APP_ENV should be
// treated as production (any value outside the dev/test allowlist).
func IsProductionEnv() bool {
	return !IsDevEnv(os.Getenv("APP_ENV"))
}

// ValidateJWTSecretForEnv validates secret whenever appEnv is not an
// allowlisted dev/test environment.
func ValidateJWTSecretForEnv(secret, appEnv string) error {
	if IsDevEnv(appEnv) {
		return nil
	}
	return ValidateJWTSecret(secret)
}
