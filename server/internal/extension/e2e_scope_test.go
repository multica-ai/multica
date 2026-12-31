package extension_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"testing"
)

const serverModulePrefix = "github.com/multica-ai/multica/"

// TestE2EExcludedPathsNotImportedByServer guarantees that every server path
// excluded from PR-side browser E2E in .github/ci-e2e-exclude.json stays
// unreachable from cmd/server and cmd/migrate. If either binary ever imports an
// excluded package, this test fails so the exclusion is removed before E2E
// silently skips a real server dependency on PRs.
func TestE2EExcludedPathsNotImportedByServer(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	excludePath := filepath.Join(repoRoot, ".github", "ci-e2e-exclude.json")
	raw, err := os.ReadFile(excludePath)
	if err != nil {
		t.Fatalf("read %s: %v", excludePath, err)
	}
	var patterns []string
	if err := json.Unmarshal(raw, &patterns); err != nil {
		t.Fatalf("parse %s: %v", excludePath, err)
	}
	if len(patterns) == 0 {
		t.Fatalf("%s has no exclusion patterns", excludePath)
	}

	// Each exclusion pattern must end in "/**" so directory boundaries stay explicit
	// (e.g. server/internal/daemon/** never matches server/internal/daemonws).
	prefixes := make([]string, 0, len(patterns))
	for _, p := range patterns {
		if !strings.HasSuffix(p, "/**") {
			t.Fatalf("exclusion pattern %q in %s must end with /**", p, excludePath)
		}
		prefixes = append(prefixes, strings.TrimSuffix(p, "/**"))
	}

	cmd := exec.Command("go", "list", "-deps", "./cmd/server", "./cmd/migrate")
	cmd.Dir = filepath.Join(repoRoot, "server")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps ./cmd/server ./cmd/migrate failed: %v\n%s", err, out)
	}

	var violations []string
	for _, pkg := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if !strings.HasPrefix(pkg, serverModulePrefix) {
			continue
		}
		relPkg := strings.TrimPrefix(pkg, serverModulePrefix)
		for i, prefix := range prefixes {
			if matchesDirPrefix(relPkg, prefix) {
				violations = append(violations, relPkg+" matches "+patterns[i])
			}
		}
	}
	if len(violations) > 0 {
		t.Fatalf(
			"cmd/server or cmd/migrate imports package(s) excluded from PR E2E in %s:\n  %s\nRemove those pattern(s) from .github/ci-e2e-exclude.json.",
			excludePath,
			strings.Join(violations, "\n  "),
		)
	}
}

func TestMatchesDirPrefixBoundaries(t *testing.T) {
	t.Parallel()

	if matchesDirPrefix("server/internal/daemonws", "server/internal/daemon") {
		t.Fatal("daemon exclusion must not match daemonws")
	}
	if !matchesDirPrefix("server/internal/daemon/execenv", "server/internal/daemon") {
		t.Fatal("daemon exclusion must match nested daemon packages")
	}
	if !matchesDirPrefix("server/cmd/backfill_codex_usage_cache", "server/cmd/backfill_*") {
		t.Fatal("backfill_* wildcard must match backfill commands")
	}
	if matchesDirPrefix("server/cmd/server", "server/cmd/backfill_*") {
		t.Fatal("backfill_* wildcard must not match cmd/server")
	}
}

// matchesDirPrefix reports whether relPkg is equal to or nested inside prefix,
// supporting '*' wildcards within a single path segment (e.g. server/cmd/backfill_*).
func matchesDirPrefix(relPkg, prefix string) bool {
	pkgParts := strings.Split(relPkg, "/")
	prefixParts := strings.Split(prefix, "/")
	if len(pkgParts) < len(prefixParts) {
		return false
	}
	for i, pat := range prefixParts {
		ok, err := path.Match(pat, pkgParts[i])
		if err != nil || !ok {
			return false
		}
	}
	return true
}
