package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// The fake `cmdc` is this test binary re-executed with a -test.run prefix, so
// the argv/stdin/exit-code assertions below can run the real Execute path
// without ever resolving a real CLI from PATH. The positional sentinel after
// -test.run is what makes that possible: the testing package's flag parser
// stops at the first non-flag argument, so cmdc's own `-p --output-format json`
// argv never has to be a valid `go test` flag.
const (
	commandCodeFakeEnv        = "MULTICA_TEST_COMMANDCODE_FAKE"
	commandCodeFakeSentinel   = "commandcode-fake-cmdc"
	commandCodeFakeArgsFile   = "MULTICA_TEST_COMMANDCODE_ARGS_FILE"
	commandCodeFakeStdinFile  = "MULTICA_TEST_COMMANDCODE_STDIN_FILE"
	commandCodeFakeStreamFile = "MULTICA_TEST_COMMANDCODE_STREAM_FILE"
	commandCodeFakeExitCode   = "MULTICA_TEST_COMMANDCODE_EXIT_CODE"
)

// commandCodePromptSentinel is a prompt no argv should ever contain. Prompt
// delivery moved off argv because a Multica prompt routinely clears the Windows
// command-line limit, so "the prompt is not in argv" is asserted by looking for
// this exact token rather than by trusting the call signature.
const commandCodePromptSentinel = "PROMPT-SENTINEL-4f1d-must-travel-on-stdin"

// commandCodeHappyStream is the wire shape a successful headless run produces:
// an `event` stream, then exactly one terminal `result` line carrying the
// subtype, the session id and the token counters.
const commandCodeHappyStream = `{"type":"event","event":{"type":"session_start","sessionId":"sess_cmd_happy","status":"running"}}
{"type":"event","event":{"type":"text","sessionId":"sess_cmd_happy","text":"Checking the workdir."}}
{"type":"event","event":{"type":"tool_call","sessionId":"sess_cmd_happy","tool":"bash","callId":"call_1","input":{"command":"ls"}}}
{"type":"event","event":{"type":"tool_result","sessionId":"sess_cmd_happy","tool":"bash","callId":"call_1","output":"main.go\n"}}
{"type":"event","event":{"type":"text_delta","sessionId":"sess_cmd_happy","delta":"Done."}}
{"type":"result","subtype":"success","sessionId":"sess_cmd_happy","stopReason":"end_turn","finalText":"Done.","usage":{"inputTokens":120,"outputTokens":8,"cacheReadInputTokens":20}}
`

var commandCodeHappyLines = strings.Split(strings.TrimSpace(commandCodeHappyStream), "\n")

func quietAgentLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// TestCommandCodeHelperProcess is not a test: it is the scripted fake CLI the
// Execute-level cases below spawn.
func TestCommandCodeHelperProcess(t *testing.T) {
	if os.Getenv(commandCodeFakeEnv) != "1" {
		return
	}
	prompt, _ := io.ReadAll(os.Stdin)
	if path := os.Getenv(commandCodeFakeArgsFile); path != "" {
		_ = os.WriteFile(path, []byte(strings.Join(os.Args[1:], "\n")), 0o600)
	}
	if path := os.Getenv(commandCodeFakeStdinFile); path != "" {
		_ = os.WriteFile(path, prompt, 0o600)
	}
	if path := os.Getenv(commandCodeFakeStreamFile); path != "" {
		stream, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		_, _ = os.Stdout.Write(stream)
	}
	if code, err := strconv.Atoi(os.Getenv(commandCodeFakeExitCode)); err == nil && code != 0 {
		os.Exit(code)
	}
	os.Exit(0)
}

// newFakeCommandCodeBackend points a commandcode backend at the fake CLI above.
func newFakeCommandCodeBackend(t *testing.T, env map[string]string) Backend {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("locate test executable: %v", err)
	}
	if env == nil {
		env = map[string]string{}
	}
	env[commandCodeFakeEnv] = "1"
	backend, err := New("commandcode", Config{
		ExecutablePath: self,
		LaunchPrefix:   []string{"-test.run=^TestCommandCodeHelperProcess$", commandCodeFakeSentinel},
		Env:            env,
		Logger:         quietAgentLogger(),
	})
	if err != nil {
		t.Fatalf("new commandcode backend: %v", err)
	}
	return backend
}

