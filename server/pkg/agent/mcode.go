package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// mcodeBlockedArgs protect the ACP stdio transport selected by the daemon.
// The public CLI currently exposes no options on `mcode acp`; its only child
// command is the interactive `login` flow, which cannot run inside a claimed
// headless task. Keeping these tokens out of custom_args prevents a profile or
// agent from replacing the protocol process with help or authentication UI.
var mcodeBlockedArgs = map[string]blockedArgMode{
	"acp":      blockedStandalone,
	"login":    blockedStandalone,
	"--region": blockedWithValue,
	"-h":       blockedStandalone,
	"--help":   blockedStandalone,
}

// mcodeBackend runs MiniMax Code as an ACP v1 agent server via `mcode acp`.
// MiniMax Code owns its Runtime, Session, permission, and questionnaire loops;
// this adapter only maps the shared ACP stream into Multica's Backend contract.
//
// Resume follows the capability the backend advertises: MiniMax Code declares
// agentCapabilities.loadSession, so a follow-up run attaches the prior Session
// through session/load. A backend that omits the capability, or a session/load
// that reports the Session is gone, returns a typed rejection so the daemon can
// retry on a fresh session — no compatibility guess or version-string gate.
type mcodeBackend struct {
	cfg Config
}

var mcodeReaderDrainGrace = 2 * time.Second
var mcodeSessionStartupReadyDelay = 100 * time.Millisecond

// mcodeSupplementTimeout bounds the wait for a `mcode/session/steer` acknowledgement.
var mcodeSupplementTimeout = 8 * time.Second

var errMcodeProcessExited = errors.New("mcode process exited")

type mcodeMessageStream struct {
	ch     chan Message
	mu     sync.Mutex
	closed bool
}

func newMcodeMessageStream(size int) *mcodeMessageStream {
	return &mcodeMessageStream{ch: make(chan Message, size)}
}

func (s *mcodeMessageStream) send(message Message) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	trySend(s.ch, message)
}

func (s *mcodeMessageStream) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	close(s.ch)
}

// mcodeSupplementSession exposes MCode's `mcode/session/steer` ACP extension
// only while the matching session/prompt request is in flight. MCode refuses a
// steer no admitted prompt turn can take, so the window closes as soon as the
// prompt answers.
//
// Observed contract (mcode 0.7.4): `mcode/session/steer {sessionId, text}`
// answers `{"turnId": "...", "mode": "steered"}` and the running turn folds the
// message in; a real run steered mid-turn answered mode=steered and the turn's
// final reply carried the steered instruction.
type mcodeSupplementSession struct {
	client    *hermesClient
	mu        sync.RWMutex
	sessionID string
	active    atomic.Bool
}

func (s *mcodeSupplementSession) stop() { s.active.Store(false) }

