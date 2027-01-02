package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"
)

// The fake ACP peer rejects startup but remains alive after stdin closes,
// as a runtime with background services can do. Only process cancellation
// makes it exit. No installed agent or provider service is used.
func TestACPStartupCleanupHelperProcess(t *testing.T) {
	if os.Getenv("MULTICA_ACP_STARTUP_CLEANUP_HELPER") != "1" {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(scanner.Bytes(), &request) != nil {
			continue
		}
		if request.Method == os.Getenv("MULTICA_ACP_STARTUP_CLEANUP_REJECT") {
			fmt.Printf("{\"jsonrpc\":\"2.0\",\"id\":%s,\"error\":{\"code\":-32000,\"message\":\"fixture startup rejected\"}}\n", request.ID)
			continue
		}
		result := `{}`
		if request.Method == "initialize" {
			result = `{"protocolVersion":1,"authMethods":[{"id":"cached_token"}]}`
		}
		fmt.Printf("{\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":%s}\n", request.ID, result)
	}
	time.Sleep(time.Minute)
	os.Exit(0)
}

func TestACPStartupFailureClosesSession(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, provider := range []string{"grok", "qoder", "kiro", "kimi", "traecli"} {
		for _, reject := range []string{"initialize", "session/new"} {
			t.Run(provider+"/"+reject, func(t *testing.T) {
				t.Parallel()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				backend, err := New(provider, Config{
					ExecutablePath: executable,
					LaunchPrefix:   []string{"-test.run=^TestACPStartupCleanupHelperProcess$", "--"},
					Env: map[string]string{
						"MULTICA_ACP_STARTUP_CLEANUP_HELPER": "1",
						"MULTICA_ACP_STARTUP_CLEANUP_REJECT": reject,
					},
					Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
				})
				if err != nil {
					t.Fatal(err)
				}
				session, err := backend.Execute(ctx, "unused fixture prompt", ExecOptions{Cwd: t.TempDir()})
				if err != nil {
					t.Fatal(err)
				}
				drained := make(chan struct{})
				go func() {
					for range session.Messages {
					}
					close(drained)
				}()
				t.Cleanup(func() {
					cancel()
					select {
					case <-drained:
					case <-time.After(10 * time.Second):
						t.Error("session did not close after fixture cancellation")
					}
				})
				select {
				case result := <-session.Result:
					if result.Status != "failed" || !strings.Contains(result.Error, "fixture startup rejected") {
						t.Fatalf("startup result = %+v", result)
					}
				case <-time.After(10 * time.Second):
					t.Fatal("startup failure was not reported")
				}
				select {
				case <-drained:
				case <-time.After(10 * time.Second):
					t.Fatal("startup failed but session stayed open waiting for the ACP process")
				}
				if _, ok := <-session.Result; ok {
					t.Fatal("startup failure produced more than one result")
				}
			})
		}
	}
}