func commandCodeArgv(extra ...string) []string {
	return append([]string{"-p", "--output-format", "json", "--yolo"}, extra...)
}

// ── argv ──

// TestBuildCommandCodeArgs pins the argv contract: the transport flags are
// exact, the per-task selections appear only when chosen, and the prompt is
// never one of them.
func TestBuildCommandCodeArgs(t *testing.T) {
	t.Parallel()

	logger := quietAgentLogger()
	tests := []struct {
		name string
		opts ExecOptions
		want []string
	}{
		{
			name: "transport only",
			opts: ExecOptions{},
			want: commandCodeArgv(),
		},
		{
			name: "model",
			opts: ExecOptions{Model: "commandcode/deepseek/deepseek-v4"},
			want: commandCodeArgv("--model", "commandcode/deepseek/deepseek-v4"),
		},
		{
			name: "effort",
			opts: ExecOptions{ThinkingLevel: "high"},
			want: commandCodeArgv("--effort", "high"),
		},
		{
			name: "resume",
			opts: ExecOptions{ResumeSessionID: "sess_prior"},
			want: commandCodeArgv("--resume", "sess_prior"),
		},
		{
			name: "model effort and resume keep their documented order",
			opts: ExecOptions{
				Model:           "commandcode/deepseek/deepseek-v4",
				ThinkingLevel:   "max",
				ResumeSessionID: "sess_prior",
			},
			want: commandCodeArgv(
				"--model", "commandcode/deepseek/deepseek-v4",
				"--effort", "max",
				"--resume", "sess_prior",
			),
		},
		{
			name: "unmanaged custom args pass through",
			opts: ExecOptions{CustomArgs: []string{"--keep-me", "value"}},
			want: commandCodeArgv("--keep-me", "value"),
		},
		{
			name: "extra args precede custom args",
			opts: ExecOptions{
				ExtraArgs:  []string{"--from-extra"},
				CustomArgs: []string{"--from-custom"},
			},
			want: commandCodeArgv("--from-extra", "--from-custom"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := buildCommandCodeArgs(tt.opts, logger)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("argv = %q, want %q", got, tt.want)
			}
			if len(got) < 4 || !reflect.DeepEqual(got[:4], commandCodeArgv()) {
				t.Fatalf("argv = %q, want it to open with %q", got, commandCodeArgv())
			}
			for _, arg := range got {
				if arg == commandCodePromptSentinel {
					t.Fatalf("prompt sentinel leaked into argv: %q", got)
				}
			}
		})
	}
}

// TestBuildCommandCodeArgsCannotReintroduceDaemonFlags is the fail-closed half
// of the blocklist: without --yolo a headless cmdc silently stops writing files
// and running commands, and a machine-wide --model/--resume/--continue would
// outvote the per-task selection, so no user-supplied arg list may set them.
func TestBuildCommandCodeArgsCannotReintroduceDaemonFlags(t *testing.T) {
	t.Parallel()

	logger := quietAgentLogger()
	// Paired flags carry their value token so the cases also prove the value is
	// consumed with its flag instead of surviving as a stray positional.
	hostile := []string{
		"-p",
		"--print",
		"--output-format", "text",
		"--output-format=text",
		"--yolo",
		"--dangerously-skip-permissions",
		"--resume", "sess_user",
		"--resume=sess_user",
		"-m", "user-model",
		"--model", "user-model",
		"--model=user-model",
		"--effort", "user-effort",
		"--effort=user-effort",
		"--continue",
		"--keep-me", "keep-value",
	}
	kept := []string{"--keep-me", "keep-value"}

	tests := []struct {
		name string
		opts ExecOptions
		want []string
	}{
		{
			name: "custom args",
			opts: ExecOptions{CustomArgs: append([]string(nil), hostile...)},
			want: commandCodeArgv(kept...),
		},
		{
			name: "extra args",
			opts: ExecOptions{ExtraArgs: append([]string(nil), hostile...)},
			want: commandCodeArgv(kept...),
		},
		{
			name: "both sources and the daemon's own selections",
			opts: ExecOptions{
				Model:           "commandcode/daemon-model",
				ThinkingLevel:   "daemon-effort",
				ResumeSessionID: "sess_daemon",
				ExtraArgs:       append([]string(nil), hostile...),
				CustomArgs:      append([]string(nil), hostile...),
			},
			want: commandCodeArgv(
				"--model", "commandcode/daemon-model",
				"--effort", "daemon-effort",
				"--resume", "sess_daemon",
				"--keep-me", "keep-value",
				"--keep-me", "keep-value",
			),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := buildCommandCodeArgs(tt.opts, logger)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("argv = %q, want %q", got, tt.want)
			}
			for _, blocked := range []string{"text", "user-model", "user-effort", "sess_user", "--continue", "--print", "--dangerously-skip-permissions"} {
				for _, value := range got {
					if value == blocked {
						t.Fatalf("blocked token %q survived into argv %q", blocked, got)
					}
				}
			}
			for _, flag := range []string{"-p", "--output-format", "--yolo"} {
				if n := countArg(got, flag); n != 1 {
					t.Fatalf("%s appears %d times in %q, want exactly the daemon's own one", flag, n, got)
				}
			}
			wantModel := tt.opts.Model
			if wantModel != "" && !containsAdjacent(got, "--model", wantModel) {
				t.Fatalf("daemon-selected model lost from %q", got)
			}
		})
	}
}