func (s *mcodeSupplementSession) ready() bool {
	if !s.active.Load() {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sessionID != ""
}

func (s *mcodeSupplementSession) send(ctx context.Context, text string) error {
	if !s.active.Load() {
		return fmt.Errorf("mcode: %w", ErrSupplementTurnEnded)
	}
	s.mu.RLock()
	sessionID := s.sessionID
	s.mu.RUnlock()
	if sessionID == "" {
		return fmt.Errorf("mcode session is not ready for steering")
	}
	rpcCtx, cancel := context.WithTimeout(ctx, mcodeSupplementTimeout)
	defer cancel()
	response, err := s.client.request(rpcCtx, "mcode/session/steer", map[string]any{
		"sessionId": sessionID,
		"text":      text,
	})
	if err != nil {
		// MCode answers -32602 when no admitted prompt turn can take the
		// message, which is the turn-ended case rather than a rejection.
		var rpcErr *acpRPCError
		if errors.As(err, &rpcErr) && rpcErr.Code == -32602 {
			return fmt.Errorf("mcode: %w (%v)", ErrSupplementTurnEnded, err)
		}
		return fmt.Errorf("mcode/session/steer failed: %w", err)
	}
	// A JSON-RPC frame alone is not proof of delivery: only mode=steered on a
	// named turn means the running turn accepted the message.
	var result struct {
		TurnID string `json:"turnId"`
		Mode   string `json:"mode"`
	}
	if err := json.Unmarshal(response, &result); err != nil {
		return fmt.Errorf("mcode/session/steer returned an invalid result: %w", err)
	}
	if result.Mode != "steered" || result.TurnID == "" {
		return fmt.Errorf("mcode/session/steer did not steer the running turn: %s", strings.TrimSpace(string(response)))
	}
	return nil
}

func (b *mcodeBackend) Execute(ctx context.Context, prompt string, opts ExecOptions) (*Session, error) {
	execPath := b.cfg.ExecutablePath
	if execPath == "" {
		execPath = "mcode"
	}
	if _, err := exec.LookPath(execPath); err != nil {
		return nil, fmt.Errorf("mcode executable not found at %q: %w", execPath, err)
	}

	// A daemon with the warm pool enabled keeps the ACP process alive across
	// turns (mcode_warm.go); without the pool, every turn spawns and reaps
	// its own process below.
	if b.cfg.WarmPool != nil {
		return b.executeWarmMcode(ctx, execPath, prompt, opts)
	}

	var mcpBinding *SessionMCPBinding
	if opts.PrepareSessionMCP != nil {
		binding, bindErr := opts.PrepareSessionMCP(false)
		if bindErr != nil {
			return nil, bindErr
		}
		mcpBinding = binding
		opts.McpConfig = binding.McpConfig
	}
	releaseMCP := func() { releaseSessionMCPBinding(mcpBinding) }
	defer func() {
		if releaseMCP != nil {
			releaseMCP()
		}
	}()

	mcpServers, err := buildACPMcpServers(opts.McpConfig, b.cfg.Logger)
	if err != nil {
		return nil, fmt.Errorf("mcode: invalid mcp_config: %w", err)
	}

	runCtx, cancel := runContext(ctx, opts.Timeout)
	args := []string{"acp"}
	args = append(args, filterCustomArgs(opts.ExtraArgs, mcodeBlockedArgs, b.cfg.Logger)...)
	args = append(args, filterCustomArgs(opts.CustomArgs, mcodeBlockedArgs, b.cfg.Logger)...)
	cmd := b.cfg.commandAt(execPath).exec(runCtx, args...)
	hideAgentWindow(cmd)
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			signalProcessGroup(cmd, syscall.SIGKILL)
		}
		return nil
	}
	cmd.WaitDelay = mcodeReaderDrainGrace
	b.cfg.logAgentCommand(cmd, newAgentCommandLogArgs(args, trustAgentCommandPositional(0, "acp")))
	if opts.Cwd != "" {
		cmd.Dir = opts.Cwd
	}
	cmd.Env = buildEnv(b.cfg.Env)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("mcode stdout pipe: %w", err)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("mcode stdin pipe: %w", err)
	}
	providerErr := newACPProviderErrorSniffer("mcode")
	stderr, err := cmd.StderrPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("mcode stderr pipe: %w", err)
	}
	if err := startOwnedProcessTree(cmd, b.cfg.Logger); err != nil {
		cancel()
		return nil, fmt.Errorf("start mcode: %w", err)
	}

	stderrSink := io.MultiWriter(newLogWriter(b.cfg.Logger, "[mcode:stderr] "), providerErr)
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		_, _ = io.Copy(stderrSink, stderr)
	}()

	b.cfg.Logger.Info("mcode acp started", "pid", cmd.Process.Pid, "cwd", opts.Cwd)
	msgStream := newMcodeMessageStream(256)
	resCh := make(chan Result, 1)
	var deliverable acpDeliverableTracker
	var streamingCurrentTurn atomic.Bool
	promptDone := make(chan hermesPromptResult, 1)
	activity := make(chan struct{}, 1)
	supplements := &mcodeSupplementSession{}

	c := &hermesClient{
		cfg:          b.cfg,
		stdin:        stdin,
		pending:      make(map[int]*pendingRPC),
		pendingTools: make(map[string]*pendingToolCall),
		acceptNotification: func(string) bool {
			return streamingCurrentTurn.Load()
		},
		onActivity: func() {
			select {
			case activity <- struct{}{}:
			default:
			}
		},
		onMessage: func(message Message) {
			if !streamingCurrentTurn.Load() {
				return
			}
			deliverable.observe(message)
			msgStream.send(message)
		},
		onPromptDone: func(result hermesPromptResult) {
			if !streamingCurrentTurn.Load() {
				return
			}
			select {
			case promptDone <- result:
			default:
			}
		},
	}

	supplements.client = c

	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		scanner := newAgentStreamScanner(stdout)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line != "" {
				c.handleLine(line)
			}
		}
		c.closeAllPending(errMcodeProcessExited)
	}()

	go func() {
		defer msgStream.close()
		defer close(resCh)
		defer func() {
			_ = stdin.Close()
			// Cancellation must remain reachable before Wait. MCode or a tool
			// descendant may ignore stdin EOF, so waiting first can deadlock every
			// early-return path, including a rejected session resume.
			cancel()
			_ = cmd.Wait()
			releaseProcessGroup(cmd)
		}()

		startTime := time.Now()
		finalStatus := "completed"
		var finalError string
		// promptStopReason is the session/prompt stopReason, judged by
		// failACPRunOnStopReason once every more specific outcome check ran.
		var promptStopReason string
		var sessionID string
		var resumeLanded bool
		var resumeRejected bool

		initResult, err := c.request(runCtx, "initialize", map[string]any{
			"protocolVersion": 1,
			"clientInfo": map[string]any{
				"name":    "multica-agent-sdk",
				"version": "0.2.0",
			},
			"clientCapabilities": map[string]any{},
		})
		if err != nil {
			finalStatus, finalError = mcodeRequestFailure(runCtx, opts.Timeout, "initialize", err)
			resCh <- Result{Status: finalStatus, Error: finalError, DurationMs: time.Since(startTime).Milliseconds()}
			return
		}

		var mcpDropNotice string
		mcpServers, mcpDropNotice = filterACPMcpServersForTurn(
			mcpServers,
			extractACPMcpCapabilities(initResult),
			"mcode",
			b.cfg,
		)
		cwd := opts.Cwd
		if cwd == "" {
			cwd = "."
		}

		var sessionOptions json.RawMessage
		if opts.ResumeSessionID != "" {
			if !mcodeLoadSessionSupported(initResult) {
				finalStatus = "failed"
				finalError = "mcode ACP does not support session loading; retry with a fresh session"
				resumeRejected = true
				resCh <- Result{
					Status:         finalStatus,
					Error:          finalError,
					DurationMs:     time.Since(startTime).Milliseconds(),
					ResumeRejected: true,
				}
				return
			}
			if err := mcodeWaitForSessionStartup(runCtx); err != nil {
				finalStatus, finalError = mcodeRequestFailure(runCtx, opts.Timeout, "session/load", err)
				resCh <- Result{
					Status:         finalStatus,
					Error:          finalError,
					DurationMs:     time.Since(startTime).Milliseconds(),
					ResumeRejected: resumeRejected,
				}
				return
			}
			result, loadErr := c.request(runCtx, "session/load", map[string]any{
				"cwd":        cwd,
				"sessionId":  opts.ResumeSessionID,
				"mcpServers": mcpServers,
			})
			if loadErr != nil {
				finalStatus, finalError = mcodeRequestFailure(runCtx, opts.Timeout, "session/load", loadErr)
				if finalStatus == "failed" && isACPSessionNotFound(loadErr) {
					resumeRejected = true
				}
				resCh <- Result{
					Status:         finalStatus,
					Error:          finalError,
					DurationMs:     time.Since(startTime).Milliseconds(),
					ResumeRejected: resumeRejected,
				}
				return
			}
			var changed bool
			sessionID, changed = resolveResumedSessionID(opts.ResumeSessionID, result)
			resumeLanded = !changed
			if changed {
				b.cfg.Logger.Warn("mcode returned a different session id on resume; continuing with the new id",
					"requested", opts.ResumeSessionID, "actual", sessionID)
			}
			sessionOptions = result
		} else {
			if err := mcodeWaitForSessionStartup(runCtx); err != nil {
				finalStatus, finalError = mcodeRequestFailure(runCtx, opts.Timeout, "session/new", err)
				resCh <- Result{Status: finalStatus, Error: finalError, DurationMs: time.Since(startTime).Milliseconds()}
				return
			}
			result, newErr := c.request(runCtx, "session/new", map[string]any{
				"cwd":        cwd,
				"mcpServers": mcpServers,
			})
			if newErr != nil {
				finalStatus, finalError = mcodeRequestFailure(runCtx, opts.Timeout, "session/new", newErr)
				resCh <- Result{Status: finalStatus, Error: finalError, DurationMs: time.Since(startTime).Milliseconds()}
				return
			}
			sessionID = extractACPSessionID(result)
			sessionOptions = result
			if sessionID == "" {
				resCh <- Result{
					Status:     "failed",
					Error:      "mcode session/new returned no session ID",
					DurationMs: time.Since(startTime).Milliseconds(),
				}
				return
			}
		}

		c.sessionID = sessionID
		supplements.mu.Lock()
		supplements.sessionID = sessionID
		supplements.mu.Unlock()
		if opts.SystemPrompt != "" {
			b.cfg.Logger.Debug("mcode ignoring ExecOptions.SystemPrompt; using cwd-scoped AGENTS.md", "cwd", opts.Cwd)
		}
		// A model switch rewrites the session's config options, and MCode's
		// effort option depends on the model, so the switch response is what
		// describes the session from here on.
		stateIsCurrent := true
		// Token usage is keyed by the model the session reports, not the
		// configured one: a foreign id is ignored and MCode may fall back.
		sessionModel, _ := acpConfigOptionCurrentValue(sessionOptions, "model")
		if opts.Model != "" && !looksLikeMcodeModelID(opts.Model) {
			// A model id from another runtime was never a choice for MCode — an
			// agent moved here, or a stale manual entry — so the session keeps
			// the CLI default instead of failing on a value nobody meant here.
			b.cfg.Logger.Warn("mcode ignoring a model id that is not a MCode model value; using the CLI default", "model", opts.Model)
		} else if opts.Model != "" {
			switched, err := c.request(runCtx, "session/set_config_option", map[string]any{
				"sessionId": sessionID,
				"configId":  "model",
				"value":     opts.Model,
			})
			if err != nil {
				finalStatus, finalError = mcodeRequestFailure(runCtx, opts.Timeout, "session/set_config_option", err)
				if finalStatus == "failed" {
					// The member picked this model, so name it and say how to
					// recover rather than surfacing a raw RPC error.
					finalError = fmt.Sprintf("mcode rejected model %q: %v; pick another model or clear it to use the CLI default", opts.Model, err)
				}
				if setupFailureWithholdsSessionID(opts) {
					sessionID = ""
				}
				resCh <- Result{Status: finalStatus, Error: finalError, DurationMs: time.Since(startTime).Milliseconds()}
				return
			}
			if hasACPConfigOptions(switched) {
				sessionOptions = switched
			} else {
				stateIsCurrent = false
			}
			// MCode accepted the switch; prefer the model it echoes back.
			sessionModel = opts.Model
			if current, ok := acpConfigOptionCurrentValue(switched, "model"); ok {
				sessionModel = current
			}
		}
		applyACPEffortOption(runCtx, c.request, "mcode", b.cfg.Logger,
			sessionID, sessionOptions, opts.ThinkingLevel, stateIsCurrent)
		streamingCurrentTurn.Store(true)
		// Steering opens only once the prompt is on the wire and closes as
		// soon as it answers, so a supplement can never target setup or a
		// finished turn.
		turnPrompt := acpTurnPromptWithFallback(prompt, opts, resumeLanded)
		_, err = c.requestAndNotifySent(runCtx, "session/prompt", map[string]any{
			"sessionId": sessionID,
			"prompt": []map[string]any{
				{"type": "text", "text": turnPrompt + mcpDropNotice},
			},
		}, func() {
			if opts.EnableTaskSupplement {
				supplements.active.Store(true)
			}
		})
		supplements.stop()
		if err != nil {
			finalStatus, finalError = mcodeRequestFailure(runCtx, opts.Timeout, "session/prompt", err)
			if opts.ResumeSessionID != "" && isACPSessionNotFound(err) {
				resumeRejected = true
				sessionID = ""
			}
		} else {
			select {
			case result := <-promptDone:
				c.mergeUsage(result.usage)
				promptStopReason = result.stopReason
				if result.stopReason == "cancelled" {
					finalStatus = "aborted"
					finalError = "execution cancelled"
				}
			default:
			}
			waitForACPNotificationQuiescence(runCtx, activity, readerDone, acpNotificationQuietTime, mcodeReaderDrainGrace)
		}
		streamingCurrentTurn.Store(false)

		duration := time.Since(startTime)
		_ = stdin.Close()
		cancel()
		<-readerDone
		<-stderrDone

		finalOutput, fullOutput := deliverable.result()
		finalStatus, finalError = promoteACPResultOnProviderError(
			finalStatus,
			finalError,
			fullOutput,
			providerErr,
		)
		// session/prompt also answers successfully for a refused or capped turn;
		// fail it here unless a more specific check above already explained it.
		finalStatus, finalError = failACPRunOnStopReason("mcode", finalStatus, finalError, promptStopReason)
		var usage map[string]TokenUsage
		if accumulated := c.accumulatedUsage(); acpUsagePresent(accumulated) {
			usage = map[string]TokenUsage{mcodeUsageModel(sessionModel): accumulated}
		}
		resCh <- Result{
			Status:         finalStatus,
			Output:         finalOutput,
			Error:          finalError,
			DurationMs:     duration.Milliseconds(),
			SessionID:      sessionID,
			ResumeRejected: resumeRejected,
			Usage:          usage,
		}
	}()

	session := &Session{Messages: msgStream.ch, Result: resCh}
	if opts.EnableTaskSupplement {
		session.Supplement = supplements.send
		session.SupplementReady = supplements.ready
	}
	cleanup := releaseMCP
	releaseMCP = nil
	return wrapSessionCleanup(session, cleanup), nil
}

