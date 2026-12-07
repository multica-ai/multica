package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// commandcodeBackend drives the Command Code CLI's headless NDJSON protocol:
// `cmdc -p --output-format json --yolo`, the task prompt on stdin, `event`
// frames during the run and exactly one terminal `result` line. Prompt-off-argv
// is the same invariant every stdin-driven backend here keeps: a Multica prompt
// carries the workspace brief and skills and routinely clears the Windows
// CreateProcess command-line limit (see ErrArgvLimitExceeded), and keeping it
// out of argv also keeps it out of process listings.
type commandcodeBackend struct {
	cfg Config
}

// commandcodeBlockedArgs are the flags the daemon owns. `-p`, `--output-format`
// and `--yolo` ARE the transport: without --yolo a headless cmdc refuses to
// write files or run shell commands, so a custom_args override that dropped it
// would silently turn every task into a no-op. Model, effort and resume are
// per-task selections from Multica, so a machine-wide default must not outvote
// them.
var commandcodeBlockedArgs = map[string]blockedArgMode{
	"-p":                             blockedStandalone,
	"--print":                        blockedStandalone,
	"--output-format":                blockedWithValue,
	"--yolo":                         blockedStandalone,
	"--dangerously-skip-permissions": blockedStandalone,
	"--resume":                       blockedWithValue,
	"-m":                             blockedWithValue,
	"--model":                        blockedWithValue,
	"--effort":                       blockedWithValue,
	// --continue resumes the most recently used session in the workdir, which
	// is not this task's conversation. Every task owns its explicit session
	// pointer, and the daemon writes into a workdir reused across turns, so
	// letting a custom arg pick "whatever ran last" would silently continue
	// someone else's thread.
	"--continue": blockedStandalone,
}

// buildCommandCodeArgs assembles the argv for one headless cmdc invocation. The
// prompt is deliberately absent: it is written to stdin in Execute.
func buildCommandCodeArgs(opts ExecOptions, logger *slog.Logger) []string {
	args := []string{"-p", "--output-format", "json", "--yolo"}
	if opts.Model != "" {
		args = append(args, "--model", opts.Model)
	}
	if opts.ThinkingLevel != "" {
		// `--effort` is part of cmdc's own contract, but neither its docs nor
		// its output publish the accepted vocabulary, so nothing here can
		// validate a token and this backend registers no picker (see
		// providerThinkingEnums). The flag is still injected when a caller has
		// a level, because dropping a value the CLI understands would be worse
		// than letting cmdc reject one it does not.
		args = append(args, "--effort", opts.ThinkingLevel)
	}
	if opts.ResumeSessionID != "" {
		args = append(args, "--resume", opts.ResumeSessionID)
	}
	args = append(args, filterCustomArgs(opts.ExtraArgs, commandcodeBlockedArgs, logger)...)
	args = append(args, filterCustomArgs(opts.CustomArgs, commandcodeBlockedArgs, logger)...)
	return args
}

// CommandCodeExitFailureReason returns the documented meaning of a cmdc process
// exit code, or "" for 0 and for any code the CLI does not define (including
// the -1 streamProcessExitCode reports for a signalled process).
//
// It is exported because the meaning is the CLI's own vocabulary, not the
// daemon's: the backend folds it into Result.Error so the shared
// taskfailure.Classify path sees it, and any other caller holding an exit code
// can ask the same question instead of re-deriving the table.
func CommandCodeExitFailureReason(code int) string {
	switch code {
	case 0:
		return ""
	case 1:
		return "general error"
	case 3:
		return "not authenticated: log in with `cmdc` or set COMMAND_CODE_API_KEY"
	case 4:
		return "permission denied by the runtime"
	case 5:
		return "rate limited by the provider"
	case 6:
		return "network failure"
	case 7:
		return "provider API server error"
	case 8:
		return "reached its turn limit"
	case 9:
		return "the model produced no response"
	case 10:
		return "insufficient credits"
	case 130:
		return "interrupted"
	default:
		return ""
	}
}

