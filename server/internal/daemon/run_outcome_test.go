package daemon

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/pkg/agent"
)

const acceptedRunReceipt = `{"v":1,"outcome":"completed","code":"accepted"}`

func TestRunOutcomeSelectionIsRunOnlyAndExplicit(t *testing.T) {
	for _, tc := range []struct {
		name string
		ids  []string
		task Task
		want bool
	}{
		{"default off", nil, Task{AutopilotID: "a", AutopilotRunID: "r"}, false},
		{"selected", []string{"a"}, Task{AutopilotID: "a", AutopilotRunID: "r"}, true},
		{"different autopilot", []string{"a"}, Task{AutopilotID: "b", AutopilotRunID: "r"}, false},
		{"missing run", []string{"a"}, Task{AutopilotID: "a"}, false},
		{"issue", []string{"a"}, Task{AutopilotID: "a", AutopilotRunID: "r", IssueID: "i"}, false},
		{"chat", []string{"a"}, Task{AutopilotID: "a", AutopilotRunID: "r", ChatSessionID: "c"}, false},
		{"wildcard is not selection", []string{"*"}, Task{AutopilotID: "a", AutopilotRunID: "r"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := taskRequiresRunOutcome(Config{RequireRunOutcomeAutopilotIDs: tc.ids}, tc.task); got != tc.want {
				t.Fatalf("selection = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRunOutcomeReceiptRejectsAnythingExceptStrictAcceptance(t *testing.T) {
	for _, tc := range []struct {
		name, receipt string
		want          bool
	}{
		{"accepted", acceptedRunReceipt, true},
		{"blocked", `{"v":1,"outcome":"blocked","code":"not_accepted"}`, false},
		{"failed", `{"v":1,"outcome":"failed","code":"not_accepted"}`, false},
		{"validation error", `{"v":1,"outcome":"failed","code":"validation_error"}`, false},
		{"wrong combination", `{"v":1,"outcome":"completed","code":"not_accepted"}`, false},
		{"unknown field", `{"v":1,"outcome":"completed","code":"accepted","secret":"canary"}`, false},
		{"duplicate field", `{"v":2,"v":1,"outcome":"completed","code":"accepted"}`, false},
		{"wrong version", `{"v":2,"outcome":"completed","code":"accepted"}`, false},
		{"float version", `{"v":1.0,"outcome":"completed","code":"accepted"}`, false},
		{"boolean version", `{"v":true,"outcome":"completed","code":"accepted"}`, false},
		{"null code", `{"v":1,"outcome":"completed","code":null}`, false},
		{"missing code", `{"v":1,"outcome":"completed"}`, false},
		{"wrong outcome type", `{"v":1,"outcome":true,"code":"accepted"}`, false},
		{"trailing json", acceptedRunReceipt + `{}`, false},
		{"empty", "", false},
		{"array", `[]`, false},
		{"invalid utf8", string([]byte{0xff}), false},
		{"over limit", acceptedRunReceipt + strings.Repeat(" ", 513), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, err := prepareRunOutcomeAttempt(t.TempDir(), map[string]string{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(a.remove)
			if err := os.WriteFile(a.path, []byte(tc.receipt), 0600); err != nil {
				t.Fatal(err)
			}
			a.capture()
			got := a.settle(agent.Result{Status: "completed", Output: "canary"})
			if (got.Status == "completed") != tc.want {
				t.Fatalf("status = %q, want completed=%v", got.Status, tc.want)
			}
			if !tc.want && strings.Contains(got.Error, "canary") {
				t.Fatal("receipt content leaked")
			}
			if _, err := os.Lstat(a.path); !os.IsNotExist(err) {
				t.Fatalf("receipt not consumed: %v", err)
			}
		})
	}
}

func TestRunOutcomeUnsafeFilesFailClosed(t *testing.T) {
	for _, kind := range []string{"missing", "symlink", "directory", "public file", "public parent", "replaced parent"} {
		t.Run(kind, func(t *testing.T) {
			a, err := prepareRunOutcomeAttempt(t.TempDir(), map[string]string{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(a.remove)
			switch kind {
			case "symlink":
				target := filepath.Join(t.TempDir(), "target")
				if err := os.WriteFile(target, []byte(acceptedRunReceipt), 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, a.path); err != nil {
					t.Fatal(err)
				}
			case "directory":
				if err := os.Mkdir(a.path, 0700); err != nil {
					t.Fatal(err)
				}
			case "public file", "public parent", "replaced parent":
				if kind == "replaced parent" {
					if err := os.Rename(a.dir, a.dir+"-old"); err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { os.RemoveAll(a.dir + "-old") })
					if err := os.Mkdir(a.dir, 0700); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.WriteFile(a.path, []byte(acceptedRunReceipt), 0600); err != nil {
					t.Fatal(err)
				}
				if kind == "public file" {
					if err := os.Chmod(a.path, 0644); err != nil {
						t.Fatal(err)
					}
				}
				if kind == "public parent" {
					if err := os.Chmod(a.dir, 0755); err != nil {
						t.Fatal(err)
					}
				}
			}
			a.capture()
			if got := a.settle(agent.Result{Status: "completed"}); got.Status == "completed" {
				t.Fatal("unsafe receipt completed")
			}
		})
	}
}

type runOutcomeBackend struct {
	env      map[string]string
	receipt  string
	statuses []string
	result   agent.Result
	path     string
}

type stalledOutcomeHermesBackend struct {
	backend       agent.Backend
	resumeFailure bool
}

func (b stalledOutcomeHermesBackend) Execute(ctx context.Context, prompt string, opts agent.ExecOptions) (*agent.Session, error) {
	session, err := b.backend.Execute(ctx, prompt, opts)
	if err != nil {
		return nil, err
	}
	// Hold the consumer boundary shut until the actual ACP producer settles.
	// This deterministically fills its public transcript buffer without a
	// production switch or replacing the producer's safety implementation.
	select {
	case result := <-session.Result:
		if b.resumeFailure {
			result.Status = "failed"
			result.ResumeRejected = true
		}
		results := make(chan agent.Result, 1)
		results <- result
		session.Result = results
		return session, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestRunOutcomeActualHermesSaturationCannotCompleteOrRetryAsZeroTools(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake ACP executable")
	}
	for _, resumeFailure := range []bool{false, true} {
		t.Run(fmt.Sprint(resumeFailure), func(t *testing.T) {
			d, rec := newTranscriptRecorder(t)
			env := map[string]string{}
			fake := filepath.Join(t.TempDir(), "hermes")
			flood := `      i=0; while [ "$i" -lt 512 ]; do printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"test-session","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"flood"}}}}'; i=$((i+1)); done
`
			script := strings.NewReplacer("FIXTURE_STATUS", "failed", "FIXTURE_RECEIPT", acceptedRunReceipt, "FIXTURE_ENV_LOG", filepath.Join(t.TempDir(), "env-log")).Replace(runOutcomeACPFixture)
			script = strings.Replace(script, `      printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"test-session","update":{"sessionUpdate":"tool_call"`, flood+`      printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"test-session","update":{"sessionUpdate":"tool_call"`, 1)
			writeTestExecutable(t, fake, []byte(script))
			backend, err := agent.New("hermes", agent.Config{ExecutablePath: fake, Env: env, Logger: slog.Default(), BuiltinRuntime: true})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			result, tools, a, err := d.executeRunOutcomeAttempt(ctx, &runOutcomePolicy{tempDir: t.TempDir(), env: env}, stalledOutcomeHermesBackend{backend: backend, resumeFailure: resumeFailure}, "p", agent.ExecOptions{Timeout: 5 * time.Second}, slog.Default(), "task", "", new(atomic.Int32))
			if err != nil {
				t.Fatal(err)
			}
			defer a.remove()
			if !a.accepted {
				t.Fatal("fixture must retain a valid accepted receipt")
			}
			if got := a.settle(result); got.Status == "completed" {
				t.Fatal("dropped failed-tool transcript allowed native completion")
			}
			if tools < 1 || shouldRetryWithFreshSession(result, "old-session", tools, "hermes") {
				t.Fatalf("authoritative tool activity lost: tools=%d result=%+v", tools, result)
			}
			for _, msg := range rec.snapshot() {
				if msg.Type == "tool_result" && msg.Tool == "terminal" {
					t.Fatal("failed-tool transcript was not dropped by fixture")
				}
			}
		})
	}
}

func (b *runOutcomeBackend) Execute(context.Context, string, agent.ExecOptions) (*agent.Session, error) {
	b.path = b.env[runOutcomeFileEnv]
	if b.receipt != "" {
		if err := os.WriteFile(b.path, []byte(b.receipt), 0600); err != nil {
			return nil, err
		}
	}
	messages := make(chan agent.Message, len(b.statuses)*2)
	for _, status := range b.statuses {
		messages <- agent.Message{Type: agent.MessageToolUse, Tool: "terminal"}
		messages <- agent.Message{Type: agent.MessageToolResult, Tool: "terminal", Status: status, Output: "not parsed"}
	}
	close(messages)
	result := b.result
	if result.ToolSafety == nil {
		result.ToolSafety = &agent.ToolSafety{ToolCalls: int32(len(b.statuses))}
		for _, status := range b.statuses {
			if status != "completed" {
				result.ToolSafety.Unsafe = true
			}
		}
	}
	results := make(chan agent.Result, 1)
	results <- result
	return &agent.Session{Messages: messages, Result: results}, nil
}

type missingToolSafetyBackend struct{ runOutcomeBackend }

func (b *missingToolSafetyBackend) Execute(ctx context.Context, prompt string, opts agent.ExecOptions) (*agent.Session, error) {
	session, err := b.runOutcomeBackend.Execute(ctx, prompt, opts)
	if err != nil {
		return nil, err
	}
	result := <-session.Result
	result.ToolSafety = nil
	results := make(chan agent.Result, 1)
	results <- result
	session.Result = results
	return session, nil
}

func TestRunOutcomeMissingAuthoritativeToolSafetyFailsClosed(t *testing.T) {
	d, _ := newTranscriptRecorder(t)
	env := map[string]string{}
	b := &missingToolSafetyBackend{runOutcomeBackend{env: env, receipt: acceptedRunReceipt, result: agent.Result{Status: "completed"}}}
	r, _, a, err := d.executeRunOutcomeAttempt(context.Background(), &runOutcomePolicy{tempDir: t.TempDir(), env: env}, b, "p", agent.ExecOptions{}, slog.Default(), "task", "", new(atomic.Int32))
	if err != nil {
		t.Fatal(err)
	}
	defer a.remove()
	if got := a.settle(r); got.Status == "completed" {
		t.Fatal("absent producer evidence silently treated as no failures")
	}
}

func TestRunOutcomeExecutionStickyToolFailureAndAttemptIsolation(t *testing.T) {
	d, rec := newTranscriptRecorder(t)
	env := map[string]string{}
	p := &runOutcomePolicy{tempDir: t.TempDir(), env: env}
	var priorPath string
	for _, tc := range []struct {
		name     string
		statuses []string
		want     string
	}{
		{"clear failure followed by stale success", []string{"failed", "completed"}, "run_outcome_rejected"},
		{"next attempt is independent", []string{"completed"}, "completed"},
		{"cancelled tool", []string{"cancelled"}, "run_outcome_rejected"},
		{"unknown tool status", []string{"unknown"}, "run_outcome_rejected"},
		{"missing tool status", []string{""}, "run_outcome_rejected"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := &runOutcomeBackend{env: env, receipt: acceptedRunReceipt, statuses: tc.statuses, result: agent.Result{Status: "completed"}}
			r, _, a, err := d.executeRunOutcomeAttempt(context.Background(), p, b, "p", agent.ExecOptions{}, slog.Default(), "task", "", new(atomic.Int32))
			if err != nil {
				t.Fatal(err)
			}
			defer a.remove()
			if got := a.settle(r); got.Status != tc.want {
				t.Fatalf("status = %q, want %q", got.Status, tc.want)
			}
			if b.path == priorPath || !filepath.IsAbs(b.path) {
				t.Fatal("attempt receipt path reused or relative")
			}
			priorPath = b.path
			if _, err := os.Lstat(b.path); !os.IsNotExist(err) {
				t.Fatalf("receipt not captured/deleted: %v", err)
			}
		})
	}
	if len(rec.snapshot()) != 12 {
		t.Fatalf("callback delivery changed: %d messages", len(rec.snapshot()))
	}
}

func TestRunOutcomeRunTaskSettlesNativeFailureAndDefaultOff(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake ACP executable")
	}
	for _, tc := range []struct {
		name, provider, toolStatus, receipt string
		enabled                             bool
		want                                string
	}{
		{"accepted Hermes", "hermes", "completed", acceptedRunReceipt, true, "completed"},
		{"missing receipt", "hermes", "completed", "", true, "blocked"},
		{"tool failure with success receipt", "hermes", "failed", acceptedRunReceipt, true, "blocked"},
		{"cancelled tool with success receipt", "hermes", "cancelled", acceptedRunReceipt, true, "blocked"},
		{"error tool with success receipt", "hermes", "error", acceptedRunReceipt, true, "blocked"},
		{"unknown tool with success receipt", "hermes", "unknown", acceptedRunReceipt, true, "blocked"},
		{"empty tool status with success receipt", "hermes", "", acceptedRunReceipt, true, "blocked"},
		{"missing final tool status", "hermes", "MISSING", acceptedRunReceipt, true, "blocked"},
		{"legitimate partial updates", "hermes", "completed", acceptedRunReceipt, true, "completed"},
		{"default off unchanged", "hermes", "failed", "", false, "completed"},
		{"default off unknown unchanged", "hermes", "unknown", "", false, "completed"},
		{"issue isolation", "hermes", "failed", "", true, "completed"},
		{"chat isolation", "hermes", "failed", "", true, "completed"},
		{"nonallowlisted isolation", "hermes", "failed", "", true, "completed"},
		{"durable failed settlement", "hermes", "completed", "", true, "blocked"},
		{"unsupported selected backend", "grok", "completed", acceptedRunReceipt, true, "blocked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			fake := filepath.Join(t.TempDir(), "fake-acp")
			envLog := filepath.Join(t.TempDir(), "env-log")
			script := strings.NewReplacer("FIXTURE_STATUS", tc.toolStatus, "FIXTURE_RECEIPT", tc.receipt, "FIXTURE_ENV_LOG", envLog).Replace(runOutcomeACPFixture)
			if tc.toolStatus == "MISSING" {
				script = strings.ReplaceAll(script, `"status":"MISSING",`, "")
			}
			if tc.name == "legitimate partial updates" {
				partial := `      printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"test-session","update":{"sessionUpdate":"tool_call_update","toolCallId":"t1","status":"pending"}}}'
      printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"test-session","update":{"sessionUpdate":"tool_call_update","toolCallId":"t1","status":"in_progress"}}}'
      printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"test-session","update":{"sessionUpdate":"tool_call_update","toolCallId":"t1","content":[{"type":"content","content":{"type":"text","text":"partial output"}}]}}}'
`
				script = strings.Replace(script, `      printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"test-session","update":{"sessionUpdate":"tool_call_update"`, partial+`      printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"test-session","update":{"sessionUpdate":"tool_call_update"`, 1)
			}
			writeTestExecutable(t, fake, []byte(script))
			rec := &reportTaskResultRecorder{}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/fail") || strings.HasSuffix(r.URL.Path, "/complete") {
					if tc.name == "durable failed settlement" {
						rec.handler(t).ServeHTTP(httptest.NewRecorder(), r)
						w.WriteHeader(http.StatusUnauthorized)
					} else {
						rec.handler(t).ServeHTTP(w, r)
					}
					return
				}
				_, _ = w.Write([]byte(`{}`))
			}))
			defer srv.Close()
			d := &Daemon{client: NewClient(srv.URL), logger: logger, workspaces: make(map[string]*workspaceState), activeEnvRoots: make(map[string]int), activeStores: make(map[string]int), runtimeIndex: map[string]Runtime{"rt": {ID: "rt", Provider: tc.provider}}, cfg: Config{WorkspacesRoot: t.TempDir(), AgentTimeout: 5 * time.Second, ServerBaseURL: srv.URL, Agents: map[string]AgentEntry{tc.provider: {Path: fake}}}}
			if tc.enabled {
				d.cfg.RequireRunOutcomeAutopilotIDs = []string{"a"}
			}
			d.terminalReports = newTerminalReportStore(d.cfg)
			task := Task{ID: "run-task", WorkspaceID: "ws", RuntimeID: "rt", AutopilotID: "a", AutopilotRunID: "r", AgentID: "agent", AuthToken: "mat_test", Agent: &AgentData{ID: "agent", Name: "test"}}
			switch tc.name {
			case "issue isolation":
				task.IssueID = "issue"
			case "chat isolation":
				task.ChatSessionID = "chat"
			case "nonallowlisted isolation":
				task.AutopilotID = "different"
			}
			result, err := d.runTask(context.Background(), task, tc.provider, 0, logger)
			if err != nil {
				t.Fatal(err)
			}
			if result.Status != tc.want {
				t.Fatalf("result = %+v, want %q", result, tc.want)
			}
			if tc.provider == "hermes" {
				logged, err := os.ReadFile(envLog)
				if err != nil {
					t.Fatal(err)
				}
				if taskRequiresRunOutcome(d.cfg, task) {
					paths := strings.Split(strings.TrimSpace(string(logged)), "\n")
					wantPaths := 1
					if task.PriorSessionID != "" {
						wantPaths = 2
					}
					if len(paths) != wantPaths {
						t.Fatalf("executed paths=%q, want %d independent attempts", logged, wantPaths)
					}
					if len(paths) == 2 && paths[0] == paths[1] {
						t.Fatal("retry reused receipt")
					}
					for _, path := range paths {
						if !filepath.IsAbs(path) {
							t.Fatalf("nonabsolute injected path %q", path)
						}
						if _, err := os.Lstat(path); !os.IsNotExist(err) {
							t.Fatalf("receipt left behind: %v", err)
						}
					}
				} else if strings.TrimSpace(string(logged)) != "" {
					t.Fatal("outcome env injected into unselected task")
				}
			}
			if tc.want == "blocked" {
				if result.FailureReason != "agent_blocked" || !strings.HasPrefix(result.Comment, "run_outcome_") {
					t.Fatalf("unsanitized native rejection: %+v", result)
				}
				d.reportTaskResult(context.Background(), task.ID, result, logger)
				rec.mu.Lock()
				path := rec.path
				reason := rec.payload["failure_reason"]
				rec.mu.Unlock()
				if path != "/api/daemon/tasks/run-task/fail" || reason != "agent_blocked" {
					t.Fatalf("settlement path=%q reason=%v", path, reason)
				}
				items, err := d.terminalReports.list()
				if err != nil {
					t.Fatal(err)
				}
				if tc.name == "durable failed settlement" {
					if len(items) != 1 || items[0].report.kind != terminalTaskReportFail || items[0].report.failureReason != "agent_blocked" {
						t.Fatalf("failure not durably queued: %+v", items)
					}
				} else if len(items) != 0 {
					t.Fatalf("acknowledged failure still queued: %+v", items)
				}
			}
		})
	}
}

const runOutcomeACPFixture = `#!/bin/sh
case "$*" in *--version*) echo '0.22.5'; exit 0;; esac
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*) printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"authMethods":[],"agentCapabilities":{"mcpCapabilities":{"http":true,"sse":true}}}}\n' "$id";;
    *'"method":"session/new"'*) printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"test-session"}}\n' "$id";;
    *'"method":"session/prompt"'*)
      printf '%s\n' "${MULTICA_RUN_OUTCOME_FILE:-}" >> 'FIXTURE_ENV_LOG'
      if [ -n "${MULTICA_RUN_OUTCOME_FILE:-}" ] && [ -n 'FIXTURE_RECEIPT' ]; then
        (umask 077; printf '%s' 'FIXTURE_RECEIPT' > "$MULTICA_RUN_OUTCOME_FILE")
      fi
      printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"test-session","update":{"sessionUpdate":"tool_call","toolCallId":"t1","title":"terminal","kind":"execute","status":"in_progress","rawInput":{"command":"not parsed"}}}}'
      printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"test-session","update":{"sessionUpdate":"tool_call_update","toolCallId":"t1","status":"FIXTURE_STATUS","content":[{"type":"content","content":{"type":"text","text":"not parsed"}}]}}}'
      printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"test-session","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"done"}}}}'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$id";;
    *) if [ -n "$id" ]; then printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"; fi;;
  esac
done
`

func TestRunOutcomeNeverUpgradesNonCompletedResults(t *testing.T) {
	for _, status := range []string{"failed", "timeout", "cancelled", "aborted", "idle_watchdog", "cleanup_unconfirmed"} {
		t.Run(status, func(t *testing.T) {
			a, err := prepareRunOutcomeAttempt(t.TempDir(), map[string]string{})
			if err != nil {
				t.Fatal(err)
			}
			defer a.remove()
			if err := os.WriteFile(a.path, []byte(acceptedRunReceipt), 0600); err != nil {
				t.Fatal(err)
			}
			a.capture()
			if got := a.settle(agent.Result{Status: status, Error: "original"}); got.Status != status || got.Error != "original" {
				t.Fatalf("changed noncompletion: %+v", got)
			}
		})
	}
}

func TestRunOutcomePreparationFailureDoesNotDispatch(t *testing.T) {
	d, _ := newTranscriptRecorder(t)
	for _, root := range []string{"relative", filepath.Join(t.TempDir(), "missing")} {
		b := &runOutcomeBackend{env: map[string]string{}, result: agent.Result{Status: "completed"}}
		r, _, a, err := d.executeRunOutcomeAttempt(context.Background(), &runOutcomePolicy{tempDir: root, env: b.env}, b, "p", agent.ExecOptions{}, slog.Default(), "task", "", new(atomic.Int32))
		if err != nil || a != nil || r.Status != "run_outcome_rejected" || r.Error != "run_outcome_preparation_failed" || b.path != "" {
			t.Fatalf("unsafe dispatch: result=%+v attempt=%v err=%v path=%q", r, a, err, b.path)
		}
		if len(b.env) != 0 {
			t.Fatal("preparation failure changed backend environment")
		}
	}
}

func TestRunOutcomeUnselectedExecutionDoesNoReceiptIO(t *testing.T) {
	d, _ := newTranscriptRecorder(t)
	b := &runOutcomeBackend{env: map[string]string{}, statuses: []string{"failed"}, result: agent.Result{Status: "completed"}}
	r, _, a, err := d.executeRunOutcomeAttempt(context.Background(), nil, b, "p", agent.ExecOptions{}, slog.Default(), "task", "", new(atomic.Int32))
	if err != nil || a != nil || r.Status != "completed" || len(b.env) != 0 {
		t.Fatalf("unselected execution changed: %+v, %v", r, err)
	}
}

func TestRunOutcomeRetryUsesOnlyRetainedAttempt(t *testing.T) {
	for _, tc := range []struct{ name, firstReceipt, retryReceipt, retryStatus, retrySession, want string }{
		{"old acceptance cannot green retry", acceptedRunReceipt, "", "completed", "new", "run_outcome_rejected"},
		{"new acceptance wins", "", acceptedRunReceipt, "completed", "new", "completed"},
		{"failed retry without session retains original", acceptedRunReceipt, "", "failed", "", "failed"},
		{"failed retry with session is authoritative", acceptedRunReceipt, acceptedRunReceipt, "failed", "new", "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, _ := newTranscriptRecorder(t)
			env := map[string]string{}
			p := &runOutcomePolicy{tempDir: t.TempDir(), env: env}
			seq := new(atomic.Int32)
			firstBackend := &runOutcomeBackend{env: env, receipt: tc.firstReceipt, result: agent.Result{Status: "failed", ResumeRejected: true, SessionID: "old"}}
			first, firstTools, firstAttempt, err := d.executeRunOutcomeAttempt(context.Background(), p, firstBackend, "p", agent.ExecOptions{}, slog.Default(), "task", "", seq)
			if err != nil {
				t.Fatal(err)
			}
			defer firstAttempt.remove()
			if !shouldRetryWithFreshSession(first, "old", firstTools, "hermes") {
				t.Fatal("existing retry policy declined fixture")
			}
			retryBackend := &runOutcomeBackend{env: env, receipt: tc.retryReceipt, result: agent.Result{Status: tc.retryStatus, SessionID: tc.retrySession}}
			retry, retryTools, retryAttempt, err := d.executeRunOutcomeAttempt(context.Background(), p, retryBackend, "p", agent.ExecOptions{}, slog.Default(), "task", "", seq)
			if err != nil {
				t.Fatal(err)
			}
			defer retryAttempt.remove()
			result, _, a := reconcileRunOutcomeRetry(first, firstAttempt, first.Usage, firstTools, retry, retryAttempt, retryTools, nil)
			if got := a.settle(result); got.Status != tc.want {
				t.Fatalf("retained settlement=%+v want %q", got, tc.want)
			}
			if firstBackend.path == retryBackend.path {
				t.Fatal("fresh retry shared receipt")
			}
		})
	}
}

func TestRunOutcomeRepairCannotReplaceCapturedReceiptOrClearVeto(t *testing.T) {
	for _, tc := range []struct{ name, originalReceipt, repairStatus, toolStatus, want string }{
		{"repair acceptance is not validation", "", "completed", "completed", "run_outcome_rejected"},
		{"failed repair tool", acceptedRunReceipt, "completed", "failed", "run_outcome_rejected"},
		{"repair cleanup unconfirmed", acceptedRunReceipt, "cleanup_unconfirmed", "completed", "cleanup_unconfirmed"},
		{"repair failed", acceptedRunReceipt, "failed", "completed", "run_outcome_rejected"},
		{"clean repair retains acceptance", acceptedRunReceipt, "completed", "completed", "completed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, _ := newTranscriptRecorder(t)
			env := map[string]string{}
			a, err := prepareRunOutcomeAttempt(t.TempDir(), env)
			if err != nil {
				t.Fatal(err)
			}
			defer a.remove()
			if tc.originalReceipt != "" {
				if err := os.WriteFile(a.path, []byte(tc.originalReceipt), 0600); err != nil {
					t.Fatal(err)
				}
			}
			a.capture()
			_, wt := squashedWorktree(t)
			problem := wt.CheckDelivery()
			b := &runOutcomeRepairBackend{repairingBackend: repairingBackend{worktree: wt, problem: problem, comply: true}, evidence: runOutcomeBackend{env: env, receipt: acceptedRunReceipt, statuses: []string{tc.toolStatus}, result: agent.Result{Status: tc.repairStatus}}}
			ctx := context.WithValue(context.Background(), runOutcomeAttemptKey{}, a)
			r, _ := d.repairWorktreeDelivery(ctx, b, agent.ExecOptions{}, agent.Result{Status: "completed", Output: "original"}, 0, problem, &execenv.Environment{LocalWorktree: wt}, slog.Default(), "task", new(atomic.Int32))
			if b.runErr != nil {
				t.Fatal(b.runErr)
			}
			a.remove()
			if got := a.settle(r); got.Status != tc.want {
				t.Fatalf("repair settlement=%+v want %q", got, tc.want)
			}
		})
	}
}

