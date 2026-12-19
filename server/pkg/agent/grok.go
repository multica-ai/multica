package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// grokBlockedArgs are flags/subcommands hardcoded by the daemon that must not
// be overridden by user-configured custom_args. `agent` + `stdio` select the
// ACP transport; `--always-approve` is daemon-owned so headless Multica runs
// do not block on interactive permission prompts. Switching into
// headless/serve/leader/print modes would break the daemon↔grok ACP contract.
// Model / thinking are managed via session/set_model and --effort.
var grokBlockedArgs = map[string]blockedArgMode{
	"agent":                    blockedStandalone,
	"stdio":                    blockedStandalone,
	"headless":                 blockedStandalone,
	"serve":                    blockedStandalone,
	"leader":                   blockedStandalone,
	"--always-approve":         blockedStandalone,
	"--yolo":                   blockedStandalone,
	"--no-auto-update":         blockedStandalone,
	"--no-alt-screen":          blockedStandalone,
	"-p":                       blockedStandalone,
	"--print":                  blockedStandalone,
	"--single":                 blockedWithValue,
	"--output-format":          blockedWithValue,
	"--permission-mode":        blockedWithValue,
	"-m":                       blockedWithValue,
	"--model":                  blockedWithValue,
	"--reasoning-effort":       blockedWithValue,
	"--effort":                 blockedWithValue,
	"-r":                       blockedWithValue,
	"--resume":                 blockedWithValue,
	"-c":                       blockedStandalone,
	"--continue":               blockedStandalone,
	"-s":                       blockedWithValue,
	"--session-id":             blockedWithValue,
	"--system-prompt-override": blockedWithValue,
	"--cwd":                    blockedWithValue,
	"-w":                       blockedOptionalValue,
	"--worktree":               blockedOptionalValue,
	"--ref":                    blockedWithValue,
	"--fork-session":           blockedStandalone,
}

// grokBackend implements Backend by spawning
// `grok --no-auto-update agent --always-approve [--effort <level>] stdio`
// and communicating via the standard ACP (Agent Client Protocol) JSON-RPC 2.0
// transport over stdin/stdout.
//
// This targets xAI's Grok Build CLI (the `grok` binary). Grok Build exposes
// ACP via `grok agent stdio` (flags such as --always-approve and
// --effort belong on the `agent` command, before the transport
// subcommand). We reuse hermesClient (same as traecli/kimi/kiro/qoder) with
// provider-specific launch args and tool-name normalization.
//
// Capability notes: we attempt session/load on resume and session/set_model
// when a model is requested; if a particular Grok Build version lacks those
// methods, the run fails with a clear error rather than silently continuing
// on the wrong session/model. Real initialize (0.2.x) advertises
// loadSession:true and mcpCapabilities {http, …}.
type grokBackend struct {
	cfg Config
}

var (
	grokReaderDrainGrace      = 2 * time.Second
	grokNotificationQuietTime = 250 * time.Millisecond
)

// grokMessageStream serializes sends and the final close so a late stdout
// reader cannot send on a closed channel. Mirrors traecli/qoder.
type grokMessageStream struct {
	ch     chan Message
	mu     sync.Mutex
	closed bool
}

// grokSupplementSession exposes xAI's ACP interjection extension only while
// the matching session/prompt request is active. Grok Build does not advertise
// this vendor extension during initialize, so the daemon separately gates the
// feature by the CLI version that introduced atomic in-turn interjections.
type grokSupplementSession struct {
	client    *hermesClient
	mu        sync.RWMutex
	sessionID string
	active    atomic.Bool
}

// grokSupplementTimeout bounds the wait for an ACP interjection acknowledgement.
var grokSupplementTimeout = 8 * time.Second

func (s *grokSupplementSession) stop() {
	s.active.Store(false)
}

