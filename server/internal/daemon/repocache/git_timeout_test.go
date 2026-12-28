package repocache

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCacheGitTimeoutIsPerCache(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test Git executable is a shell script")
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nsleep 0.3\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	short := New(t.TempDir(), testLogger())
	long := New(t.TempDir(), testLogger())
	short.SetGitTimeout(50 * time.Millisecond)
	long.SetGitTimeout(2 * time.Second)
	var shortErr, longErr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		shortErr = short.SyncContext(t.Context(), "ws", []RepoInfo{{URL: "https://example.com/a.git"}})
	}()
	go func() {
		defer wg.Done()
		longErr = long.SyncContext(t.Context(), "ws", []RepoInfo{{URL: "https://example.com/b.git"}})
	}()
	wg.Wait()
	if !errors.Is(shortErr, context.DeadlineExceeded) {
		t.Errorf("short cache: got %v, want deadline exceeded", shortErr)
	}
	if longErr == nil || errors.Is(longErr, context.DeadlineExceeded) {
		t.Errorf("long cache: got %v, want Git failure without timeout", longErr)
	}
}

func TestCheckoutUsesCacheGitTimeout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test hook is a shell script")
	}
	sourceRepo := createTestRepo(t)
	cache := New(t.TempDir(), testLogger())
	if err := cache.Sync("ws", []RepoInfo{{URL: sourceRepo}}); err != nil {
		t.Fatal(err)
	}
	barePath := cache.Lookup("ws", sourceRepo)
	hook := filepath.Join(barePath, "hooks", "post-checkout")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nsleep 20\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cache.SetGitTimeout(time.Second)
	workDir := t.TempDir()
	_, err := cache.CreateWorktreeContext(t.Context(), WorktreeParams{
		WorkspaceID: "ws", RepoURL: sourceRepo, WorkDir: workDir,
		AgentName: "agent", TaskID: "d4444444-0000-0000-0000-000000000000",
	})
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "timed out after 1s") {
		t.Fatalf("checkout error = %v, want configured Git timeout", err)
	}
	worktreePath := filepath.Join(workDir, repoNameFromURL(sourceRepo))
	if _, err := os.Stat(worktreePath); !os.IsNotExist(err) {
		t.Fatalf("partial checkout left at %s: %v", worktreePath, err)
	}
}
