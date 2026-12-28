package agent

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestCodexExecuteSerializesOnlySharedOAuthTurns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fixture is POSIX-only")
	}
	for _, tc := range []struct {
		name       string
		shared     bool
		copied     bool
		wantActive int64
	}{
		{name: "shared grant", shared: true, wantActive: 1},
		{name: "copied shared grant", shared: true, copied: true, wantActive: 1},
		{name: "independent grants", wantActive: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakePath := writeFakeCodexAppServer(t, ""+
				`read line`+"\n"+
				`sleep 0.4`+"\n"+
				`echo '{"jsonrpc":"2.0","id":1,"result":{}}'`+"\n"+
				`read line`+"\n"+
				`read line`+"\n"+
				`echo '{"jsonrpc":"2.0","id":2,"result":{"thread":{"id":"thr-shared-auth"}}}'`+"\n"+
				`read line`+"\n"+
				`echo '{"jsonrpc":"2.0","id":3,"result":{}}'`+"\n"+
				`echo '{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"thr-shared-auth","turn":{"id":"turn-1","status":"completed"}}}'`+"\n")

			root := t.TempDir()
			sharedAuth := filepath.Join(root, "shared", "auth.json")
			writeCodexAuthFixture(t, sharedAuth)
			homes := []string{filepath.Join(root, "task-a"), filepath.Join(root, "task-b")}
			for _, home := range homes {
				if err := os.MkdirAll(home, 0o700); err != nil {
					t.Fatal(err)
				}
				auth := filepath.Join(home, "auth.json")
				if tc.shared {
					if tc.copied {
						raw, err := os.ReadFile(sharedAuth)
						if err != nil {
							t.Fatal(err)
						}
						if err := os.WriteFile(auth, raw, 0o600); err != nil {
							t.Fatal(err)
						}
					} else if err := os.Symlink(sharedAuth, auth); err != nil {
						t.Fatal(err)
					}
				} else {
					writeCodexAuthFixture(t, auth)
				}
			}

			maxActiveCodexLaunchesObserved.Store(0)
			results := make(chan Result, len(homes))
			for _, home := range homes {
				env := map[string]string{"CODEX_HOME": home}
				if tc.shared {
					env["MULTICA_CODEX_AUTH_SOURCE"] = sharedAuth
				}
				go func() {
					backend, err := New("codex", Config{
						ExecutablePath: fakePath,
						Env:            env,
						Logger:         slog.Default(),
					})
					if err != nil {
						results <- Result{Status: "failed", Error: err.Error()}
						return
					}
					session, err := backend.Execute(context.Background(), "prompt", ExecOptions{Timeout: 5 * time.Second})
					if err != nil {
						results <- Result{Status: "failed", Error: err.Error()}
						return
					}
					go func() {
						for range session.Messages {
						}
					}()
					results <- <-session.Result
				}()
			}
			for range homes {
				select {
				case result := <-results:
					if result.Status != "completed" {
						t.Fatalf("run failed: %+v", result)
					}
				case <-time.After(15 * time.Second):
					t.Fatal("timeout waiting for Codex runs")
				}
			}
			if got := maxActiveCodexLaunchesObserved.Load(); got != tc.wantActive {
				t.Fatalf("max concurrent launches = %d, want %d", got, tc.wantActive)
			}
		})
	}
}

func TestCodexAuthLockSkipsNonRotatingCredentials(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "auth.json"), []byte(`{"OPENAI_API_KEY":"test-only"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	lockPath, err := codexAuthLockPath(home, "")
	if err != nil {
		t.Fatal(err)
	}
	if lockPath != "" {
		t.Fatalf("API key credentials acquired lock %q", lockPath)
	}
}

func writeCodexAuthFixture(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"auth_mode":"chatgpt","tokens":{"refresh_token":"test-only"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
}