// TestCommandCodeBackendKeepsPromptOffArgv drives Execute against the fake CLI
// and pins the delivery contract end to end: argv is exactly the transport plus
// the per-task selections, the prompt arrives on stdin, and the run completes
// with the session id and usage the result line reported.
func TestCommandCodeBackendKeepsPromptOffArgv(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	argsFile := filepath.Join(dir, "argv.txt")
	stdinFile := filepath.Join(dir, "stdin.txt")
	streamFile := filepath.Join(dir, "stream.ndjson")
	if err := os.WriteFile(streamFile, []byte(commandCodeHappyStream), 0o600); err != nil {
		t.Fatalf("write fake stream: %v", err)
	}

	backend := newFakeCommandCodeBackend(t, map[string]string{
		commandCodeFakeArgsFile:   argsFile,
		commandCodeFakeStdinFile:  stdinFile,
		commandCodeFakeStreamFile: streamFile,
	})

	ctx, cancel := context.WithTimeout(context.Background(), testFallbackTimeout)
	defer cancel()
	session, err := backend.Execute(ctx, commandCodePromptSentinel, ExecOptions{
		Cwd:     dir,
		Model:   "commandcode/deepseek/deepseek-v4",
		Timeout: testFallbackTimeout,
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	var messages []Message
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		for msg := range session.Messages {
			messages = append(messages, msg)
		}
	}()
	result := <-session.Result
	<-drained

	if result.Status != "completed" {
		t.Fatalf("result = {Status:%q Error:%q}, want completed", result.Status, result.Error)
	}
	if result.SessionID != "sess_cmd_happy" {
		t.Fatalf("SessionID = %q, want the id from the result line", result.SessionID)
	}
	if result.Output != "Done." {
		t.Fatalf("Output = %q, want the result line's final text", result.Output)
	}
	usage, ok := result.Usage["commandcode/deepseek/deepseek-v4"]
	if !ok {
		t.Fatalf("Usage = %+v, want it keyed by the model the run was started with", result.Usage)
	}
	want := TokenUsage{InputTokens: 100, OutputTokens: 8, CacheReadTokens: 20}
	if usage != want {
		t.Fatalf("Usage = %+v, want %+v (cache reads are reported inside the input count)", usage, want)
	}

	var textContents []string
	var toolUses []Message
	for _, msg := range messages {
		switch msg.Type {
		case MessageText:
			textContents = append(textContents, msg.Content)
		case MessageToolUse:
			toolUses = append(toolUses, msg)
		}
	}
	if want := []string{"Checking the workdir.", "Done."}; !reflect.DeepEqual(textContents, want) {
		t.Fatalf("text messages = %q, want %q", textContents, want)
	}
	if len(toolUses) != 1 || toolUses[0].Tool != "bash" || toolUses[0].CallID != "call_1" {
		t.Fatalf("tool-use messages = %+v, want one bash/call_1", toolUses)
	}
	if got := toolUses[0].Input["command"]; got != "ls" {
		t.Fatalf("tool-use input = %v, want the frame's decoded input", toolUses[0].Input)
	}

	raw, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("read argv capture: %v", err)
	}
	argv := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	for _, arg := range argv {
		if arg == commandCodePromptSentinel {
			t.Fatalf("prompt reached argv: %q", argv)
		}
	}
	sentinel := -1
	for i, arg := range argv {
		if arg == commandCodeFakeSentinel {
			sentinel = i
			break
		}
	}
	if sentinel < 0 {
		t.Fatalf("argv = %q, want the launch sentinel %q present", argv, commandCodeFakeSentinel)
	}
	wantArgv := commandCodeArgv("--model", "commandcode/deepseek/deepseek-v4")
	if got := argv[sentinel+1:]; !reflect.DeepEqual(got, wantArgv) {
		t.Fatalf("cmdc argv = %q, want %q", got, wantArgv)
	}

	stdin, err := os.ReadFile(stdinFile)
	if err != nil {
		t.Fatalf("read stdin capture: %v", err)
	}
	if string(stdin) != commandCodePromptSentinel {
		t.Fatalf("stdin = %q, want the prompt written verbatim", string(stdin))
	}
}

