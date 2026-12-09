package agent

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// freehandBlockedArgs are flags hardcoded by the daemon that must not be
// overridden by user-configured custom_args. `acp` is the protocol
// subcommand that carries the ACP JSON-RPC transport; anything that starts
// an interactive session (-p/--print/--resume/-c), opens the browser UI
// (web), edits auth (login) or prints help would switch the CLI into a mode
// that never starts the ACP server.
//
// FreeHand's global options (--provider, --model, --api-base, ...) must
// precede the `acp` subcommand on argv, but custom_args are appended after
// the launch header, so there is no supported custom_args channel for them:
// the provider and model come from `freehand login` / ~/.freehand config
// (see ModelSelectionSupported). Blocking the whole family fails closed
// instead of letting a misplaced flag abort the acp subcommand parse.
var freehandBlockedArgs = map[string]blockedArgMode{
	"acp":           blockedStandalone,
	"--help":        blockedStandalone,
	"-h":            blockedStandalone,
	"login":         blockedStandalone,
	"web":           blockedStandalone,
	"status":        blockedStandalone,
	"check":         blockedStandalone,
	"doctor":        blockedStandalone,
	"sessions":      blockedStandalone,
	"stats":         blockedStandalone,
	"gc":            blockedStandalone,
	"update":        blockedStandalone,
	"mcp":           blockedStandalone,
	"models":        blockedStandalone,
	"skills":        blockedStandalone,
	"-p":            blockedWithValue,
	"--print":       blockedWithValue,
	"-c":            blockedStandalone,
	"--continue":    blockedStandalone,
	"--resume":      blockedWithValue,
	"--provider":    blockedWithValue,
	"--model":       blockedWithValue,
	"--api-base":    blockedWithValue,
	"--api-key-env": blockedWithValue,
}

// freehandBackend implements Backend by spawning `freehand acp` and
// communicating via the standard ACP (Agent Client Protocol) JSON-RPC 2.0
// transport over stdin/stdout.
//
// FreeHand (microsoft/FreeHand, PyPI `freehand-ai`) is Microsoft's
// minimalist "agent harness that leaves the decisions to the model": a
// ~200-word runtime prompt, one bash tool, and a context the model trims
// itself. Its `freehand acp` subcommand (added in 0.1.4) exposes ACP v1 over
// stdio, so the backend reuses the shared hermesClient ACP transport — only
// the binary, the session bootstrap and the resume path differ. Verified
// against the FreeHand 0.1.4 source (src/freehand/acp.py); the departures
// from vanilla ACP that shape this file are:
//
//   - initialize answers {protocolVersion, agentInfo, agentCapabilities:
//     {loadSession: true, mcpCapabilities: {http: true, sse: false}},
//     authMethods: []}. There is no session/resume: continuity goes through
//     session/load with the exact saved session id.
//   - session/new answers exactly {sessionId}; no model catalog and no
//     currentModelId, and no handler reads a model param ("ACP model/mode
//     selectors are not exposed in this version"), so ModelSelectionSupported
//     opts FreeHand out — the model belongs to `freehand login` / config.
//   - session/load replays the saved transcript (user/assistant/thought
//     chunks plus tool_call frames) as session/update notifications BEFORE
//     answering the load request. The streamingCurrentTurn gate stays closed
//     until session/prompt is sent, so the replay is dropped instead of
//     re-emitting the previous answer as this turn's output.
//   - session/load requires cwd to resolve to the session's saved workdir —
//     the daemon reuses one workdir per task, so a load failure that is not
//     "Session not found" is a genuine mismatch, not a rejection.
//   - session/prompt resolves asynchronously with {stopReason} only: no
//     content, no usage. stopReason is end_turn / refusal /
//     max_turn_requests / max_tokens / cancelled; a failed turn or reached
//     usage limit arrives as JSON-RPC -32603, and a missing-credentials
//     prompt as -32000 "Authentication required. Run `freehand login`...".
//   - There is no ACP permission-request mechanism at all: FreeHand executes
//     every bash command with the user's permissions by design, so nothing
//     ever needs auto-approval.
//   - session/new and session/load both consume client-supplied mcpServers
//     (stdio + Streamable HTTP), unlike ZeroClaw which discards them; the
//     broker binds them per session and a loaded session needs the specs
//     re-supplied ("Reconnecting requires fresh mcpServers").
//
// Trust: FreeHand only feeds a project's AGENTS.md / skills into sessions
// for trusted project folders; ACP sessions do not auto-trust (verified in
// session.create: project_instructions = trust(cwd) is True). The daemon's
// runtime brief is therefore also prepended to the prompt text (see
// opts.SystemPrompt below), exactly like zeroclaw, so the brief reaches the
// model even in an untrusted workdir.
//
// MinVersions requires FreeHand 0.1.4+, the first release shipping
// `freehand acp`.
type freehandBackend struct {
	cfg Config
}

