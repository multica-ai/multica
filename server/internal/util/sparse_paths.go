package util

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
)

// ErrInvalidSparsePath is returned when a sparse-checkout directory entry is
// empty, absolute, attempts traversal, references .git, or contains unsafe
// control characters.
var ErrInvalidSparsePath = errors.New("invalid sparse checkout path")

// NormalizeSparsePath validates and canonicalizes a single repository-relative
// directory path for Git cone-mode sparse checkout.
func NormalizeSparsePath(raw string) (string, error) {
	for _, r := range raw {
		if r == 0 || r == '\r' || r == '\n' {
			return "", fmt.Errorf("%w: %q contains control characters", ErrInvalidSparsePath, raw)
		}
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("%w: path must not be empty", ErrInvalidSparsePath)
	}
	// Reject Windows drive prefixes and UNC paths on every OS so workspace/project
	// configs stay portable across macOS, Linux, and Windows daemons.
	if len(s) >= 2 && s[1] == ':' {
		return "", fmt.Errorf("%w: %q must be a relative path", ErrInvalidSparsePath, raw)
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, "\\") {
		return "", fmt.Errorf("%w: %q must be a relative path", ErrInvalidSparsePath, raw)
	}
	slash := strings.ReplaceAll(s, "\\", "/")
	slash = strings.TrimRight(slash, "/")
	if slash == "" {
		return "", fmt.Errorf("%w: %q must be a relative directory path", ErrInvalidSparsePath, raw)
	}
	// Validate each raw segment before path.Clean so traversal segments such as
	// "a/../b" or empty segments such as "a//b" are rejected instead of collapsed.
	for _, seg := range strings.Split(slash, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("%w: %q contains disallowed path segment %q", ErrInvalidSparsePath, raw, seg)
		}
		if seg == ".git" {
			return "", fmt.Errorf("%w: %q must not reference .git", ErrInvalidSparsePath, raw)
		}
	}
	cleaned := path.Clean(slash)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", fmt.Errorf("%w: %q escapes repository root", ErrInvalidSparsePath, raw)
	}
	for _, seg := range strings.Split(cleaned, "/") {
		if seg == ".git" {
			return "", fmt.Errorf("%w: %q must not reference .git", ErrInvalidSparsePath, raw)
		}
	}
	return cleaned, nil
}

// NormalizeSparsePaths validates, canonicalizes, and deduplicates (preserving
// first-seen order) a list of sparse-checkout directory paths. Returns nil when
// the input slice is empty.
func NormalizeSparsePaths(paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(paths))
	normalized := make([]string, 0, len(paths))
	for _, raw := range paths {
		p, err := NormalizeSparsePath(raw)
		if err != nil {
			return nil, err
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		normalized = append(normalized, p)
	}
	return normalized, nil
}

// SparsePathsEqual reports whether two sparse-checkout path lists contain the
// same set of normalized paths (ignoring ordering).
func SparsePathsEqual(a, b []string) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	normA, errA := NormalizeSparsePaths(a)
	normB, errB := NormalizeSparsePaths(b)
	if errA != nil || errB != nil {
		return slices.Equal(a, b)
	}
	if len(normA) != len(normB) {
		return false
	}
	slices.Sort(normA)
	slices.Sort(normB)
	return slices.Equal(normA, normB)
}
