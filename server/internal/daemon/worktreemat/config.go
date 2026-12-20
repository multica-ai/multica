package worktreemat

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

const (
	// ConfigRelPath is the primary repository-level worktree materialization
	// config file, following the `.multica/*.toml` convention.
	ConfigRelPath = ".multica/worktree.toml"

	// WorktreeIncludeRelPath is a line-oriented fallback list of gitignored
	// relative paths to materialize using CoW (with bounded copy fallback).
	WorktreeIncludeRelPath = ".worktreeinclude"

	// DefaultCopyBudgetMaxBytes bounds fallback full copies when CoW is
	// unavailable (2 GiB).
	DefaultCopyBudgetMaxBytes int64 = 2 << 30

	// DefaultCopyBudgetMaxEntries bounds total filesystem entries copied in
	// fallback mode (50,000 entries).
	DefaultCopyBudgetMaxEntries = 50_000
)

// CopyBudget limits fallback file copies when copy-on-write cloning is not
// available on the current filesystem or across volumes. CoW clones do not
// consume byte budget because they allocate zero additional physical blocks.
type CopyBudget struct {
	MaxBytes   int64 `toml:"max_bytes"`
	MaxEntries int   `toml:"max_entries"`
}

// Config declares repository-owned gitignored paths that may be materialized
// into newly created worktrees to avoid redundant dependency installations.
type Config struct {
	// Cow lists gitignored paths materialized via copy-on-write cloning
	// (APFS clonefile / Linux reflink), falling back to a budget-bounded copy.
	Cow []string `toml:"cow"`

	// Shared lists gitignored directories materialized via symlink (or
	// directory junction on Windows) to a stable shared cache/source directory.
	Shared []string `toml:"shared"`

	// CopyBudget overrides the default fallback copy limits when positive.
	CopyBudget CopyBudget `toml:"copy_budget"`
}

// EffectiveCopyBudget returns the budget with defaults filled in for unset
// fields.
func (c Config) EffectiveCopyBudget() CopyBudget {
	b := c.CopyBudget
	if b.MaxBytes <= 0 {
		b.MaxBytes = DefaultCopyBudgetMaxBytes
	}
	if b.MaxEntries <= 0 {
		b.MaxEntries = DefaultCopyBudgetMaxEntries
	}
	return b
}

// IsEmpty reports whether no cow or shared paths are configured.
func (c Config) IsEmpty() bool {
	return len(c.Cow) == 0 && len(c.Shared) == 0
}

// LoadConfig reads `.multica/worktree.toml` and `.worktreeinclude` from
// repoRoot, merging and deduplicating valid relative paths. Missing files are
// ignored. Shared paths take precedence over Cow paths if listed in both.
func LoadConfig(repoRoot string) (Config, error) {
	var cfg Config
	if repoRoot == "" {
		return cfg, nil
	}

	tomlPath := filepath.Join(repoRoot, filepath.FromSlash(ConfigRelPath))
	if data, err := os.ReadFile(tomlPath); err == nil {
		if err := toml.Unmarshal(data, &cfg); err != nil {
			return Config{}, fmt.Errorf("parse %s: %w", ConfigRelPath, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return Config{}, fmt.Errorf("read %s: %w", ConfigRelPath, err)
	}

	includePath := filepath.Join(repoRoot, WorktreeIncludeRelPath)
	if lines, err := readIncludeFile(includePath); err == nil {
		cfg.Cow = append(cfg.Cow, lines...)
	} else if !errors.Is(err, os.ErrNotExist) {
		return Config{}, fmt.Errorf("read %s: %w", WorktreeIncludeRelPath, err)
	}

	// Normalize, validate, and deduplicate. Invalid entries are dropped here
	// during validation by Materialize as well, so LoadConfig preserves raw
	// order for deterministic processing while deduplicating identical entries.
	sharedSeen := make(map[string]struct{}, len(cfg.Shared))
	cleanShared := make([]string, 0, len(cfg.Shared))
	for _, raw := range cfg.Shared {
		norm, ok := NormalizeRelativePath(raw)
		if !ok {
			continue
		}
		if _, dup := sharedSeen[norm]; dup {
			continue
		}
		sharedSeen[norm] = struct{}{}
		cleanShared = append(cleanShared, norm)
	}
	cfg.Shared = cleanShared

	cowSeen := make(map[string]struct{}, len(cfg.Cow))
	cleanCow := make([]string, 0, len(cfg.Cow))
	for _, raw := range cfg.Cow {
		norm, ok := NormalizeRelativePath(raw)
		if !ok {
			continue
		}
		if _, inShared := sharedSeen[norm]; inShared {
			continue
		}
		if _, dup := cowSeen[norm]; dup {
			continue
		}
		cowSeen[norm] = struct{}{}
		cleanCow = append(cleanCow, norm)
	}
	cfg.Cow = cleanCow

	return cfg, nil
}

func readIncludeFile(filePath string) ([]string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var out []string
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// Negation patterns and glob wildcards are not materialized directly.
		if strings.HasPrefix(line, "!") || strings.ContainsAny(line, "*?[") {
			continue
		}
		out = append(out, line)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// NormalizeRelativePath validates and normalizes a repository-relative path.
// It rejects empty paths, absolute paths, Windows drive prefixes, path
// traversal (".."), ".", and ".git" (or any path beneath ".git/").
func NormalizeRelativePath(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	if strings.ContainsRune(s, 0) {
		return "", false
	}
	// Reject Windows drive letters or UNC paths on every OS.
	if len(s) >= 2 && s[1] == ':' {
		return "", false
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, "\\") {
		return "", false
	}
	slash := strings.ReplaceAll(s, "\\", "/")
	slash = strings.TrimRight(slash, "/")
	if slash == "" {
		return "", false
	}
	// Check raw segments before path.Clean so "a/../b" or "../x" is rejected
	// rather than silently collapsed.
	for _, seg := range strings.Split(slash, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", false
		}
	}
	cleaned := path.Clean(slash)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", false
	}
	if cleaned == ".git" || strings.HasPrefix(cleaned, ".git/") {
		return "", false
	}
	// Disallow touching .git anywhere in a nested segment as well.
	for _, seg := range strings.Split(cleaned, "/") {
		if seg == ".git" {
			return "", false
		}
	}
	return cleaned, true
}