var (
	freehandReaderDrainGrace      = 2 * time.Second
	freehandNotificationQuietTime = 250 * time.Millisecond
)

// freehandMessageStream serializes sends and the final close so a late
// stdout reader cannot send on a closed channel. Mirrors zeroclaw/dim/grok.
type freehandMessageStream struct {
	ch     chan Message
	mu     sync.Mutex
	closed bool
}

func newFreehandMessageStream(size int) *freehandMessageStream {
	return &freehandMessageStream{ch: make(chan Message, size)}
}

func (s *freehandMessageStream) send(msg Message) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	trySend(s.ch, msg)
}

func (s *freehandMessageStream) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	close(s.ch)
}

// freehandResumeRejected reports whether a session/load error means "this
// session id no longer exists on the agent side" (curable by restarting
// fresh) rather than a transport or cwd-mismatch failure. FreeHand phrases
// its load-time miss as -32602 "Session not found.", which
// isACPSessionNotFound already recognises.
func freehandResumeRejected(err error) bool {
	return isACPSessionNotFound(err)
}

func (b *freehandBackend) Execute(ctx context.Context, prompt string, opts ExecOptions) (*Session, error) {
	execPath := b.cfg.ExecutablePath
	if execPath == "" {
		execPath = "freehand"
	}
	if _, err := exec.LookPath(execPath); err != nil {
		return nil, fmt.Errorf("freehand executable not found at %q: %w", execPath, err)
	}

	// Translate the agent's mcp_config (Claude-style object of objects) into
	// the array shape ACP session/new and session/load expect. Fail closed on
	// malformed JSON so the launch surfaces the real error instead of
	// silently dropping all MCP servers. FreeHand binds the servers to the
	// session (its broker serves them per session) and a loaded session needs
	// the specs re-supplied, so the same list goes to both open paths.
	mcpServers, err := buildACPMcpServers(opts.McpConfig, b.cfg.Logger)
	if err != nil {
		return nil, fmt.Errorf("freehand: invalid mcp_config: %w", err)
	}

	timeout := opts.Timeout
	runCtx, cancel := runContext(ctx, timeout)

	freehandArgs := append([]string{"acp"}, filterCustomArgs(opts.CustomArgs, freehandBlockedArgs, b.cfg.Logger)...)

	cmd := b.cfg.commandAt(execPath).exec(runCtx, freehandArgs...)
	hideAgentWindow(cmd)
	b.cfg.logAgentCommand(cmd, newAgentCommandLogArgs(freehandArgs, trustAgentCommandPositional(0, "acp")))
	if opts.Cwd != "" {
		cmd.Dir = opts.Cwd
	}
	cmd.Env = buildEnv(b.cfg.Env)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("freehand stdout pipe: %w", err)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("freehand stdin pipe: %w", err)
	}
	// StderrPipe + an explicit copier give us a join point (`stderrDone`)
	// before the failure-promotion decision; see hermes.go for why the
	// io.MultiWriter form races with stopReason=end_turn under load.
	providerErr := newACPProviderErrorSniffer("freehand")
	stderr, err := cmd.StderrPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("freehand stderr pipe: %w", err)
	}

	if err := startOwnedProcessTree(cmd, b.cfg.Logger); err != nil {
		cancel()
		return nil, fmt.Errorf("start freehand: %w", err)
	}

	stderrSink := io.MultiWriter(newLogWriter(b.cfg.Logger, "[freehand:stderr] "), providerErr)
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		_, _ = io.Copy(stderrSink, stderr)
	}()

	b.cfg.Logger.Info("freehand acp started", "pid", cmd.Process.Pid, "cwd", opts.Cwd)

	msgStream := newFreehandMessageStream(256)
	resCh := make(chan Result, 1)

	// FreeHand streams interim narration and the final answer as the same
	// agent_message_chunk type; the tracker keeps only the post-tool-call
	// block for Result.Output while retaining the full text for error
	// detection.
	var deliverable acpDeliverableTracker
	// streamingCurrentTurn gates every session update so that the
	// session/load transcript replay — which FreeHand emits before answering
	// the load request — is dropped instead of duplicating the previous
	// answer into this turn's output. It must default to false and flip to
	// true only just before session/prompt is sent.
	var streamingCurrentTurn atomic.Bool

	promptDone := make(chan hermesPromptResult, 1)
	activity := make(chan struct{}, 1)

	c := &hermesClient{
		cfg:              b.cfg,
		stdin:            stdin,
		pending:          make(map[int]*pendingRPC),
		pendingTools:     make(map[string]*pendingToolCall),
		selectPermission: selectACPPermissionOption,
		acceptNotification: func(string) bool {
			return streamingCurrentTurn.Load()
		},
		onActivity: func() {
			select {
			case activity <- struct{}{}:
			default:
			}
		},
		onMessage: func(msg Message) {
			if !streamingCurrentTurn.Load() {
				return
			}
			if msg.Type == MessageToolUse {
				// Re-normalise tool titles the same way kimi/traecli/grok/dim
				// do so the UI sees consistent snake_case names.
				msg.Tool = kimiToolNameFromTitle(msg.Tool)
			}
			deliverable.observe(msg)
			msgStream.send(msg)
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

	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		scanner := newAgentStreamScanner(stdout)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			c.handleLine(line)
		}
		c.closeAllPending(fmt.Errorf("freehand process exited"))
	}()

	go func() {
		defer cancel()
		defer msgStream.close()
		defer close(resCh)
		defer func() {
			stdin.Close()
			_ = cmd.Wait()
			releaseProcessGroup(cmd)
		}()

		startTime := time.Now()
		finalStatus := "completed"
		var finalError string
		var sessionID string
		// Set when the ACP runtime refuses the session we asked to
		// resume. Only that is curable by starting a fresh session, so
		// handshake/network failures below must leave it false.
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
			finalStatus = "failed"
			finalError = fmt.Sprintf("freehand initialize failed: %v", err)
			resCh <- Result{Status: finalStatus, Error: finalError, DurationMs: time.Since(startTime).Milliseconds()}
			return
		}
		// initialize's authMethods is always empty today; FreeHand fails a
		// prompt without credentials with an explicit -32000 instead, which
		// the prompt path below surfaces verbatim.
		_ = initResult

		cwd := opts.Cwd
		if cwd == "" {
			cwd = "."
		}

		if opts.ResumeSessionID != "" {
			// FreeHand has no session/resume; session/load is the only
			// continuity path. It replays the saved transcript as
			// session/update notifications before answering (the gate above
			// drops them) and requires cwd to match the session's saved
			// workdir, which the daemon's per-task workdir reuse satisfies.
			result, err := c.request(runCtx, "session/load", map[string]any{
				"sessionId":  opts.ResumeSessionID,
				"cwd":        cwd,
				"mcpServers": mcpServers,
			})
			if err != nil {
				if freehandResumeRejected(err) {
					b.cfg.Logger.Warn("freehand session/load found no such session; the daemon will retry fresh",
						"backend", "freehand",
						"requested_session", opts.ResumeSessionID,
					)
					resumeRejected = true
					resCh <- Result{Status: "failed", Error: fmt.Sprintf("freehand session/load failed: %v", err), DurationMs: time.Since(startTime).Milliseconds(), ResumeRejected: resumeRejected}
					return
				}
				if runCtx.Err() == context.DeadlineExceeded {
					finalStatus = "timeout"
					finalError = fmt.Sprintf("freehand timed out during session/load: %v", timeout)
				} else if runCtx.Err() == context.Canceled {
					finalStatus = "aborted"
					finalError = fmt.Sprintf("freehand aborted: %v", err)
				} else {
					finalStatus = "failed"
					finalError = fmt.Sprintf("freehand session/load failed: %v", err)
				}
				resCh <- Result{Status: finalStatus, Error: finalError, DurationMs: time.Since(startTime).Milliseconds(), ResumeRejected: resumeRejected}
				return
			}
			// session/load answers a bare {} — the loaded id is the one we
			// asked for, validated against the saved workdir above.
			sessionID = opts.ResumeSessionID
			_ = result
		} else {
			result, err := c.request(runCtx, "session/new", map[string]any{
				"cwd":        cwd,
				"mcpServers": mcpServers,
			})
			if err != nil {
				if runCtx.Err() == context.DeadlineExceeded {
					finalStatus = "timeout"
					finalError = fmt.Sprintf("freehand timed out during session/new: %v", timeout)
				} else if runCtx.Err() == context.Canceled {
					finalStatus = "aborted"
					finalError = fmt.Sprintf("freehand aborted: %v", err)
				} else {
					finalStatus = "failed"
					finalError = fmt.Sprintf("freehand session/new failed: %v", err)
				}
				resCh <- Result{Status: finalStatus, Error: finalError, DurationMs: time.Since(startTime).Milliseconds()}
				return
			}
			sessionID = extractACPSessionID(result)
			if sessionID == "" {
				finalStatus = "failed"
				finalError = "freehand session/new returned no session ID"
				resCh <- Result{Status: finalStatus, Error: finalError, DurationMs: time.Since(startTime).Milliseconds()}
				return
			}
		}

		c.sessionID = sessionID
		// Early session pin so a cancelled run still preserves resume pointer.
		msgStream.send(Message{Type: MessageStatus, Status: "running", SessionID: sessionID})
		b.cfg.Logger.Info("freehand session ready", "session_id", sessionID)

		userText := prompt
		if opts.SystemPrompt != "" {
			// FreeHand reads no system prompt over ACP, and an untrusted
			// project folder's AGENTS.md never reaches the model (trust is
			// per-project, decided interactively). Prepending the runtime
			// brief to the prompt text is the one channel that always lands.
			userText = opts.SystemPrompt + "\n\n---\n\n" + prompt
		}

		streamingCurrentTurn.Store(true)
		_, err = c.request(runCtx, "session/prompt", map[string]any{
			"sessionId": sessionID,
			"prompt": []map[string]any{
				{"type": "text", "text": userText},
			},
		})
		if err != nil {
			if runCtx.Err() == context.DeadlineExceeded {
				finalStatus = "timeout"
				finalError = fmt.Sprintf("freehand timed out after %s", timeout)
			} else if runCtx.Err() == context.Canceled {
				finalStatus = "aborted"
				finalError = "execution cancelled"
			} else {
				finalStatus = "failed"
				finalError = fmt.Sprintf("freehand session/prompt failed: %v", err)
			}
		} else {
			select {
			case pr := <-promptDone:
				if pr.stopReason == "cancelled" {
					finalStatus = "aborted"
					finalError = "freehand cancelled the prompt"
				}
				c.mergeUsage(pr.usage)
			default:
			}
			// Give the stdout reader a bounded chance to consume notifications
			// FreeHand may emit just after session/prompt returns. Closing
			// stdin at the response boundary otherwise races the reader and
			// truncates the final text — the same race fixed for
			// hermes/dim/grok/zeroclaw.
			waitForACPNotificationQuiescence(runCtx, activity, readerDone, freehandNotificationQuietTime, freehandReaderDrainGrace)
		}

		duration := time.Since(startTime)
		b.cfg.Logger.Info("freehand finished", "pid", cmd.Process.Pid, "status", finalStatus, "duration", duration.Round(time.Millisecond).String())

		stdin.Close()
		cancel()

		// FreeHand's ACP server may keep the process — and the stdout/stderr
		// pipes — open briefly after session/prompt returns. Bound the drain.
		drainCtx, drainCancel := context.WithTimeout(context.Background(), freehandReaderDrainGrace)
		select {
		case <-readerDone:
		case <-drainCtx.Done():
		}
		select {
		case <-stderrDone:
		case <-drainCtx.Done():
		}
		drainCancel()
		streamingCurrentTurn.Store(false)

		finalOutput, providerErrorOutput := deliverable.result()

		// Promote completed→failed when stderr or the agent text stream show a
		// terminal upstream-LLM failure (auth / rate-limit / HTTP 4xx). It
		// reads the full text stream, not the deliverable, so a give-up turn
		// that lands before a tool call stays visible.
		finalStatus, finalError = promoteACPResultOnProviderError(finalStatus, finalError, providerErrorOutput, providerErr)

		u := c.accumulatedUsage()

		// FreeHand 0.1.4 reports no token counts over ACP — session/prompt
		// resolves with {stopReason} only — so usageMap stays nil today. If a
		// later release reports usage without a per-turn model id, keep it
		// under "unknown": initialize carries no model id and session/load
		// binds the session's own provider, so there is no authoritative
		// per-turn model source yet.
		var usageMap map[string]TokenUsage
		if acpUsagePresent(u) {
			usageMap = map[string]TokenUsage{"unknown": u}
		}

		resCh <- Result{
			Status:         finalStatus,
			Output:         finalOutput,
			Error:          finalError,
			DurationMs:     duration.Milliseconds(),
			SessionID:      sessionID,
			ResumeRejected: resumeRejected,
			Usage:          usageMap,
		}
	}()

	return &Session{Messages: msgStream.ch, Result: resCh}, nil
}
