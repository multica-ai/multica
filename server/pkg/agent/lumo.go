package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// lumoBlockedArgs keep custom_args from replacing what the daemon owns on the
// `lumo acp` command line (https://developer.proton.me/lumo-code/reference/commands):
//
//   - `acp` is the protocol subcommand the daemon appends itself, and
//     `login` is the interactive sign-in flow, which cannot run in a task.
//   - `-p`/`--print` and `--output` switch to one-shot mode and leave ACP stdio.
//   - `-m`/`--model` is set from the agent's model selection.
//   - `-C` would move the agent out of the task workdir the daemon prepared.
//   - `-c`, `-r` and `--fork-session` pick a session; the daemon resumes
//     sessions itself through ACP session/load.
//   - `-h`/`--help` would print usage instead of starting the agent.
var lumoBlockedArgs = map[string]blockedArgMode{
	"acp":            blockedStandalone,
	"login":          blockedStandalone,
	"-p":             blockedStandalone,
	"--print":        blockedStandalone,
	"--output":       blockedWithValue,
	"-m":             blockedWithValue,
	"--model":        blockedWithValue,
	"-C":             blockedWithValue,
	"-c":             blockedStandalone,
	"-r":             blockedOptionalValue,
	"--fork-session": blockedStandalone,
	"-h":             blockedStandalone,
	"--help":         blockedStandalone,
}

// lumoBackend runs Proton's Lumo Code as an Agent Client Protocol agent via
// `lumo acp`, talking JSON-RPC over stdin/stdout
// (https://developer.proton.me/lumo-code/guides/editors).
//
// Lumo Code takes its options before the `acp` subcommand ("Put options before
// acp"), so the model flag, daemon-wide extra args and the agent's custom args
// all precede it.
//
// Permission prompts arrive as session/request_permission and are answered by
// the shared ACP client (selectACPPermissionOption), the same as the other ACP
// runtimes. The permission mode stays Lumo Code's default unless the agent's
// custom args set `--mode`.
//
// Resume follows the capability the agent advertises: when initialize declares
// agentCapabilities.loadSession, a follow-up run attaches the prior session
// through session/load. Without it, or when session/load reports the session is
// gone, the run returns a typed rejection so the daemon retries on a fresh
// session.
type lumoBackend struct {
	cfg Config
}

var lumoReaderDrainGrace = 2 * time.Second

var errLumoProcessExited = errors.New("lumo process exited")

type lumoMessageStream struct {
	ch     chan Message
	mu     sync.Mutex
	closed bool
}

func newLumoMessageStream(size int) *lumoMessageStream {
	return &lumoMessageStream{ch: make(chan Message, size)}
}

func (s *lumoMessageStream) send(message Message) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	trySend(s.ch, message)
}

func (s *lumoMessageStream) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	close(s.ch)
}

// buildLumoArgs assembles the `lumo` argv: options first, then `acp`.
func buildLumoArgs(model string, extraArgs, customArgs []string, cfg Config) []string {
	args := []string{}
	if model = strings.TrimSpace(model); model != "" {
		args = append(args, "--model", model)
	}
	args = append(args, filterCustomArgs(extraArgs, lumoBlockedArgs, cfg.Logger)...)
	args = append(args, filterCustomArgs(customArgs, lumoBlockedArgs, cfg.Logger)...)
	return append(args, "acp")
}

