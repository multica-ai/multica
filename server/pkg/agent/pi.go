package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// piBackend implements Backend by spawning the Pi CLI in non-interactive
// JSON mode (or RPC mode for negotiated steering) and parsing its event
// stream on stdout.
//
// It also backs the "omp" (oh-my-pi) provider — omp is a separate CLI
// (https://omp.sh) that is a drop-in fork of pi and speaks the same JSON
// event protocol. The daemon probes a separate `omp` binary and registers
// it under the "omp" key; piBackend uses defaultExecutable so the fallback
// binary name matches the provider key (pi → "pi", omp → "omp") when
// cfg.ExecutablePath is empty.
type piBackend struct {
	cfg               Config
	defaultExecutable string
	// providerLabel is the human-facing name used in log messages and error
	// strings ("pi" or "omp"). Defaults to "pi" when empty so existing callers
	// that construct piBackend directly (tests) keep their original output.
	providerLabel string
	// turnErrorGrace overrides the silence window after a turn-level provider
	// error. Production uses defaultPiTurnErrorGrace; tests shorten it without
	// changing concurrent executions through package-global state.
	turnErrorGrace time.Duration
	terminateGrace time.Duration
	// settledExitGrace overrides defaultPiSettledExitGrace in tests.
	settledExitGrace time.Duration
	// Tests inject unsupported kernels per backend without changing global state.
	cleanupPreflight func() error
}

var (
	piControlTokenRE = regexp.MustCompile(`<\|[A-Za-z0-9_-]+>[A-Za-z0-9_-]*|<[A-Za-z0-9_-]+\|>`)
)

// defaultPiTurnErrorGrace is the recovery window Pi gets after reporting a
// provider error without exiting. Pi reports the same turn_end stopReason
// before automatic retries, so the error cannot be treated as terminal at
// once. Ten minutes matches the existing provider-specific semantic-idle
// precedent while remaining far below the daemon's two-hour fallback.
const defaultPiTurnErrorGrace = 10 * time.Minute

const piExitPipeDrainGrace = 250 * time.Millisecond

// defaultPiSettledExitGrace is how long Pi may take to exit after a settled
// run. Pi then waits for extension session_shutdown handlers, MCP servers and
// credential writes without a limit of its own, and in print mode anything an
// extension leaves open keeps the process alive. The grace must outlast an
// OAuth refresh, which Pi allows 15 seconds per request: stopping Pi after the
// server rotated a refresh token but before Pi saved it signs the user out.
const defaultPiSettledExitGrace = 30 * time.Second

// piTurnErrorGuard owns the only timer associated with a pending Pi turn
// error. The stream goroutine records protocol activity; the timer callback
// invokes the execution's bounded stop path after re-checking the state. It
// never emits a Message, so observing the provider error cannot refresh the
// daemon's independent lastActivityAt watchdog clock.
type piTurnErrorGuard struct {
	mu            sync.Mutex
	grace         time.Duration
	expireRun     func()
	timer         *time.Timer
	generation    uint64
	lastError     string
	inFlightTools int
	graceExpired  bool
	terminal      bool
	stopped       bool
}

func newPiTurnErrorGuard(grace time.Duration, expireRun func()) *piTurnErrorGuard {
	return &piTurnErrorGuard{grace: grace, expireRun: expireRun}
}

// piSettledExitGuard bounds the wait between the end of a run and the exit of
// the process that ran it. The run's outcome is already known by then, so
// expiry stops the process without changing that outcome.
type piSettledExitGuard struct {
	mu      sync.Mutex
	grace   time.Duration
	stopRun func()
	timer   *time.Timer
	expired bool
}

func newPiSettledExitGuard(grace time.Duration, stopRun func()) *piSettledExitGuard {
	return &piSettledExitGuard{grace: grace, stopRun: stopRun}
}

// arm starts the grace once; later output does not extend it.
func (g *piSettledExitGuard) arm() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.timer != nil || g.expired {
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(g.grace, func() {
		g.mu.Lock()
		current := g.timer == timer
		if current {
			g.expired = true
		}
		g.mu.Unlock()
		if current {
			g.stopRun()
		}
	})
	g.timer = timer
}

func (g *piSettledExitGuard) disarm() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.timer != nil {
		g.timer.Stop()
		g.timer = nil
	}
}

// finish stops the guard and reports whether it had to stop the process.
func (g *piSettledExitGuard) finish() bool {
	g.disarm()
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.expired
}

// closePiReadPipe interrupts a scanner/copy blocked in Read before releasing
// the adapter's descriptor. The deadline matters on Unix, where Close from a
// different goroutine need not interrupt a syscall already in the kernel.
func closePiReadPipe(pipe io.ReadCloser) {
	if deadlinePipe, ok := pipe.(interface{ SetReadDeadline(time.Time) error }); ok {
		_ = deadlinePipe.SetReadDeadline(time.Now())
	}
	_ = pipe.Close()
}

// observeEvent records a parseable Pi protocol event. Recovery events clear a
// stale provider error; every other event gives an unresolved error a fresh
// grace window. Tool accounting is kept inside the adapter so an error timer
// can never terminate a tool that is still in flight.
func (g *piTurnErrorGuard) observeEvent(eventType string) {
	if eventType == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped {
		return
	}

	switch eventType {
	case "turn_start", "auto_retry_start":
		g.clearErrorLocked()
		return
	case "tool_execution_start":
		g.inFlightTools++
	case "tool_execution_end":
		if g.inFlightTools > 0 {
			g.inFlightTools--
		}
	}
	g.rearmLocked()
}

func (g *piTurnErrorGuard) record(errText string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped {
		return
	}
	g.lastError = errText
	g.rearmLocked()
}

func (g *piTurnErrorGuard) clear() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped {
		return
	}
	g.clearErrorLocked()
}

func (g *piTurnErrorGuard) clearErrorLocked() {
	g.lastError = ""
	g.generation++
	if g.timer != nil {
		g.timer.Stop()
		g.timer = nil
	}
}

func (g *piTurnErrorGuard) rearmLocked() {
	if g.lastError == "" || g.stopped {
		return
	}
	g.generation++
	generation := g.generation
	if g.timer != nil {
		g.timer.Stop()
	}
	g.timer = time.AfterFunc(g.grace, func() {
		g.expire(generation)
	})
}

func (g *piTurnErrorGuard) expire(generation uint64) {
	g.mu.Lock()
	if g.stopped || generation != g.generation || g.lastError == "" {
		g.mu.Unlock()
		return
	}
	g.timer = nil
	if g.inFlightTools > 0 {
		g.mu.Unlock()
		return
	}
	g.graceExpired = true
	g.stopped = true
	expireRun := g.expireRun
	g.mu.Unlock()

	// The callback owns both process-tree cancellation and the adapter's local
	// pipes. terminal remains false until the result goroutine has escaped its
	// scanner/Wait path and can publish a Result, so a liveness watcher can never
	// mistake "we decided to stop" for "finalization is guaranteed to finish".
	expireRun()
}

func (g *piTurnErrorGuard) finish() (lastError string, graceExpired bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.stopped = true
	g.generation++
	if g.timer != nil {
		g.timer.Stop()
		g.timer = nil
	}
	return g.lastError, g.graceExpired
}

func (g *piTurnErrorGuard) markTerminal() {
	g.mu.Lock()
	g.terminal = true
	g.mu.Unlock()
}

