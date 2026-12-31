//go:build unix

package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestModelRefreshLifecycleStopsOpenCodeProbe(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/plugin" {
			_, _ = w.Write([]byte(`{"data":[{"id":"fixture","state":{"status":"active"}}]}`))
			return
		}
		if r.URL.Path != "/api/model" {
			http.NotFound(w, r)
			return
		}
		once.Do(func() { close(started) })
		select {
		case <-r.Context().Done():
			close(canceled)
		case <-release:
		}
	}))
	t.Cleanup(server.Close)
	dir := t.TempDir()
	pidFile, fallbackFile := filepath.Join(dir, "pid"), filepath.Join(dir, "fallback")
	fake := filepath.Join(dir, "fixture-cli")
	writeTestExecutable(t, fake, []byte(fmt.Sprintf(`#!/bin/sh
case "$1" in
 --version) echo 'opencode v2.0.32' ;;
 serve)
  printf '%%s\n' "$$" > %s
  printf '%%s\n' %s
  cat >/dev/null
  ;;
 models) : > %s; echo 'fixture/fallback' ;;
 *) exit 1 ;;
esac
`, strconv.Quote(pidFile), strconv.Quote(`{"url":"`+server.URL+`"}`), strconv.Quote(fallbackFile))))
	command := Command{Path: fake}
	key := staleLifecycleCatalog(t, discoveryCacheKey("opencode", command))
	// Unblock the server before joining the cache worker even on a failed
	// assertion, so the negative control cannot leak a helper process.
	t.Cleanup(func() { close(release) })
	root, stop := context.WithCancel(t.Context())
	defer stop()
	catalog, err := ListModels(WithModelDiscoveryLifecycle(t.Context(), root), "opencode", command)
	if err != nil || catalog.Models[0].ID != "verified" {
		t.Fatalf("stale catalog = %+v, %v", catalog, err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("metadata probe did not start")
	}
	stop()
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("metadata request survived daemon shutdown")
	}
	waitLifecycleRefreshIdle(t, key)
	if _, err := os.Stat(fallbackFile); !os.IsNotExist(err) {
		t.Fatalf("plain fallback ran after shutdown: %v", err)
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	waitProcessGone(t, pid)
}