// TestCommandCodeBackendFoldsExitReasonIntoError pins that the CLI's documented
// exit code is named in Result.Error before the shared terminal contract wraps
// it: "exit status 6" alone classifies as an anonymous crash, "network failure"
// is what taskfailure.Classify needs to retry it.
func TestCommandCodeBackendFoldsExitReasonIntoError(t *testing.T) {
	t.Parallel()

	backend := newFakeCommandCodeBackend(t, map[string]string{
		commandCodeFakeExitCode: "6",
	})

	ctx, cancel := context.WithTimeout(context.Background(), testFallbackTimeout)
	defer cancel()
	session, err := backend.Execute(ctx, commandCodePromptSentinel, ExecOptions{Timeout: testFallbackTimeout})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	go func() {
		for range session.Messages {
		}
	}()
	result := <-session.Result

	if result.Status != "failed" {
		t.Fatalf("result = {Status:%q Error:%q}, want failed", result.Status, result.Error)
	}
	for _, wantSubstring := range []string{"network failure", "exit status 6"} {
		if !strings.Contains(result.Error, wantSubstring) {
			t.Fatalf("Error = %q, want it to contain %q", result.Error, wantSubstring)
		}
	}
}

// TestCommandCodeBackendFailsOnStreamEndingWithoutResult is the same regression
// over the whole Execute path rather than the parser alone: the child exits 0
// on a clean EOF after nothing but `event` frames and no error anywhere, which
// must still surface as a failed Result with no output — otherwise a dead run
// reports success with an empty deliverable.
func TestCommandCodeBackendFailsOnStreamEndingWithoutResult(t *testing.T) {
	t.Parallel()

	streamFile := filepath.Join(t.TempDir(), "stream.ndjson")
	stream := `{"type":"event","event":{"type":"session_start","sessionId":"sess_events_only","status":"running"}}
{"type":"event","event":{"type":"text","sessionId":"sess_events_only","text":"Let me plan the work..."}}
`
	if err := os.WriteFile(streamFile, []byte(stream), 0o600); err != nil {
		t.Fatalf("write fake stream: %v", err)
	}
	backend := newFakeCommandCodeBackend(t, map[string]string{
		commandCodeFakeStreamFile: streamFile,
	})

	ctx, cancel := context.WithTimeout(context.Background(), testFallbackTimeout)
	defer cancel()
	session, err := backend.Execute(ctx, commandCodePromptSentinel, ExecOptions{Timeout: testFallbackTimeout})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	go func() {
		for range session.Messages {
		}
	}()
	result := <-session.Result

	if result.Status != "failed" {
		t.Fatalf("result = {Status:%q Error:%q}, want failed", result.Status, result.Error)
	}
	if result.Output != "" {
		t.Fatalf("Output = %q, want empty so a partial transcript cannot be delivered as the answer", result.Output)
	}
	if !strings.Contains(result.Error, "stream ended without terminal result") {
		t.Fatalf("Error = %q, want the missing-terminal-result diagnosis", result.Error)
	}
	// The session id the events carried is still the only resume pointer this
	// run has, so it must survive the failure.
	if result.SessionID != "sess_events_only" {
		t.Fatalf("SessionID = %q, want the id the events reported", result.SessionID)
	}
}

// ── stream ──

type commandCodeStreamOutcome struct {
	status   string
	output   string
	errMsg   string
	session  string
	messages []Message
	state    commandcodeStreamState
}

