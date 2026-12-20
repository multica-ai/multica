package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The background fixtures are real Claude Code stream-json, captured by
// driving the CLI the way the daemon does against a scripted model: the first
// turn starts `sleep N; echo` with run_in_background and answers "waiting";
// the turn that handles the task's notification answers "collected". The
// daemon's SDK hooks were registered, so every hook callback the CLI sent is
// in the trace. Only paths are rewritten and the prompt's uuid templated.
//
//   - ends-before-result: the task ends while the first turn's last model
//     call is in flight. task_notification and an empty
//     background_tasks_changed come before the first result, whose
//     queued_turn_count is 0; the notification turn follows it.
//   - ends-after-result: the first turn ends and the CLI goes idle while the
//     task runs; its end starts the notification turn. 2.1.280 drops the task
//     from background_tasks_changed before it sends task_notification.
//   - folded-into-turn: the task ends while the first turn still runs a
//     foreground tool, so the notification is folded into that turn and only
//     one result comes.
//   - stopped-in-turn: the turn stops its own task with TaskStop and answers
//     "stopped"; the stop still sends a notification.
const (
	claudeFixtureEndsBeforeResult    = "testdata/claude-code-2.1.346-background-ends-before-result.jsonl"
	claudeFixtureEndsAfterResult     = "testdata/claude-code-2.1.346-background-ends-after-result.jsonl"
	claudeFixtureFoldedIntoTurn      = "testdata/claude-code-2.1.346-background-folded-into-turn.jsonl"
	claudeFixtureStoppedInTurn       = "testdata/claude-code-2.1.346-background-stopped-in-turn.jsonl"
	claudeFixture280EndsBeforeResult = "testdata/claude-code-2.1.280-background-ends-before-result.jsonl"
	claudeFixture280EndsAfterResult  = "testdata/claude-code-2.1.280-background-ends-after-result.jsonl"
	claudeFixture280StoppedInTurn    = "testdata/claude-code-2.1.280-background-stopped-in-turn.jsonl"
	claudeFixturePromptBlocked       = "testdata/claude-code-2.1.346-resume-prompt-blocked-by-hook.jsonl"
)