func (g *piTurnErrorGuard) terminalObserved() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.terminal
}

func stripPiToolCallMarkup(s string) string {
	s = stripPiStructuredToolMarkup(s)
	return piControlTokenRE.ReplaceAllString(s, "")
}

func drainPiTextBuffer(buf *strings.Builder, delta string) string {
	buf.WriteString(delta)
	emit, pending := drainPiSanitizedText(buf.String())
	buf.Reset()
	buf.WriteString(pending)
	return emit
}

func flushPiTextBuffer(buf *strings.Builder) string {
	s := buf.String()
	buf.Reset()
	emit, pending := drainPiSanitizedText(s)
	emit += piControlTokenRE.ReplaceAllString(pending, "")
	return emit
}

func drainPiSanitizedText(s string) (string, string) {
	var out strings.Builder
	for i := 0; i < len(s); {
		start, prefixLen := nextPiToolMarkupPrefix(s, i)
		if start == -1 {
			safeLen := safePiTextEmitLen(s[i:])
			out.WriteString(s[i : i+safeLen])
			return piControlTokenRE.ReplaceAllString(out.String(), ""), s[i+safeLen:]
		}
		out.WriteString(s[i:start])
		end, ok := scanPiToolMarkupEnd(s, start+prefixLen)
		if !ok {
			return piControlTokenRE.ReplaceAllString(out.String(), ""), s[start:]
		}
		i = end
	}
	return piControlTokenRE.ReplaceAllString(out.String(), ""), ""
}

func stripPiStructuredToolMarkup(s string) string {
	var out strings.Builder
	for i := 0; i < len(s); {
		start, prefixLen := nextPiToolMarkupPrefix(s, i)
		if start == -1 {
			out.WriteString(s[i:])
			break
		}
		out.WriteString(s[i:start])
		end, ok := scanPiToolMarkupEnd(s, start+prefixLen)
		if !ok {
			out.WriteString(s[start:])
			break
		}
		i = end
	}
	return out.String()
}

func safePiTextEmitLen(s string) int {
	hold := 0
	for _, prefix := range []string{"call:", "response:"} {
		for n := 1; n < len(prefix) && n <= len(s); n++ {
			if strings.HasSuffix(s, prefix[:n]) && n > hold {
				hold = n
			}
		}
	}
	if i := strings.LastIndexByte(s, '<'); i >= 0 && looksLikePiControlTokenPrefix(s[i:]) {
		if len(s)-i > hold {
			hold = len(s) - i
		}
	}
	return len(s) - hold
}

func looksLikePiControlTokenPrefix(s string) bool {
	if len(s) == 0 || s[0] != '<' || len(s) > 64 {
		return false
	}
	for i := 1; i < len(s); i++ {
		b := s[i]
		if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '-' || b == '|' || b == '>' {
			continue
		}
		return false
	}
	return true
}

func nextPiToolMarkupPrefix(s string, from int) (int, int) {
	best := -1
	bestLen := 0
	for _, prefix := range []string{"call:", "response:"} {
		if i := strings.Index(s[from:], prefix); i >= 0 {
			abs := from + i
			if best == -1 || abs < best {
				best = abs
				bestLen = len(prefix)
			}
		}
	}
	return best, bestLen
}

func scanPiToolMarkupEnd(s string, i int) (int, bool) {
	nameStart := i
	for i < len(s) && isPiToolNameByte(s[i]) {
		i++
	}
	if i == nameStart || i >= len(s) || s[i] != '{' {
		return 0, false
	}

	const quoteMarker = `<|"|>`
	depth := 0
	inQuote := false
	for i < len(s) {
		if strings.HasPrefix(s[i:], quoteMarker) {
			inQuote = !inQuote
			i += len(quoteMarker)
			continue
		}

		if !inQuote {
			switch s[i] {
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					i++
					if strings.HasPrefix(s[i:], "<tool_call|>") {
						i += len("<tool_call|>")
					}
					return i, true
				}
			}
		}
		i++
	}
	return 0, false
}

func isPiToolNameByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '-'
}

