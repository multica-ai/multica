package repocache

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSyncSerializesColdClonesAcrossWorkspaces(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	source := createTestRepo(t)
	if err := runGit("-C", source, "update-server-info"); err != nil {
		t.Fatal(err)
	}
	files := http.StripPrefix("/repo.git", http.FileServer(http.Dir(filepath.Join(source, ".git"))))
	started := make(chan struct{})
	release := make(chan struct{})
	var requests atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, ok := r.BasicAuth()
		if !ok || (user != "first" && user != "second") || password != user {
			w.Header().Set("WWW-Authenticate", `Basic realm="fixture"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if requests.Add(1) == 1 {
			close(started)
			select {
			case <-release:
			case <-r.Context().Done():
			}
			http.Error(w, "first clone failed", http.StatusServiceUnavailable)
			return
		}
		files.ServeHTTP(w, r)
	}))
	defer remote.Close()

	cache := New(t.TempDir(), testLogger())
	// Each workspace registers the same repository under its own Git user.
	repoURL := func(workspace string) string {
		return strings.Replace(remote.URL, "://", "://"+workspace+":"+workspace+"@", 1) + "/repo.git"
	}
	syncRepo := func(ctx context.Context, workspace string) error {
		return cache.SyncContext(ctx, workspace, []RepoInfo{{URL: repoURL(workspace)}})
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	first := make(chan error, 1)
	go func() { first <- syncRepo(ctx, "first") }()
	select {
	case <-started:
	case err := <-first:
		t.Fatalf("first clone returned before reaching the remote: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	waitCtx, stopWaiting := context.WithTimeout(ctx, 300*time.Millisecond)
	err := syncRepo(waitCtx, "second")
	stopWaiting()
	if got := requests.Load(); got != 1 {
		t.Errorf("remote saw %d requests while the first clone was blocked, want 1", got)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("waiting sync returned %v, want context.DeadlineExceeded", err)
	}

	// An unrelated cold clone can still complete while this remote is busy.
	if err := cache.SyncContext(ctx, "second", []RepoInfo{{URL: source}}); err != nil {
		t.Fatal(err)
	}
	second := make(chan error, 1)
	go func() { second <- syncRepo(ctx, "second") }()
	close(release)
	if err := <-first; err == nil {
		t.Fatal("expected the first clone to fail")
	}
	if err := <-second; err != nil {
		t.Fatalf("second clone after failure: %v", err)
	}
	if err := syncRepo(ctx, "first"); err != nil {
		t.Fatalf("retry first clone: %v", err)
	}
	for _, workspace := range []string{"first", "second"} {
		url := repoURL(workspace)
		bare := cache.Lookup(workspace, url)
		if filepath.Dir(bare) != filepath.Join(cache.root, workspace) {
			t.Fatalf("%s cache is outside its workspace: %q", workspace, bare)
		}
		if got := gitConfigGet(t, bare, "remote.origin.url"); got != url {
			t.Errorf("%s origin = %q, want %q", workspace, got, url)
		}
		if got, want := gitRefCommit(t, bare, "refs/remotes/origin/HEAD"), gitHead(t, source); got != want {
			t.Errorf("%s cached commit = %s, want %s", workspace, got, want)
		}
	}
}