// runCommandCodeStream feeds canned NDJSON through the backend's scanner and
// projects the state onto the shared terminal contract the way Execute does for
// a child that reached a clean EOF and exited 0: no run deadline, no prompt
// write error, no exit error. Whatever status comes back therefore had to come
// from the stream itself.
func runCommandCodeStream(t *testing.T, lines ...string) commandCodeStreamOutcome {
	t.Helper()
	b := &commandcodeBackend{cfg: Config{Logger: quietAgentLogger()}}
	ch := make(chan Message, 256)
	state := commandcodeStreamState{}
	scanErr := b.scanStream(strings.NewReader(strings.Join(lines, "\n")), ch, &state)
	close(ch)
	var messages []Message
	for msg := range ch {
		messages = append(messages, msg)
	}
	state.scanErr = scanErr
	status, output, errMsg := finalizeStreamResult("commandcode", 0, nil, nil, nil, state.sessionID, state.terminal(), "")
	return commandCodeStreamOutcome{
		status:   status,
		output:   output,
		errMsg:   errMsg,
		session:  state.sessionID,
		messages: messages,
		state:    state,
	}
}

// TestCommandCodeStreamHappyPath covers the successful wire shape end to end:
// events build the live transcript, and only the terminal result line decides
// the outcome, the session pointer and the usage.
func TestCommandCodeStreamHappyPath(t *testing.T) {
	t.Parallel()

	out := runCommandCodeStream(t, commandCodeHappyLines...)

	if out.status != "completed" {
		t.Fatalf("status = %q (err %q), want completed", out.status, out.errMsg)
	}
	if out.errMsg != "" {
		t.Fatalf("errMsg = %q, want empty", out.errMsg)
	}
	if out.output != "Done." {
		t.Fatalf("output = %q, want the result line's final text", out.output)
	}
	if out.session != "sess_cmd_happy" {
		t.Fatalf("session = %q, want %q", out.session, "sess_cmd_happy")
	}
	if !out.state.hasUsage || out.state.usage != (TokenUsage{InputTokens: 100, OutputTokens: 8, CacheReadTokens: 20}) {
		t.Fatalf("usage = %+v (reported %v), want input/cache-read buckets split like TokenUsage documents", out.state.usage, out.state.hasUsage)
	}

	var statuses, texts, toolUses, toolResults int
	for _, msg := range out.messages {
		switch msg.Type {
		case MessageStatus:
			statuses++
		case MessageText:
			texts++
		case MessageToolUse:
			toolUses++
		case MessageToolResult:
			toolResults++
		}
	}
	if statuses != 1 || texts != 2 || toolUses != 1 || toolResults != 1 {
		t.Fatalf("messages = %+v, want 1 status, 2 text, 1 tool-use and 1 tool-result", out.messages)
	}
	for _, msg := range out.messages {
		if msg.Type == MessageToolResult && msg.Output != "main.go\n" {
			t.Fatalf("tool-result output = %q, want the frame's output", msg.Output)
		}
	}
}

