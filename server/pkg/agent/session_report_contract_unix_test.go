//go:build unix

package agent

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	contractNewSession = "07a6d8f2-8523-46fc-8fc9-87e630cbe295"
	contractOldSession = "17a6d8f2-8523-46fc-8fc9-87e630cbe295"
)

// contractRPCScript fakes every JSON-RPC runtime: ACP, Codex app-server, Muse
// and ZCode. It opens FAKE_SESSION and never finishes the turn.
const contractRPCScript = `#!/bin/sh
if [ "$1" = "--version" ]; then echo "9.9.9"; exit 0; fi
crash() { if [ "$FAKE_MODE" = crash ]; then exit 1; fi; }
reply() { printf '{"jsonrpc":"2.0","id":%s,"result":%s}\n' "$id" "$1"; }
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -nE 's/.*"id":("[^"]*"|[0-9]+).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      reply '{"protocolVersion":1,"authMethods":[{"id":"xai.api_key","name":"API key"}],"agentCapabilities":{"loadSession":true,"sessionCapabilities":{"resume":{}}},"agentInfo":{"name":"fake","version":"9.9.9"},"serverInfo":{"name":"fake","version":"9.9.9"},"schema":{"version":1}}'
      ;;
    *'"method":"session/new"'*|*'"method":"session/load"'*|*'"method":"session/resume"'*|*'"method":"session/start"'*|*'"method":"session/create"'*|*'"method":"thread/start"'*|*'"method":"thread/resume"'*)
      if [ "$FAKE_MODE" = setup-failure ]; then exit 1; fi
      reply '{"sessionId":"'"$FAKE_SESSION"'","session":{"sessionId":"'"$FAKE_SESSION"'"},"thread":{"id":"'"$FAKE_SESSION"'"}}'
      ;;
    *'"method":"session/set_model"'*|*'"method":"session/set_config_option"'*)
      if [ "$FAKE_MODE" = rejected-model ]; then
        printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"model not available"}}\n' "$id"
      else
        reply '{}'
      fi
      ;;
    *'"method":"session/prompt"'*)
      crash
      ;;
    *'"method":"turn/start"'*)
      reply '{"startedNewTurn":true,"disposition":"started","turn":{"id":"turn-1"}}'
      printf '{"jsonrpc":"2.0","method":"turn/started","params":{"sessionId":"%s","turnId":"turn-1","threadId":"%s","turn":{"id":"turn-1"}}}\n' "$FAKE_SESSION" "$FAKE_SESSION"
      # Codex holds the ID back until the turn shows real activity.
      printf '{"jsonrpc":"2.0","method":"item/started","params":{"sessionId":"%s","threadId":"%s","turnId":"turn-1","item":{"type":"commandExecution","id":"cmd-1","command":"sleep 60"}}}\n' "$FAKE_SESSION" "$FAKE_SESSION"
      crash
      ;;
    *'"method":"session/send"'*)
      reply '{"accepted":true}'
      crash
      ;;
    *'"method":"turn/interrupt"'*)
      reply '{}'
      printf '{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"%s","turn":{"id":"turn-1","status":"interrupted"}}}\n' "$FAKE_SESSION"
      ;;
    *)
      if [ -n "$id" ]; then reply '{}'; fi
      ;;
  esac
done
`

// contractStreamScript fakes a CLI that streams JSON lines: opening is what it
// prints once the turn is in flight.
func contractStreamScript(opening string) string {
	return "#!/bin/sh\n" +
		`if [ "$1" = "--version" ]; then echo "9999.9.9"; exit 0; fi` + "\n" +
		`if [ "$FAKE_MODE" = setup-failure ]; then echo "startup failed" >&2; exit 1; fi` + "\n" +
		opening + "\n" +
		`if [ "$FAKE_MODE" = crash ]; then exit 1; fi` + "\nexec sleep 60\n"
}

func contractStreamLine(line string) string {
	return contractStreamScript(`printf '` + line + `\n' "$FAKE_SESSION"`)
}

// contractDSHScript fakes the DSH backend, which writes its execute request to
// stdin immediately after starting the process without waiting for ready. Both
// the setup-failure and normal paths drain that line before exiting so the
// backend does not hit a broken pipe.
const contractDSHScript = `#!/bin/sh
if [ "$1" = "--version" ]; then echo "9999.9.9"; exit 0; fi
if [ "$FAKE_MODE" = setup-failure ]; then
  IFS= read -r command
  echo "startup failed" >&2
  exit 1
fi
printf '{"v":1,"type":"ready","runtime":"dsh","plugin_version":"test","capabilities":{}}\n'
IFS= read -r command
printf '{"v":1,"type":"session","request_id":"task-1","session_id":"%s"}\n' "$FAKE_SESSION"
if [ "$FAKE_MODE" = crash ]; then exit 1; fi
exec sleep 60
`