// looksLikeMcodeModelID reports whether a model string can be a MCode model
// config value. Those are `m:<provider>:<model>:v:<variant>`; anything else
// belongs to another runtime.
func looksLikeMcodeModelID(model string) bool {
	return strings.HasPrefix(model, "m:")
}

// mcodeUsageModel turns a MCode model config value
// (`m:<provider>:<model>:v:<variant>`) into the model name token usage is
// recorded under, e.g. `MiniMax-M4`, so the price tables can resolve it. A
// value that does not have that shape stays "unknown" rather than guessing.
func mcodeUsageModel(configValue string) string {
	rest, ok := strings.CutPrefix(strings.TrimSpace(configValue), "m:")
	if !ok {
		return "unknown"
	}
	_, rest, ok = strings.Cut(rest, ":")
	if !ok {
		return "unknown"
	}
	i := strings.LastIndex(rest, ":v:")
	if i < 0 {
		return "unknown"
	}
	if model := strings.TrimSpace(rest[:i]); model != "" {
		return model
	}
	return "unknown"
}

func mcodeLoadSessionSupported(result json.RawMessage) bool {
	var payload struct {
		AgentCapabilities struct {
			LoadSession bool `json:"loadSession"`
		} `json:"agentCapabilities"`
	}
	return json.Unmarshal(result, &payload) == nil && payload.AgentCapabilities.LoadSession
}

