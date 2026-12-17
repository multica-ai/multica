//go:build unix

package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAntigravityStartupCatalog(t *testing.T) {
	for _, tc := range []struct {
		name, model, discovery, wantCalls string
		cached, reject                    bool
	}{
		{"known after expiry", "known", "", "run", true, false},
		{"unknown after failed refresh", "typo", "", "models", true, true},
		{"newly available", "new", "new", "models run", true, false},
		{"cold invalid", "typo", "known", "models", false, true},
		{"cold unavailable", "known", "", "models run", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "agy")
			writeTestExecutable(t, path, []byte(`#!/bin/sh
if [ "$1" = models ]; then
 echo models >> "$0.calls"
 if [ -z '`+tc.discovery+`' ]; then
  echo 'Error: authentication timed out.' >&2
  exit 1
 fi
 echo '`+tc.discovery+`'
 exit 0
fi
echo run >> "$0.calls"
`+fakeAgyFailedStreamJSONScript()))
			cfg := Config{ExecutablePath: path, Logger: quietAntigravityLogger()}
			key := discoveryCacheKey("antigravity", cfg.commandAt(path))
			t.Cleanup(func() {
				modelCacheMu.Lock()
				delete(modelCache, key)
				modelCacheMu.Unlock()
			})
			if tc.cached {
				// Zero deadlines represent a successful discovery beyond both TTLs.
				modelCacheMu.Lock()
				modelCache[key] = modelCacheEntry{models: []Model{{ID: "known"}}}
				modelCacheMu.Unlock()
			}
			backend, err := New("antigravity", cfg)
			if err != nil {
				t.Fatal(err)
			}
			session, err := backend.Execute(t.Context(), "ignored", ExecOptions{Model: tc.model})
			if err == nil {
				for range session.Messages {
				}
				if got := (<-session.Result).Status; got != "failed" {
					t.Errorf("expected fake provider failure, got %s", got)
				}
			}
			if (err != nil) != tc.reject || (err != nil && !strings.Contains(err.Error(), "not available")) {
				t.Errorf("Execute error = %v, want model rejection = %v", err, tc.reject)
			}
			calls, err := os.ReadFile(path + ".calls")
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(strings.Fields(string(calls)), " "); got != tc.wantCalls {
				t.Errorf("calls = %q, want %q", got, tc.wantCalls)
			}
		})
	}
}