type sessionReportContract struct {
	// provider defaults to the case name.
	provider string
	script   string
	cfg      Config
	// model is one the runtime rejects after it has opened the session. Empty
	// for runtimes that have no such setup step.
	model string
	// resumeKeepsID marks runtimes that cannot answer a resume with a different
	// session.
	resumeKeepsID bool
	// daemonNamesSession marks runtimes that are told which session ID to use,
	// so a fresh run's ID is only known from the run itself.
	daemonNamesSession bool
	// serial runs the cases one at a time.
	serial bool
	// resumeID builds the ID to resume when it is not an opaque string.
	resumeID func(t *testing.T) string
}

func contractSessionFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, []byte("{\"type\":\"session\",\"id\":\"old\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func sessionReportContracts() map[string]sessionReportContract {
	acp := sessionReportContract{script: contractRPCScript}
	acpModel := sessionReportContract{script: contractRPCScript, model: "bogus-model"}
	systemInit := sessionReportContract{script: contractStreamLine(`{"type":"system","subtype":"init","session_id":"%s"}`)}
	stepStart := sessionReportContract{script: contractStreamLine(`{"type":"step_start","sessionID":"%s","part":{"type":"step-start"}}`)}
	return map[string]sessionReportContract{
		"claude":     systemInit,
		"codebuddy":  systemInit,
		"qwen":       systemInit,
		"droid":      systemInit,
		"amp":        {script: systemInit.script, cfg: Config{Env: map[string]string{"AMP_API_KEY": "test-only-key"}}},
		"cursor":     systemInit,
		"codearts":   stepStart,
		"deveco":     stepStart,
		"opencode":   stepStart,
		"codex":      acp,
		"muse":       acp,
		"zcode":      acp,
		"qwenpaw":    acp,
		"devin":      acpModel,
		"dim":        acpModel,
		"grok":       {script: contractRPCScript, model: "bogus-model", cfg: Config{Env: map[string]string{"XAI_API_KEY": "test-only-key"}}},
		"hermes":     acpModel,
		"kimi":       acpModel,
		"kiro":       acpModel,
		"qoder":      acpModel,
		"qoderclicn": acpModel,
		"reasonix":   acpModel,
		"traecli":    acpModel,
		"zeroclaw":   acp,
		"mcode":      {script: contractRPCScript, model: "m:minimax:bogus:v:none"},
		"opencode over acp": {
			provider: "opencode",
			script:   contractRPCScript,
			cfg:      Config{BuiltinRuntime: true, CLIVersion: "1.17.7"},
		},
		"antigravity": {script: contractStreamLine(`{"event":"init","conversation_id":"%s","init":{}}`)},
		"dsh": {
			script: contractDSHScript,
			cfg:    Config{TaskID: "task-1"},
		},
		"copilot": {
			script: contractStreamScript(`case "$*" in
  *--resume*) echo '{"type":"session.resume","data":{}}' ;;
  *) printf '{"type":"session.start","data":{"sessionId":"%s"}}\n' "$FAKE_SESSION" ;;
esac
echo '{"type":"assistant.turn_start","data":{"turnId":"0"}}'`),
			resumeKeepsID: true,
		},
		"pi": {
			script:             contractStreamScript(`echo '{"type":"agent_start"}'`),
			resumeKeepsID:      true,
			daemonNamesSession: true,
			// Pi names a fresh transcript after the current time, so runs that
			// start together can pick the same file.
			serial:   true,
			resumeID: contractSessionFile,
		},
		"omp": {
			script: contractStreamScript(`dir=""
while [ "$#" -gt 0 ]; do
  if [ "$1" = "--session-dir" ]; then dir="$2"; fi
  shift
done
if [ -n "$dir" ]; then echo '{"type":"session","id":"new"}' > "$dir/new.jsonl"; fi
echo '{"type":"agent_start"}'
echo '{"type":"turn_start"}'`),
			resumeKeepsID:      true,
			daemonNamesSession: true,
			resumeID:           contractSessionFile,
		},
	}
}

// sessionReportExempt lists backends that deliberately break the contract.
var sessionReportExempt = map[string]string{
	"openclaw": "it prints nothing until its turn ends, so nothing shows mid-run that the session holds any work, and it answers an unknown ID with an empty session instead of an error",
	"museapp":  "a restarted daemon blocks automatic retries until the remote worker is confirmed gone, so an early ID would not help one resume",
}