func mcodeWaitForSessionStartup(ctx context.Context) error {
	timer := time.NewTimer(mcodeSessionStartupReadyDelay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func mcodeRequestFailure(ctx context.Context, timeout time.Duration, operation string, err error) (string, string) {
	if ctx.Err() == context.DeadlineExceeded {
		return "timeout", fmt.Sprintf("mcode timed out during %s after %s", operation, timeout)
	}
	if ctx.Err() == context.Canceled {
		return "aborted", "execution cancelled"
	}
	if mcodeSessionStartupExited(operation, err) {
		return "failed", "mcode session/new failed after initialize: MiniMax Code ACP exited before starting a session; retry agent creation, and if it persists upgrade MiniMax Code or verify `mcode acp` starts successfully"
	}
	return "failed", fmt.Sprintf("mcode %s failed: %v", operation, err)
}

func mcodeSessionStartupExited(operation string, err error) bool {
	if operation != "session/new" {
		return false
	}
	// Only trust transport-level signals. A still-running MCode reports
	// session/new failures as a JSON-RPC error, and session/new is where
	// mcpServers are launched, so text matching on "process exited" or
	// "broken pipe" would rewrite a caller's real MCP startup error into
	// an MCode-exited message and drop its root cause.
	return errors.Is(err, errMcodeProcessExited) || errors.Is(err, io.ErrClosedPipe) || errors.Is(err, syscall.EPIPE)
}