func (b *piBackend) Execute(ctx context.Context, prompt string, opts ExecOptions) (*Session, error) {
	label := b.providerLabel
	if label == "" {
		label = "pi"
	}
	// Pi trims piped stdin before building its initial message. Reject an empty
	// task here so whitespace-only input cannot turn into a successful process
	// with no turn, no output, and an empty session.
	if strings.TrimSpace(prompt) == "" {
		return nil, fmt.Errorf("%s prompt must not be empty", label)
	}

	execName := b.cfg.ExecutablePath
	if execName == "" {
		execName = b.defaultExecutable
	}
	if execName == "" {
		execName = "pi"
	}
	lookedUp, err := exec.LookPath(execName)
	if err != nil {
		return nil, fmt.Errorf("%s executable not found at %q: %w", label, execName, err)
	}
	checkCleanup := b.cleanupPreflight
	if checkCleanup == nil {
		checkCleanup = checkPiCleanupSupport
	}
	if err := checkCleanup(); err != nil {
		return nil, fmt.Errorf("%s process cleanup unavailable before start: %w", label, err)
	}

	// Use the same decision for argv, stdin framing and the live session.
	rpcMode := opts.EnableTaskSupplement && (label == "pi" ||
		(label == "omp" && b.cfg.BuiltinRuntime && SupportsTaskSupplement(label, b.cfg.CLIVersion)))
	opts.EnableTaskSupplement = rpcMode
	timeout := opts.Timeout

	// The persisted JSONL path is our opaque session identifier. OMP's
	// --session is strictly resume-only; let it create fresh sessions in a
	// private directory, then return the transcript it actually persisted.
	sessionPath := opts.ResumeSessionID
	var sessionDir string
	var sessionLock *os.File
	if label == "omp" && sessionPath == "" {
		dir, err := piSessionDir()
		if err != nil {
			return nil, fmt.Errorf("%s session directory: %w", label, err)
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("%s session directory: %w", label, err)
		}
		sessionDir, err = os.MkdirTemp(dir, "omp-")
		if err != nil {
			return nil, fmt.Errorf("%s session directory: %w", label, err)
		}
	} else {
		if sessionPath == "" {
			sessionPath, err = newPiSessionPath()
			if err != nil {
				return nil, fmt.Errorf("%s session path: %w", label, err)
			}
		}
		if label != "omp" {
			if err := ensurePiSessionFile(sessionPath); err != nil {
				return nil, fmt.Errorf("%s session file: %w", label, err)
			}
		}
		var locked bool
		sessionLock, locked, err = tryLockPiSessionFile(sessionPath)
		if err != nil {
			return nil, fmt.Errorf("%s session lock: %w", label, err)
		}
		if !locked {
			if opts.ResumeSessionID != "" {
				return piResumeFailureSession(Result{
					Status:                  "failed",
					Error:                   fmt.Sprintf("%s session file %q is already in use by another execution", label, sessionPath),
					ResumeRejectedTransient: true,
				}), nil
			}
			return nil, fmt.Errorf("%s session file %q is already in use", label, sessionPath)
		}
	}

	var replacementLock *os.File
	releaseSession := func() {
		releasePiSessionFileLock(replacementLock)
		replacementLock = nil
		releasePiSessionFileLock(sessionLock)
		sessionLock = nil
	}
	if label == "pi" && b.cfg.BuiltinRuntime && opts.ResumeSessionID != "" && opts.RelocatePiSessionCwd {
		replacementLock, err = relocatePiSessionCwd(sessionPath, opts.Cwd)
		if err != nil {
			releaseSession()
			// Relocation failed before launch, so the daemon can retry without the transcript.
			return piResumeFailureSession(Result{
				Status:         "failed",
				Error:          fmt.Sprintf("pi session working directory: %v", err),
				ResumeRejected: true,
			}), nil
		}
	}

	extensionPath, err := b.preparePiMcpExtension(opts.McpConfig)
	if err != nil {
		releaseSession()
		return nil, fmt.Errorf("%s mcp extension: %w", label, err)
	}
	// Execute owns the temp extension until the process is running. The
	// reader goroutine takes ownership after start so a launch failure still
	// deletes the directory, and a running process can read it until exit.
	releaseExtension := func() { removePiMcpExtension(extensionPath) }
	defer func() {
		if releaseExtension != nil {
			releaseExtension()
		}
	}()
	if extensionPath != "" {
		opts.piMcpExtensionPath = extensionPath
	}

	runCtx, cancel := runContext(ctx, timeout)
	processCtx, cancelProcess := context.WithCancel(runCtx)

	var args []string
	if label == "omp" {
		args = buildOmpArgs(sessionPath, sessionDir, opts, b.cfg.Logger)
	} else {
		args = buildPiArgs(sessionPath, opts, b.cfg.Logger)
	}
	// Pi natively expands a leading "/skill:<name> " in session.prompt, which
	// is exactly where both delivery modes land the task text (stdin in print
	// mode, a prompt command in RPC mode). omp shares this backend but never
	// command-dispatches the stdin prompt, and a custom runtime profile only
	// promises the JSON protocol, not the vendor binary's skill grammar — an
	// unexpanded token would reach the model as literal text. Both keep the
	// fallback prompt; only the built-in pi binary earns the native one.
	if label == "pi" && b.cfg.BuiltinRuntime && opts.SkillInvocation != nil {
		prompt = opts.SkillInvocation.piSkillPrompt(opts.PiSkillPaths, b.cfg.LaunchPrefix, opts.ExtraArgs, opts.CustomArgs)
	}
	cmd, _, _ := b.cfg.commandAt(execName).execVia(processCtx, choosePiInvocation, lookedUp, args, b.cfg.Logger)
	// The joined cleanup below owns TERM, escalation and pipe release.
	cmd.Cancel = func() error { return nil }
	hideAgentWindow(cmd)
	b.cfg.logAgentCommand(cmd, newAgentCommandLogArgs(args))
	cmd.WaitDelay = 10 * time.Second
	if opts.Cwd != "" {
		cmd.Dir = opts.Cwd
	}
	cmd.Env = buildEnv(b.cfg.Env)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		releaseSession()
		cancelProcess()
		cancel()
		return nil, fmt.Errorf("%s stdout pipe: %w", label, err)
	}
	// Print/JSON mode reads its initial prompt to EOF; RPC uses JSONL commands.
	// Keeping user-controlled text off argv prevents the npm PowerShell shim
	// from re-tokenising embedded quotes into CLI flags on Windows (#6457).
	// The explicit close remains part of the #2188 contract too: under systemd,
	// Pi has been observed to wait indefinitely when stdin never reaches EOF.
	stdin, err := cmd.StdinPipe()
	if err != nil {
		closePiReadPipe(stdout)
		releaseSession()
		cancelProcess()
		cancel()
		return nil, fmt.Errorf("%s stdin pipe: %w", label, err)
	}
	var supplements *piSupplementSession
	if rpcMode {
		supplements = newPiSupplementSession(stdin)
		if label == "omp" {
			supplements.ompMode = make(chan struct{}, 1)
		}
	}
	var closeStdinOnce sync.Once
	closeStdin := func() { closeStdinOnce.Do(func() { _ = stdin.Close() }) }
	// Watch stderr as well as log it. When Pi refuses a resume it exits before
	// emitting a single JSON event, so stderr is the only place the reason
	// exists and Result.ResumeRejected has nothing else to be built from. Own the
	// pipe directly instead of letting os/exec hide it behind a copy goroutine:
	// an escaped descendant can inherit stderr too, and the error-grace path must
	// be able to release every read that could hold Result finalization open.
	stderrRead, err := cmd.StderrPipe()
	if err != nil {
		closeStdin()
		closePiReadPipe(stdout)
		releaseSession()
		cancelProcess()
		cancel()
		return nil, fmt.Errorf("%s stderr pipe: %w", label, err)
	}
	stderrWatch := newPiStderrWatcher(newLogWriter(b.cfg.Logger, "["+label+":stderr] "))

	if err := startOwnedProcessTree(cmd, b.cfg.Logger); err != nil {
		closeStdin()
		closePiReadPipe(stdout)
		closePiReadPipe(stderrRead)
		releaseSession()
		cancelProcess()
		cancel()
		return nil, fmt.Errorf("start %s: %w", label, err)
	}
	stderrDone := make(chan struct{})
	go func() {
		_, _ = io.Copy(stderrWatch, stderrRead)
		close(stderrDone)
	}()
	cleanup := newPiRunCleanup(cmd)
	grace := b.terminateGrace
	if grace <= 0 {
		grace = 2 * time.Second
	}
	closePipes := func() {
		closePiReadPipe(stdout)
		closePiReadPipe(stderrRead)
	}
	finishCleanup := func() error { return cleanup.finish(cmd, closeStdin, closePipes, grace) }

	b.cfg.Logger.Info(label+" started", "pid", cmd.Process.Pid, "cwd", opts.Cwd, "model", opts.Model)

	msgCh := make(chan Message, 256)
	resCh := make(chan Result, 1)
	turnErrorGrace := b.turnErrorGrace
	if turnErrorGrace <= 0 {
		turnErrorGrace = defaultPiTurnErrorGrace
	}
	turnErrors := newPiTurnErrorGuard(turnErrorGrace, func() {
		b.cfg.Logger.Info(label + " turn error recovery grace expired; stopping runtime")
		cancelProcess()
	})

	settledExitGrace := b.settledExitGrace
	if settledExitGrace <= 0 {
		settledExitGrace = defaultPiSettledExitGrace
	}
	settledExit := newPiSettledExitGuard(settledExitGrace, func() {
		b.cfg.Logger.Warn(label+" did not exit after its run settled; stopping runtime", "grace", settledExitGrace.String())
		cancelProcess()
	})

	// Write concurrently with stdout consumption. A large prompt can fill the
	// stdin pipe while the child fills stdout; serialising those operations can
	// deadlock both processes. RPC keeps stdin open until settlement; print
	// mode closes it to signal the end of the initial prompt.
	writeErrCh := make(chan error, 1)
	go func() {
		var err error
		if rpcMode {
			err = supplements.start(processCtx, prompt, opts.HandshakeTimeout)
		} else {
			_, err = io.WriteString(stdin, prompt)
			closeStdin()
		}
		if err != nil {
			cancelProcess()
		}
		writeErrCh <- err
	}()

	go func() {
		select {
		case <-processCtx.Done():
			_ = finishCleanup()
		case <-cleanup.exited:
			// Descendants can inherit stdout after a successful parent exit. Allow
			// buffered protocol events to drain before ending that read. In-flight
			// tool accounting below decides whether termination is required.
			if pipe, ok := stdout.(interface{ SetReadDeadline(time.Time) error }); ok {
				_ = pipe.SetReadDeadline(time.Now().Add(piExitPipeDrainGrace))
			}
			select {
			case <-processCtx.Done():
				_ = finishCleanup()
			case <-cleanup.done:
			}
		case <-cleanup.done:
		}
	}()

	releaseExtension = nil
	go func() {
		if rpcMode {
			defer supplements.stop()
		}
		defer removePiMcpExtension(extensionPath)
		defer releaseSession()
		defer cancelProcess()
		defer cancel()
		defer close(msgCh)
		defer close(resCh)

		startTime := time.Now()
		var output strings.Builder
		finalStatus := "completed"
		var finalError string
		// Track the latest explicit stop reason without arming the error guard:
		// Pi and OMP may compact and continue after a truncated turn.
		var lastStopReason string
		// settled and settledAborted describe the latest agent_settled.
		var settled, settledAborted bool
		usage := make(map[string]TokenUsage)

		// Pi message_update events can be large (they embed the full message
		// partial on each delta); the shared stream bound covers that.
		scanner := newAgentStreamScanner(stdout)
		var textBuffer strings.Builder
		var ompSessionPath string
		ompSessionReported := false
		var lastOmpProbe time.Time
		const ompDeltaProbeInterval = 200 * time.Millisecond
		discoverAndLockOmpSession := func(evtType string) string {
			if ompSessionPath != "" {
				return ompSessionPath
			}
			// Throttle directory scans across consecutive text deltas while
			// still checking immediately on lifecycle and tool events.
			if evtType == "message_update" && !lastOmpProbe.IsZero() && time.Since(lastOmpProbe) < ompDeltaProbeInterval {
				return ""
			}
			lastOmpProbe = time.Now()
			path, err := findOmpSessionFile(sessionDir)
			if err != nil {
				return ""
			}
			lock, locked, err := tryLockPiSessionFile(path)
			if err != nil || !locked {
				return ""
			}
			sessionLock = lock
			ompSessionPath = path
			return ompSessionPath
		}

		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			var evt piStreamEvent
			if err := json.Unmarshal([]byte(line), &evt); err != nil {
				continue
			}
			if rpcMode {
				if response := piExtensionDialogResponse([]byte(line)); response != nil {
					// A dialog can arrive while the initial prompt is still being
					// written. Keep stdout draining independently of stdin writes.
					go func() {
						if err := supplements.write(processCtx, response); err != nil {
							cancelProcess()
						}
					}()
				}
				if err := supplements.observe([]byte(line)); err != nil {
					finalStatus = "failed"
					finalError = err.Error()
					supplements.stop()
					closeStdin()
					settledExit.arm()
				}
			}
			if rpcMode && supplements.isSettled() {
				supplements.stop()
				closeStdin()
				settledExit.arm()
			}
			turnErrors.observeEvent(evt.Type)
			cleanup.observe(evt.Type)

			// A fresh OMP run chooses its own transcript path and persists the
			// file lazily. Lock and report it as soon as the private directory
			// holds one unambiguous transcript, so an interrupted first run can
			// resume without a follow-up run racing the still-exiting process.
			// If the message queue is full, keep the lock and retry on a later
			// event.
			if sessionDir != "" && !ompSessionReported {
				if path := discoverAndLockOmpSession(evt.Type); path != "" && evt.Type != "agent_start" {
					ompSessionReported = trySend(msgCh, Message{Type: MessageStatus, Status: "running", SessionID: path})
				}
			}

			switch evt.Type {
			case "prompt_result":
				if rpcMode && label == "omp" && evt.ID == "initial-prompt" && finalStatus == "completed" {
					switch evt.Status {
					case "aborted":
						finalStatus, finalError = "aborted", "omp execution aborted"
					case "error":
						finalStatus, finalError = "failed", "omp prompt failed: "+decodePiString(evt.Error)
					}
				}
			case "agent_settled":
				// OMP RPC may still have work until session_settled.
				if !rpcMode || label == "pi" {
					settled, settledAborted = true, evt.Aborted
					settledExit.arm()
				}

			// Print mode finishes a run that an extension queued from its
			// agent_settled handler, and may compact before starting it. RPC mode
			// has already closed stdin, so its first settlement is final.
			case "compaction_start":
				if !rpcMode {
					settledExit.disarm()
				}
			case "compaction_end":
				// No run has to follow a compaction, so wait for the exit again.
				if settled {
					settledExit.arm()
				}
			case "agent_start":
				if !rpcMode {
					settled, settledAborted = false, false
					settledExit.disarm()
				}
				// Report the session path once Pi has accepted it so the daemon
				// can pin the resume pointer mid-run (PinTaskSession). Fresh
				// omp runs report only a transcript that already exists and has
				// been locked; later events retry if OMP has not persisted it
				// yet or the message queue was full. Rejected resumes exit
				// before emitting agent_start.
				startSessionID := sessionPath
				if sessionDir != "" {
					startSessionID = ompSessionPath
				}
				if trySend(msgCh, Message{Type: MessageStatus, Status: "running", SessionID: startSessionID}) && sessionDir != "" && startSessionID != "" {
					ompSessionReported = true
				}

			case "turn_start":
				output.Reset()
				textBuffer.Reset()
				lastStopReason = ""

			case "auto_retry_start":
				lastStopReason = ""

			case "message_update":
				if evt.AssistantMessageEvent == nil {
					continue
				}
				switch evt.AssistantMessageEvent.Type {
				case "text_delta":
					if d := drainPiTextBuffer(&textBuffer, evt.AssistantMessageEvent.Delta); d != "" {
						output.WriteString(d)
						trySend(msgCh, Message{Type: MessageText, Content: d})
					}
				case "thinking_delta":
					if d := evt.AssistantMessageEvent.Delta; d != "" {
						trySend(msgCh, Message{Type: MessageThinking, Content: d})
					}
				}

			case "tool_execution_start":
				var params map[string]any
				if len(evt.Args) > 0 {
					_ = json.Unmarshal(evt.Args, &params)
				}
				trySend(msgCh, Message{
					Type:   MessageToolUse,
					Tool:   evt.ToolName,
					CallID: evt.ToolCallID,
					Input:  params,
				})

			case "tool_execution_end":
				trySend(msgCh, Message{
					Type:   MessageToolResult,
					CallID: evt.ToolCallID,
					Output: decodePiResult(evt.Result),
				})

			case "turn_end":
				msg := decodePiMessage(evt.Message)
				if msg == nil {
					continue
				}
				// Each turn_end describes the latest turn, so an omitted stop
				// reason must not inherit an earlier truncated turn's.
				lastStopReason = msg.StopReason
				if msg.Usage != nil {
					model := msg.Model
					if model == "" {
						model = opts.Model
					}
					if model == "" {
						model = "unknown"
					}
					u := usage[model]
					u.InputTokens += msg.Usage.Input
					u.OutputTokens += msg.Usage.Output
					u.CacheReadTokens += msg.Usage.CacheRead
					u.CacheWriteTokens += msg.Usage.CacheWrite
					usage[model] = u
				}
				// A turn Pi ends on an error is only terminal when nothing
				// follows it. Pi emits the same stopReason before an automatic
				// retry, and turn_start clears this, so a later successful turn
				// leaves nothing behind.
				if msg.StopReason == "error" {
					turnError := msg.ErrorMessage
					if turnError == "" {
						turnError = label + " ended the turn with an error"
					}
					turnErrors.record(turnError)
				} else {
					// A successful terminal turn is positive recovery evidence even
					// if a future Pi version omits the expected turn_start.
					turnErrors.clear()
				}

			case "agent_end":
				// agent_end closes the run, and its last assistant message holds
				// the run's terminal state. Pi 0.74.0 and earlier report a
				// failure raised outside a model stream, such as an API key they
				// cannot resolve, only here: no turn_end, no error event, and
				// print mode still exits 0. Record it like a turn_end error, so
				// an automatic retry or a later successful turn still clears it.
				msg := lastPiAssistantMessage(evt.Messages)
				if msg == nil {
					continue
				}
				if msg.StopReason != "" {
					lastStopReason = msg.StopReason
				}
				if msg.StopReason != "error" {
					continue
				}
				runError := msg.ErrorMessage
				if runError == "" {
					runError = label + " ended the run with an error"
				}
				turnErrors.record(runError)

			case "error":
				errText := decodePiString(evt.Message)
				trySend(msgCh, Message{Type: MessageError, Content: errText})
				if finalStatus == "completed" {
					finalStatus = "failed"
					finalError = errText
				}

			case "auto_retry_end":
				if evt.Success {
					turnErrors.clear()
					lastStopReason = ""
				} else if finalStatus == "completed" {
					finalStatus = "failed"
					if evt.FinalError != "" {
						finalError = evt.FinalError
					} else {
						finalError = label + " exhausted automatic retries"
					}
				}
			}
		}
		// stdout has ended, so Pi can no longer consume steering. Close it now
		// rather than after process cleanup and Wait.
		if rpcMode {
			supplements.stop()
		}
		if settledAborted && finalStatus == "completed" {
			finalStatus = "aborted"
			finalError = label + " execution aborted"
		}
		scanErr := scanner.Err()
		if rpcMode && scanErr == nil && !supplements.isSettled() && processCtx.Err() == nil && finalStatus == "completed" {
			finalStatus = "failed"
			finalError = "pi RPC exited before agent_settled"
			if label == "omp" {
				finalError = "omp RPC exited before session_settled"
			}
		}
		if errors.Is(scanErr, os.ErrDeadlineExceeded) {
			select {
			case <-cleanup.exited:
				// This deadline only releases an inherited pipe after the runtime's
				// own exit; all available events were consumed before the deadline.
				scanErr = nil
			default:
			}
		}
		if scanErr != nil {
			// Scanner stopped consuming stdout. Close the pipe before Wait so Pi,
			// still writing an oversized event, cannot deadlock on the full OS
			// pipe; the scanner error remains the primary failure.
			closePiReadPipe(stdout)
		}
		if d := flushPiTextBuffer(&textBuffer); d != "" {
			output.WriteString(d)
			trySend(msgCh, Message{Type: MessageText, Content: d})
		}

		// Do not reap the root before the cancellation owner releases its numeric
		// process group: an unreaped root prevents PGID reuse during cleanup.
		if scanErr == nil && cleanup.tools.Load() == 0 && processCtx.Err() == nil {
			if piCanObserveRuntimeExit && !piRuntimeExited(cmd) {
				select {
				case <-cleanup.exited:
				case <-processCtx.Done():
				}
			}
			// Read any final stderr (including a resume refusal) before complete
			// closes the pipe. A descendant may still hold the write end.
			drain := time.NewTimer(piExitPipeDrainGrace)
			select {
			case <-stderrDone:
			case <-processCtx.Done():
			case <-drain.C:
			}
			drain.Stop()
		}
		var cleanupErr error
		if scanErr != nil || cleanup.tools.Load() > 0 || processCtx.Err() != nil {
			cleanupErr = finishCleanup()
		} else {
			cleanupErr = cleanup.complete(closeStdin, closePipes)
		}
		<-stderrDone

		waitErr := waitOwnedProcessTree(cmd)
		if settledExit.finish() {
			// The run had settled before we stopped the process, so the read and
			// exit errors come from that stop and say nothing about the run.
			scanErr, waitErr = nil, nil
		}
		duration := time.Since(startTime)
		lastTurnError, turnErrorGraceExpired := turnErrors.finish()
		if cleanupErr == nil {
			cleanupErr = cleanup.toolOwnershipError()
		}

		// Wait closes the process pipes, so a prompt write still blocked when the
		// child exited has returned by now. The writer sends exactly once.
		writeErr := <-writeErrCh
		authoritativeTerminal := false

		if runCtx.Err() == context.DeadlineExceeded {
			finalStatus = "timeout"
			finalError = fmt.Sprintf("%s timed out after %s", label, timeout)
		} else if runCtx.Err() == context.Canceled {
			if lastTurnError != "" {
				// A daemon watchdog or user cancellation must not replace a
				// provider failure Pi had already reported with a generic local
				// cancellation. The daemon can then persist and classify the
				// original provider message.
				finalStatus = "failed"
				finalError = lastTurnError
				authoritativeTerminal = true
			} else {
				finalStatus = "aborted"
				finalError = "execution cancelled"
			}
		} else if turnErrorGraceExpired {
			finalStatus = "failed"
			finalError = lastTurnError
			authoritativeTerminal = true
		} else if scanErr != nil && finalStatus == "completed" {
			// The unread rest of the stream may hold the run's terminal state
			// (agent_end repeats every message of the run, so it is the line
			// most likely to overflow), so the run cannot count as a success.
			// Ranked above waitErr: closing stdout is what made Pi exit.
			authoritativeTerminal = true
			finalStatus = "failed"
			finalError = fmt.Sprintf("%s stdout read error: %v", label, scanErr)
			if lastTurnError != "" {
				finalError = lastTurnError + "; " + finalError
			}
		} else if rpcMode && label == "omp" && writeErr != nil && finalStatus == "completed" {
			authoritativeTerminal = true
			finalStatus, finalError = "failed", fmt.Sprintf("omp RPC startup failed: %v", writeErr)
		} else if waitErr != nil && finalStatus == "completed" {
			authoritativeTerminal = true
			finalStatus = "failed"
			// Prefer the turn's provider message over the process exit code.
			// Pi (and pi-print-clean-exit) exits 1 after stopReason=error, so
			// Wait() wins this branch and used to drop lastTurnError. The
			// classifier then saw only "exit status 1" and filed the run as
			// non-retryable process_failure — even when the turn was a
			// transient LiteLLM/OpenAI "Connection error." / "Request timed
			// out." Keep the exit status as a suffix so a genuine crash is
			// still visible (same shape as the OpenCode empty-step+exit
			// composite).
			if lastTurnError != "" {
				finalError = fmt.Sprintf("%s; %s exited with error: %v", lastTurnError, label, waitErr)
			} else {
				finalError = fmt.Sprintf("%s exited with error: %v", label, waitErr)
			}
		} else if writeErr != nil && finalStatus == "completed" {
			authoritativeTerminal = true
			finalStatus = "failed"
			finalError = fmt.Sprintf("%s prompt write failed: %v", label, writeErr)
		} else if lastTurnError != "" && finalStatus == "completed" {
			authoritativeTerminal = true
			// Pi exits 0 after a turn it could not complete and did not retry,
			// and emits neither an `error` event nor `auto_retry_end`. Without
			// this the run reports success with no output.
			finalStatus = "failed"
			finalError = lastTurnError
		} else if lastStopReason == "length" && finalStatus == "completed" {
			authoritativeTerminal = true
			finalStatus = "failed"
			finalError = label + " response was cut off at the model's output length limit"
		} else if runCtx.Err() == nil {
			authoritativeTerminal = true
		}

		if sessionDir != "" {
			var sessionErr error
			sessionPath, sessionErr = findOmpSessionFile(sessionDir)
			if sessionErr != nil && finalStatus == "completed" {
				finalStatus = "failed"
				finalError = fmt.Sprintf("omp session file: %v", sessionErr)
			}
		}
		var residualProcesses []ProcessIdentity
		if cleanupErr != nil {
			residualProcesses = cleanup.residualProcesses()
			finalStatus = "cleanup_unconfirmed"
			finalError = fmt.Sprintf("%s process cleanup unconfirmed: %v; background processes may still be running. Check them before manually rerunning this task. %s", label, cleanupErr, finalError)
			authoritativeTerminal = true
		}

		b.cfg.Logger.Info(label+" finished", "pid", cmd.Process.Pid, "status", finalStatus, "duration", duration.Round(time.Millisecond).String())
		// Publish the authoritative terminal boundary before Result. The daemon
		// uses this ordering to let an already-observed provider failure outrank
		// a watchdog cancellation that raced with adapter finalization.
		if authoritativeTerminal {
			turnErrors.markTerminal()
		}

		// Publish the terminal result only after the transcript is available to
		// a follow-up run. The result channel is buffered, so relying on a defer
		// would let the receiver race ahead and spuriously treat the session as
		// still busy after Pi had already exited.
		releaseSession()
		resCh <- Result{
			Status:     finalStatus,
			Output:     output.String(),
			Error:      finalError,
			DurationMs: duration.Milliseconds(),
			SessionID:  sessionPath,
			Usage:      usage,

			ResidualProcesses: residualProcesses,
			// Only a run that asked to resume can have had a resume refused.
			// On a cold run the phrase cannot appear anyway, but stating the
			// precondition keeps this honest against Result.ResumeRejected's
			// contract rather than relying on Pi never saying it.
			ResumeRejected: opts.ResumeSessionID != "" && stderrWatch.resumeRefused(),
		}
	}()

	session := &Session{
		CleanupRequired:  true,
		Messages:         msgCh,
		Result:           resCh,
		TerminalObserved: turnErrors.terminalObserved,
	}
	if rpcMode {
		session.Supplement = supplements.send
		session.SupplementReady = supplements.ready
	}
	return session, nil
}

