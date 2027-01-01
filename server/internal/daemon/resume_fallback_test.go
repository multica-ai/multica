package daemon

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

// A local rollout passes preflight. Only the running app-server can tell us
// whether the old thread still exists.
func TestRunTaskCodexLiveResumeFallback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	capture := filepath.Join(t.TempDir(), "turn.json")
	t.Setenv("CODEX_TEST_CAPTURE", capture)
	fake := filepath.Join(t.TempDir(), "codex-fixture")
	writeTestExecutable(t, fake, []byte(`#!/bin/sh
case "$*" in *--version*) echo '0.144.6'; exit 0;; esac
thread=prior
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"thread/resume"'*)
      if [ "$CODEX_TEST_MODE" != warm ]; then
        printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32000,"message":"thread not found"}}\n' "$id"
        thread=fresh
        continue
      fi;;
    *'"method":"thread/start"'*) ;;
    *'"method":"skills/list"'*)
      if [ "$CODEX_TEST_MODE" = native ]; then
        printf '{"jsonrpc":"2.0","id":%s,"result":{"data":[{"skills":[{"name":"review-code","enabled":true,"path":"%s/skills/review-code/SKILL.md"}]}]}}\n' "$id" "$CODEX_HOME"
      else
        printf '{"jsonrpc":"2.0","id":%s,"result":{"data":[]}}\n' "$id"
      fi
      continue;;
    *'"method":"turn/start"'*)
      printf '%s' "$line" > "$CODEX_TEST_CAPTURE"
      printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"
      printf '{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"%s","turn":{"id":"turn"}}}\n' "$thread"
      printf '{"jsonrpc":"2.0","method":"item/completed","params":{"threadId":"%s","item":{"type":"agentMessage","id":"msg","text":"done"}}}\n' "$thread"
      printf '{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"%s","turn":{"id":"turn","status":"completed"}}}\n' "$thread"
      exit 0;;
    *)
      [ -z "$id" ] || printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"
      continue;;
  esac
  mkdir -p "$CODEX_HOME/sessions"
  echo '{}' > "$CODEX_HOME/sessions/rollout-test-$thread.jsonl"
  printf '{"jsonrpc":"2.0","id":%s,"result":{"thread":{"id":"%s"}}}\n' "$id" "$thread"
done
`))
	var mu sync.Mutex
	var last ContextReceipt
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/context-receipt") {
			var req struct{ Receipt ContextReceipt }
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			mu.Lock()
			last = req.Receipt
			mu.Unlock()
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := &Daemon{
		client: NewClient(srv.URL), logger: logger,
		workspaces: make(map[string]*workspaceState), activeEnvRoots: make(map[string]int), activeStores: make(map[string]int),
		runtimeIndex: map[string]Runtime{"test-rt": {ID: "test-rt", Provider: "codex"}},
		cfg: Config{
			WorkspacesRoot: t.TempDir(), AgentTimeout: 10 * time.Second, ServerBaseURL: srv.URL,
			Agents: map[string]AgentEntry{"codex": {Path: fake}},
		},
	}
	resume := "[/review](slash://skill/one) original objective"
	task := chatSkillTask(resume + "\n\ndelivered guidance")
	task.ID, task.WorkspaceID, task.RuntimeID = "first-task", "test-ws", "test-rt"
	task.AgentID, task.Agent.ID, task.Agent.Name, task.AuthToken = "test-agent", "test-agent", "test", "mat_test"
	task.InitiatorName = "Alex Chen"
	first, err := d.runTask(t.Context(), task, "codex", 0, logger)
	if err != nil || first.Status != "completed" || first.SessionID != "prior" {
		t.Fatalf("first run=%+v, err=%v", first, err)
	}
	task.PriorWorkDir, task.PriorSessionID, task.ChatResumeMessage = first.WorkDir, first.SessionID, &resume
	for _, mode := range []string{"warm", "inline", "native"} {
		t.Setenv("CODEX_TEST_MODE", mode)
		task.ID = mode + "-task"
		reject := mode != "warm"
		wantSession, want := "prior", 0
		if reject {
			wantSession, want = "fresh", 1
		}
		run, err := d.runTask(t.Context(), task, "codex", 0, logger)
		if err != nil || run.Status != "completed" || run.SessionID != wantSession {
			t.Fatalf("run=%+v, err=%v", run, err)
		}
		wire, err := os.ReadFile(capture)
		if err != nil {
			t.Fatal(err)
		}
		var frame struct {
			Params struct{ Input []struct{ Text string } }
		}
		if err := json.Unmarshal(wire, &frame); err != nil || len(frame.Params.Input) != 1 {
			t.Fatalf("turn/start=%s, err=%v", wire, err)
		}
		got := frame.Params.Input[0].Text
		mu.Lock()
		receipt := last
		mu.Unlock()
		if strings.Count(got, "delivered guidance") != want || strings.Count(got, execenv.SessionContinuityNoticeChatTranscript) != want || strings.Count(got, "original objective") != 1 {
			t.Errorf("%s input lost or duplicated context: %s", mode, got)
		}
		// The resumed session already holds this baseline; a fresh one does not.
		if strings.Count(got, "## On Behalf Of") != want || strings.Contains(got, "no longer active for this turn") {
			t.Errorf("%s input has the wrong context baseline: %s", mode, got)
		}
		skill, unexpected := "FIRST BODY", "$review-code"
		if mode == "native" {
			skill, unexpected = unexpected, skill
		}
		if strings.Count(got, skill) != 1 || strings.Contains(got, unexpected) {
			t.Errorf("%s expected only %q: %s", mode, skill, got)
		}
		// Receipts record the daemon's rendering, which always injects skills inline.
		if receipt.ResumedSession == reject || receipt.FreshRetry != reject || (mode != "native" && receipt.PromptBytes != len(got)) {
			t.Errorf("%s receipt resumed=%v fresh=%v bytes=%d, input bytes=%d", mode, receipt.ResumedSession, receipt.FreshRetry, receipt.PromptBytes, len(got))
		}
	}
}
