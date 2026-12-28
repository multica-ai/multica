package worktreemat

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// expiringContext reports its deadline as passed after a set number of checks,
// so a test can run out of time at an exact point instead of racing a clock.
type expiringContext struct {
	context.Context
	checksLeft int
}

func (c *expiringContext) Err() error {
	if c.checksLeft == 0 {
		return context.DeadlineExceeded
	}
	c.checksLeft--
	return nil
}

// One large file can outlast the caller's time limit on its own, so the limit
// has to stop it partway rather than at the next file.
func TestCopyStopsInTheMiddleOfAFile(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "cache.pack")
	if err := os.WriteFile(src, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(src, 32<<20); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "copy.pack")

	ctx := &expiringContext{Context: context.Background(), checksLeft: 1}
	if err := copyTreeBounded(ctx, src, dst, &copyBudgetTracker{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("copyTreeBounded = %v, want context.DeadlineExceeded", err)
	}
	if _, err := os.Lstat(dst); !os.IsNotExist(err) {
		t.Fatalf("partial copy left behind: %v", err)
	}
}