func piResumeFailureSession(result Result) *Session {
	msgCh := make(chan Message)
	close(msgCh)
	resCh := make(chan Result, 1)
	resCh <- result
	close(resCh)
	return &Session{Messages: msgCh, Result: resCh}
}

// piResumeRefusedMarker is Pi's message when a resumed transcript names a
// working directory that no longer exists. Pi re-anchors a resumed run to the
// cwd recorded in the session header; when that directory is gone it prints
// this to stderr and exits 1 immediately, before any JSON event, any tool call
// and any output (GH #8082).
//
// The daemon's resume gate already declines to hand Pi such a session, so in
// normal operation this never fires. It is the second layer, and its reach is
// exactly this one refusal arriving on a run the gate let through: the
// directory disappearing between the gate's check and Pi's, a header the
// gate's bounded scan did not reach or could not parse, or a Pi-family runtime
// the gate does not model as refusing. It is a single phrase match, so it does
// NOT generalise to some other refusal Pi might grow later.
//
// Without it such a run fails as a generic non-retryable process_failure and
// the same stale pointer is served again on the next claim — the permanent
// loop #8082 reported.
const piResumeRefusedMarker = "Stored session working directory does not exist"

// piStderrTailLimit bounds the retained stderr tail. The marker arrives in a
// single write at startup, so this only has to be large enough that a partial
// flush cannot split it apart.
const piStderrTailLimit = 8 << 10