// TestCommandCodeStreamTerminalOutcome is the terminal-state table. Each case
// is a wire shape the CLI is documented (or observed) to produce, and the
// expected status/output/error is what a task row would show for it.
func TestCommandCodeStreamTerminalOutcome(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		lines       []string
		status      string
		output      string
		errContains []string
		errExact    string
	}{
		{
			name: "error result with no session id and no stop reason",
			// The documented early-failure shape: a run that dies during setup
			// (auth, bad input) reports subtype "error" with neither optional
			// field. Treating them as required panic'd exactly on this path.
			lines:    []string{`{"type":"result","subtype":"error"}`},
			status:   "failed",
			errExact: "commandcode returned an error result without details",
		},
		{
			name:     "error result carrying the CLI's own message",
			lines:    []string{`{"type":"result","subtype":"error","sessionId":"sess_err","finalText":"model not found: bad/model"}`},
			status:   "failed",
			errExact: "model not found: bad/model",
		},
		{
			name:        "turn limit reached",
			lines:       []string{`{"type":"result","subtype":"max_turns","sessionId":"sess_turns","stopReason":"max_turns"}`},
			status:      "failed",
			errContains: []string{"iteration limit", "max_turns"},
		},
		{
			name:        "unrecognised subtype fails closed",
			lines:       []string{`{"type":"result","subtype":"paused"}`},
			status:      "failed",
			errContains: []string{`unrecognised result subtype "paused"`},
		},
		{
			name: "a result line without a subtype fails closed",
			// Only "success" completes: a missing subtype is a stop reason we
			// cannot vouch for.
			lines:       []string{`{"type":"result","sessionId":"sess_bare"}`},
			status:      "failed",
			errContains: []string{"unrecognised result subtype"},
		},
		{
			name: "success keeps the final text",
			lines: []string{
				`{"type":"event","event":{"type":"text","sessionId":"sess_ok","text":"working"}}`,
				`{"type":"result","subtype":"success","sessionId":"sess_ok","finalText":"finished"}`,
			},
			status: "completed",
			output: "finished",
		},
		{
			name: "success without final text falls back to the last assistant turn",
			// A successful run whose result line carries no text is allowed to
			// answer with the last assistant message the stream delivered.
			lines: []string{
				`{"type":"event","event":{"type":"text","sessionId":"sess_fb","text":"the answer"}}`,
				`{"type":"result","subtype":"success","sessionId":"sess_fb"}`,
			},
			status: "completed",
			output: "the answer",
		},
		{
			name: "malformed json does not abort the run",
			// A truncated line and a line whose event body is not an object are
			// dropped frame by frame; the terminal outcome still comes from the
			// result line that follows them.
			lines: []string{
				`{"type":"event","event":{"type":"text","sessionId":"sess_bad","text":"trunc`,
				`not json at all`,
				`{"type":"event","event":"not-an-object"}`,
				`{"type":"event","event":{"type":"text","sessionId":"sess_bad","text":"recovered"}}`,
				`{"type":"result","subtype":"success","sessionId":"sess_bad","finalText":"recovered"}`,
			},
			status: "completed",
			output: "recovered",
		},
		{
			name: "blank lines are skipped",
			lines: []string{
				"",
				"   ",
				`{"type":"result","subtype":"success","sessionId":"sess_blank","finalText":"ok"}`,
				"",
			},
			status: "completed",
			output: "ok",
		},
		{
			name: "empty event body is ignored instead of failing the run",
			lines: []string{
				`{"type":"event"}`,
				`{"type":"result","subtype":"success","sessionId":"sess_noev","finalText":"ok"}`,
			},
			status: "completed",
			output: "ok",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			out := runCommandCodeStream(t, tt.lines...)
			if out.status != tt.status {
				t.Fatalf("status = %q (err %q), want %q", out.status, out.errMsg, tt.status)
			}
			if out.output != tt.output {
				t.Fatalf("output = %q, want %q", out.output, tt.output)
			}
			if tt.errExact != "" && out.errMsg != tt.errExact {
				t.Fatalf("errMsg = %q, want %q", out.errMsg, tt.errExact)
			}
			if tt.errContains != nil {
				for _, want := range tt.errContains {
					if !strings.Contains(out.errMsg, want) {
						t.Fatalf("errMsg = %q, want it to contain %q", out.errMsg, want)
					}
				}
			}
			if tt.status != "completed" && out.errMsg == "" {
				t.Fatal("a non-completed run must name its failure")
			}
		})
	}
}

// TestCommandCodeStreamWithoutTerminalResultNeverCompletes is the regression
// this parser exists to prevent: a stream that stops after events, with no
// error anywhere and a zero exit code, is a dead run — "no error seen" must
// never be read as success.
func TestCommandCodeStreamWithoutTerminalResultNeverCompletes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		lines []string
	}{
		{
			name:  "status event only",
			lines: []string{`{"type":"event","event":{"type":"session_start","sessionId":"sess_dead","status":"running"}}`},
		},
		{
			name: "successful-looking events with no result",
			lines: []string{
				`{"type":"event","event":{"type":"text","sessionId":"sess_dead","text":"All done."}}`,
				`{"type":"event","event":{"type":"tool_result","sessionId":"sess_dead","tool":"bash","output":"ok"}}`,
				// An event that claims completion is still not the terminal
				// result line the contract requires.
				`{"type":"event","event":{"type":"status","sessionId":"sess_dead","status":"completed"}}`,
			},
		},
		{
			name:  "unknown frames only",
			lines: []string{`{"type":"heartbeat"}`, `{"type":"event","event":{"type":"mystery"}}`},
		},
		{
			name:  "empty stream",
			lines: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			out := runCommandCodeStream(t, tt.lines...)
			if out.status != "failed" {
				t.Fatalf("status = %q, want failed: a stream with no terminal result is not a completed run", out.status)
			}
			if out.output != "" {
				t.Fatalf("output = %q, want empty so no partial transcript can be delivered as an answer", out.output)
			}
			if !strings.Contains(out.errMsg, "stream ended without terminal result") {
				t.Fatalf("errMsg = %q, want the missing-terminal-result diagnosis", out.errMsg)
			}
		})
	}
}

