//go:build unix

package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	fakeAgyReply = `printf '%s\n' '{"event":"result","result":{"status":"SUCCESS","response":"done"}}'`
	fakeAgyBlank = `exit 0`
)

// antigravityCatalogFixture is a fake agy that records whether each process
// was a model discovery or a prompt run. Discovery prints the "catalog" file
// and fails like an authentication timeout while that file is missing.
type antigravityCatalogFixture struct {
	t       *testing.T
	path    string
	key     string
	backend Backend
}

func newAntigravityCatalogFixture(t *testing.T, onRun string) *antigravityCatalogFixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "agy")
	writeTestExecutable(t, path, []byte(`#!/bin/sh
if [ "$1" = models ]; then
  echo models >> "$0.calls"
  if [ ! -f "$0.catalog" ]; then
    echo 'Error: authentication timed out.' >&2
    exit 1
  fi
  cat "$0.catalog"
  exit 0
fi
echo run >> "$0.calls"
# Consume the prompt before the scripted result or exit.
IFS= read -r prompt
`+onRun+"\n"))
	cfg := Config{ExecutablePath: path, Logger: quietAntigravityLogger()}
	backend, err := New("antigravity", cfg)
	if err != nil {
		t.Fatal(err)
	}
	f := &antigravityCatalogFixture{t: t, path: path, key: discoveryCacheKey("antigravity", cfg.commandAt(path)), backend: backend}
	t.Cleanup(func() {
		waitLifecycleRefreshIdle(t, f.key)
		modelCacheMu.Lock()
		delete(modelCache, f.key)
		modelCacheMu.Unlock()
	})
	return f
}

// remember stores "known" as the last discovered catalog, found age ago.
func (f *antigravityCatalogFixture) remember(age time.Duration) {
	found := modelCacheNow().Add(-age)
	modelCacheMu.Lock()
	modelCache[f.key] = modelCacheEntry{
		models:     []Model{{ID: "known"}},
		freshUntil: found.Add(modelCacheTTL),
		staleUntil: found.Add(modelCacheStaleTTL),
	}
	modelCacheMu.Unlock()
}

func (f *antigravityCatalogFixture) advertise(model string) {
	f.t.Helper()
	if err := os.WriteFile(f.path+".catalog", []byte(model+"\n"), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

// execute runs one task to its end, including any background refresh it
// started, and returns the launch error.
func (f *antigravityCatalogFixture) execute(model string) error {
	f.t.Helper()
	session, err := f.backend.Execute(f.t.Context(), "ignored", ExecOptions{Model: model})
	if err == nil {
		for range session.Messages {
		}
		if result := <-session.Result; result.Status != "completed" {
			f.t.Fatalf("result = %q (%s), want completed", result.Status, result.Error)
		}
	}
	waitLifecycleRefreshIdle(f.t, f.key)
	return err
}

func (f *antigravityCatalogFixture) expectCalls(want string) {
	f.t.Helper()
	raw, err := os.ReadFile(f.path + ".calls")
	if err != nil {
		f.t.Fatal(err)
	}
	if got := strings.Join(strings.Fields(string(raw)), " "); got != want {
		f.t.Errorf("agy processes = %q, want %q", got, want)
	}
}

func TestAntigravityStartupCatalog(t *testing.T) {
	const (
		cold    = time.Duration(-1)
		stale   = 20 * time.Minute
		expired = 24 * time.Hour
	)
	for _, tc := range []struct {
		name       string
		catalogAge time.Duration
		advertised string // empty: discovery fails
		model      string
		wantCalls  string
		wantErr    string
	}{
		{"known in the stale window", stale, "known", "known", "run", ""},
		{"known after expiry", expired, "known", "known", "run", ""},
		{"known after expiry with discovery down", expired, "", "known", "run", ""},
		{"unknown after failed refresh", expired, "", "typo", "models", "refreshing that list failed"},
		{"unknown after refresh", expired, "known", "typo", "models", "pick one of: known"},
		{"newly released", expired, "new", "new", "models run", ""},
		{"cold unknown", cold, "known", "typo", "models", "pick one of: known"},
		{"cold with discovery down", cold, "", "known", "models run", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newAntigravityCatalogFixture(t, fakeAgyReply)
			if tc.catalogAge != cold {
				f.remember(tc.catalogAge)
			}
			if tc.advertised != "" {
				f.advertise(tc.advertised)
			}
			err := f.execute(tc.model)
			if tc.wantErr == "" && err != nil {
				t.Errorf("Execute error = %v", err)
			}
			if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Errorf("Execute error = %v, want %q", err, tc.wantErr)
			}
			f.expectCalls(tc.wantCalls)
		})
	}
}

// In the stale window a miss is answered from the old catalog while a refresh
// runs, so a newly released model works on the next attempt.
func TestAntigravityStaleCatalogMissRefreshes(t *testing.T) {
	f := newAntigravityCatalogFixture(t, fakeAgyReply)
	f.remember(20 * time.Minute)
	f.advertise("new")
	if err := f.execute("new"); err == nil {
		t.Fatal("expected the stale catalog to reject the new model")
	}
	if err := f.execute("new"); err != nil {
		t.Fatalf("model still rejected after the refresh: %v", err)
	}
	f.expectCalls("models run")
}

// agy exits 0 without output for a model it no longer has. Trusting an expired
// catalog must not let that repeat forever.
func TestAntigravityRetiredModelRejectedAfterBlankRun(t *testing.T) {
	f := newAntigravityCatalogFixture(t, fakeAgyBlank)
	f.remember(24 * time.Hour)
	f.advertise("replacement")
	if err := f.execute("known"); err != nil {
		t.Fatal(err)
	}
	f.expectCalls("run models")
	if err := f.execute("known"); err == nil || !strings.Contains(err.Error(), "pick one of: replacement") {
		t.Fatalf("retired model error = %v, want rejection", err)
	}
	f.expectCalls("run models")
}