// piStderrWatcher tees Pi's stderr to the debug log while retaining a bounded
// tail to test for a resume refusal. Writes arrive from the child process
// goroutine and resumeRefused is read from the result goroutine after Wait, so
// the buffer is mutex-guarded rather than relying on that ordering.
type piStderrWatcher struct {
	log io.Writer

	mu   sync.Mutex
	tail []byte
}

func newPiStderrWatcher(log io.Writer) *piStderrWatcher {
	return &piStderrWatcher{log: log}
}

func (w *piStderrWatcher) Write(p []byte) (int, error) {
	w.mu.Lock()
	w.tail = append(w.tail, p...)
	if len(w.tail) > piStderrTailLimit {
		w.tail = w.tail[len(w.tail)-piStderrTailLimit:]
	}
	w.mu.Unlock()
	// Never fail the child's stderr write on a logging problem: a short write
	// here makes Pi's own writer error out mid-run.
	_, _ = w.log.Write(p)
	return len(p), nil
}

func (w *piStderrWatcher) resumeRefused() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return bytes.Contains(w.tail, []byte(piResumeRefusedMarker))
}

// ── Pi event types ──

// piStreamEvent is the union of fields we consume from Pi's JSON event
// stream. Fields that can be either string or object across event types
// (e.g. `message`, `result`) are held as json.RawMessage and decoded on
// demand by the switch arms.
type piStreamEvent struct {
	Type    string `json:"type"`
	Aborted bool   `json:"aborted,omitempty"`

	// OMP prompt_result
	ID     string          `json:"id,omitempty"`
	Status string          `json:"status,omitempty"`
	Error  json.RawMessage `json:"error,omitempty"`

	// message_update
	AssistantMessageEvent *piAssistantMessageEvent `json:"assistantMessageEvent,omitempty"`

	// tool_execution_start / tool_execution_end
	ToolCallID string          `json:"toolCallId,omitempty"`
	ToolName   string          `json:"toolName,omitempty"`
	Args       json.RawMessage `json:"args,omitempty"`
	Result     json.RawMessage `json:"result,omitempty"`
	IsError    bool            `json:"isError,omitempty"`

	// error: Message is a string. turn_end: Message is an object.
	Message json.RawMessage `json:"message,omitempty"`

	// agent_end: the messages the agent run produced, oldest first.
	Messages json.RawMessage `json:"messages,omitempty"`

	// auto_retry_end
	Success    bool   `json:"success,omitempty"`
	FinalError string `json:"finalError,omitempty"`
}