// runFakeClaudeReplay replays one fixture per prompt (CLAUDE_FAKE_FIXTURES,
// comma separated). Every control_request in a fixture waits for the daemon's
// reply, which is appended to CLAUDE_FAKE_REPLIES; a request left unanswered
// fails the fake. CLAUDE_FAKE_EXIT_AFTER_REPLAY ends the process after the
// first fixture. CLAUDE_FAKE_PROBE_AFTER_REPLAY sends a UserPromptSubmit and a
// PreToolUse hook callback once the first fixture is done, as a CLI that
// starts work on its own would.
func runFakeClaudeReplay() {
	fixtures := strings.Split(os.Getenv("CLAUDE_FAKE_FIXTURES"), ",")
	if path := os.Getenv("CLAUDE_FAKE_SPAWN_LOG"); path != "" {
		appendFakeLine(path, fmt.Sprint(os.Getpid()))
	}
	lines := make(chan string, 64)
	go func() {
		scanner := bufio.NewScanner(os.Stdin)
		scanner.Buffer(make([]byte, 0, 1<<20), 16<<20)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
		close(lines)
	}()
	var queued []string
	waitReply := func(requestID string) {
		timeout := time.After(5 * time.Second)
		for {
			select {
			case line, ok := <-lines:
				if !ok {
					fmt.Fprintf(os.Stderr, "stdin closed before the reply to %s\n", requestID)
					os.Exit(3)
				}
				var frame struct {
					Type     string `json:"type"`
					Response struct {
						RequestID string `json:"request_id"`
					} `json:"response"`
				}
				if json.Unmarshal([]byte(line), &frame) == nil && frame.Type == "control_response" && frame.Response.RequestID == requestID {
					appendFakeLine(os.Getenv("CLAUDE_FAKE_REPLIES"), line)
					return
				}
				queued = append(queued, line)
			case <-timeout:
				fmt.Fprintf(os.Stderr, "no reply to %s\n", requestID)
				os.Exit(4)
			}
		}
	}
	emit := func(line string) {
		fmt.Println(line)
		var frame struct {
			Type      string `json:"type"`
			RequestID string `json:"request_id"`
		}
		if json.Unmarshal([]byte(line), &frame) == nil && frame.Type == "control_request" {
			waitReply(frame.RequestID)
		}
	}
	prompts := 0
	for {
		var line string
		if len(queued) > 0 {
			line, queued = queued[0], queued[1:]
		} else {
			var ok bool
			if line, ok = <-lines; !ok {
				return
			}
		}
		var in struct {
			Type      string `json:"type"`
			UUID      string `json:"uuid"`
			RequestID string `json:"request_id"`
			Request   struct {
				Subtype string `json:"subtype"`
			} `json:"request"`
		}
		if json.Unmarshal([]byte(line), &in) != nil {
			continue
		}
		if in.Type == "control_request" && in.Request.Subtype == "initialize" {
			fmt.Printf(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"commands":[]}}}`+"\n", in.RequestID)
			continue
		}
		if in.Type != "user" || prompts >= len(fixtures) {
			continue
		}
		data, err := os.ReadFile(fixtures[prompts])
		if err != nil {
			fmt.Fprintf(os.Stderr, "read fixture: %v\n", err)
			os.Exit(5)
		}
		prompts++
		for _, event := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			emit(strings.ReplaceAll(event, "{{COMMAND_UUID}}", in.UUID))
		}
		if os.Getenv("CLAUDE_FAKE_EXIT_AFTER_REPLAY") == "1" {
			return
		}
		if os.Getenv("CLAUDE_FAKE_PROBE_AFTER_REPLAY") == "1" && prompts == 1 {
			time.Sleep(300 * time.Millisecond)
			emit(`{"type":"control_request","request_id":"probe-prompt","request":{"subtype":"hook_callback","callback_id":"multica-supplement-UserPromptSubmit","input":{"hook_event_name":"UserPromptSubmit","prompt":"<task-notification>late</task-notification>"}}}`)
			emit(`{"type":"control_request","request_id":"probe-tool","request":{"subtype":"hook_callback","callback_id":"multica-supplement-PreToolUse","input":{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"echo late"}}}}`)
		}
	}
}

func appendFakeLine(path, line string) {
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintln(f, line)
}

type claudeReplayRun struct {
	pool       *WarmSessionPool
	cliVersion string
	fixtures   []string
	env        map[string]string
	resumeID   string
	timeout    time.Duration
	// cwd is part of the warm pool's fingerprint: runs that must share a
	// process set it to the same directory.
	cwd string
}

func (r claudeReplayRun) execute(t *testing.T) Result {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	fixtures := make([]string, len(r.fixtures))
	for i, fixture := range r.fixtures {
		abs, err := filepath.Abs(fixture)
		if err != nil {
			t.Fatal(err)
		}
		fixtures[i] = abs
	}
	env := map[string]string{
		"CLAUDE_FAKE_MODE":     "replay",
		"CLAUDE_FAKE_FIXTURES": strings.Join(fixtures, ","),
		"IS_SANDBOX":           "1",
	}
	for k, v := range r.env {
		env[k] = v
	}
	cfg := Config{
		ExecutablePath: self,
		CLIVersion:     r.cliVersion,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		Env:            env,
	}
	if r.pool != nil {
		cfg.WarmPool = r.pool
	}
	b, err := New("claude", cfg)
	if err != nil {
		t.Fatalf("New(claude): %v", err)
	}
	timeout := r.timeout
	if timeout == 0 {
		timeout = 15 * time.Second
	}
	cwd := r.cwd
	if cwd == "" {
		cwd = t.TempDir()
	}
	sess, err := b.Execute(context.Background(), "go", ExecOptions{
		Cwd:                  cwd,
		Model:                "claude-sonnet-4-5",
		ResumeSessionID:      r.resumeID,
		Timeout:              timeout,
		EnableTaskSupplement: true,
		HandshakeTimeout:     2 * time.Second,
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	for range sess.Messages {
	}
	return <-sess.Result
}

func newTestClaudePool(t *testing.T) *WarmSessionPool {
	t.Helper()
	pool := NewWarmSessionPool(WarmSessionPoolConfig{IdleTTL: 30 * time.Second, MaxIdle: 4, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	t.Cleanup(func() { pool.Close() })
	return pool
}

// writeClaudeFixture writes events as a fixture file and returns its path.
func writeClaudeFixture(t *testing.T, events ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fixture.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(events, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// truncateClaudeFixture keeps a fixture's events up to and including the
// first one containing marker.
func truncateClaudeFixture(t *testing.T, fixture, marker string) string {
	t.Helper()
	data, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	var kept []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		kept = append(kept, line)
		if strings.Contains(line, marker) {
			return writeClaudeFixture(t, kept...)
		}
	}
	t.Fatalf("%s has no event containing %q", fixture, marker)
	return ""
}

// A plain second turn on the same session: it answers "second".
func claudePlainTurnFixture(t *testing.T) string {
	return writeClaudeFixture(t,
		`{"type":"system","subtype":"session_state_changed","state":"running","session_id":"s"}`,
		`{"type":"command_lifecycle","command_uuid":"{{COMMAND_UUID}}","state":"started","session_id":"s"}`,
		`{"type":"system","subtype":"init","session_id":"s"}`,
		`{"type":"assistant","message":{"id":"m2","role":"assistant","model":"claude-sonnet-4-5","content":[{"type":"text","text":"second"}]},"session_id":"s"}`,
		`{"type":"result","subtype":"success","is_error":false,"result":"second","session_id":"s"}`,
		`{"type":"command_lifecycle","command_uuid":"{{COMMAND_UUID}}","state":"completed","session_id":"s"}`,
		`{"type":"system","subtype":"session_state_changed","state":"idle","session_id":"s"}`,
	)
}

func fixtureSessionID(t *testing.T, fixture string) string {
	t.Helper()
	data, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		var msg struct {
			Type      string `json:"type"`
			SessionID string `json:"session_id"`
		}
		if json.Unmarshal([]byte(line), &msg) == nil && msg.Type == "result" && msg.SessionID != "" {
			return msg.SessionID
		}
	}
	t.Fatalf("%s has no result with a session id", fixture)
	return ""
}

// A run whose turn leaves a background task behind lasts until the task's
// report has been handled, and answers with the turn that handled it, in every
// order a real CLI produced and on both process modes. Every hook callback the
// CLI sends meanwhile, including the notification turn's, gets an answer that
// lets it run. A pooled process is parked only after that, and its next run
// sees none of the earlier work.
func TestClaudeRunWaitsForBackgroundTaskReports(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake CLI fixture is POSIX-oriented")
	}
	for _, tc := range []struct {
		name, fixture, version, want string
	}{
		{"ends before the first result", claudeFixtureEndsBeforeResult, "2.1.346", "collected"},
		{"ends after the first result", claudeFixtureEndsAfterResult, "2.1.346", "collected"},
		{"folded into the running turn", claudeFixtureFoldedIntoTurn, "2.1.346", "collected"},
		{"stopped by the turn", claudeFixtureStoppedInTurn, "2.1.346", "stopped"},
		{"2.1.280 ends before the first result", claudeFixture280EndsBeforeResult, "2.1.280", "collected"},
		{"2.1.280 ends after the first result", claudeFixture280EndsAfterResult, "2.1.280", "collected"},
		{"2.1.280 stopped by the turn", claudeFixture280StoppedInTurn, "2.1.280", "stopped"},
	} {
		t.Run(tc.name+"/one-shot", func(t *testing.T) {
			t.Parallel()
			replies := filepath.Join(t.TempDir(), "replies.log")
			res := claudeReplayRun{cliVersion: tc.version, fixtures: []string{tc.fixture}, env: map[string]string{"CLAUDE_FAKE_REPLIES": replies}}.execute(t)
			if res.Status != "completed" || res.Output != tc.want {
				t.Fatalf("result = %+v, want completed with %q", res, tc.want)
			}
			assertClaudeHooksLetRun(t, replies)
		})
		t.Run(tc.name+"/pooled", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			replies := filepath.Join(dir, "replies.log")
			spawns := filepath.Join(dir, "spawns.log")
			pool := newTestClaudePool(t)
			run := claudeReplayRun{
				pool:       pool,
				cwd:        dir,
				cliVersion: tc.version,
				fixtures:   []string{tc.fixture, claudePlainTurnFixture(t)},
				env:        map[string]string{"CLAUDE_FAKE_REPLIES": replies, "CLAUDE_FAKE_SPAWN_LOG": spawns},
			}
			res := run.execute(t)
			if res.Status != "completed" || res.Output != tc.want {
				t.Fatalf("result = %+v, want completed with %q", res, tc.want)
			}
			assertClaudeHooksLetRun(t, replies)
			if pool.Len() != 1 {
				t.Fatalf("pool.Len() = %d, want the settled process parked", pool.Len())
			}
			run.resumeID = res.SessionID
			second := run.execute(t)
			if second.Status != "completed" || second.Output != "second" {
				t.Fatalf("second run = %+v, want only its own answer", second)
			}
			if data, _ := os.ReadFile(spawns); len(splitNonEmptyLines(string(data))) != 1 {
				t.Fatalf("spawns = %q, want the parked process reused", data)
			}
		})
	}
}

// assertClaudeHooksLetRun checks that every hook callback the fake replayed was
// answered with a plain success that neither blocks nor denies.
func assertClaudeHooksLetRun(t *testing.T, replies string) {
	t.Helper()
	data, err := os.ReadFile(replies)
	if err != nil {
		t.Fatalf("read replies: %v", err)
	}
	lines := splitNonEmptyLines(string(data))
	if len(lines) == 0 {
		t.Fatal("no hook callback was answered")
	}
	for _, line := range lines {
		if !strings.Contains(line, `"subtype":"success"`) || strings.Contains(line, `"block"`) || strings.Contains(line, `"deny"`) {
			t.Fatalf("hook reply %s, want a success that lets the CLI go on", line)
		}
	}
}

// Background work that never reports back fails the run instead of passing
// the first turn's answer on, and its process is stopped, not parked.
func TestClaudeRunFailsWhenBackgroundWorkNeverReports(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake CLI fixture is POSIX-oriented")
	}
	for _, pooled := range []bool{false, true} {
		mode := "one-shot"
		if pooled {
			mode = "pooled"
		}
		t.Run("task still running at the timeout/"+mode, func(t *testing.T) {
			t.Parallel()
			// The CLI went idle after the first result; the task never ends.
			fixture := truncateClaudeFixture(t, claudeFixtureEndsAfterResult, `"state":"idle"`)
			run := claudeReplayRun{cliVersion: "2.1.346", fixtures: []string{fixture}, timeout: 1500 * time.Millisecond}
			if pooled {
				run.pool = newTestClaudePool(t)
			}
			res := run.execute(t)
			if res.Status != "timeout" || res.Output != "" || !strings.Contains(res.Error, "1 background task(s) still running") {
				t.Fatalf("result = %+v, want a timeout naming the running task", res)
			}
			if run.pool != nil && run.pool.Len() != 0 {
				t.Fatalf("pool.Len() = %d, want the process stopped", run.pool.Len())
			}
		})
		t.Run("process exits before the report/"+mode, func(t *testing.T) {
			t.Parallel()
			fixture := truncateClaudeFixture(t, claudeFixtureEndsAfterResult, `"subtype":"task_notification"`)
			run := claudeReplayRun{cliVersion: "2.1.346", fixtures: []string{fixture}, env: map[string]string{"CLAUDE_FAKE_EXIT_AFTER_REPLAY": "1"}}
			if pooled {
				run.pool = newTestClaudePool(t)
			}
			res := run.execute(t)
			if res.Status != "failed" || res.Output != "" || !strings.Contains(res.Error, "ended before the background work it started reported back") {
				t.Fatalf("result = %+v, want a failure naming the unread report", res)
			}
		})
	}
}

// A resumed prompt that a hook blocks never reaches the model. Claude Code
// 2.1.346 still reports a successful result, whose text quotes the prompt; the
// run fails on prompt_submit_outcome instead, without that text.
func TestClaudeRunFailsWhenHookDropsPrompt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake CLI fixture is POSIX-oriented")
	}
	res := claudeReplayRun{
		cliVersion: "2.1.346",
		fixtures:   []string{claudeFixturePromptBlocked},
		resumeID:   fixtureSessionID(t, claudeFixturePromptBlocked),
	}.execute(t)
	if res.Status != "failed" || res.Output != "" {
		t.Fatalf("result = %+v, want a failed run", res)
	}
	if !strings.Contains(res.Error, "prompt_submit_outcome blocked_by_hook") || !strings.Contains(res.Error, "blocked by test hook") {
		t.Fatalf("error = %q, want the outcome and the hook's reason", res.Error)
	}
	if strings.Contains(res.Error, "Original prompt") {
		t.Fatalf("error = %q, must not quote the dropped prompt", res.Error)
	}
}

// A parked process that starts work on its own has its hook callbacks
// answered at once, with the prompt blocked and the tool denied, and is then
// stopped rather than handed to the next run.
func TestClaudeParkedProcessAnswersHooksWithoutRunning(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake CLI fixture is POSIX-oriented")
	}
	dir := t.TempDir()
	replies := filepath.Join(dir, "replies.log")
	spawns := filepath.Join(dir, "spawns.log")
	pool := newTestClaudePool(t)
	run := claudeReplayRun{
		pool:       pool,
		cwd:        dir,
		cliVersion: "2.1.346",
		fixtures:   []string{claudePlainTurnFixture(t), claudePlainTurnFixture(t)},
		env: map[string]string{
			"CLAUDE_FAKE_REPLIES":            replies,
			"CLAUDE_FAKE_SPAWN_LOG":          spawns,
			"CLAUDE_FAKE_PROBE_AFTER_REPLAY": "1",
		},
	}
	res := run.execute(t)
	if res.Status != "completed" || res.Output != "second" {
		t.Fatalf("result = %+v", res)
	}
	var lines []string
	deadline := time.Now().Add(5 * time.Second)
	for len(lines) == 0 && time.Now().Before(deadline) {
		data, _ := os.ReadFile(replies)
		lines = splitNonEmptyLines(string(data))
		time.Sleep(20 * time.Millisecond)
	}
	// The process is closed once the prompt has its answer, so the probe's
	// tool call may go unanswered; any answer it gets is a denial.
	if len(lines) == 0 || !strings.Contains(lines[0], `"probe-prompt"`) || !strings.Contains(lines[0], `"decision":"block"`) {
		t.Fatalf("replies = %q, want the prompt blocked", lines)
	}
	for _, line := range lines[1:] {
		if !strings.Contains(line, `"probe-tool"`) || !strings.Contains(line, `"permissionDecision":"deny"`) {
			t.Fatalf("reply %s, want the tool denied", line)
		}
	}
	run.resumeID = res.SessionID
	if second := run.execute(t); second.Status != "completed" || second.Output != "second" {
		t.Fatalf("second run = %+v", second)
	}
	if data, _ := os.ReadFile(spawns); len(splitNonEmptyLines(string(data))) != 2 {
		t.Fatalf("spawns = %q, want the process that acted while parked replaced", data)
	}
}

// The structured async_launched tool result of older CLIs still fails a run
// that never hears back from the launched work. Once the work reports back and
// the session goes idle, the run passes on the answer of the turn that
// handled the report.
func TestClaudeAsyncLaunchGuardLiftsOnceReported(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake CLI fixture is POSIX-oriented")
	}
	launch := []string{
		`{"type":"system","subtype":"session_state_changed","state":"running","session_id":"s"}`,
		`{"type":"command_lifecycle","command_uuid":"{{COMMAND_UUID}}","state":"started","session_id":"s"}`,
		`{"type":"system","subtype":"init","session_id":"s"}`,
		`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"call-async","content":{"status":"async_launched"}}]},"session_id":"s"}`,
		`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"a1","task_type":"local_agent"}],"session_id":"s"}`,
		`{"type":"result","subtype":"success","is_error":false,"result":"waiting","session_id":"s"}`,
		`{"type":"command_lifecycle","command_uuid":"{{COMMAND_UUID}}","state":"completed","session_id":"s"}`,
		`{"type":"system","subtype":"session_state_changed","state":"idle","session_id":"s"}`,
	}
	report := []string{
		`{"type":"system","subtype":"task_notification","task_id":"a1","tool_use_id":"call-async","status":"completed","session_id":"s"}`,
		`{"type":"system","subtype":"background_tasks_changed","tasks":[],"session_id":"s"}`,
		`{"type":"system","subtype":"session_state_changed","state":"running","session_id":"s"}`,
		`{"type":"system","subtype":"init","session_id":"s"}`,
		`{"type":"assistant","message":{"id":"m2","role":"assistant","model":"claude-sonnet-4-5","content":[{"type":"text","text":"collected"}]},"session_id":"s"}`,
		`{"type":"result","subtype":"success","is_error":false,"result":"collected","origin":{"kind":"task-notification"},"session_id":"s"}`,
		`{"type":"system","subtype":"session_state_changed","state":"idle","session_id":"s"}`,
	}
	res := claudeReplayRun{cliVersion: "2.1.346", fixtures: []string{writeClaudeFixture(t, append(launch, report...)...)}}.execute(t)
	if res.Status != "completed" || res.Output != "collected" {
		t.Fatalf("result = %+v, want the reported work's answer", res)
	}
}

func TestClaudePromptDroppedFailure(t *testing.T) {
	t.Parallel()
	kept, dropped := true, false
	for _, tc := range []struct {
		name    string
		outcome *claudePromptSubmitOutcome
		want    string
	}{
		{"absent", nil, ""},
		{"prompt kept", &claudePromptSubmitOutcome{Kind: "stopped_by_hook", PromptKept: &kept}, ""},
		{"prompt_kept missing", &claudePromptSubmitOutcome{Kind: "blocked_by_hook"}, ""},
		{"unknown kind", &claudePromptSubmitOutcome{Kind: "something_new", PromptKept: &dropped}, ""},
		{"dropped without reason", &claudePromptSubmitOutcome{Kind: "no_verdict", PromptKept: &dropped}, "prompt_submit_outcome no_verdict)"},
		{"dropped with reason", &claudePromptSubmitOutcome{Kind: "blocked_by_hook", PromptKept: &dropped, Reason: " policy "}, "prompt_submit_outcome blocked_by_hook): policy"},
	} {
		got := claudePromptDroppedFailure(tc.outcome)
		if tc.want == "" && got != "" || tc.want != "" && !strings.HasSuffix(got, tc.want) {
			t.Errorf("%s: got %q, want suffix %q", tc.name, got, tc.want)
		}
	}
}

func TestClaudeBackgroundStateIgnoresAmbientTasks(t *testing.T) {
	t.Parallel()
	var s claudeBackgroundState
	s.sessionState("running")
	s.tasksChanged([]claudeBackgroundTask{{TaskID: "w", Ambient: true}})
	s.sessionState("idle")
	if !s.settled() || s.pending() != "" {
		t.Fatalf("an ambient task must not hold the run: settled=%v pending=%q", s.settled(), s.pending())
	}
	s.tasksChanged([]claudeBackgroundTask{{TaskID: "w", Ambient: true}, {TaskID: "b", RunID: "r1"}})
	if s.settled() {
		t.Fatal("a running task must hold the run")
	}
	// Turning ambient leaves the task running with no report to wait for.
	s.tasksChanged([]claudeBackgroundTask{{TaskID: "w", Ambient: true}, {TaskID: "b", RunID: "r1", Ambient: true}})
	if !s.settled() {
		t.Fatalf("a task that turned ambient must not hold the run: pending=%q", s.pending())
	}
}

// A task that leaves the live set has ended, and its report is still to be
// handled even before its task_notification arrives, as on 2.1.280.
func TestClaudeBackgroundStateWaitsForReportOfTaskThatLeft(t *testing.T) {
	t.Parallel()
	var s claudeBackgroundState
	s.sessionState("running")
	s.tasksChanged([]claudeBackgroundTask{{TaskID: "b"}})
	s.sessionState("idle")
	s.tasksChanged(nil)
	if s.settled() {
		t.Fatal("the ended task's report has not been handled yet")
	}
	s.notified("b", "")
	s.sessionState("running")
	s.sessionState("idle")
	if !s.settled() {
		t.Fatalf("idle after the report must settle: pending=%q", s.pending())
	}
}

func TestClaudeDetachedReplyNeverLetsWorkRun(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, request string
		acting        bool
		want          string
	}{
		{"prompt", `{"subtype":"hook_callback","input":{"hook_event_name":"UserPromptSubmit"}}`, true, `"decision":"block"`},
		{"tool hook", `{"subtype":"hook_callback","input":{"hook_event_name":"PreToolUse"}}`, true, `"permissionDecision":"deny"`},
		{"tool permission", `{"subtype":"can_use_tool","tool_name":"Bash"}`, true, `"behavior":"deny"`},
		{"stop hook", `{"subtype":"hook_callback","input":{"hook_event_name":"Stop"}}`, false, `"response":{}`},
		{"unknown request", `{"subtype":"something_new"}`, false, `"subtype":"error"`},
	} {
		reply, acting := claudeDetachedReply(claudeSDKMessage{Type: "control_request", RequestID: "r1", Request: json.RawMessage(tc.request)})
		var buf strings.Builder
		if err := reply(&buf); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if acting != tc.acting || !strings.Contains(buf.String(), tc.want) || !strings.Contains(buf.String(), `"request_id":"r1"`) {
			t.Errorf("%s: acting=%v reply=%s, want acting=%v and %s", tc.name, acting, buf.String(), tc.acting, tc.want)
		}
	}
}

// A CLI that reports no session state keeps the old end-at-result contract,
// but a run whose turn ends with a background task still running fails
// rather than passing the first answer on, and is not parked.
func TestClaudeRunWithoutSessionStateFailsWithLiveTask(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake CLI fixture is POSIX-oriented")
	}
	fixture := writeClaudeFixture(t,
		`{"type":"command_lifecycle","command_uuid":"{{COMMAND_UUID}}","state":"started","session_id":"s"}`,
		`{"type":"system","subtype":"init","session_id":"s"}`,
		`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b1","task_type":"local_bash"}],"session_id":"s"}`,
		`{"type":"result","subtype":"success","is_error":false,"result":"waiting","session_id":"s"}`,
	)
	for _, pooled := range []bool{false, true} {
		run := claudeReplayRun{cliVersion: "2.1.346", fixtures: []string{fixture}}
		if pooled {
			run.pool = newTestClaudePool(t)
		}
		res := run.execute(t)
		if res.Status != "failed" || !strings.Contains(res.Error, "1 background task(s) still running") {
			t.Fatalf("pooled=%v result = %+v, want a failure naming the running task", pooled, res)
		}
		if run.pool != nil && run.pool.Len() != 0 {
			t.Fatalf("pool.Len() = %d, want the process with a running task stopped", run.pool.Len())
		}
	}
}

