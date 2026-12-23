package worktreemat

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// A clone walks every file, so the caller's time limit has to stop it.
func TestTryCloneTreeStopsWhenCancelled(t *testing.T) {
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "dst")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if cloned, err := tryCloneTree(ctx, src, dst); cloned || !errors.Is(err, context.Canceled) {
		t.Fatalf("tryCloneTree = (%v, %v), want (false, context.Canceled)", cloned, err)
	}
	if _, err := os.Lstat(dst); !os.IsNotExist(err) {
		t.Fatalf("partial destination left behind: %v", err)
	}
}