type piAssistantMessageEvent struct {
	Type  string `json:"type"`
	Delta string `json:"delta,omitempty"`
}

type piMessage struct {
	Role  string   `json:"role,omitempty"`
	Model string   `json:"model,omitempty"`
	Usage *piUsage `json:"usage,omitempty"`

	// turn_end carries the terminal state of the turn, and agent_end's last
	// assistant message that of the run. Pi sets StopReason to "error" for a
	// provider call it could not complete, whether or not it goes on to retry,
	// and puts the provider's message in ErrorMessage.
	StopReason   string `json:"stopReason,omitempty"`
	ErrorMessage string `json:"errorMessage,omitempty"`
}

type piUsage struct {
	Input       int64 `json:"input"`
	Output      int64 `json:"output"`
	CacheRead   int64 `json:"cacheRead"`
	CacheWrite  int64 `json:"cacheWrite"`
	TotalTokens int64 `json:"totalTokens"`
}

func decodePiMessage(raw json.RawMessage) *piMessage {
	if len(raw) == 0 {
		return nil
	}
	var m piMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil
	}
	return &m
}

// lastPiAssistantMessage returns the newest assistant message in agent_end's
// messages, or nil when there is none. Messages are decoded one at a time so
// an unexpected shape elsewhere in the run cannot hide the last one.
func lastPiAssistantMessage(raw json.RawMessage) *piMessage {
	var messages []json.RawMessage
	if err := json.Unmarshal(raw, &messages); err != nil {
		return nil
	}
	for i := len(messages) - 1; i >= 0; i-- {
		if m := decodePiMessage(messages[i]); m != nil && m.Role == "assistant" {
			return m
		}
	}
	return nil
}

