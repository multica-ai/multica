package worktreemat

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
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

// A clone that ran out of time must not start over as a copy.
func TestMaterializeDoesNotCopyAfterACloneRunsOutOfTime(t *testing.T) {
	src := filepath.Join(t.TempDir(), "src")
	initTestGitRepo(t, src)
	if err := os.MkdirAll(filepath.Join(src, "node_modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "dst")
	initTestGitRepo(t, dst)
	if err := os.WriteFile(filepath.Join(dst, WorktreeIncludeRelPath), []byte("node_modules\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var logs bytes.Buffer
	// The first check starts the entry; the second is the clone's.
	ctx := &expiringContext{Context: context.Background(), checksLeft: 1}
	res, err := Materialize(ctx, MaterializeOptions{
		WorktreeDir:  dst,
		CowSourceDir: src,
		Logger:       slog.New(slog.NewTextHandler(&logs, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Skipped) != 1 || res.Skipped[0] != "node_modules" {
		t.Errorf("skipped = %v, want [node_modules]", res.Skipped)
	}
	if strings.Contains(logs.String(), "copy") {
		t.Errorf("a copy was attempted after the time limit:\n%s", logs.String())
	}
	if _, err := os.Lstat(filepath.Join(dst, "node_modules")); !os.IsNotExist(err) {
		t.Errorf("node_modules left behind: %v", err)
	}
}