func (b *commandcodeBackend) Execute(ctx context.Context, prompt string, opts ExecOptions) (*Session, error) {
	// cmdc has no documented MCP channel in its headless contract, so a managed
	// agent config cannot be delivered. Refusing beats launching without the
	// servers the agent's tools expect.
	if hasManagedMcpConfig(opts.McpConfig) {
		return nil, fmt.Errorf("commandcode does not support Multica-managed MCP configuration; configure MCP servers in cmdc itself")
	}
	execName := b.cfg.ExecutablePath
	if execName == "" {
		execName = "cmdc"
	}
	lookedUp, err := exec.LookPath(execName)
	if err != nil {
		return nil, fmt.Errorf("commandcode executable not found at %q: %w", execName, err)
	}
	timeout := opts.Timeout
	runCtx, cancel := runContext(ctx, timeout)
	args := buildCommandCodeArgs(opts, b.cfg.Logger)

	cmd := b.cfg.commandAt(lookedUp).exec(runCtx, args...)
	hideAgentWindow(cmd)
	b.cfg.logAgentCommandWithPrompt(cmd, newAgentCommandLogArgs(args), len(prompt))
	// newRuntimeCmd already kills the whole process group on cancellation; this
	// is the hard backstop for a descendant that keeps the output pipes open
	// after the leader is gone, matching claude and opencode.
	cmd.WaitDelay = 10 * time.Second
	if opts.Cwd != "" {
		cmd.Dir = opts.Cwd
	}
	cmd.Env = buildEnv(b.cfg.Env)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("commandcode stdout pipe: %w", err)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("commandcode stdin pipe: %w", err)
	}
	var closeStdinOnce sync.Once
	closeStdin := func() { closeStdinOnce.Do(func() { _ = stdin.Close() }) }
	stderrBuf := newStderrTail(newLogWriter(b.cfg.Logger, "[commandcode:stderr] "), agentStderrTailBytes)
	cmd.Stderr = stderrBuf

	if err := startOwnedProcessTree(cmd, b.cfg.Logger); err != nil {
		closeStdin()
		cancel()
		return nil, fmt.Errorf("start commandcode: %w", err)
	}
	if opts.MaxTurns > 0 {
		// cmdc enforces its own turn budget (reported as subtype "max_turns")
		// and documents no flag to set it.
		b.cfg.Logger.Warn("commandcode does not accept a turn-limit flag; ignoring", "maxTurns", opts.MaxTurns)
	}
	b.cfg.Logger.Info("commandcode started", "pid", cmd.Process.Pid, "cwd", opts.Cwd, "model", opts.Model)

	// Write the prompt from its own goroutine so it cannot deadlock against the
	// stdout reader: a prompt larger than the OS pipe buffer blocks mid-write
	// until the child drains it, and the child cannot drain while nobody is
	// reading its stdout. Closing stdin is what ends the prompt — cmdc reads it
	// to EOF — so every path closes it.
	writeErrCh := make(chan error, 1)
	go func() {
		_, err := io.WriteString(stdin, prompt)
		closeStdin()
		writeErrCh <- err
	}()

	msgCh := make(chan Message, 256)
	resCh := make(chan Result, 1)
	run := &commandcodeBackend{cfg: b.cfg}
	go func() {
		defer cancel()
		defer close(msgCh)
		defer close(resCh)
		started := time.Now()
		go func() {
			<-runCtx.Done()
			// Release a prompt write still blocked on a full pipe, and unblock
			// the scanner when a descendant outlives the group kill.
			closeStdin()
			_ = stdout.Close()
		}()

		state := commandcodeStreamState{model: opts.Model}
		scanErr := run.scanStream(stdout, msgCh, &state)
		if scanErr != nil {
			_ = stdout.Close()
		}
		exitErr := cmd.Wait()
		releaseProcessGroup(cmd)
		duration := time.Since(started)
		writeErr := <-writeErrCh

		// Fold the CLI's documented exit code into the process error before the
		// shared terminal contract formats it, so "exit status 6" reads as a
		// network failure rather than an anonymous crash. %w keeps errors.As
		// working for callers that still want the *exec.ExitError.
		if exitErr != nil {
			if reason := CommandCodeExitFailureReason(streamProcessExitCode(exitErr)); reason != "" {
				exitErr = fmt.Errorf("%w (%s)", exitErr, reason)
			}
		}
		state.scanErr = scanErr
		status, output, errMsg := finalizeStreamResult("commandcode", timeout, runCtx.Err(), writeErr, exitErr, state.sessionID, state.terminal(), "")
		if errMsg != "" {
			errMsg = sanitizeAgentDiagnostic(withAgentStderr(errMsg, "commandcode", stderrBuf.Tail()))
		}
		logStreamProtocolObservation(b.cfg.Logger, streamProtocolObservation{
			provider: "commandcode", cliVersion: b.cfg.CLIVersion, model: state.model,
			exitCode: streamProcessExitCode(exitErr), eventCount: state.frameCount,
			invalidEventCount: state.invalidFrameCount, toolUseCount: state.toolUseCount,
			sawResult: state.sawResult, resultIsError: state.resultIsError,
			resultBytes: len(state.finalText), lastAssistantBytes: len(state.lastAssistantText),
			scannerError: scanErr != nil, lastEventType: state.lastFrameType,
			unhandledEventTypeCount: state.unhandledFrameCount,
			unhandledEventTypes:     strings.Join(state.unhandledFrameTypes, ","),
		})
		b.cfg.Logger.Info("commandcode finished", "pid", cmd.Process.Pid, "status", status, "duration", duration.Round(time.Millisecond).String())

		var usage map[string]TokenUsage
		if state.hasUsage {
			model := state.model
			if model == "" {
				model = "unknown"
			}
			usage = map[string]TokenUsage{model: state.usage}
		}
		resCh <- Result{
			Status: status, Output: output, Error: errMsg,
			DurationMs: duration.Milliseconds(),
			// Only an ID the CLI actually reported proves a session exists. The
			// contract makes sessionId optional: a run that fails during setup
			// (auth, bad input) reports subtype "error" with no id at all.
			SessionID: state.sessionID,
			Usage:     usage,
		}
	}()
	return &Session{Messages: msgCh, Result: resCh}, nil
}