func decodePiString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	return strings.Trim(string(raw), `"`)
}

func decodePiResult(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	return string(raw)
}

// ── Arg builder ──

// piBlockedArgs are flags hardcoded by the daemon that must not be
// overridden by user-configured custom_args. Overriding these would
// break the daemon↔Pi communication protocol.
var piBlockedArgs = map[string]blockedArgMode{
	"-p":         blockedStandalone, // non-interactive mode
	"--print":    blockedStandalone, // alias for -p
	"--mode":     blockedWithValue,  // JSON/RPC event stream protocol
	"--session":  blockedWithValue,  // daemon manages the session path
	"--thinking": blockedWithValue,  // owned by agent.thinking_level
}

// piCustomArgModes mirrors Pi 0.83's built-in parser closely enough to
// distinguish option values from positional messages. Unknown long flags are
// extension flags and may take one optional value; unknown short flags are left
// intact so Pi can report them as it did before.
var piCustomArgModes = map[string]blockedArgMode{
	"--help":                 blockedStandalone,
	"-h":                     blockedStandalone,
	"--version":              blockedStandalone,
	"-v":                     blockedStandalone,
	"--continue":             blockedStandalone,
	"-c":                     blockedStandalone,
	"--resume":               blockedStandalone,
	"-r":                     blockedStandalone,
	"--provider":             blockedWithValue,
	"--model":                blockedWithValue,
	"--api-key":              blockedWithValue,
	"--system-prompt":        blockedWithValue,
	"--append-system-prompt": blockedWithValue,
	"--name":                 blockedWithValue,
	"-n":                     blockedWithValue,
	"--no-session":           blockedStandalone,
	"--session-id":           blockedWithValue,
	"--fork":                 blockedWithValue,
	"--session-dir":          blockedWithValue,
	"--models":               blockedWithValue,
	"--no-tools":             blockedStandalone,
	"-nt":                    blockedStandalone,
	"--no-builtin-tools":     blockedStandalone,
	"-nbt":                   blockedStandalone,
	"--tools":                blockedWithValue,
	"-t":                     blockedWithValue,
	"--exclude-tools":        blockedWithValue,
	"-xt":                    blockedWithValue,
	"--thinking":             blockedWithValue,
	"--export":               blockedWithValue,
	"--extension":            blockedWithValue,
	"-e":                     blockedWithValue,
	"--no-extensions":        blockedStandalone,
	"-ne":                    blockedStandalone,
	"--skill":                blockedWithValue,
	"--prompt-template":      blockedWithValue,
	"--theme":                blockedWithValue,
	"--no-skills":            blockedStandalone,
	"-ns":                    blockedStandalone,
	"--no-prompt-templates":  blockedStandalone,
	"-np":                    blockedStandalone,
	"--no-themes":            blockedStandalone,
	"--no-context-files":     blockedStandalone,
	"-nc":                    blockedStandalone,
	"--list-models":          blockedOptionalValue,
	"--verbose":              blockedStandalone,
	"--approve":              blockedStandalone,
	"-a":                     blockedStandalone,
	"--no-approve":           blockedStandalone,
	"-na":                    blockedStandalone,
	"--offline":              blockedStandalone,
}

// buildPiArgs assembles the argv for a Pi task invocation.
//
// Flags:
//
//	-p                          non-interactive mode (prompt arrives on stdin)
//	--mode json                 emit one JSON event per line on stdout
//	--mode rpc                  use RPC instead when task supplements are enabled
//	--session <path>            session log file (created upfront, reused on resume)
//	--model <selector>          model selector, passed through verbatim
//	--thinking <level>          per-agent reasoning level override
//
// The prompt is deliberately absent from argv. It arrives on stdin as text
// in print/JSON mode or a prompt command in RPC mode, preventing Windows
// PowerShell's npm shim from re-tokenising prompt content into options.
func buildPiArgs(sessionPath string, opts ExecOptions, logger *slog.Logger) []string {
	return buildPiArgsFor("pi", sessionPath, opts, logger)
}

func buildPiArgsFor(label, sessionPath string, opts ExecOptions, logger *slog.Logger) []string {
	args := []string{"-p", "--mode", "json"}
	if opts.EnableTaskSupplement {
		args = []string{"--mode", "rpc"}
	}
	if sessionPath != "" {
		args = append(args, "--session", sessionPath)
	}
	// The selector goes to --model whole, and --provider is never synthesized.
	// Pi's own resolver already accepts every shape we hold: a canonical
	// `provider/id`, a bare id, and — crucially — an id that itself contains a
	// slash, which is the normal case for gateway-style providers whose model
	// ids look like `claude/claude-opus-5`. Splitting on the first slash to
	// fill --provider turns that id into a provider name Pi has never heard of,
	// and an unknown --provider is a hard error ("Unknown provider ...") rather
	// than something Pi can recover from — whereas --model alone falls back to
	// matching the full string as a raw model id. Passing less is strictly more
	// capable here (GH #7300).
	if model := strings.TrimSpace(opts.Model); model != "" {
		args = append(args, "--model", model)
	}
	if opts.ThinkingLevel != "" {
		args = append(args, "--thinking", opts.ThinkingLevel)
	}
	// Explicitly load only this dispatch's managed skill files. Scanning the
	// project directory would also opt user-owned skills into untrusted runs.
	// OMP retains its native .omp/skills discovery.
	if label == "pi" {
		for _, path := range opts.PiSkillPaths {
			args = append(args, "--skill", path)
		}
	}
	// Note: we intentionally do NOT pass --tools here. Omitting it lets
	// Pi use its full tool registry, including user-installed extension
	// tools. Passing --tools acts as a restrictive allowlist that
	// silently filters out extension-registered tools (#2379).
	// Users who want to restrict tools can do so via custom_args.
	//
	// SystemPrompt is intentionally not forwarded as --append-system-prompt:
	// Pi loads the per-task AGENTS.md the daemon writes into the workdir, so
	// inlining the same runtime brief would duplicate it on every turn.
	// Pi 0.67.2 was verified by the MUL-5392 canary. For the author-reported
	// Pi 1.5.2 in-band evidence (GitHub #10713) and upstream contract, see
	// providerNeedsInlineSystemPrompt's evidence ledger.
	args = append(args, filterPiCustomArgs(opts.CustomArgs, logger)...)
	// The extension is explicit, so Pi loads it without trusting the project.
	// It stays after custom args so the managed path cannot be mistaken for the
	// value of an extension-defined flag. A user-provided --approve remains
	// independent and continues to opt into all project-local Pi resources.
	if opts.piMcpExtensionPath != "" {
		args = append(args, "--extension", opts.piMcpExtensionPath)
	}
	return args
}