// TestSessionReportContract is the contract every resumable backend owes the
// daemon: name the session on a MessageStatus while the turn is still running.
// The daemon pins that ID on the task (PinTaskSession), and it is the only
// resume pointer left when the daemon dies before the Result.
//
// A run whose setup fails must name none. The pin outlives the failure, so the
// next run would resume a session that never held the conversation.
func TestSessionReportContract(t *testing.T) {
	// Pi keeps its transcripts under the daemon's home directory.
	t.Setenv("HOME", t.TempDir())
	contracts := sessionReportContracts()

	var providers []string
	for provider := range launchHeaders {
		providers = append(providers, provider)
	}
	for _, builtin := range BuiltinRuntimes {
		providers = append(providers, builtin.ID)
	}
	for _, provider := range providers {
		_, covered := contracts[provider]
		_, exempt := sessionReportExempt[provider]
		if covered == exempt {
			t.Errorf("%s: covered=%v exempt=%v; add the backend to sessionReportContracts, or to sessionReportExempt with a reason", provider, covered, exempt)
		}
	}

	for name, contract := range contracts {
		if contract.provider == "" {
			contract.provider = name
		}
		t.Run(name, func(t *testing.T) {
			if !contract.serial {
				t.Parallel()
			}
			run := func(name string, check func(t *testing.T)) {
				t.Run(name, func(t *testing.T) {
					if !contract.serial {
						t.Parallel()
					}
					check(t)
				})
			}
			for mode, ending := range map[string]string{"crash": "interrupted", "hang": "cancelled"} {
				run("fresh run "+ending, func(t *testing.T) {
					contract.expectReport(t, mode, "", contractNewSession)
				})
				run("resumed run "+ending, func(t *testing.T) {
					old := contract.oldSession(t)
					contract.expectReport(t, mode, old, old)
				})
			}
			if !contract.resumeKeepsID {
				run("resume switches session", func(t *testing.T) {
					contract.expectReport(t, "hang", contractOldSession, contractNewSession)
				})
			}
			run("setup failure", func(t *testing.T) {
				contract.expectNoReport(t, "setup-failure", "")
			})
			if contract.model != "" {
				run("rejected model", func(t *testing.T) {
					contract.expectNoReport(t, "rejected-model", contract.model)
				})
			}
		})
	}
}

func (c sessionReportContract) oldSession(t *testing.T) string {
	if c.resumeID != nil {
		return c.resumeID(t)
	}
	return contractOldSession
}

func (c sessionReportContract) start(t *testing.T, mode, session, resume, model string) (*Session, context.CancelFunc) {
	t.Helper()
	dir := t.TempDir()
	fake := filepath.Join(dir, c.provider)
	writeTestExecutable(t, fake, []byte(c.script))

	cfg := c.cfg
	cfg.ExecutablePath = fake
	cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	env := map[string]string{"HOME": dir, "FAKE_MODE": mode, "FAKE_SESSION": session}
	for key, value := range c.cfg.Env {
		env[key] = value
	}
	cfg.Env = env

	backend, err := ResolveBackend(c.provider, cfg)
	if err != nil {
		t.Fatalf("new %s backend: %v", c.provider, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	run, err := backend.Execute(ctx, "long task", ExecOptions{
		Cwd:             dir,
		ResumeSessionID: resume,
		Model:           model,
		Timeout:         30 * time.Second,
	})
	if err != nil {
		cancel()
		t.Fatalf("execute: %v", err)
	}
	return run, cancel
}

// expectReport runs a turn that never finishes. In "hang" mode the run only
// ends because this test cancels it after seeing the ID, so the report cannot
// have come from the end of the run.
func (c sessionReportContract) expectReport(t *testing.T, mode, resume, want string) {
	t.Helper()
	run, cancel := c.start(t, mode, want, resume, "")
	defer cancel()

	var reported []string
	for msg := range run.Messages {
		if msg.Type == MessageStatus && msg.SessionID != "" {
			reported = append(reported, msg.SessionID)
			if mode == "hang" {
				cancel()
			}
		}
	}
	result := <-run.Result

	if c.daemonNamesSession && resume == "" {
		if result.SessionID == "" {
			t.Fatalf("result names no session: %+v", result)
		}
		want = result.SessionID
	}
	// The daemon pins the first ID it sees and ignores later ones.
	if reported = slices.Compact(reported); len(reported) != 1 || reported[0] != want {
		t.Fatalf("reported sessions = %v, want [%s]; status=%q error=%q", reported, want, result.Status, result.Error)
	}
	if result.SessionID != want {
		t.Errorf("result session = %q, want %q", result.SessionID, want)
	}
	if result.Status == "completed" {
		t.Errorf("status = completed for a turn that never finished")
	}
}

func (c sessionReportContract) expectNoReport(t *testing.T, mode, model string) {
	t.Helper()
	run, cancel := c.start(t, mode, contractNewSession, "", model)
	defer cancel()
	for msg := range run.Messages {
		if msg.Type == MessageStatus && msg.SessionID != "" {
			t.Errorf("reported session %q although setup failed", msg.SessionID)
		}
	}
	if result := <-run.Result; result.Status != "failed" || strings.TrimSpace(result.Error) == "" {
		t.Errorf("result = %+v, want a failure with an error", result)
	}
}