// The async_launched guard lifts only when the launched task itself reports
// back: another task's report does not stand in for it.
func TestClaudeAsyncLaunchGuardWaitsForItsOwnTask(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake CLI fixture is POSIX-oriented")
	}
	fixture := writeClaudeFixture(t,
		`{"type":"system","subtype":"session_state_changed","state":"running","session_id":"s"}`,
		`{"type":"command_lifecycle","command_uuid":"{{COMMAND_UUID}}","state":"started","session_id":"s"}`,
		`{"type":"system","subtype":"init","session_id":"s"}`,
		`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"call-async","content":{"status":"async_launched"}}]},"session_id":"s"}`,
		`{"type":"system","subtype":"task_notification","task_id":"other","tool_use_id":"call-other","status":"completed","session_id":"s"}`,
		`{"type":"result","subtype":"success","is_error":false,"result":"waiting","session_id":"s"}`,
		`{"type":"system","subtype":"session_state_changed","state":"idle","session_id":"s"}`,
	)
	res := claudeReplayRun{cliVersion: "2.1.346", fixtures: []string{fixture}}.execute(t)
	if res.Status != "failed" || !strings.Contains(res.Error, "async background task") {
		t.Fatalf("result = %+v, want the async launch guard", res)
	}
}

// A notification turn that gives no text answers with no text: it must not
// inherit the first turn's "waiting", which the daemon held back while the
// background command ran.
func TestClaudeNotificationTurnWithoutTextDoesNotInheritAnswer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake CLI fixture is POSIX-oriented")
	}
	data, err := os.ReadFile(claudeFixtureEndsAfterResult)
	if err != nil {
		t.Fatal(err)
	}
	body := strings.ReplaceAll(string(data), `"collected"`, `""`)
	for _, pooled := range []bool{false, true} {
		run := claudeReplayRun{cliVersion: "2.1.346", fixtures: []string{writeClaudeFixture(t, body)}}
		if pooled {
			run.pool = newTestClaudePool(t)
		}
		res := run.execute(t)
		if res.Status != "completed" || res.Output != "" {
			t.Errorf("pooled=%t: got status=%s, output=%q, want completed with empty output", pooled, res.Status, res.Output)
		}
	}
}

