package util

import (
	"fmt"
	"strings"
	"time"
	"unicode"
)

// WorktreeShared is an opt-in policy on one project repository binding.
// An empty TTL inherits the daemon setting. "0" retains the data indefinitely.
type WorktreeShared struct {
	Paths      []string          `json:"paths"`
	TTL        string            `json:"ttl,omitempty"`
	CopyBudget *SharedCopyBudget `json:"copy_budget,omitempty"`
}

// SharedCopyBudget limits seeding independently of the repository's CoW rules.
type SharedCopyBudget struct {
	MaxBytes   int64 `json:"max_bytes,omitempty"`
	MaxEntries int   `json:"max_entries,omitempty"`
}

func (s *WorktreeShared) Normalize() (*WorktreeShared, error) {
	if s == nil {
		return nil, nil
	}
	paths, err := NormalizeSparsePaths(s.Paths)
	if err != nil || len(paths) == 0 || len(paths) > 64 {
		return nil, fmt.Errorf("worktree_shared.paths requires 1–64 relative directories")
	}
	for i, p := range paths {
		if !SafeSharedPath(p) || strings.Contains(p, ",") {
			return nil, fmt.Errorf("unsafe worktree_shared path %q", p)
		}
		for _, prev := range paths[:i] {
			a, b := strings.ToLower(prev)+"/", strings.ToLower(p)+"/"
			if strings.HasPrefix(a, b) || strings.HasPrefix(b, a) {
				return nil, fmt.Errorf("overlapping worktree_shared paths %q and %q", prev, p)
			}
		}
	}
	ttl := strings.TrimSpace(s.TTL)
	if ttl != "" {
		d, err := time.ParseDuration(ttl)
		if err != nil || d < 0 || d == 0 && ttl != "0" {
			return nil, fmt.Errorf("worktree_shared.ttl must be a positive duration (e.g. 48h) or 0")
		}
	}
	if s.CopyBudget != nil && (s.CopyBudget.MaxBytes < 0 || s.CopyBudget.MaxEntries < 0) {
		return nil, fmt.Errorf("worktree_shared.copy_budget cannot be negative")
	}
	return &WorktreeShared{Paths: paths, TTL: ttl, CopyBudget: s.CopyBudget}, nil
}

// SafeSharedPath also excludes Windows device names, stream names and shell
// metacharacters on Unix because a resource can run on a Windows daemon.
func SafeSharedPath(p string) bool {
	if len(p) > 512 || strings.IndexFunc(p, unicode.IsControl) >= 0 || strings.ContainsAny(p, "\\:*?\"<>|%&!^()") {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || strings.TrimRight(seg, " .") != seg || strings.EqualFold(seg, ".git") || strings.EqualFold(seg, "git~1") {
			return false
		}
		stem, _, _ := strings.Cut(strings.ToUpper(seg), ".")
		switch stem {
		case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
			return false
		}
		if len(stem) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) && stem[3] >= '1' && stem[3] <= '9' {
			return false
		}
	}
	return true
}
