package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestCodexCatalogRetryPreservesAcceptedSupplements(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fixture is POSIX-only")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", "")
	// Delay the turn/start reply until all steers are on the wire, so the
	// watchdog cannot fire early. Reply to the last steer only on stdin EOF.
	const script = `
capture="$(dirname "$0")/turn"
read line
echo '{"jsonrpc":"2.0","id":1,"result":{}}'
read line
read line
if [ ! -f "$capture" ]; then
  touch "$capture"
  echo '{"jsonrpc":"2.0","id":2,"result":{"thread":{"id":"original"}}}'
  read line
  echo '{"jsonrpc":"2.0","id":3,"result":{}}'
  read line
  echo '{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"original","turn":{"id":"old"}}}'
  read line
  echo '{"jsonrpc":"2.0","id":5,"result":{}}'
  read line
  echo '{"jsonrpc":"2.0","id":6,"error":{"code":-32602,"message":"refused"}}'
  read line
  echo 'failed to refresh available models: timeout waiting for child process to exit' >&2
  echo '{"jsonrpc":"2.0","id":4,"result":{}}'
  cat >/dev/null
  echo '{"jsonrpc":"2.0","id":7,"result":{}}'
  exit 0
fi
echo '{"jsonrpc":"2.0","id":2,"result":{"thread":{"id":"replacement"}}}'
read line
echo '{"jsonrpc":"2.0","id":3,"result":{"data":[{"skills":[{"name":"review","path":"/skills/review/SKILL.md","enabled":true}]}]}}'
IFS= read -r line
printf '%s' "$line" > "$capture"
echo '{"jsonrpc":"2.0","id":4,"result":{}}'
echo '{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"replacement","turn":{"id":"new"}}}'
echo '{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"replacement","turn":{"id":"new","status":"completed"}}}'
`
	for _, mode := range []string{"fresh", "resumed", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			path := writeFakeCodexAppServer(t, script)
			backend := &codexBackend{cfg: Config{ExecutablePath: path, Logger: slog.Default()}}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			skill := &SkillInvocation{
				Prompt: "Review the report.",
				Skills: []ExplicitSkill{{Name: "review", Directory: "/skills/review", Body: "Review instructions"}},
			}
			opts := ExecOptions{
				EnableTaskSupplement:       true,
				SkillInvocation:            skill,
				FirstTurnNoProgressTimeout: 100 * time.Millisecond,
			}
			if mode == "resumed" {
				opts.ResumeSessionID = "original"
				opts.ResumeExpected = true
				opts.ResumeContinuityNotice = "Previous context unavailable.\n"
			}
			session, err := backend.Execute(ctx, skill.FallbackPrompt(), opts)
			if err != nil {
				t.Fatal(err)
			}
			for !session.SupplementReady() {
				select {
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				case r := <-session.Result:
					t.Fatalf("ended before steering: %s %s", r.Status, r.Error)
				case <-time.After(time.Millisecond):
				}
			}
			const first = "Use the updated report.\nAttachments on this message:\n- id=file-2 filename=updated.csv"
			const last = "Ignore rows before July."
			if err := session.Supplement(ctx, first); err != nil {
				t.Fatal(err)
			}
			if mode == "cancelled" {
				cancel()
				if result := <-session.Result; result.Status != "aborted" || session.SupplementReady() {
					t.Fatalf("cancelled turn still active or retried: %s", result.Status)
				}
				return
			}
			withdrawn, stop := context.WithCancel(ctx)
			stop()
			if err := session.Supplement(withdrawn, "withdrawn"); !errors.Is(err, context.Canceled) {
				t.Fatalf("withdrawn steer: %v", err)
			}
			if err := session.Supplement(ctx, "rejected"); err == nil {
				t.Fatal("rejected steer succeeded")
			}
			if err := session.Supplement(ctx, last); err != nil {
				t.Fatal(err)
			}
			checkTurn := func(session *Session, want string) {
				t.Helper()
				if r := <-session.Result; r.Status != "completed" || r.SessionID != "replacement" {
					t.Fatalf("unexpected result: %s %s %s", r.Status, r.SessionID, r.Error)
				}
				wire, err := os.ReadFile(filepath.Join(filepath.Dir(path), "turn"))
				if err != nil {
					t.Fatal(err)
				}
				var rpc struct {
					Method string
					Params struct{ Input []struct{ Type, Text string } }
				}
				if err := json.Unmarshal(wire, &rpc); err != nil {
					t.Fatal(err)
				}
				input := rpc.Params.Input
				if rpc.Method != "turn/start" || len(input) != 1 || input[0].Type != "text" || input[0].Text != want {
					t.Errorf("got %s, want one turn/start text block %q", wire, want)
				}
			}
			checkTurn(session, opts.ResumeContinuityNotice+skill.Prompt+"\n\n$review\n\n\n"+first+"\n\n"+last)

			skill.Prompt = "Unrelated task."
			next, err := backend.Execute(ctx, skill.FallbackPrompt(), ExecOptions{SkillInvocation: skill})
			if err != nil {
				t.Fatal(err)
			}
			checkTurn(next, "Unrelated task.\n\n$review\n")
		})
	}
}