// claudeChanPipe records each stdin write.
type claudeChanPipe chan string

func (w claudeChanPipe) Write(b []byte) (int, error) { w <- string(b); return len(b), nil }
func (w claudeChanPipe) Close() error                { return nil }

// The outcome is frozen at the event that makes a turn done. On a pooled
// process an event the reader delivers right after, before Execute's lifecycle
// has detached the turn, is handled as detached: tools are denied, prompts
// blocked. A one-shot turn stays attached to keep streaming, but answers the
// same way, and its stdin is already closing. Either way a late result cannot
// replace the answer. Routing events back to back makes the window
// deterministic.
func TestClaudeEventsAfterDoneAreHandledAsDetached(t *testing.T) {
	for _, tc := range []struct{ name, event, want string }{
		{"tool", `{"type":"control_request","request_id":"late","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"echo hello"}}}`, `"behavior":"deny"`},
		{"prompt", `{"type":"control_request","request_id":"late","request":{"subtype":"hook_callback","callback_id":"multica-supplement-UserPromptSubmit","input":{"hook_event_name":"UserPromptSubmit","prompt":"late"}}}`, `"decision":"block"`},
		{"result", `{"type":"result","subtype":"success","is_error":false,"result":"LATE","session_id":"s"}`, ""},
	} {
		for _, pooled := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/pooled=%t", tc.name, pooled), func(t *testing.T) {
				out := make(claudeChanPipe, 1)
				logger := slog.New(slog.NewTextHandler(io.Discard, nil))
				p := &claudeProcess{pooled: pooled, logger: logger, inputWriter: &claudeInputWriter{w: out}, cmd: &exec.Cmd{Process: &os.Process{}}}
				// There is no OS process in this test.
				p.closeOnce.Do(func() {})
				ch := make(chan Message, 16)
				turn := &claudeTurn{backend: &claudeBackend{cfg: Config{Logger: logger}}, proc: p, msgCh: ch, coalescer: newClaudeStreamCoalescer(ch, nil), resultCh: make(chan struct{}), ownCommandStarted: true, initializer: newClaudeSupplementSession(t.Context())}
				p.setActiveTurn(turn)
				p.route(claudeSDKMessage{Type: "system", Subtype: "session_state_changed", State: "running"})
				p.route(claudeSDKMessage{Type: "result", Subtype: "success", ResultText: "original", SessionID: "s"})
				p.route(claudeSDKMessage{Type: "system", Subtype: "session_state_changed", State: "idle"})
				select {
				case <-turn.resultCh:
				default:
					t.Fatal("expected terminal signal")
				}
				var m claudeSDKMessage
				if err := json.Unmarshal([]byte(tc.event), &m); err != nil {
					t.Fatal(err)
				}
				p.route(m)
				turn.controlWrites.Wait()
				if turn.finalResultText != "original" {
					t.Errorf("final output overwritten by %q", turn.finalResultText)
				}
				if tc.want == "" {
					return
				}
				wait := 2 * time.Second
				if !pooled {
					wait = 200 * time.Millisecond
				}
				select {
				case reply := <-out:
					if !strings.Contains(reply, tc.want) {
						t.Errorf("want %s, got %s", tc.want, reply)
					}
				case <-time.After(wait):
					// A one-shot turn closed stdin at done, so the CLI reads
					// EOF instead of a reply; nothing it asked for may run.
					if pooled {
						t.Error("no response")
					}
				}
			})
		}
	}
}

