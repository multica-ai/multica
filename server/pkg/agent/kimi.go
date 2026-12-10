package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/multica-ai/multica/server/pkg/awakeclock"
)

// kimiBlockedArgs are flags hardcoded by the daemon that must not be
// overridden by user-configured custom_args. `acp` is the protocol
// subcommand that drives the ACP JSON-RPC transport for Kimi Code CLI;
// overriding it would break the daemon↔Kimi communication contract.
var kimiBlockedArgs = map[string]blockedArgMode{
	"acp": blockedStandalone,
}

// kimiReaderDrainGrace bounds how long the turn waits for trailing ACP
// notifications after the session/prompt response. A var, not a const, so
// tests can shorten it. Mirrors qoderReaderDrainGrace / traecliReaderDrainGrace.
var kimiReaderDrainGrace = 2 * time.Second

const (
	kimiWirePollInterval     = 100 * time.Millisecond
	kimiContinuationIdle     = 5 * time.Minute
	kimiContinuationToolIdle = 2 * time.Hour
)

// kimiBackend implements Backend by spawning `kimi acp` and communicating
// via the ACP (Agent Client Protocol) JSON-RPC 2.0 over stdin/stdout.
//
// Kimi Code CLI (https://github.com/MoonshotAI/kimi-cli) supports ACP out of
// the box via the `kimi acp` subcommand. We reuse the existing hermesClient
// ACP transport since both runtimes speak the same protocol — only the
// binary, env, and tool-name extraction differ.
type kimiBackend struct {
	cfg Config
}