// ── NDJSON stream ──

// commandcodeFrame is one NDJSON line. `event` frames carry a provider event
// body; the single terminal `result` line carries the outcome. sessionId and
// stopReason are optional on that line, which is why they are plain strings
// here: a run that fails before it has a session reports neither, and indexing
// them as required would panic exactly on the failure path.
type commandcodeFrame struct {
	Type       string            `json:"type"`
	Event      json.RawMessage   `json:"event"`
	Subtype    string            `json:"subtype"`
	SessionID  string            `json:"sessionId"`
	StopReason string            `json:"stopReason"`
	FinalText  string            `json:"finalText"`
	Usage      *commandcodeUsage `json:"usage"`
}

// commandcodeEvent is the body of an `event` frame. Only the terminal result
// line decides the outcome, so this vocabulary is read for transcript richness
// only: an unrecognised event type is ignored (forward compatible), and a field
// name we guessed wrong can thin the live transcript but can never change a
// run's status.
type commandcodeEvent struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Delta     string          `json:"delta"`
	Message   string          `json:"message"`
	Tool      string          `json:"tool"`
	Name      string          `json:"name"`
	CallID    string          `json:"callId"`
	ID        string          `json:"id"`
	Input     json.RawMessage `json:"input"`
	Output    json.RawMessage `json:"output"`
	Status    string          `json:"status"`
	SessionID string          `json:"sessionId"`
}