const (
	piMcpExtensionDirPrefix = "multica-pi-mcp-"
	// Pi 0.99.0 introduced the built-in MCP extension and the
	// registerMcpServer API used by the task-local adapter below. This is a
	// capability floor, not a global Pi floor: older Pi installations keep
	// working for agents without managed MCP configuration.
	piMcpMinVersion = "0.99.0"
)

// preparePiMcpExtension writes Pi's own temporary extension. omp shares this
// backend but keeps its project mcp.json, so it never gets this file.
func (b *piBackend) preparePiMcpExtension(raw json.RawMessage) (string, error) {
	if b.providerLabel == "omp" || !hasManagedMcpConfig(raw) {
		return "", nil
	}
	servers, err := piMcpExtensionServers(raw)
	if err != nil {
		return "", err
	}
	if len(servers) == 0 {
		return "", nil
	}
	if err := b.validatePiMcpVersion(); err != nil {
		return "", err
	}
	return writePiMcpExtension(raw)
}

func (b *piBackend) validatePiMcpVersion() error {
	// Custom runtime profiles only promise Pi's JSON protocol, not the vendor's
	// version scheme. Their explicit extension load remains the capability
	// probe; applying Pi's vendor floor would reject compatible wrappers.
	if !b.cfg.BuiltinRuntime {
		return nil
	}
	detected, err := parseSemver(b.cfg.CLIVersion)
	if err != nil {
		return fmt.Errorf("pi MCP requires a newer version: %s or later; could not verify detected version %q; upgrade Pi or remove the MCP configuration", piMcpMinVersion, b.cfg.CLIVersion)
	}
	minimum, _ := parseSemver(piMcpMinVersion)
	if detected.lessThan(minimum) {
		return fmt.Errorf("pi MCP requires a newer version: %s or later (detected %s); upgrade Pi or remove the MCP configuration", piMcpMinVersion, b.cfg.CLIVersion)
	}
	return nil
}

// writePiMcpExtension writes mcp-extension.mjs under a multica-pi-mcp-*
// directory. An empty server list returns an empty path and leaves no
// directory behind. The caller deletes the directory with
// removePiMcpExtension. Pi validates each server; the generated extension
// isolates those errors so one malformed entry cannot suppress valid servers.
func writePiMcpExtension(raw json.RawMessage) (string, error) {
	if !hasManagedMcpConfig(raw) {
		return "", nil
	}
	servers, err := piMcpExtensionServers(raw)
	if err != nil {
		return "", err
	}
	if len(servers) == 0 {
		return "", nil
	}
	encoded, err := json.Marshal(servers)
	if err != nil {
		return "", err
	}
	literal, err := json.Marshal(string(encoded))
	if err != nil {
		return "", err
	}
	script := "const servers = JSON.parse(" + string(literal) + ");\n" +
		"export default function (pi) {\n" +
		"  if (typeof pi.registerMcpServer !== \"function\") {\n" +
		"    throw new Error(\"Multica MCP delivery requires Pi " + piMcpMinVersion + " or newer\");\n" +
		"  }\n" +
		"  for (const [name, config] of Object.entries(servers)) {\n" +
		"    try {\n" +
		"      pi.registerMcpServer(name, config);\n" +
		"    } catch (error) {\n" +
		"      const reason = error instanceof Error ? error.message : String(error);\n" +
		"      console.error(\"[multica] could not register MCP server \" + JSON.stringify(name) + \": \" + reason);\n" +
		"    }\n" +
		"  }\n" +
		"}\n"
	dir, err := os.MkdirTemp("", piMcpExtensionDirPrefix)
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, "mcp-extension.mjs")
	if err := os.WriteFile(path, []byte(script), 0o600); err != nil {
		removePiMcpExtension(path)
		return "", err
	}
	return path, nil
}

// removePiMcpExtension deletes the temporary extension directory. It refuses
// any path whose parent is not a multica-pi-mcp-* directory.
func removePiMcpExtension(path string) {
	if path == "" {
		return
	}
	dir := filepath.Dir(path)
	if !strings.HasPrefix(filepath.Base(dir), piMcpExtensionDirPrefix) {
		return
	}
	_ = os.RemoveAll(dir)
}

func piMcpExtensionServers(raw json.RawMessage) (map[string]json.RawMessage, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("parse mcp_config: %w", err)
	}
	rawServers, ok := doc["mcpServers"]
	if !ok || bytes.Equal(bytes.TrimSpace(rawServers), []byte("null")) {
		return nil, nil
	}
	var servers map[string]json.RawMessage
	if err := json.Unmarshal(rawServers, &servers); err != nil {
		return nil, fmt.Errorf("parse mcp_config mcpServers: %w", err)
	}
	return servers, nil
}

// filterPiCustomArgs removes @file and positional message inputs from
// custom_args. Once the task prompt is delivered on stdin, Pi concatenates the
// first positional message to stdin with no separator. Keeping those tokens
// would silently mutate or replace the task prompt. Option values remain
// supported, including values for extension-provided --long flags.
func filterPiCustomArgs(args []string, logger *slog.Logger) []string {
	args = filterCustomArgs(args, piBlockedArgs, logger)
	filtered := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if strings.HasPrefix(arg, "@") {
			if logger != nil {
				logger.Warn("custom_args: Pi file input would alter the stdin task prompt, skipping")
			}
			continue
		}
		if !strings.HasPrefix(arg, "-") {
			if logger != nil {
				logger.Warn("custom_args: Pi positional input would alter the stdin task prompt, skipping")
			}
			continue
		}

		flag := arg
		hasInlineValue := false
		if idx := strings.Index(arg, "="); idx > 0 {
			flag = arg[:idx]
			hasInlineValue = true
		}
		filtered = append(filtered, arg)
		if hasInlineValue {
			continue
		}

		mode, known := piCustomArgModes[flag]
		if !known {
			if strings.HasPrefix(flag, "--") {
				mode = blockedOptionalValue
			} else {
				continue
			}
		}
		switch mode {
		case blockedWithValue:
			if i+1 < len(args) {
				filtered = append(filtered, args[i+1])
				i++
			}
		case blockedOptionalValue:
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") && !strings.HasPrefix(args[i+1], "@") {
				filtered = append(filtered, args[i+1])
				i++
			}
		}
	}
	return filtered
}

// ── Session path ──

// piSessionDir returns the directory where Pi session JSONL files live.
// Exported via a helper so the usage scanner (package usage) can point at
// the same location without duplicating the path construction.
func piSessionDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".multica", "pi-sessions"), nil
}

func newPiSessionPath() (string, error) {
	dir, err := piSessionDir()
	if err != nil {
		return "", err
	}
	name := fmt.Sprintf("%s.jsonl", time.Now().UTC().Format("20060102T150405.000000000"))
	return filepath.Join(dir, name), nil
}

// ensurePiSessionFile creates an empty session file if one does not yet
// exist at path. Pi refuses to start when --session points at a missing
// file; paths that already exist (a resumed session) are left untouched.
func ensurePiSessionFile(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	return f.Close()
}

// PiSessionDir exposes piSessionDir to other packages in this module.
func PiSessionDir() (string, error) {
	return piSessionDir()
}