// A one-shot process keeps streaming until it exits, but what it emits after
// the turn was done does not change the outcome: not the fallback answer, not
// the background-work guard. A pooled process detaches the turn at done.
func TestClaudeEventsAfterDoneDoNotChangeOutcome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake CLI fixture is POSIX-oriented")
	}
	for _, tc := range []struct{ name, result, late string }{
		{"late init clears fallback", "", `{"type":"system","subtype":"init","session_id":"s"}`},
		{"late assistant replaces fallback", "", `{"type":"assistant","message":{"id":"m2","role":"assistant","content":[{"type":"text","text":"LATE"}]}}`},
		{"late notification changes status", "original", `{"type":"system","subtype":"task_notification","task_id":"late","status":"completed","session_id":"s"}`},
	} {
		for _, pooled := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/pooled=%t", tc.name, pooled), func(t *testing.T) {
				fixture := writeClaudeFixture(t,
					`{"type":"system","subtype":"session_state_changed","state":"running","session_id":"s"}`,
					`{"type":"command_lifecycle","command_uuid":"{{COMMAND_UUID}}","state":"started","session_id":"s"}`,
					`{"type":"system","subtype":"init","session_id":"s"}`,
					`{"type":"assistant","message":{"id":"m1","role":"assistant","content":[{"type":"text","text":"original"}]}}`,
					`{"type":"result","subtype":"success","is_error":false,"result":"`+tc.result+`","session_id":"s"}`,
					`{"type":"command_lifecycle","command_uuid":"{{COMMAND_UUID}}","state":"completed","session_id":"s"}`,
					`{"type":"system","subtype":"session_state_changed","state":"idle","session_id":"s"}`,
					tc.late)
				run := claudeReplayRun{cliVersion: "2.1.346", fixtures: []string{fixture}}
				if pooled {
					run.pool = newTestClaudePool(t)
				}
				res := run.execute(t)
				if res.Status != "completed" || res.Output != "original" {
					t.Errorf("got %s %q, error=%q; want completed with the original answer", res.Status, res.Output, res.Error)
				}
			})
		}
	}
}

// A process tainted after the warm pool handed it out is not attached: the
// run resumes on a fresh process instead of one that is being stopped.
func TestClaudeAttachRefusesTaintedProcess(t *testing.T) {
	t.Parallel()
	p := &claudeProcess{}
	turn := &claudeTurn{}
	if !p.attach(turn) || p.activeTurn != turn {
		t.Fatal("a clean process must take the turn")
	}
	p.setActiveTurn(nil)
	p.tainted.Store(true)
	if p.attach(turn) || p.activeTurn != nil {
		t.Fatal("a tainted process must not take the turn")
	}
}