type runOutcomeRepairBackend struct {
	repairingBackend
	evidence runOutcomeBackend
}

func (b *runOutcomeRepairBackend) Execute(ctx context.Context, prompt string, opts agent.ExecOptions) (*agent.Session, error) {
	if _, err := b.repairingBackend.Execute(ctx, prompt, opts); err != nil {
		return nil, err
	}
	return b.evidence.Execute(ctx, prompt, opts)
}

func TestRunOutcomeConfigDefaultsOffAndReadsExplicitIDs(t *testing.T) {
	stageFakeAgent(t)
	redirectTestHome(t, t.TempDir())
	t.Setenv("SHELL", filepath.Join(t.TempDir(), "missing-shell"))
	for _, raw := range []string{"", " a, b , , a"} {
		t.Setenv("MULTICA_REQUIRE_RUN_OUTCOME_AUTOPILOT_IDS", raw)
		cfg, err := LoadConfig(Overrides{ServerURL: "http://localhost:0", WorkspacesRoot: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		task := Task{AutopilotID: "a", AutopilotRunID: "r"}
		if got := taskRequiresRunOutcome(cfg, task); got != (raw != "") {
			t.Fatalf("config %q selected=%v", raw, got)
		}
		task.AutopilotID = "other"
		if taskRequiresRunOutcome(cfg, task) {
			t.Fatal("allowlist broadened selection")
		}
	}
}