func (s *grokSupplementSession) ready() bool {
	if !s.active.Load() {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sessionID != ""
}

func (s *grokSupplementSession) send(ctx context.Context, text string) error {
	if !s.active.Load() {
		return fmt.Errorf("grok turn is no longer active")
	}
	s.mu.RLock()
	sessionID := s.sessionID
	s.mu.RUnlock()
	if sessionID == "" {
		return fmt.Errorf("grok session is not ready for interjection")
	}
	// ACP custom method names are underscore-prefixed on the JSON-RPC wire;
	// Grok's ACP server strips that marker before routing to x.ai/interject.
	rpcCtx, cancel := context.WithTimeout(ctx, grokSupplementTimeout)
	defer cancel()
	response, err := s.client.request(rpcCtx, "_x.ai/interject", map[string]any{
		"sessionId": sessionID,
		"text":      text,
	})
	if err != nil {
		return fmt.Errorf("grok x.ai/interject failed: %w", err)
	}
	// Grok's extension wraps its acknowledgement inside the JSON-RPC result:
	// {"result":{"status":"queued"}}. The extension can also return an
	// in-band error, so a successful JSON-RPC frame alone is not delivery.
	var result struct {
		Result json.RawMessage `json:"result"`
		Error  json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(response, &result); err != nil {
		return fmt.Errorf("grok x.ai/interject returned an invalid response: %w", err)
	}
	if len(result.Error) > 0 && string(result.Error) != "null" {
		var providerError string
		if err := json.Unmarshal(result.Error, &providerError); err != nil || providerError == "" {
			providerError = "provider extension error"
		}
		return fmt.Errorf("grok x.ai/interject rejected: %s", providerError)
	}
	var nested struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(result.Result, &nested); err != nil {
		return fmt.Errorf("grok x.ai/interject returned an invalid result: %w", err)
	}
	if nested.Status != "queued" {
		return fmt.Errorf("grok x.ai/interject returned status %q, want queued", nested.Status)
	}
	return nil
}

func newGrokMessageStream(size int) *grokMessageStream {
	return &grokMessageStream{ch: make(chan Message, size)}
}

func (s *grokMessageStream) send(msg Message) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	trySend(s.ch, msg)
}

func (s *grokMessageStream) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	close(s.ch)
}