// TestCommandCodeStreamDuplicateResultKeepsFirst pins the exactly-one-result
// contract: a second result line must not overwrite the authoritative outcome,
// in either direction.
func TestCommandCodeStreamDuplicateResultKeepsFirst(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		lines       []string
		status      string
		output      string
		errContains string
	}{
		{
			name: "success then error",
			lines: []string{
				`{"type":"result","subtype":"success","sessionId":"sess_dup","finalText":"first"}`,
				`{"type":"result","subtype":"error","sessionId":"sess_dup","finalText":"second"}`,
			},
			status: "completed",
			output: "first",
		},
		{
			name: "error then success",
			lines: []string{
				`{"type":"result","subtype":"error","sessionId":"sess_dup","finalText":"boom"}`,
				`{"type":"result","subtype":"success","sessionId":"sess_dup","finalText":"recovered"}`,
			},
			status:      "failed",
			errContains: "boom",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			out := runCommandCodeStream(t, tt.lines...)
			if out.status != tt.status {
				t.Fatalf("status = %q (err %q), want %q", out.status, out.errMsg, tt.status)
			}
			if out.output != tt.output {
				t.Fatalf("output = %q, want %q", out.output, tt.output)
			}
			if tt.errContains != "" && !strings.Contains(out.errMsg, tt.errContains) {
				t.Fatalf("errMsg = %q, want it to contain %q", out.errMsg, tt.errContains)
			}
		})
	}
}

// TestCommandCodeStreamIgnoresUnknownFrameAndEventTypes pins forward
// compatibility: frame kinds and event types the parser does not recognise are
// counted and skipped, and the frames after them are still read normally. A new
// CLI vocabulary may thin the live transcript but can never fail a healthy run.
func TestCommandCodeStreamIgnoresUnknownFrameAndEventTypes(t *testing.T) {
	t.Parallel()

	out := runCommandCodeStream(t,
		`{"type":"heartbeat","ts":1}`,
		`{"type":"event","event":{"type":"mystery_event","sessionId":"sess_unknown","text":"ignored"}}`,
		`{"type":"event","event":{"type":"text","sessionId":"sess_unknown","text":"before"}}`,
		`{"type":"future_frame","payload":{"anything":true}}`,
		`{"type":"event","event":{"type":"tool_call","sessionId":"sess_unknown","tool":"read","callId":"call_9"}}`,
		`{"type":"event","event":{"type":"text","sessionId":"sess_unknown","text":"after"}}`,
		`{"type":"result","subtype":"success","sessionId":"sess_unknown","finalText":"after"}`,
	)

	if out.status != "completed" {
		t.Fatalf("status = %q (err %q), want completed", out.status, out.errMsg)
	}
	if out.output != "after" {
		t.Fatalf("output = %q, want %q", out.output, "after")
	}
	if out.session != "sess_unknown" {
		t.Fatalf("session = %q, want %q", out.session, "sess_unknown")
	}

	var texts []string
	var tools []string
	for _, msg := range out.messages {
		switch msg.Type {
		case MessageText:
			texts = append(texts, msg.Content)
		case MessageToolUse:
			tools = append(tools, msg.Tool)
		}
	}
	if want := []string{"before", "after"}; !reflect.DeepEqual(texts, want) {
		t.Fatalf("text messages = %q, want %q: frames after the unhandled ones must still be read", texts, want)
	}
	if want := []string{"read"}; !reflect.DeepEqual(tools, want) {
		t.Fatalf("tool-use messages = %q, want %q", tools, want)
	}
	if out.state.unhandledFrameCount != 2 {
		t.Fatalf("unhandled frame count = %d, want the two unrecognised frame kinds recorded", out.state.unhandledFrameCount)
	}
}