func (b *kimiBackend) Execute(ctx context.Context, prompt string, opts ExecOptions) (*Session, error) {
	execPath := b.cfg.ExecutablePath
	if execPath == "" {
		execPath = "kimi"
	}
	if _, err := exec.LookPath(execPath); err != nil {
		return nil, fmt.Errorf("kimi executable not found at %q: %w", execPath, err)
	}

	// Translate the agent's mcp_config (Claude-style object of objects)
	// into the array shape ACP `session/new` expects. Fail closed on
	// malformed JSON so the launch surfaces the real error instead of
	// silently dropping all MCP servers.
	mcpServers, err := buildACPMcpServers(opts.McpConfig, b.cfg.Logger)
	if err != nil {
		return nil, fmt.Errorf("kimi: invalid mcp_config: %w", err)
	}

	timeout := opts.Timeout
	runCtx, cancel := runContext(ctx, timeout)

	// `kimi acp` ignores --yolo / --auto-approve (they're flags on the
	// root `kimi` command, not on the `acp` subcommand). Instead, the
	// daemon auto-approves in hermesClient.handleAgentRequest by selecting
	// a safe granting option the agent offered (see
	// selectACPApprovalOptionID) for each session/request_permission request.
	kimiArgs := append([]string{"acp"}, filterCustomArgs(opts.CustomArgs, kimiBlockedArgs, b.cfg.Logger)...)
	cmd := b.cfg.commandAt(execPath).exec(runCtx, kimiArgs...)
	hideAgentWindow(cmd)
	b.cfg.logAgentCommand(cmd, newAgentCommandLogArgs(kimiArgs, trustAgentCommandPositional(0, "acp")))
	if opts.Cwd != "" {
		cmd.Dir = opts.Cwd
	}
	cmd.Env = buildEnv(b.cfg.Env)
	kimiHome := kimiChildHome(cmd.Env, cmd.Dir)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("kimi stdout pipe: %w", err)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("kimi stdin pipe: %w", err)
	}
	// Forward stderr to the daemon log *and* sniff provider-level
	// errors out of it so we can surface them in the task result.
	// Kimi's session/prompt still reports stopReason=end_turn when
	// the underlying HTTP call to api.kimi.com returns 4xx/5xx, so
	// without this the daemon reports a misleading "empty output"
	// and the actionable error (expired token, rate limit, upstream
	// 5xx, …) stays buried in the daemon log.
	//
	// StderrPipe + an explicit copier give us a join point
	// (`stderrDone`) that fires before the failure-promotion
	// decision; see the matching comment in hermes.go for why the
	// io.MultiWriter form races with stopReason=end_turn under load.
	providerErr := newACPProviderErrorSniffer("kimi")
	stderr, err := cmd.StderrPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("kimi stderr pipe: %w", err)
	}

	if err := startOwnedProcessTree(cmd, b.cfg.Logger); err != nil {
		cancel()
		return nil, fmt.Errorf("start kimi: %w", err)
	}

	stderrSink := io.MultiWriter(newLogWriter(b.cfg.Logger, "[kimi:stderr] "), providerErr)
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		_, _ = io.Copy(stderrSink, stderr)
	}()

	b.cfg.Logger.Info("kimi acp started", "pid", cmd.Process.Pid, "cwd", opts.Cwd)

	msgCh := make(chan Message, 256)
	resCh := make(chan Result, 1)

	// Kimi streams interim narration and the final answer as the same
	// agent_message_chunk type; the tracker keeps only the post-tool-call block
	// for Result.Output while retaining the full text for error detection.
	var deliverable acpDeliverableTracker
	// streamingCurrentTurn gates all session updates so that history replay
	// (Kimi sends full prior-turn transcripts on session/resume, and may
	// flush queued chunks before our session/prompt response streams) is
	// dropped instead of duplicating the previous answer into output. We
	// flip it to true only after session/prompt is sent.
	var streamingCurrentTurn atomic.Bool

	promptDone := make(chan hermesPromptResult, 1)
	activity := make(chan struct{}, 1)
	var continuationActivity kimiContinuationActivity

	// Reuse the hermesClient ACP transport — Kimi speaks the same protocol.
	c := &hermesClient{
		cfg:             b.cfg,
		stdin:           stdin,
		pending:         make(map[int]*pendingRPC),
		pendingTools:    make(map[string]*pendingToolCall),
		terminalEnabled: true,
		terminalCtx:     runCtx,
		terminalCwd:     opts.Cwd,
		terminalEnv:     buildEnv(b.cfg.Env),
		terminals:       make(map[string]*acpTerminal),
		acceptNotification: func(string) bool {
			return streamingCurrentTurn.Load()
		},
		acceptUpdate: func(kind string, data json.RawMessage) bool {
			continuationActivity.observeACP(kind, data)
			return true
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
			// hermesClient.handleToolCallStart has already mapped
			// the raw ACP title via hermesToolNameFromTitle — which
			// covers lowercase hermes-style titles ("read:", "patch
			// (replace)", …) but not capitalised kimi-style ones
			// ("Read file: …", "Run command: …"). Re-normalise so
			// the UI sees consistent snake_case identifiers across
			// both backends. No-op when the name is already normal
			// form (e.g. already mapped to "read_file").
			if msg.Type == MessageToolUse {
				msg.Tool = kimiToolNameFromTitle(msg.Tool)
			}
			deliverable.observe(msg)
			trySend(msgCh, msg)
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

	// Start reading stdout in background.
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
		c.closeAllPending(fmt.Errorf("kimi process exited"))
	}()

	// Drive the ACP session lifecycle in a goroutine.
	go func() {
		defer cancel()
		defer close(msgCh)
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

		// 1. Initialize handshake.
		initResult, err := c.request(runCtx, "initialize", map[string]any{
			"protocolVersion": 1,
			"clientInfo": map[string]any{
				"name":    "multica-agent-sdk",
				"version": "0.2.0",
			},
			"clientCapabilities": map[string]any{
				"terminal": true,
			},
		})
		if err != nil {
			finalStatus = "failed"
			finalError = fmt.Sprintf("kimi initialize failed: %v", err)
			resCh <- Result{Status: finalStatus, Error: finalError, DurationMs: time.Since(startTime).Milliseconds()}
			return
		}

		// Drop MCP entries whose remote transport the runtime didn't
		// advertise. See the matching comment in hermes.go for the why —
		// shipping an http/sse entry to a stdio-only runtime tanks the
		// whole session/new.
		mcpServers = filterACPMcpServersByCapability(mcpServers, extractACPMcpCapabilities(initResult), "kimi", b.cfg)

		// 2. Create or resume a session.
		cwd := opts.Cwd
		if cwd == "" {
			cwd = "."
		}

		if opts.ResumeSessionID != "" {
			// Per ACP Session Setup, session/resume accepts mcpServers and
			// the runtime re-connects them as part of the resume. Without
			// this, a resumed Kimi task lost access to MCP tools that a
			// fresh task on the same agent would have.
			result, err := c.request(runCtx, "session/resume", map[string]any{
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
					runCtx, "kimi", "session/resume", err, timeout, b.cfg.Logger)
				resCh <- Result{Status: finalStatus, Error: finalError, DurationMs: time.Since(startTime).Milliseconds(), ResumeRejected: resumeRejected}
				return
			}
			var changed bool
			sessionID, changed = resolveResumedSessionID(opts.ResumeSessionID, result)
			if changed {
				b.cfg.Logger.Warn("agent returned a different session id on resume — original was likely lost; continuing with the new id",
					"backend", "kimi",
					"requested", opts.ResumeSessionID,
					"actual", sessionID,
				)
			}
		} else {
			result, err := c.request(runCtx, "session/new", map[string]any{
				"cwd":        cwd,
				"mcpServers": mcpServers,
			})
			if err != nil {
				finalStatus = "failed"
				finalError = fmt.Sprintf("kimi session/new failed: %v", err)
				resCh <- Result{Status: finalStatus, Error: finalError, DurationMs: time.Since(startTime).Milliseconds()}
				return
			}
			sessionID = extractACPSessionID(result)
			if sessionID == "" {
				finalStatus = "failed"
				finalError = "kimi session/new returned no session ID"
				resCh <- Result{Status: finalStatus, Error: finalError, DurationMs: time.Since(startTime).Milliseconds()}
				return
			}
		}

		c.sessionID = sessionID
		b.cfg.Logger.Info("kimi session created", "session_id", sessionID)

		// 3. If the caller picked a model (via agent.model from the
		// UI dropdown), ask kimi to switch the session to it before
		// we send any prompt. Kimi's ACP server exposes
		// `session/set_model` and advertises available models via
		// the `models.availableModels` block returned by
		// `session/new` — we pass the chosen modelId through
		// verbatim. This MUST fail the task on error: silently
		// falling back to kimi's default model would let the user
		// believe their pick was honoured while the task actually
		// ran on something else.
		if opts.Model != "" {
			if _, err := c.request(runCtx, "session/set_model", map[string]any{
				"sessionId": sessionID,
				"modelId":   opts.Model,
			}); err != nil {
				b.cfg.Logger.Warn("kimi set_session_model failed", "error", err, "requested_model", opts.Model)
				finalStatus = "failed"
				finalError = fmt.Sprintf("kimi could not switch to model %q: %v", opts.Model, err)
				if setupFailureWithholdsSessionID(opts) {
					sessionID = ""
				} else if isACPSessionNotFound(err) {
					// On a resumed session with a model override, the dead
					// session surfaces here instead of at session/prompt.
					// Same fix as the prompt path below: clear the id so
					// the daemon's resume-failure fallback retries fresh.
					b.cfg.Logger.Warn("resumed session not found at set_model time; clearing session id so the daemon retries fresh",
						"backend", "kimi",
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
			b.cfg.Logger.Info("kimi session model set", "model", opts.Model)
		}

		// 3b. Apply a persisted thinking override through Kimi's native ACP
		// config option before prompting. As with other providers, a configuration
		// failure does not block the task: the prompt goes out either way, and the
		// warnings below are the only record that the level shown in the UI may not
		// be the level in effect. Which level that is depends on how the call
		// failed. If the request itself fails, the session keeps whatever it had
		// beforehand — the CLI's own setting on a fresh session, the previous
		// turn's level on a resumed one. If Kimi answers but confirms a different
		// value, the session sits at that value. If it answers without a `thinking`
		// currentValue at all, we cannot tell which level is in effect.
		if opts.ThinkingLevel != "" {
			configResult, err := c.request(runCtx, "session/set_config_option", map[string]any{
				"sessionId": sessionID,
				"configId":  "thinking",
				"value":     opts.ThinkingLevel,
			})
			if err != nil {
				b.cfg.Logger.Warn("kimi rejected the thinking level request; sending the prompt anyway",
					"requested_level", opts.ThinkingLevel,
					"effective_level", "unchanged",
					"error", err,
				)
			} else {
				effectiveLevel, confirmed := acpConfigOptionCurrentValue(configResult, "thinking")
				if !confirmed || effectiveLevel != opts.ThinkingLevel {
					if !confirmed {
						effectiveLevel = "unknown"
					}
					b.cfg.Logger.Warn("kimi did not confirm the requested thinking level; sending the prompt anyway",
						"requested_level", opts.ThinkingLevel,
						"effective_level", effectiveLevel,
					)
				} else {
					b.cfg.Logger.Info("kimi session thinking level confirmed", "level", effectiveLevel)
				}
			}
		}

		// 4. Build the prompt content. If we have a system prompt, prepend it.
		userText := prompt
		if opts.SystemPrompt != "" {
			userText = opts.SystemPrompt + "\n\n---\n\n" + prompt
		}

		wireScan := kimiUsageScan{
			startTime: startTime,
			kimiHome:  kimiHome,
			sessionID: sessionID,
			resumed:   opts.ResumeSessionID != "",
		}
		// Keep a process-exit error separate until stderr and the wire log have
		// been checked for a more specific failure.
		continuationProcessExited := false

		// 5. Send the prompt and wait for PromptResponse.
		promptStartedAt := time.Now()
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
				finalError = fmt.Sprintf("kimi timed out after %s", timeout)
			} else if runCtx.Err() == context.Canceled {
				finalStatus = "aborted"
				finalError = "execution cancelled"
			} else {
				finalStatus = "failed"
				finalError = fmt.Sprintf("kimi session/prompt failed: %v", err)
				if opts.ResumeSessionID != "" && isACPSessionNotFound(err) {
					// See the hermes backend: the runtime echoes the
					// requested id back from session/resume even when
					// the session is gone, so the stale id only fails
					// here, at prompt time. Empty SessionID lets the
					// daemon's resume-failure fallback retry fresh and
					// store the replacement id.
					b.cfg.Logger.Warn("resumed session not found at prompt time; clearing session id so the daemon retries fresh",
						"backend", "kimi",
						"session_id", sessionID,
					)
					sessionID = ""
					resumeRejected = true
				}
			}
		} else {
			select {
			case pr := <-promptDone:
				if pr.stopReason == "cancelled" {
					finalStatus = "aborted"
					finalError = "kimi cancelled the prompt"
				}
				// kimi-code 0.33.0 sends no usage at all on this path,
				// so this is inert today; it exists so a future
				// kimi that does populate the ACP result is billed
				// correctly instead of silently dropping cache or cost
				// fields. scanKimiSessionUsage below is the live path.
				c.mergeUsage(pr.usage)
			default:
			}
			waitForACPNotificationQuiescence(runCtx, activity, readerDone, acpNotificationQuietTime, kimiReaderDrainGrace)
			if finalStatus == "completed" {
				promptScan := wireScan
				promptScan.startTime = promptStartedAt
				idleWindow := kimiContinuationIdle
				if opts.IdleWatchdogTimeout > 0 {
					idleWindow = min(idleWindow, opts.IdleWatchdogTimeout)
				}
				pending, waitErr := waitForKimiContinuation(runCtx, promptScan, readerDone, &continuationActivity, idleWindow)
				switch {
				case errors.Is(waitErr, context.DeadlineExceeded):
					finalStatus = "timeout"
					finalError = waitErr.Error()
				case errors.Is(waitErr, context.Canceled):
					finalStatus = "aborted"
					finalError = "execution cancelled while waiting for kimi continuation"
				case runCtx.Err() == context.DeadlineExceeded:
					finalStatus = "timeout"
					finalError = "kimi timed out while draining the prompt response"
				case runCtx.Err() == context.Canceled:
					finalStatus = "aborted"
					finalError = "execution cancelled"
				case waitErr != nil:
					continuationProcessExited = true
				case pending != "":
					// The wire log and ACP stdout are independent. Keep draining
					// any last chunks that accompanied the terminal wire record.
					waitForACPNotificationQuiescence(runCtx, activity, readerDone, acpNotificationQuietTime, kimiReaderDrainGrace)
				}
			}
		}

		duration := time.Since(startTime)
		b.cfg.Logger.Info("kimi finished", "pid", cmd.Process.Pid, "status", finalStatus, "duration", duration.Round(time.Millisecond).String())

		stdin.Close()
		cancel()

		<-readerDone
		// Ensure the stderr copier has drained before consulting the
		// provider-error sniffer; see hermes.go for the failure mode.
		<-stderrDone
		// Flush any partial stderr line that arrived without a trailing '\n'
		// before the pipe closed (P1 from multica#5785 review Aug 10).
		providerErr.Finalize()
		streamingCurrentTurn.Store(false)

		finalOutput, providerErrorOutput := deliverable.result()

		// Promote completed→failed when stderr or the agent text
		// stream show a terminal upstream-LLM failure (HTTP 4xx /
		// rate-limit / expired token). See the helper docs for the
		// full signal set; the key safety property is that transient
		// per-attempt warnings followed by a successful retry stay
		// "completed". It reads the full text stream, not the
		// deliverable, so a give-up turn that lands before a tool call
		// stays visible.
		finalStatus, finalError = promoteACPResultOnProviderError(finalStatus, finalError, providerErrorOutput, providerErr)
		// A poisoned session history (400 "assistant must not be empty") is
		// unresumable — every resume replays the identical body and reproduces
		// the same 400 — so signal the daemon to drop the session and retry
		// fresh. Guard on ResumeSessionID: only a resume can inherit a poisoned
		// history; a fresh run cannot reproduce it deterministically. This is
		// the positive backend signal; taskfailure.UnresumableHistory keys off
		// the surfaced Result.Error string as the backend-agnostic path (#6083).
		if finalStatus == "failed" && opts.ResumeSessionID != "" && providerErr.isPoisonedHistory() {
			resumeRejected = true
		}

		u := c.accumulatedUsage()

		// Fallback: kimi-code 0.33.0 exports no token counters over ACP.
		// Its session/prompt result carries only stopReason, and its
		// `usage_update` notification carries only {used,size} — context
		// window occupancy, not billing. Verified against the CLI Multica's
		// own onboarding installs. Without this scan every kimi task lands
		// on the usage dashboard with no row at all (MUL-5773 / #6448).
		//
		// The counters do exist in kimi's per-session wire log, so read
		// them from there, the same way codex.go falls back to Codex
		// rollouts. Bound by sessionID so a concurrent kimi session is
		// never billed to this task.
		fallbackModel := opts.Model
		if fallbackModel == "" {
			fallbackModel = "unknown"
		}

		wireScan.fallbackModel = fallbackModel
		var usageMap map[string]TokenUsage
		if acpTokenUsagePresent(u) {
			usageMap = map[string]TokenUsage{fallbackModel: u}
		} else {
			// Keyed per model by the scan itself: a task whose subagent
			// or compaction step ran on a different model must not have
			// that model's tokens priced at the main model's rate.
			usageMap = scanKimiSessionUsage(wireScan)
			// A future Kimi build may expose provider cost before it exposes
			// token buckets over ACP. Preserve that cost alongside the current
			// wire-log fallback instead of dropping either source.
			if u.CostUSDTicks > 0 {
				modelUsage := usageMap[fallbackModel]
				modelUsage.CostUSDTicks = u.CostUSDTicks
				if usageMap == nil {
					usageMap = make(map[string]TokenUsage)
				}
				usageMap[fallbackModel] = modelUsage
			}
		}

		// kimi's own wire log is authoritative on turn outcome: its ACP
		// adapter can answer session/prompt successfully while the turn's
		// `agent.turn.ended` record says failed — a bare
		// "OAuthConnectionError: ..." carries none of the stderr sniffer's
		// terminal signatures (#9054). Without this flip the run publishes
		// its partial narration as a successfully delivered result and the
		// retry/continuation policy never sees the failure. Only a
		// completed run is promoted: timeout/abort/already-failed keep
		// their own terminal semantics.
		if finalStatus == "completed" {
			if turnErr, failed := scanKimiMainTurnFailure(wireScan); failed {
				finalStatus = "failed"
				finalError = "kimi turn failed: runtime did not record error details (error category unknown)"
				if turnErr != "" {
					finalError = fmt.Sprintf("kimi turn failed: %s", turnErr)
				}
			}
		}

		if finalStatus == "completed" && continuationProcessExited {
			finalStatus = "failed"
			finalError = "kimi process exited before its continuation completed"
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

	return &Session{Messages: msgCh, Result: resCh, ToolActivity: continuationActivity.watchdogActivity}, nil
}

// kimiToolNameFromTitle normalises tool names emitted by Kimi's ACP
// server into the snake_case identifiers the Multica UI expects.
//
// Kimi follows the ACP spec where `title` is a short human-readable
// label such as "Read file: /path/to/foo.go" or "Run command: ls".
// hermesToolNameFromTitle upstream handles hermes' lowercase
// convention ("read:", "patch (replace)") but not kimi's capitalised
// format — so we get called on the already-mapped name from hermes
// and fix up anything that slipped through. Empty input returns "".
func kimiToolNameFromTitle(title string) string {
	t := strings.TrimSpace(title)
	if t == "" {
		return ""
	}

	// Strip everything after the first colon — ACP titles often look like
	// "Tool Name: argument detail" and we want only the tool name.
	if idx := strings.Index(t, ":"); idx > 0 {
		t = strings.TrimSpace(t[:idx])
	}

	lower := strings.ToLower(t)
	switch lower {
	case "read", "read file":
		return "read_file"
	case "write", "write file":
		return "write_file"
	case "edit", "patch":
		return "edit_file"
	case "shell", "bash", "terminal", "run command", "run shell command":
		return "terminal"
	case "search", "grep", "find":
		return "search_files"
	case "glob":
		return "glob"
	case "web search":
		return "web_search"
	case "fetch", "web fetch":
		return "web_fetch"
	case "todo", "todo write":
		return "todo_write"
	}

	// Fallback: snake_case the title so the UI gets a stable identifier.
	return strings.ReplaceAll(lower, " ", "_")
}

// kimiUsageRecordType is the wire-log entry kimi-code writes after every LLM
// call. Its sibling `step.end` loop event repeats the same numbers, so only
// this type may be summed — counting both double-bills every turn.
const kimiUsageRecordType = "usage.record"

// kimiWireUsage is one `usage.record` entry from a kimi session wire log.
//
// The buckets are mutually exclusive: on a verified two-turn session the
// records read {inputOther:4844, inputCacheRead:17664, output:22} and
// {inputOther:272, inputCacheRead:22272, output:22}, and each turn's three
// fields sum exactly to the `used` figure kimi reports over ACP (22530 and
// 22566). So `inputOther` is uncached input only and maps straight onto
// TokenUsage.InputTokens with no cached-prefix subtraction — unlike the ACP
// `inputTokens` case normalizeACPTokenUsage exists to correct.
type kimiWireUsage struct {
	Type string `json:"type"`
	// Time is the record's epoch-millisecond write time. It is what keeps a
	// resumed session from being billed twice: kimi appends to the same wire
	// log across resumes, so the file still holds the previous task's
	// records.
	Time  int64  `json:"time"`
	Model string `json:"model"`
	Usage struct {
		InputOther         int64 `json:"inputOther"`
		Output             int64 `json:"output"`
		InputCacheRead     int64 `json:"inputCacheRead"`
		InputCacheCreation int64 `json:"inputCacheCreation"`
	} `json:"usage"`
}

// kimiUsageScan parameterises a wire-log scan.
type kimiUsageScan struct {
	startTime time.Time
	kimiHome  string
	sessionID string
	// resumed marks a turn that continued an existing kimi session. Those
	// append to the wire log the previous task already billed, so records are
	// filtered by their own timestamp, not just by the file's mtime.
	resumed bool
	// fallbackModel keys records that carry no model of their own.
	fallbackModel string
}

// scanKimiSessionUsage returns the usage kimi-code recorded for this session,
// bucketed by the model that produced each record.
//
// Records are per-LLM-call and incremental, never cumulative: a verified
// two-step turn logged one record per `llm.request`, with the second call's
// uncached input far below the first's as the prefix moved into cache. So the
// total for a task is the plain sum over every record in the session.
//
// Subagent turns get their own `agents/<name>/wire.jsonl` and may run a
// different model, which is why the result is a map rather than one total:
// billing only `agents/main` would drop delegated work, and folding every
// agent into one model name would price it wrong.
func scanKimiSessionUsage(scan kimiUsageScan) map[string]TokenUsage {
	root := kimiSessionRoot(scan.kimiHome)
	if root == "" {
		return nil
	}

	usage := make(map[string]TokenUsage)
	// Some filesystems round mtimes down to whole seconds. Compare against a
	// cutoff at the same precision so a log written during this turn is not
	// discarded before its authoritative per-record timestamps are checked.
	mtimeCutoff := scan.startTime.Truncate(time.Second)
	for _, path := range kimiSessionWireLogs(root, scan.sessionID) {
		// A wire log clearly untouched since before the turn began belongs to
		// an earlier run of a resumed session. The record-level filter below
		// remains the authority at the turn boundary.
		if info, err := os.Stat(path); err != nil || info.ModTime().Before(mtimeCutoff) {
			continue
		}
		accumulateKimiWireUsage(usage, path, scan)
	}
	if len(usage) == 0 {
		return nil
	}
	return usage
}

// kimiSessionWireLogs returns the wire logs belonging to sessionID.
//
// kimi names the session directory with the ACP session id verbatim
// (`<root>/<workspace>/<sessionID>/agents/<name>/wire.jsonl`), so the session
// is addressed by exact path rather than by globbing every session and
// filtering after: session history only grows, and this runs on the billing
// path at the end of every task. Building the path also keeps the agent's
// session id out of a glob pattern, where a `*` or `[` would be read as a
// wildcard — as would one in a custom KIMI_CODE_HOME.
func kimiSessionWireLogs(root, sessionID string) []string {
	sessionID = strings.TrimSpace(sessionID)
	// Guard the path join: the id comes from the agent.
	if sessionID == "" || sessionID == "." || sessionID == ".." ||
		strings.ContainsRune(sessionID, '/') || strings.ContainsRune(sessionID, os.PathSeparator) {
		return nil
	}

	workspaces, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var paths []string
	for _, workspace := range workspaces {
		if !workspace.IsDir() {
			continue
		}
		agentsDir := filepath.Join(root, workspace.Name(), sessionID, "agents")
		agents, err := os.ReadDir(agentsDir)
		if err != nil {
			continue
		}
		for _, agent := range agents {
			if !agent.IsDir() {
				continue
			}
			paths = append(paths, filepath.Join(agentsDir, agent.Name(), "wire.jsonl"))
		}
	}
	return paths
}

// accumulateKimiWireUsage adds one wire log's records into usage, keyed by the
// model each record names. A malformed or truncated line is skipped rather
// than failing the scan: the log is appended to live, so the tail can be a
// partial write, and reporting the records we could read beats reporting
// nothing.
func accumulateKimiWireUsage(usage map[string]TokenUsage, path string, scan kimiUsageScan) {
	file, err := os.Open(path)
	if err != nil {
		return
	}
	defer file.Close()

	scanner := newAgentStreamScanner(file)
	for scanner.Scan() {
		line := scanner.Bytes()
		if !bytes.Contains(line, []byte(kimiUsageRecordType)) {
			continue
		}
		var record kimiWireUsage
		if err := json.Unmarshal(line, &record); err != nil || record.Type != kimiUsageRecordType {
			continue
		}
		if !kimiWireRecordInTurn(record.Time, scan.startTime, scan.resumed) {
			continue
		}
		model := record.Model
		if model == "" {
			model = scan.fallbackModel
		}
		total := usage[model]
		total.InputTokens += record.Usage.InputOther
		total.OutputTokens += record.Usage.Output
		total.CacheReadTokens += record.Usage.InputCacheRead
		total.CacheWriteTokens += record.Usage.InputCacheCreation
		usage[model] = total
	}
}

// kimiWireRecordInTurn reports whether a usage record belongs to the turn that
// started at startTime.
//
// kimi-code 0.33.0 stamps every usage record, so the untimed case is only a
// guard against a future format change. There it errs toward billing on a
// fresh session (whose records are all ours anyway) and toward dropping on a
// resume, where counting an untimed record risks charging a user twice for
// tokens the earlier task already reported.
func kimiWireRecordInTurn(recordTimeMillis int64, startTime time.Time, resumed bool) bool {
	if recordTimeMillis <= 0 {
		return !resumed
	}
	if startTime.IsZero() {
		return true
	}
	return recordTimeMillis >= startTime.UnixMilli()
}

// kimiTurnEndedRecordType is the wire record kimi-code appends when a turn
// terminates, with its own verdict in `outcome`.
const (
	kimiTurnEndedRecordType     = "agent.turn.ended"
	kimiCoreTurnEndedRecordType = "turn.ended"
)

// kimiWireTurnEnd is the parsed shape of one `agent.turn.ended` record.
// Turn ids alternate between number and string across kimi builds, so they
// are deliberately not modeled — only the outcome and diagnostic matter.
type kimiWireTurnEnd struct {
	Type         string          `json:"type"`
	Outcome      string          `json:"outcome"`
	ErrorMessage json.RawMessage `json:"errorMessage"`
	Reason       string          `json:"reason"`
	Error        json.RawMessage `json:"error"`
	Continuation string          `json:"continuation"`
	LoopEnd      *struct {
		Outcome string `json:"outcome"`
	} `json:"loopEnd"`
	Time int64 `json:"time"`
}

func parseKimiWireTurnEnd(line []byte, scan kimiUsageScan) (kimiWireTurnEnd, bool) {
	var record kimiWireTurnEnd
	if !bytes.Contains(line, []byte(kimiCoreTurnEndedRecordType)) || json.Unmarshal(line, &record) != nil {
		return record, false
	}
	return record, (record.Type == kimiTurnEndedRecordType || record.Type == kimiCoreTurnEndedRecordType) &&
		kimiWireRecordInTurn(record.Time, scan.startTime, scan.resumed)
}

func (record kimiWireTurnEnd) failed() bool {
	return record.Outcome == "failed" || record.Reason == "failed"
}

func (record kimiWireTurnEnd) pendingWork() string {
	if record.failed() || record.Reason == "cancelled" || record.Outcome == "cancelled" {
		return ""
	}
	if record.LoopEnd != nil {
		switch record.LoopEnd.Outcome {
		case "drained":
			return ""
		case "idle":
			return "background"
		}
	}
	switch record.Continuation {
	case "none":
		return ""
	case "turn", "background":
		return record.Continuation
	}
	// With the newer core protocol queued work omits loopEnd altogether.
	// The older agent.turn.ended record did not have lifecycle fields.
	if record.Type == kimiCoreTurnEndedRecordType {
		return "turn"
	}
	return ""
}

// kimiContinuationActivity is shared by the ACP reader and the wire-log
// follower. The two sources may use different IDs for the same tool. Keeping
// their sets separate lets either source identify a silent in-flight tool.
type kimiContinuationActivity struct {
	mu        sync.Mutex
	acpTools  map[string]struct{}
	wireTools map[string]struct{}
	last      time.Duration
	kind      string
}

func (a *kimiContinuationActivity) observeACP(kind string, data json.RawMessage) {
	switch kind {
	case "agent_message_chunk", "agent_thought_chunk":
		a.record("ACP "+kind, "", false, false)
	case "tool_call", "tool_call_update":
		var update struct {
			ID     string `json:"toolCallId"`
			Status string `json:"status"`
		}
		if json.Unmarshal(data, &update) != nil || update.ID == "" {
			return
		}
		switch update.Status {
		case "completed", "failed", "cancelled", "canceled":
			a.record("ACP "+kind, update.ID, false, false)
		case "pending", "in_progress":
			a.record("ACP "+kind, update.ID, true, false)
		case "":
			if kind == "tool_call" {
				a.record("ACP "+kind, update.ID, true, false)
			} else {
				a.record("ACP "+kind, "", false, false)
			}
		}
	}
}

func (a *kimiContinuationActivity) record(kind, toolID string, inFlight, wire bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if toolID != "" {
		tools := &a.acpTools
		if wire {
			tools = &a.wireTools
		}
		if inFlight {
			if *tools == nil {
				*tools = make(map[string]struct{})
			}
			(*tools)[toolID] = struct{}{}
		} else {
			delete(*tools, toolID)
		}
	}
	if wire && kind == "wire turn.ended" {
		clear(a.wireTools)
	}
	a.last = awakeclock.Now()
	a.kind = kind
}

func (a *kimiContinuationActivity) snapshot() (int32, time.Duration, string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	// The watchdog only distinguishes whether at least one tool is running.
	return int32(max(len(a.acpTools), len(a.wireTools))), a.last, a.kind
}

func (a *kimiContinuationActivity) watchdogActivity() (int32, time.Duration) {
	tools, last, _ := a.snapshot()
	return tools, last
}

func kimiContinuationTimeout(pending, cause string, elapsed, idle time.Duration, lastKind string, tools int32) error {
	if lastKind == "" {
		lastKind = "prompt response"
	}
	return fmt.Errorf("kimi timed out waiting for continuation (%s): %s, waited %s, last activity %s ago (%s), tools in flight: %d: %w",
		pending, cause, elapsed.Round(time.Millisecond), idle.Round(time.Millisecond), lastKind, tools, context.DeadlineExceeded)
}

// waitForKimiContinuation follows the main agent's wire log because
// session/prompt acknowledges a single turn. An explicit run deadline still
// applies. Without one, progress can renew the silence budget indefinitely.
func waitForKimiContinuation(ctx context.Context, scan kimiUsageScan, readerDone <-chan struct{}, activity *kimiContinuationActivity, idleWindow time.Duration) (string, error) {
	root := kimiSessionRoot(scan.kimiHome)
	if root == "" {
		return "", nil
	}
	var file *os.File
	for _, path := range kimiSessionWireLogs(root, scan.sessionID) {
		if filepath.Base(filepath.Dir(path)) == "main" {
			file, _ = os.Open(path)
			if file != nil {
				break
			}
		}
	}
	if file == nil {
		return "", nil
	}
	defer file.Close()

	ticker := time.NewTicker(kimiWirePollInterval)
	defer ticker.Stop()

	started := awakeclock.Now()
	var offset int64
	var pending string
	readerExited := false
	for {
		var record kimiWireTurnEnd
		record, offset = readKimiContinuationWire(ctx, file, scan, offset, activity)
		if record.Type != "" {
			work := record.pendingWork()
			if work == "" {
				return pending, nil
			}
			pending = work
		}
		if pending == "" {
			return "", nil
		}

		tools, last, lastKind := activity.snapshot()
		now := awakeclock.Now()
		idle := now - max(started, last)
		if err := ctx.Err(); err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				return pending, kimiContinuationTimeout(pending, "execution deadline exceeded", now-started, idle, lastKind, tools)
			}
			return pending, err
		}
		if readerExited {
			return pending, io.ErrUnexpectedEOF
		}

		budget := idleWindow
		cause := "idle timeout"
		if tools > 0 {
			budget = kimiContinuationToolIdle
			cause = "in-flight tool idle timeout"
		}
		if idle >= budget {
			return pending, kimiContinuationTimeout(pending, cause, now-started, idle, lastKind, tools)
		}
		select {
		case <-ctx.Done():
		case <-readerDone:
			// Rescan before treating EOF as a failure. The final wire
			// record can land between the previous poll and stdout EOF.
			readerExited = true
		case <-ticker.C:
		}
	}
}

// readKimiContinuationWire scans only appended records. Leave an unterminated
// line unread so a poll racing a partial write can parse it on the next pass.
func readKimiContinuationWire(ctx context.Context, file *os.File, scan kimiUsageScan, offset int64, activity *kimiContinuationActivity) (kimiWireTurnEnd, int64) {
	var latest kimiWireTurnEnd
	info, err := file.Stat()
	if err != nil || info.Size() <= offset {
		return latest, offset
	}
	section := io.NewSectionReader(file, offset, info.Size()-offset)
	reader := bufio.NewReader(section)
	var lastByte [1]byte
	_, err = file.ReadAt(lastByte[:], info.Size()-1)
	if err != nil {
		return latest, offset
	}
	nextOffset := offset
	for ctx.Err() == nil {
		line, err := readAgentStreamLine(reader)
		if err != nil && !errors.Is(err, bufio.ErrTooLong) {
			break
		}
		position, _ := section.Seek(0, io.SeekCurrent)
		consumed := position - int64(reader.Buffered())
		if consumed == section.Size() && lastByte[0] != '\n' {
			break
		}
		nextOffset = offset + consumed
		if record, ok := parseKimiWireTurnEnd(line, scan); ok {
			latest = record
			activity.record("wire turn.ended", "", false, true)
			continue
		}
		observeKimiWireProgress(line, scan, activity)
	}
	return latest, nextOffset
}

func observeKimiWireProgress(line []byte, scan kimiUsageScan, activity *kimiContinuationActivity) {
	var record struct {
		Type  string `json:"type"`
		Time  int64  `json:"time"`
		Event struct {
			Type       string `json:"type"`
			ToolCallID string `json:"toolCallId"`
		} `json:"event"`
	}
	if json.Unmarshal(line, &record) != nil || !kimiWireRecordInTurn(record.Time, scan.startTime, scan.resumed) {
		return
	}
	switch record.Type {
	case "turn.prompt", "agent.turn.started", "task.started", "task.terminated":
		activity.record("wire "+record.Type, "", false, true)
	case "context.append_loop_event":
		switch record.Event.Type {
		case "step.begin", "step.end", "content.part", "llm.request":
			activity.record("wire "+record.Event.Type, "", false, true)
		case "tool.call", "tool.result":
			activity.record("wire "+record.Event.Type, record.Event.ToolCallID, record.Event.Type == "tool.call", true)
		}
	}
}

// kimiWireErrorMessage accepts string diagnostics and structured error payloads.
// An unsupported diagnostic shape must not hide an otherwise valid failed turn.
// Only code/message are surfaced; details may contain private provider context.
func kimiWireErrorMessage(raw json.RawMessage) string {
	text := func(value json.RawMessage) string {
		var s string
		if err := json.Unmarshal(value, &s); err != nil {
			return ""
		}
		s = strings.TrimSpace(sanitizeAgentDiagnostic(s))
		if s == "[object Object]" {
			return ""
		}
		return s
	}
	var payload struct {
		Code    json.RawMessage `json:"code"`
		Message json.RawMessage `json:"message"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return text(raw)
	}
	code, message := text(payload.Code), text(payload.Message)
	if code == "" {
		return message
	}
	return strings.TrimSpace(fmt.Sprintf("[%s] %s", code, message))
}

// scanKimiMainTurnFailure reports whether the main agent's wire log recorded
// a failed turn for this run, carrying kimi's own diagnostic message. It
// reads the same wire logs with the same turn-boundary rules as
// scanKimiSessionUsage, and only the structured `outcome:"failed"` verdict
// counts — conversation text merely echoing failure words must not flip a
// healthy run (see the anchoring lesson in #7920). A delegated agent's
// failed turn is that agent's own task path; only the main agent's terminal
// event fails this run.
func scanKimiMainTurnFailure(scan kimiUsageScan) (string, bool) {
	root := kimiSessionRoot(scan.kimiHome)
	if root == "" {
		return "", false
	}
	for _, path := range kimiSessionWireLogs(root, scan.sessionID) {
		if filepath.Base(filepath.Dir(path)) != "main" {
			continue
		}
		if detail, failed := kimiWireTurnFailure(path, scan); failed {
			return detail, true
		}
	}
	return "", false
}

// kimiWireTurnFailure walks one wire log for a failed main turn. A malformed
// or truncated line is skipped: the log is appended to live, so reporting
// what is readable beats failing the scan (same policy as the usage scan).
// A record beyond the scan bound is discarded rather than ending the walk —
// an oversized context.append ahead of the terminal event must not hide the
// failed outcome (review on #9057).
func kimiWireTurnFailure(path string, scan kimiUsageScan) (string, bool) {
	file, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer file.Close()

	detail := ""
	found := false
	reader := bufio.NewReaderSize(file, agentStreamInitialBufferBytes)
	for {
		line, err := readAgentStreamLine(reader)
		if err != nil && !errors.Is(err, bufio.ErrTooLong) && !errors.Is(err, io.EOF) {
			// Any other read failure ends the walk; the records read so
			// far are the answer (same best-effort policy as a truncated
			// tail above).
			break
		}
		if record, ok := parseKimiWireTurnEnd(line, scan); ok && record.failed() {
			// kimi's diagnostic is provider-authored text: a JSON
			// credential in it (request={"api_key":...}) survives both
			// the raw string and the shared redact.Text, so it takes
			// the same sanitize pass as every child-process diagnostic
			// before this reaches Result.Error (review on #9057).
			detail = kimiWireErrorMessage(record.ErrorMessage)
			if detail == "" {
				detail = kimiWireErrorMessage(record.Error)
			}
			found = true
		}
		if errors.Is(err, io.EOF) {
			break
		}
	}
	return detail, found
}

// kimiChildHome follows the data directory selected by the launched CLI.
func kimiChildHome(env []string, cwd string) string {
	home, _ := lastAgentEnvValue(env, "KIMI_CODE_HOME")
	if home == "" {
		homeKey := "HOME"
		if runtime.GOOS == "windows" {
			homeKey = "USERPROFILE"
		}
		userHome, _ := lastAgentEnvValue(env, homeKey)
		if userHome == "" {
			userHome, _ = os.UserHomeDir()
		}
		if userHome == "" {
			return ""
		}
		home = filepath.Join(userHome, ".kimi-code")
	}
	if cwd != "" && !filepath.IsAbs(home) {
		home = filepath.Join(cwd, home)
	}
	return home
}

func kimiSessionRoot(kimiHome string) string {
	if kimiHome == "" {
		return ""
	}
	return filepath.Join(kimiHome, "sessions")
}