// commandcodeUsage accepts both spellings of each token counter. The CLI's
// frames are camelCase while every other stream-json agent in this package
// reports snake_case, and a dropped counter is a billing gap rather than a
// crash, so both are read instead of picking one.
type commandcodeUsage struct {
	InputTokens          int64 `json:"input_tokens"`
	OutputTokens         int64 `json:"output_tokens"`
	CacheReadInputTokens int64 `json:"cache_read_input_tokens"`
	CacheCreationTokens  int64 `json:"cache_creation_input_tokens"`
	InputTokensCamel     int64 `json:"inputTokens"`
	OutputTokensCamel    int64 `json:"outputTokens"`
	CacheReadCamel       int64 `json:"cacheReadInputTokens"`
	CacheWriteCamel      int64 `json:"cacheWriteInputTokens"`
}

// tokenUsage normalizes the reported counters into TokenUsage, whose buckets
// are mutually exclusive, and reports whether anything was reported at all.
func (u commandcodeUsage) tokenUsage() (TokenUsage, bool) {
	in := max(u.InputTokens, u.InputTokensCamel)
	out := max(u.OutputTokens, u.OutputTokensCamel)
	read := max(u.CacheReadInputTokens, u.CacheReadCamel)
	write := max(u.CacheCreationTokens, u.CacheWriteCamel)
	// Providers of this shape report cache reads inside the input count; keep
	// the buckets disjoint the way TokenUsage documents them.
	if read > 0 && in >= read {
		in -= read
	}
	usage := TokenUsage{InputTokens: in, OutputTokens: out, CacheReadTokens: read, CacheWriteTokens: write}
	return usage, usage != TokenUsage{}
}

// commandcodeStreamState accumulates one run's frame-by-frame observations.
type commandcodeStreamState struct {
	model               string
	sessionID           string
	stopReason          string
	lastAssistantText   string
	finalText           string
	terminalReason      string
	usage               TokenUsage
	hasUsage            bool
	scanErr             error
	sawResult           bool
	resultIsError       bool
	lastFrameType       string
	unhandledFrameTypes []string
	frameCount          int
	invalidFrameCount   int
	toolUseCount        int
	unhandledFrameCount int
}

// terminal projects the accumulated state onto the shared stream-json terminal
// contract. finalizeStreamResult owns the failure precedence (deadline,
// cancellation, exit status, missing result), so this only reports what the
// stream said.
func (s *commandcodeStreamState) terminal() streamTerminalState {
	return streamTerminalState{
		lastAssistantText:   s.lastAssistantText,
		finalResultText:     s.finalText,
		sawResult:           s.sawResult,
		resultIsError:       s.resultIsError,
		terminalReasonError: s.terminalReason,
		scanErr:             s.scanErr,
	}
}

func (b *commandcodeBackend) scanStream(r io.Reader, ch chan<- Message, state *commandcodeStreamState) error {
	scanner := newAgentStreamScanner(r)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var frame commandcodeFrame
		if err := json.Unmarshal([]byte(line), &frame); err != nil {
			state.invalidFrameCount++
			continue
		}
		state.frameCount++
		state.lastFrameType = frame.Type
		switch frame.Type {
		case "event":
			state.handleEvent(frame.Event, ch)
		case "result":
			state.handleResult(frame)
		default:
			// Forward compatible: the CLI may add frame kinds, and a frame we
			// do not understand is not evidence that anything went wrong. The
			// terminal result line is what decides the run.
			state.unhandledFrameCount++
			if len(state.unhandledFrameTypes) < 8 {
				state.unhandledFrameTypes = append(state.unhandledFrameTypes, frame.Type)
			}
		}
	}
	return scanner.Err()
}