func (b *grokBackend) Execute(ctx context.Context, prompt string, opts ExecOptions) (*Session, error) {
	execPath := b.cfg.ExecutablePath
	if execPath == "" {
		execPath = "grok"
	}
	if _, err := exec.LookPath(execPath); err != nil {
		return nil, fmt.Errorf("grok executable not found at %q: %w", execPath, err)
	}

	// Translate the agent's mcp_config (Claude-style object of objects) into
	// the array shape ACP session/new and session/load expect. Fail closed on
	// malformed JSON so the launch surfaces the real error instead of silently
	// dropping every MCP server.
	mcpServers, err := buildACPMcpServers(opts.McpConfig, b.cfg.Logger)
	if err != nil {
		return nil, fmt.Errorf("grok: invalid mcp_config: %w", err)
	}

	timeout := opts.Timeout
	runCtx, cancel := runContext(ctx, timeout)

	// Flags on `grok agent` come before the transport subcommand (`stdio`).
	// Thinking is a process-level flag on the agent command; model is set
	// after session create via session/set_model (ACP).
	//
	// `--no-auto-update` is a *global* flag (before the `agent` subcommand):
	// xAI recommends it for headless/ACP/CI runs so a background update check
	// never interferes with an unattended daemon task. It is daemon-owned
	// (grokBlockedArgs) so user custom_args cannot double it or strip it.
	grokArgs := []string{"--no-auto-update", "agent", "--always-approve"}
	if opts.ThinkingLevel != "" {
		grokArgs = append(grokArgs, "--effort", opts.ThinkingLevel)
	}
	grokArgs = append(grokArgs, filterCustomArgs(opts.CustomArgs, grokBlockedArgs, b.cfg.Logger)...)
	grokArgs = append(grokArgs, "stdio")

	cmd := b.cfg.commandAt(execPath).exec(runCtx, grokArgs...)
	hideAgentWindow(cmd)
	b.cfg.logAgentCommand(cmd, newAgentCommandLogArgs(grokArgs,
		trustAgentCommandPositional(1, "agent"),
		trustAgentCommandPositional(len(grokArgs)-1, "stdio"),
	))
	if opts.Cwd != "" {
		cmd.Dir = opts.Cwd
	}
	childEnv := buildEnv(b.cfg.Env)
	cmd.Env = childEnv

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("grok stdout pipe: %w", err)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("grok stdin pipe: %w", err)
	}
	// StderrPipe + an explicit copier give us a join point (`stderrDone`) that
	// fires before the failure-promotion decision; see hermes.go for why the
	// io.MultiWriter form races with stopReason=end_turn under load.
	providerErr := newACPProviderErrorSniffer("grok")
	stderr, err := cmd.StderrPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("grok stderr pipe: %w", err)
	}

	if err := startOwnedProcessTree(cmd, b.cfg.Logger); err != nil {
		cancel()
		return nil, fmt.Errorf("start grok: %w", err)
	}

	stderrSink := io.MultiWriter(newLogWriter(b.cfg.Logger, "[grok:stderr] "), providerErr)
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		_, _ = io.Copy(stderrSink, stderr)
	}()

	b.cfg.Logger.Info("grok acp started", "pid", cmd.Process.Pid, "cwd", opts.Cwd)

	msgStream := newGrokMessageStream(256)
	resCh := make(chan Result, 1)
	supplements := &grokSupplementSession{}

	// Grok streams interim narration and the final answer as the same
	// agent_message_chunk type; the tracker keeps only the post-tool-call block
	// for Result.Output while retaining the full text for error detection.
	var deliverable acpDeliverableTracker
	var streamingCurrentTurn atomic.Bool

	promptDone := make(chan hermesPromptResult, 1)
	activity := make(chan struct{}, 1)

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
		onMessage: func(msg Message) {
			if !streamingCurrentTurn.Load() {
				return
			}
			if msg.Type == MessageToolUse {
				// Re-normalise capitalised titles ("Read file: …") the same way
				// kimi/traecli do so the UI sees consistent snake_case names.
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
	supplements.client = c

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
		c.closeAllPending(fmt.Errorf("grok process exited"))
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
		// promptStopReason is the session/prompt stopReason, judged by
		// failACPRunOnStopReason once every more specific outcome check ran.
		var promptStopReason string
		var sessionID string
		// Set when the ACP runtime refuses the session we asked to
		// resume. Only that is curable by starting a fresh session, so
		// handshake/network failures below must leave it false.
		var resumeRejected bool
		effectiveModel := strings.TrimSpace(opts.Model)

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
			finalError = fmt.Sprintf("grok initialize failed: %v", err)
			resCh <- Result{Status: finalStatus, Error: finalError, DurationMs: time.Since(startTime).Milliseconds()}
			return
		}

		// Grok's ACP surface requires an explicit auth handshake between
		// `initialize` and any session operation: read the advertised
		// authMethods, pick one, and send `authenticate` before session/new
		// or session/load. Skipping this makes a real, logged-in CLI reject
		// every session op (the fake ACP in tests happens to accept them,
		// which is exactly why this must be asserted in tests too). xAI's
		// documented preference is the API key when XAI_API_KEY is set and
		// offered, otherwise the cached login token.
		// Ref: https://docs.x.ai/build/cli/headless-scripting
		methodIDs, err := selectGrokAuthMethods(extractACPAuthMethods(initResult), envHasNonEmpty(childEnv, "XAI_API_KEY"))
		if err != nil {
			finalStatus = "failed"
			finalError = fmt.Sprintf("grok authentication setup failed: %v", err)
			resCh <- Result{Status: finalStatus, Error: finalError, DurationMs: time.Since(startTime).Milliseconds()}
			return
		}
		// Try each advertised method in preference order. A credential that is
		// present is not necessarily a credential that works — an expired or
		// revoked XAI_API_KEY selects `xai.api_key` and fails there, while the
		// cached login token beside it would have succeeded. Only give up once
		// every method has refused, and report the last refusal.
		//
		// ⚠ Only a JSON-RPC error is a refusal. Everything else `c.request`
		// can return — a write failure, the reader clearing pending requests
		// on stdout EOF, a cancelled or expired context — means the transport
		// is gone, and the next `authenticate` would wait on a reader that has
		// already exited until the run timeout fires, replacing the real cause
		// with `context deadline exceeded`. Retry the credential, never the
		// connection.
		authenticated := ""
		refused := 0
		var authErr error
		for _, methodID := range methodIDs {
			_, err := c.request(runCtx, "authenticate", map[string]any{
				"methodId": methodID,
				"_meta":    map[string]any{"headless": true},
			})
			if err == nil {
				authenticated = methodID
				break
			}
			var rpcErr *acpRPCError
			if !errors.As(err, &rpcErr) {
				finalStatus = "failed"
				finalError = fmt.Sprintf("grok authenticate (%s) failed: %v", methodID, err)
				resCh <- Result{Status: finalStatus, Error: finalError, DurationMs: time.Since(startTime).Milliseconds()}
				return
			}
			refused++
			authErr = fmt.Errorf("grok authenticate (%s) failed: %w", methodID, err)
			b.cfg.Logger.Warn("grok authenticate failed; trying the next advertised method",
				"method", methodID, "error", err)
		}
		if authenticated == "" {
			finalStatus = "failed"
			finalError = authErr.Error()
			resCh <- Result{Status: finalStatus, Error: finalError, DurationMs: time.Since(startTime).Milliseconds()}
			return
		}
		// A refusal the fallback recovered from is not a run failure. The
		// stderr sniffer has been reading since process start, so a rejected
		// key that also logged `[ERROR] AuthenticationError [HTTP 401]` left a
		// terminal diagnostic behind; left in place, promoteACPResultOnProviderError
		// would flip this run to `failed` after the next method authenticated
		// and the prompt answered. Drop what the handshake recorded — and only
		// that: the sniffer keeps watching, so a genuine execution failure
		// still promotes.
		if refused > 0 {
			providerErr.discardRecovered()
		}
		b.cfg.Logger.Info("grok authenticated", "method", authenticated)

		// Drop MCP entries whose remote transport the runtime didn't advertise.
		// See hermes.go for why sending an unsupported transport tanks session/new.
		var mcpDropNotice string
		mcpServers, mcpDropNotice = filterACPMcpServersForTurn(mcpServers, extractACPMcpCapabilities(initResult), "grok", b.cfg)

		cwd := opts.Cwd
		if cwd == "" {
			cwd = "."
		}

		if opts.ResumeSessionID != "" {
			result, err := c.request(runCtx, "session/load", map[string]any{
				"cwd":        cwd,
				"sessionId":  opts.ResumeSessionID,
				"mcpServers": mcpServers,
			})
			if err != nil {
				// A runtime that refuses the recorded id has to say so here:
				// without ResumeRejected the daemon reads the bare failure as
				// "checked, not a rejection", keeps the pointer and replays the
				// same dead session on every later turn (GH #8116).
				finalStatus, finalError, resumeRejected = classifyACPResumeFailure(
					runCtx, "grok", "session/load", err, timeout, b.cfg.Logger)
				resCh <- Result{Status: finalStatus, Error: finalError, DurationMs: time.Since(startTime).Milliseconds(), ResumeRejected: resumeRejected}
				return
			}
			var changed bool
			sessionID, changed = resolveResumedSessionID(opts.ResumeSessionID, result)
			if changed {
				b.cfg.Logger.Warn("agent returned a different session id on resume — original was likely lost; continuing with the new id",
					"backend", "grok",
					"requested", opts.ResumeSessionID,
					"actual", sessionID,
				)
			}
			if effectiveModel == "" {
				effectiveModel = extractACPCurrentModelID(result)
			}
		} else {
			result, err := c.request(runCtx, "session/new", map[string]any{
				"cwd":        cwd,
				"mcpServers": mcpServers,
			})
			if err != nil {
				finalStatus = "failed"
				finalError = fmt.Sprintf("grok session/new failed: %v", err)
				resCh <- Result{Status: finalStatus, Error: finalError, DurationMs: time.Since(startTime).Milliseconds()}
				return
			}
			sessionID = extractACPSessionID(result)
			if sessionID == "" {
				finalStatus = "failed"
				finalError = "grok session/new returned no session ID"
				resCh <- Result{Status: finalStatus, Error: finalError, DurationMs: time.Since(startTime).Milliseconds()}
				return
			}
			if effectiveModel == "" {
				effectiveModel = extractACPCurrentModelID(result)
			}
		}

		c.sessionID = sessionID
		supplements.mu.Lock()
		supplements.sessionID = sessionID
		supplements.mu.Unlock()
		b.cfg.Logger.Info("grok session created", "session_id", sessionID)

		if opts.Model != "" {
			if _, err := c.request(runCtx, "session/set_model", map[string]any{
				"sessionId": sessionID,
				"modelId":   opts.Model,
			}); err != nil {
				b.cfg.Logger.Warn("grok set_session_model failed", "error", err, "requested_model", opts.Model)
				finalStatus = "failed"
				finalError = fmt.Sprintf("grok could not switch to model %q: %v", opts.Model, err)
				if setupFailureWithholdsSessionID(opts) {
					sessionID = ""
				} else if isACPSessionNotFound(err) {
					b.cfg.Logger.Warn("resumed session not found at set_model time; clearing session id so the daemon retries fresh",
						"backend", "grok",
						"session_id", sessionID,
					)
					sessionID = ""
					resumeRejected = true
				}
				resCh <- Result{
					Status:         finalStatus,
					Error:          finalError,
					DurationMs:     time.Since(startTime).Milliseconds(),
					SessionID:      sessionID,
					ResumeRejected: resumeRejected,
				}
				return
			}
			b.cfg.Logger.Info("grok session model set", "model", opts.Model)
		}

		userText := prompt
		if opts.SystemPrompt != "" {
			// Grok also reads AGENTS.md from cwd; inline system prompt covers
			// Multica runtime brief delivery when file injection is not enough.
			userText = opts.SystemPrompt + "\n\n---\n\n" + prompt
		}

		// Session pin for the daemon (PinTaskSession keys off
		// MessageStatus+SessionID), deliberately sent only once setup has
		// succeeded and the prompt is about to go out. Pinning right after
		// session creation used to publish the id before set_model could fail,
		// and FailAgentTask merges session_id with COALESCE — so a setup failure
		// could no longer take the id back and left a ghost pointer on the task
		// row for the next turn to resume forever (GH #8116). A cancel between
		// here and the prompt response is still covered: this send happens first.
		msgStream.send(Message{Type: MessageStatus, Status: "running", SessionID: sessionID})

		streamingCurrentTurn.Store(true)
		_, err = c.requestAndNotifySent(runCtx, "session/prompt", map[string]any{
			"sessionId": sessionID,
			"prompt": []map[string]any{
				{"type": "text", "text": userText + mcpDropNotice},
			},
		}, func() {
			if opts.EnableTaskSupplement {
				supplements.active.Store(true)
			}
		})
		supplements.stop()
		if err != nil {
			if runCtx.Err() == context.DeadlineExceeded {
				finalStatus = "timeout"
				finalError = fmt.Sprintf("grok timed out after %s", timeout)
			} else if runCtx.Err() == context.Canceled {
				finalStatus = "aborted"
				finalError = "execution cancelled"
			} else {
				finalStatus = "failed"
				finalError = fmt.Sprintf("grok session/prompt failed: %v", err)
				if opts.ResumeSessionID != "" && isACPSessionNotFound(err) {
					b.cfg.Logger.Warn("resumed session not found at prompt time; clearing session id so the daemon retries fresh",
						"backend", "grok",
						"session_id", sessionID,
					)
					sessionID = ""
					resumeRejected = true
				}
			}
		} else {
			select {
			case pr := <-promptDone:
				promptStopReason = pr.stopReason
				if pr.stopReason == "cancelled" {
					finalStatus = "aborted"
					finalError = "grok cancelled the prompt"
				}
				// `session/load` carries no model id (only `session/new`
				// does), so a resumed session with no configured model would
				// otherwise bucket its whole spend under "unknown" — which
				// prices at $0 because no pricing row matches. The turn's
				// own `_meta.modelId` is authoritative; use it.
				if effectiveModel == "" {
					effectiveModel = pr.modelID
				}
				// xAI prices the turn itself and reports the result here.
				// Carrying it through is the only way the ≥200K long-context
				// surcharge reaches the bill — token counts alone cannot
				// reconstruct which tier a request hit.
				c.mergeUsage(pr.usage)
			default:
			}
			waitForGrokNotificationQuiescence(runCtx, activity, readerDone)
		}

		duration := time.Since(startTime)
		b.cfg.Logger.Info("grok finished", "pid", cmd.Process.Pid, "status", finalStatus, "duration", duration.Round(time.Millisecond).String())

		stdin.Close()
		cancel()

		// Grok ACP may keep the process — and the stdout/stderr pipes — open
		// briefly after session/prompt returns. Bound the drain.
		drainCtx, drainCancel := context.WithTimeout(context.Background(), grokReaderDrainGrace)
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
		// terminal upstream-LLM failure (auth / rate-limit / HTTP 4xx). It reads
		// the full text stream, not the deliverable, so a give-up turn that
		// lands before a tool call stays visible.
		finalStatus, finalError = promoteACPResultOnProviderError(finalStatus, finalError, providerErrorOutput, providerErr)
		// session/prompt also answers successfully for a refused or capped turn;
		// fail it here unless a more specific check above already explained it.
		finalStatus, finalError = failACPRunOnStopReason("grok", finalStatus, finalError, promptStopReason)

		u := c.accumulatedUsage()

		var usageMap map[string]TokenUsage
		if acpUsagePresent(u) {
			model := effectiveModel
			if model == "" {
				model = "unknown"
			}
			usageMap = map[string]TokenUsage{model: u}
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

	session := &Session{Messages: msgStream.ch, Result: resCh}
	if opts.EnableTaskSupplement {
		session.Supplement = supplements.send
		session.SupplementReady = supplements.ready
	}
	return session, nil
}

// Grok's ACP `authenticate` method ids (from `initialize`.authMethods).
// `xai.api_key` consumes XAI_API_KEY from the environment; `cached_token`
// reuses the credentials written by `grok login`.
const (
	grokAuthMethodAPIKey      = "xai.api_key"
	grokAuthMethodCachedToken = "cached_token"
)

// selectGrokAuthMethod chooses which advertised ACP auth method to use,
// following xAI's documented headless flow: prefer the API key when
// XAI_API_KEY is present in the child env and the CLI offers it, otherwise
// fall back to the cached login token. Grok requires an explicit authenticate
// step: an empty or unknown method list is a protocol/authentication failure,
// not permission to continue directly to session/new.
//
// It returns every usable method, most-preferred first, rather than a single
// choice. Presence of a credential is not proof it works: an XAI_API_KEY that
// is expired, revoked or out of credit still selects `xai.api_key`, and
// returning only that would fail the run while a perfectly good cached login
// token sat unused next to it. The caller walks the list and keeps the last
// error only once every method has been refused.
func selectGrokAuthMethods(methods []string, haveAPIKey bool) ([]string, error) {
	offered := make(map[string]bool, len(methods))
	for _, m := range methods {
		if m = strings.TrimSpace(m); m != "" {
			offered[m] = true
		}
	}
	ordered := make([]string, 0, 2)
	if haveAPIKey && offered[grokAuthMethodAPIKey] {
		ordered = append(ordered, grokAuthMethodAPIKey)
	}
	if offered[grokAuthMethodCachedToken] {
		ordered = append(ordered, grokAuthMethodCachedToken)
	}
	if len(ordered) > 0 {
		return ordered, nil
	}
	if offered[grokAuthMethodAPIKey] {
		return nil, fmt.Errorf("Grok advertised only API-key authentication, but XAI_API_KEY is not set")
	}
	advertised := make([]string, 0, len(offered))
	for method := range offered {
		advertised = append(advertised, method)
	}
	sort.Strings(advertised)
	if len(advertised) == 0 {
		return nil, fmt.Errorf("Grok advertised no usable authentication methods; set XAI_API_KEY or run `grok login`")
	}
	return nil, fmt.Errorf("Grok advertised unsupported authentication methods %q; update Multica or authenticate with XAI_API_KEY / `grok login`", advertised)
}

// waitForGrokNotificationQuiescence gives the ACP stdout reader a bounded
// chance to consume notifications that Grok may emit just after the
// session/prompt response. Without this window, cancelling the process at the
// response boundary can truncate the final text or usage update.
func waitForGrokNotificationQuiescence(ctx context.Context, activity <-chan struct{}, readerDone <-chan struct{}) {
	waitForACPNotificationQuiescence(ctx, activity, readerDone, grokNotificationQuietTime, grokReaderDrainGrace)
}

// envHasNonEmpty reports whether an `os/exec`-style env slice
// ("KEY=value" entries) contains key with a non-empty value. Later entries
// win (matching how the OS resolves duplicate keys), so we scan from the end.
func envHasNonEmpty(env []string, key string) bool {
	prefix := key + "="
	for i := len(env) - 1; i >= 0; i-- {
		if strings.HasPrefix(env[i], prefix) {
			return strings.TrimSpace(env[i][len(prefix):]) != ""
		}
	}
	return false
}
