package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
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

// A steer claimed after the stalled attempt closed but before the replacement
// turn starts must stay retryable: the task is still running. Retrying it on
// the replacement turn delivers it once, outside the replayed input.
func TestCodexCatalogRetrySteerBetweenAttemptsStaysRetryable(t *testing.T) {
	// Not t.Parallel(): this test mutates codexGracefulShutdownTimeoutNanos.
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fixture is POSIX-only")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", "")
	codexGracefulShutdownTimeoutNanos.Store(int64(100 * time.Millisecond))
	t.Cleanup(func() { codexGracefulShutdownTimeoutNanos.Store(0) })
	// The replacement holds its turn/start reply until the test creates "go",
	// so the first steer deterministically lands between the two turns.
	const script = `
dir="$(dirname "$0")"
read line
echo '{"jsonrpc":"2.0","id":1,"result":{}}'
read line
read line
if [ ! -f "$dir/started" ]; then
  touch "$dir/started"
  echo '{"jsonrpc":"2.0","id":2,"result":{"thread":{"id":"original"}}}'
  read line
  echo '{"jsonrpc":"2.0","id":3,"result":{}}'
  echo '{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"original","turn":{"id":"old"}}}'
  echo 'failed to refresh available models: timeout waiting for child process to exit' >&2
  cat >/dev/null
  exit 0
fi
echo '{"jsonrpc":"2.0","id":2,"result":{"thread":{"id":"replacement"}}}'
IFS= read -r line
printf '%s\n' "$line" > "$dir/turn"
while [ ! -f "$dir/go" ]; do sleep 0.01; done
echo '{"jsonrpc":"2.0","id":3,"result":{}}'
echo '{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"replacement","turn":{"id":"new"}}}'
echo '{"jsonrpc":"2.0","method":"item/completed","params":{"threadId":"replacement","item":{"type":"agentMessage","id":"m","text":"working"}}}'
IFS= read -r line
printf '%s\n' "$line" >> "$dir/steers"
echo '{"jsonrpc":"2.0","id":4,"result":{}}'
echo '{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"replacement","turn":{"id":"new","status":"completed"}}}'
`
	path := writeFakeCodexAppServer(t, script)
	dir := filepath.Dir(path)
	backend := &codexBackend{cfg: Config{ExecutablePath: path, Logger: slog.Default()}}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	session, err := backend.Execute(ctx, "Original task.", ExecOptions{
		Timeout:                    10 * time.Second,
		EnableTaskSupplement:       true,
		FirstTurnNoProgressTimeout: 100 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for range session.Messages {
		}
	}()
	waitReady := func(want bool) {
		t.Helper()
		for session.SupplementReady() != want {
			select {
			case <-ctx.Done():
				t.Fatalf("SupplementReady never became %v: %v", want, ctx.Err())
			case <-time.After(time.Millisecond):
			}
		}
	}
	waitReady(true)
	waitReady(false)

	const steer = "Use the updated report."
	err = session.Supplement(ctx, steer)
	if !errors.Is(err, errCodexTurnNotStarted) {
		t.Fatalf("steer between attempts: got %v, want %v", err, errCodexTurnNotStarted)
	}
	if err := os.WriteFile(filepath.Join(dir, "go"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	waitReady(true)
	if err := session.Supplement(ctx, steer); err != nil {
		t.Fatalf("retried steer: %v", err)
	}
	if r := <-session.Result; r.Status != "completed" || r.SessionID != "replacement" {
		t.Fatalf("unexpected result: %s %s %s", r.Status, r.SessionID, r.Error)
	}
	turn, err := os.ReadFile(filepath.Join(dir, "turn"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(turn), steer) {
		t.Fatalf("failed steer was replayed into the replacement turn: %s", turn)
	}
	steers, err := os.ReadFile(filepath.Join(dir, "steers"))
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(strings.TrimSpace(string(steers)), "\n"); len(lines) != 1 ||
		!strings.Contains(lines[0], `"turn/steer"`) || !strings.Contains(lines[0], steer) {
		t.Fatalf("want one turn/steer carrying the message, got %q", steers)
	}
}

// A resumed run may send a shortened prompt. The replacement thread needs the
// full fallback prompt and the guidance the first thread accepted.
func TestCodexCatalogRetryAddsSupplementsToFreshFallbackPrompt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fixture is POSIX-only")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", "")
	const script = `
dir="$(dirname "$0")"
read line
echo '{"jsonrpc":"2.0","id":1,"result":{}}'
read line
read line
if [ ! -f "$dir/started" ]; then
  touch "$dir/started"
  echo '{"jsonrpc":"2.0","id":2,"result":{"thread":{"id":"original"}}}'
  read line
  echo '{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"original","turn":{"id":"old"}}}'
  read line
  echo '{"jsonrpc":"2.0","id":4,"result":{}}'
  echo 'failed to refresh available models: timeout waiting for child process to exit' >&2
  echo '{"jsonrpc":"2.0","id":3,"result":{}}'
  cat >/dev/null
  exit 0
fi
echo '{"jsonrpc":"2.0","id":2,"result":{"thread":{"id":"replacement"}}}'
IFS= read -r line
printf '%s' "$line" > "$dir/turn"
echo '{"jsonrpc":"2.0","id":3,"result":{}}'
echo '{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"replacement","turn":{"id":"new"}}}'
echo '{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"replacement","turn":{"id":"new","status":"completed"}}}'
`
	path := writeFakeCodexAppServer(t, script)
	backend := &codexBackend{cfg: Config{ExecutablePath: path, Logger: slog.Default()}}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	session, err := backend.Execute(ctx, "Short prompt.", ExecOptions{
		EnableTaskSupplement:       true,
		FirstTurnNoProgressTimeout: 100 * time.Millisecond,
		ResumeSessionID:            "original",
		ResumeExpected:             true,
		ResumeContinuityNotice:     "Previous context unavailable.\n",
		FreshFallbackPrompt:        func() (string, *SkillInvocation) { return "Full prompt.", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	for !session.SupplementReady() {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Millisecond):
		}
	}
	if err := session.Supplement(ctx, "Use the updated report."); err != nil {
		t.Fatal(err)
	}
	if r := <-session.Result; r.Status != "completed" || r.SessionID != "replacement" {
		t.Fatalf("unexpected result: %s %s %s", r.Status, r.SessionID, r.Error)
	}
	turn, err := os.ReadFile(filepath.Join(filepath.Dir(path), "turn"))
	if err != nil {
		t.Fatal(err)
	}
	const want = `"text":"Previous context unavailable.\nFull prompt.\n\nUse the updated report."`
	if !strings.Contains(string(turn), want) {
		t.Fatalf("replacement turn got %s, want %s", turn, want)
	}
}