func (b *lumoBackend) Execute(ctx context.Context, prompt string, opts ExecOptions) (*Session, error) {
	execPath := b.cfg.ExecutablePath
	if execPath == "" {
		execPath = "lumo"
	}
	if _, err := exec.LookPath(execPath); err != nil {
		return nil, fmt.Errorf("lumo executable not found at %q: %w", execPath, err)
	}
	cwd := opts.Cwd
	if cwd == "" {
		cwd = "."
	}
	// ACP session/new and session/load take an absolute working directory.
	cwd, err := filepath.Abs(cwd)
	if err != nil {
		return nil, fmt.Errorf("lumo working directory: %w", err)
	}

	mcpServers, err := buildACPMcpServers(opts.McpConfig, b.cfg.Logger)
	if err != nil {
		return nil, fmt.Errorf("lumo: invalid mcp_config: %w", err)
	}

	runCtx, cancel := runContext(ctx, opts.Timeout)
	args := buildLumoArgs(opts.Model, opts.ExtraArgs, opts.CustomArgs, b.cfg)
	cmd := b.cfg.commandAt(execPath).exec(runCtx, args...)
	hideAgentWindow(cmd)
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			signalProcessGroup(cmd, syscall.SIGKILL)
		}
		return nil
	}
	cmd.WaitDelay = lumoReaderDrainGrace
	b.cfg.logAgentCommand(cmd, newAgentCommandLogArgs(args, trustAgentCommandPositional(len(args)-1, "acp")))
	cmd.Dir = cwd
	cmd.Env = buildEnv(b.cfg.Env)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("lumo stdout pipe: %w", err)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("lumo stdin pipe: %w", err)
	}
	// Lumo Code writes its warnings to stderr. Copy it through an explicit
	// goroutine so stderrDone can be joined before the failure-promotion
	// decision below.
	providerErr := newACPProviderErrorSniffer("lumo")
	stderr, err := cmd.StderrPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("lumo stderr pipe: %w", err)
	}
	if err := startOwnedProcessTree(cmd, b.cfg.Logger); err != nil {
		cancel()
		return nil, fmt.Errorf("start lumo: %w", err)
	}

	stderrSink := io.MultiWriter(newLogWriter(b.cfg.Logger, "[lumo:stderr] "), providerErr)
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		_, _ = io.Copy(stderrSink, stderr)
	}()

	b.cfg.Logger.Info("lumo acp started", "pid", cmd.Process.Pid, "cwd", cwd)
	msgStream := newLumoMessageStream(256)
	resCh := make(chan Result, 1)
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
		onMessage: func(message Message) {
			// session/load replays the earlier conversation as session/update
			// notifications; only the current prompt turn is streamed.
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
		c.closeAllPending(errLumoProcessExited)
	}()

	go func() {
		defer msgStream.close()
		defer close(resCh)
		defer func() {
			_ = stdin.Close()
			// Cancel before Wait: Lumo Code or a tool it started may ignore
			// stdin EOF, so waiting first could hang every early-return path.
			cancel()
			_ = cmd.Wait()
			releaseProcessGroup(cmd)
		}()

		startTime := time.Now()
		finalStatus := "completed"
		var finalError string
		var sessionID string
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
			finalStatus, finalError = lumoRequestFailure(runCtx, opts.Timeout, "initialize", err)
			resCh <- Result{Status: finalStatus, Error: finalError, DurationMs: time.Since(startTime).Milliseconds()}
			return
		}

		mcpServers = filterACPMcpServersByCapability(
			mcpServers,
			extractACPMcpCapabilities(initResult),
			"lumo",
			b.cfg,
		)

		if opts.ResumeSessionID != "" {
			if !lumoLoadSessionSupported(initResult) {
				resCh <- Result{
					Status:         "failed",
					Error:          "lumo ACP does not support session loading; retry with a fresh session",
					DurationMs:     time.Since(startTime).Milliseconds(),
					ResumeRejected: true,
				}
				return
			}
			result, loadErr := c.request(runCtx, "session/load", map[string]any{
				"cwd":        cwd,
				"sessionId":  opts.ResumeSessionID,
				"mcpServers": mcpServers,
			})
			if loadErr != nil {
				finalStatus, finalError = lumoRequestFailure(runCtx, opts.Timeout, "session/load", loadErr)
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
			sessionID, _ = resolveResumedSessionID(opts.ResumeSessionID, result)
		} else {
			result, newErr := c.request(runCtx, "session/new", map[string]any{
				"cwd":        cwd,
				"mcpServers": mcpServers,
			})
			if newErr != nil {
				finalStatus, finalError = lumoRequestFailure(runCtx, opts.Timeout, "session/new", newErr)
				resCh <- Result{Status: finalStatus, Error: finalError, DurationMs: time.Since(startTime).Milliseconds()}
				return
			}
			sessionID = extractACPSessionID(result)
			if sessionID == "" {
				resCh <- Result{
					Status:     "failed",
					Error:      "lumo session/new returned no session ID",
					DurationMs: time.Since(startTime).Milliseconds(),
				}
				return
			}
		}

		c.sessionID = sessionID
		if opts.SystemPrompt != "" {
			b.cfg.Logger.Debug("lumo ignoring ExecOptions.SystemPrompt; using cwd-scoped AGENTS.md", "cwd", cwd)
		}

		streamingCurrentTurn.Store(true)
		_, err = c.request(runCtx, "session/prompt", map[string]any{
			"sessionId": sessionID,
			"prompt": []map[string]any{
				{"type": "text", "text": prompt},
			},
		})
		if err != nil {
			finalStatus, finalError = lumoRequestFailure(runCtx, opts.Timeout, "session/prompt", err)
			if opts.ResumeSessionID != "" && isACPSessionNotFound(err) {
				resumeRejected = true
				sessionID = ""
			}
		} else {
			select {
			case result := <-promptDone:
				c.mergeUsage(result.usage)
				if result.stopReason == "cancelled" {
					finalStatus = "aborted"
					finalError = "execution cancelled"
				} else if result.stopReason == "max_turn_requests" {
					finalStatus = "failed"
					finalError = "lumo reached its maximum turn requests"
				}
			default:
			}
			waitForACPNotificationQuiescence(runCtx, activity, readerDone, acpNotificationQuietTime, lumoReaderDrainGrace)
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
		var usage map[string]TokenUsage
		if accumulated := c.accumulatedUsage(); acpUsagePresent(accumulated) {
			usage = map[string]TokenUsage{"unknown": accumulated}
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

	return &Session{Messages: msgStream.ch, Result: resCh}, nil
}

func lumoLoadSessionSupported(result json.RawMessage) bool {
	var payload struct {
		AgentCapabilities struct {
			LoadSession bool `json:"loadSession"`
		} `json:"agentCapabilities"`
	}
	return json.Unmarshal(result, &payload) == nil && payload.AgentCapabilities.LoadSession
}

func lumoRequestFailure(ctx context.Context, timeout time.Duration, operation string, err error) (string, string) {
	if ctx.Err() == context.DeadlineExceeded {
		return "timeout", fmt.Sprintf("lumo timed out during %s after %s", operation, timeout)
	}
	if ctx.Err() == context.Canceled {
		return "aborted", "execution cancelled"
	}
	return "failed", fmt.Sprintf("lumo %s failed: %v", operation, err)
}

// discoverLumoModels lists the selected provider's models with
// `lumo models --json`, which prints a JSON array whose entries carry an `id`
// and, when available, a `name`; an empty catalog is `[]`, and a failure exits
// nonzero with the error on stderr
// (https://developer.proton.me/lumo-code/reference/models-and-providers).
// Any failure degrades to an empty catalog so the UI keeps manual entry.
func discoverLumoModels(ctx context.Context, runtimeCmd Command) ([]Model, error) {
	if runtimeCmd.Path == "" {
		runtimeCmd.Path = "lumo"
	}
	if _, err := exec.LookPath(runtimeCmd.Path); err != nil {
		return nil, nil
	}
	runCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := runtimeCmd.exec(runCtx, "models", "--json")
	hideAgentWindow(cmd)
	out, err := outputOwned(cmd, runtimeCmd.logger)
	if err != nil {
		return nil, nil
	}
	return parseLumoModels(out), nil
}

// parseLumoModels turns `lumo models --json` output into Model entries,
// labelled by `name` when present. Entries without an id and duplicate ids are
// skipped; output that is not a JSON array yields no models.
func parseLumoModels(output []byte) []Model {
	var entries []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(output, &entries); err != nil {
		return nil
	}
	models := []Model{}
	seen := map[string]bool{}
	for _, entry := range entries {
		id := strings.TrimSpace(entry.ID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		label := strings.TrimSpace(entry.Name)
		if label == "" {
			label = id
		}
		models = append(models, Model{ID: id, Label: label, Provider: "lumo"})
	}
	return models
}