func (s *commandcodeStreamState) handleEvent(raw json.RawMessage, ch chan<- Message) {
	if len(raw) == 0 {
		s.invalidFrameCount++
		return
	}
	var event commandcodeEvent
	if err := json.Unmarshal(raw, &event); err != nil {
		s.invalidFrameCount++
		return
	}
	if event.SessionID != "" {
		s.sessionID = event.SessionID
	}
	switch strings.ToLower(strings.ReplaceAll(event.Type, "-", "_")) {
	case "text", "text_delta", "delta":
		text := event.Text
		if text == "" {
			text = event.Delta
		}
		if text == "" {
			return
		}
		// resolveFallback drops narration that preceded a tool call, so a
		// successful run with no finalText cannot hand a mid-run aside to the
		// user as the answer (#6006).
		s.lastAssistantText = assistantTurn{text: text, understood: true}.resolveFallback(s.lastAssistantText)
		trySend(ch, Message{Type: MessageText, Content: text, SessionID: s.sessionID})
	case "thinking", "reasoning":
		if text := firstNonEmpty(event.Text, event.Delta); text != "" {
			trySend(ch, Message{Type: MessageThinking, Content: text})
		}
	case "tool_use", "tool_call":
		s.toolUseCount++
		s.lastAssistantText = assistantTurn{toolUses: 1, understood: true}.resolveFallback(s.lastAssistantText)
		trySend(ch, Message{
			Type:      MessageToolUse,
			Tool:      firstNonEmpty(event.Tool, event.Name),
			CallID:    firstNonEmpty(event.CallID, event.ID),
			Input:     commandcodeJSONObject(event.Input),
			SessionID: s.sessionID,
		})
	case "tool_result", "tool_output":
		trySend(ch, Message{
			Type:   MessageToolResult,
			Tool:   firstNonEmpty(event.Tool, event.Name),
			CallID: firstNonEmpty(event.CallID, event.ID),
			Output: commandcodeJSONText(event.Output),
		})
	case "error":
		msg := firstNonEmpty(event.Message, event.Text)
		if msg == "" {
			msg = "commandcode reported an error event"
		}
		trySend(ch, Message{Type: MessageError, Content: sanitizeAgentDiagnostic(msg)})
	case "status", "init", "session_start", "session":
		status := event.Status
		if status == "" {
			status = "running"
		}
		trySend(ch, Message{Type: MessageStatus, Status: status, SessionID: s.sessionID})
	}
}

// handleResult applies the single terminal result line.
func (s *commandcodeStreamState) handleResult(frame commandcodeFrame) {
	if s.sawResult {
		// The contract says exactly one result line. A duplicate must not
		// overwrite the first authoritative outcome.
		return
	}
	s.sawResult = true
	if frame.SessionID != "" {
		s.sessionID = frame.SessionID
	}
	s.stopReason = frame.StopReason
	if frame.Usage != nil {
		if usage, ok := frame.Usage.tokenUsage(); ok {
			s.usage, s.hasUsage = usage, true
		}
	}
	switch frame.Subtype {
	case "success":
		s.finalText = frame.FinalText
	case "error":
		// finalizeStreamResult supplies the "returned an error result without
		// details" wording when finalText is empty, which is the common shape
		// for a run that died during setup.
		s.resultIsError = true
		s.finalText = frame.FinalText
	case "max_turns":
		// The CLI's own turn cap is a Multica-visible failure, not a quiet
		// success: the task did not finish the work it was given.
		s.terminalReason = "commandcode reached its iteration limit (max_turns)"
		if s.stopReason != "" {
			s.terminalReason += ": " + s.stopReason
		}
	default:
		// Only "success" completes. An unrecognised subtype is a stop reason we
		// cannot vouch for, so it fails closed instead of being reported as a
		// finished task.
		s.terminalReason = fmt.Sprintf("commandcode returned an unrecognised result subtype %q", frame.Subtype)
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func commandcodeJSONObject(raw json.RawMessage) map[string]any {
	if len(raw) == 0 {
		return nil
	}
	var object map[string]any
	if json.Unmarshal(raw, &object) != nil {
		return nil
	}
	return object
}

func commandcodeJSONText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	return string(raw)
}
