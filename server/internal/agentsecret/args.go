package agentsecret

import (
	"regexp"
	"strings"
)

// ArgMask replaces a credential inside a launch argument. It matches the
// custom_env sentinel so clients have one placeholder to recognise.
const ArgMask = "****"

// secretWords are flag-name words that mark the flag's value as a credential.
var secretWords = map[string]bool{
	"key": true, "apikey": true, "token": true, "secret": true, "password": true,
	"passwd": true, "pwd": true, "credential": true, "credentials": true,
	"auth": true, "authorization": true, "bearer": true, "cookie": true, "pat": true,
}

var secretValuePatterns = []*regexp.Regexp{
	regexp.MustCompile(`^sk-[A-Za-z0-9_\-]{16,}`),
	regexp.MustCompile(`^(ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`^github_pat_[A-Za-z0-9_]{20,}`),
	regexp.MustCompile(`^glpat-[A-Za-z0-9_\-]{16,}`),
	regexp.MustCompile(`^xox[abposr]-[A-Za-z0-9\-]{10,}`),
	regexp.MustCompile(`^xapp-[A-Za-z0-9\-]{10,}`),
	regexp.MustCompile(`^(AKIA|ASIA)[A-Z0-9]{16}$`),
	regexp.MustCompile(`^AIza[0-9A-Za-z_\-]{35}$`),
	regexp.MustCompile(`^ya29\.[0-9A-Za-z_\-]{20,}`),
	regexp.MustCompile(`^eyJ[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]{10,}`),
	regexp.MustCompile(`^mul_[A-Za-z0-9]{20,}`),
}

// envVarName matches a value that names an environment variable (Codex's
// env_key="OPENAI_API_KEY") rather than holding a credential.
var envVarName = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)

// isSecretName reports whether a flag or env-style name marks its value as a
// credential: any word in secretWords, or a compound ending in key / token /
// secret (apikey, accesstoken).
func isSecretName(name string) bool {
	name = strings.ToLower(strings.TrimLeft(name, "-"))
	if name == "" {
		return false
	}
	for _, word := range strings.FieldsFunc(name, func(r rune) bool { return r == '-' || r == '_' || r == '.' }) {
		if secretWords[word] {
			return true
		}
		for _, suffix := range [...]string{"apikey", "token", "secret", "password"} {
			if strings.HasSuffix(word, suffix) {
				return true
			}
		}
	}
	return false
}

// isSecretValue reports whether a bare value has the shape of a credential.
func isSecretValue(value string) bool {
	value = strings.Trim(strings.TrimSpace(value), `"'`)
	if value == "" {
		return false
	}
	lower := strings.ToLower(value)
	if strings.HasPrefix(lower, "bearer ") || strings.HasPrefix(lower, "basic ") || strings.Contains(lower, "authorization:") {
		return true
	}
	for _, re := range secretValuePatterns {
		if re.MatchString(value) {
			return true
		}
	}
	return false
}

// isNamedSecretValue reports whether the value of a secret-named flag is worth
// masking: long enough to be a credential, and not a file path or an
// environment variable reference, which name where the secret lives without
// holding it.
func isNamedSecretValue(value string) bool {
	value = strings.Trim(strings.TrimSpace(value), `"'`)
	if len(value) < 8 || value == ArgMask || envVarName.MatchString(value) {
		return false
	}
	for _, prefix := range [...]string{"/", "./", "../", "~/", "$"} {
		if strings.HasPrefix(value, prefix) {
			return false
		}
	}
	return true
}

// splitAssignment splits "name=value" (flag or env style). ok is false when
// there is no '=' or nothing before it.
func splitAssignment(arg string) (name, value string, ok bool) {
	idx := strings.Index(arg, "=")
	if idx <= 0 {
		return "", "", false
	}
	return arg[:idx], arg[idx+1:], true
}

// MaskArgs returns args with credential values replaced by ArgMask, and
// whether anything was masked. It recognises --flag=value and
// NAME=value pairs whose name marks a secret, a secret flag followed by its
// value as the next token, and values shaped like well-known tokens.
func MaskArgs(args []string) ([]string, bool) {
	out := make([]string, len(args))
	changed := false
	maskNext := false
	for i, arg := range args {
		out[i] = arg
		if maskNext {
			maskNext = false
			if !strings.HasPrefix(arg, "-") && (isNamedSecretValue(arg) || isSecretValue(arg)) {
				out[i] = ArgMask
				changed = true
				continue
			}
		}
		if name, value, ok := splitAssignment(arg); ok {
			if value != ArgMask && ((isSecretName(name) && isNamedSecretValue(value)) || isSecretValue(value)) {
				out[i] = name + "=" + ArgMask
				changed = true
			}
			continue
		}
		if strings.HasPrefix(arg, "-") {
			maskNext = isSecretName(arg)
			continue
		}
		if arg != ArgMask && isSecretValue(arg) {
			out[i] = ArgMask
			changed = true
		}
	}
	return out, changed
}

// RestoreMaskedArgs undoes MaskArgs for a client that round-trips a masked
// list: every incoming arg equal to the masked form of a stored arg (and
// different from it) gets the stored value back, matched in order so
// repeated masks resolve to their own originals. A bare mask token carries no
// name, so it is restored only where the token before it matches the stored
// list too: a value can never move to another flag, where it would be stored
// under a name that is not masked.
func RestoreMaskedArgs(incoming, stored []string) []string {
	masked, changed := MaskArgs(stored)
	if !changed {
		return incoming
	}
	used := make([]bool, len(stored))
	out := make([]string, len(incoming))
	for i, arg := range incoming {
		out[i] = arg
		if !strings.Contains(arg, ArgMask) {
			continue
		}
		for j := range stored {
			if used[j] || masked[j] == stored[j] || masked[j] != arg {
				continue
			}
			if arg == ArgMask && !sameMaskContext(incoming, i, masked, j) {
				continue
			}
			out[i] = stored[j]
			used[j] = true
			break
		}
	}
	return out
}

// sameMaskContext reports whether incoming[i] and masked[j] follow the same
// token (or both open their list).
func sameMaskContext(incoming []string, i int, masked []string, j int) bool {
	if i == 0 || j == 0 {
		return i == 0 && j == 0
	}
	return incoming[i-1] == masked[j-1]
}

// HasMaskedValue reports whether args still carries a mask placeholder as a
// whole token or as the value of an assignment.
func HasMaskedValue(args []string) bool {
	for _, arg := range args {
		if arg == ArgMask {
			return true
		}
		if _, value, ok := splitAssignment(arg); ok && value == ArgMask {
			return true
		}
	}
	return false
}

// FirstSecretArg returns the index of the first arg that carries a credential,
// or -1. Used to refuse credentials in launch args shared by every agent on a
// runtime, where neither masking nor per-agent ownership applies.
func FirstSecretArg(args []string) int {
	masked, changed := MaskArgs(args)
	if !changed {
		return -1
	}
	for i := range args {
		if masked[i] != args[i] {
			return i
		}
	}
	return -1
}