// TestCommandCodeStreamSessionIDFromResultLine pins that the id on the terminal
// line is surfaced even when no event carried one — that id is the only resume
// pointer a run that failed before its first event can offer.
func TestCommandCodeStreamSessionIDFromResultLine(t *testing.T) {
	t.Parallel()

	out := runCommandCodeStream(t,
		`{"type":"event","event":{"type":"text","text":"no id on this event"}}`,
		`{"type":"result","subtype":"success","sessionId":"sess_only_on_result","finalText":"ok"}`,
	)

	if out.status != "completed" {
		t.Fatalf("status = %q (err %q), want completed", out.status, out.errMsg)
	}
	if out.session != "sess_only_on_result" {
		t.Fatalf("session = %q, want the result line's id", out.session)
	}
}

// ── exit codes ──

// TestCommandCodeExitFailureReason pins the CLI's own exit vocabulary. "" means
// "not a code the CLI defines" — including -1, which the shared helper reports
// for a signalled process — so callers must treat it as unknown rather than as
// a named failure.
func TestCommandCodeExitFailureReason(t *testing.T) {
	t.Parallel()

	tests := []struct {
		code int
		want string
	}{
		{code: 0, want: ""},
		{code: 1, want: "general error"},
		{code: 3, want: "not authenticated: log in with `cmdc` or set COMMAND_CODE_API_KEY"},
		{code: 4, want: "permission denied by the runtime"},
		{code: 5, want: "rate limited by the provider"},
		{code: 6, want: "network failure"},
		{code: 7, want: "provider API server error"},
		{code: 8, want: "reached its turn limit"},
		{code: 9, want: "the model produced no response"},
		{code: 10, want: "insufficient credits"},
		{code: 130, want: "interrupted"},
		{code: 2, want: ""},
		{code: 11, want: ""},
		{code: 255, want: ""},
		{code: -1, want: ""},
	}

	for _, tt := range tests {
		t.Run(strconv.Itoa(tt.code), func(t *testing.T) {
			t.Parallel()
			if got := CommandCodeExitFailureReason(tt.code); got != tt.want {
				t.Fatalf("CommandCodeExitFailureReason(%d) = %q, want %q", tt.code, got, tt.want)
			}
		})
	}
}

// ── managed MCP config ──

// TestCommandCodeExecuteRefusesManagedMcpConfig pins the fail-loud choice: cmdc
// has no documented headless MCP channel, so launching without the servers the
// agent's tools expect is worse than refusing the task. An explicitly empty set
// is still managed (the API's three-state semantics), while null/absent means
// "inherit the runtime's own configuration" and must reach the launch path.
func TestCommandCodeExecuteRefusesManagedMcpConfig(t *testing.T) {
	t.Parallel()

	backend, err := New("commandcode", Config{
		ExecutablePath: filepath.Join(t.TempDir(), "cmdc-not-installed"),
		Logger:         quietAgentLogger(),
	})
	if err != nil {
		t.Fatalf("new commandcode backend: %v", err)
	}

	refused := []struct {
		name string
		raw  json.RawMessage
	}{
		{name: "servers", raw: json.RawMessage(`{"mcpServers":{"probe":{"command":"echo"}}}`)},
		{name: "empty object", raw: json.RawMessage(`{}`)},
		{name: "empty server set", raw: json.RawMessage(`{"mcpServers":{}}`)},
	}
	for _, tt := range refused {
		t.Run("refused/"+tt.name, func(t *testing.T) {
			t.Parallel()
			session, err := backend.Execute(t.Context(), commandCodePromptSentinel, ExecOptions{McpConfig: tt.raw})
			if err == nil {
				t.Fatalf("Execute accepted managed MCP config %s", tt.raw)
			}
			if session != nil {
				t.Fatal("Execute returned a session for a refused configuration")
			}
			if !strings.Contains(err.Error(), "does not support Multica-managed MCP configuration") {
				t.Fatalf("error = %q, want the managed-MCP refusal", err)
			}
		})
	}

	inherited := []struct {
		name string
		raw  json.RawMessage
	}{
		{name: "absent", raw: nil},
		{name: "null", raw: json.RawMessage("null")},
	}
	for _, tt := range inherited {
		t.Run("inherited/"+tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := backend.Execute(t.Context(), commandCodePromptSentinel, ExecOptions{McpConfig: tt.raw})
			if err == nil {
				t.Fatalf("Execute succeeded with an executable that does not exist")
			}
			if strings.Contains(err.Error(), "MCP") {
				t.Fatalf("error = %q, want the execution to proceed past the MCP gate", err)
			}
			if !strings.Contains(err.Error(), "commandcode executable not found") {
				t.Fatalf("error = %q, want the executable lookup failure", err)
			}
		})
	}
}
