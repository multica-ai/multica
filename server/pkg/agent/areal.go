package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// The daemon owns the credential recipient and the lifetime of the private
// host. A profile must never be able to add a second recipient.
var arealBlockedArgs = map[string]blockedArgMode{
	"acp":                       blockedStandalone,
	"--data-dir":                blockedWithValue,
	"--task-credential-command": blockedWithValue,
	"--no-session-name":         blockedStandalone,
	"--setup":                   blockedStandalone,
	"--help":                    blockedStandalone,
	"-h":                        blockedStandalone,
	"--version":                 blockedStandalone,
	"-V":                        blockedStandalone,
}

type arealBackend struct {
	cfg Config
}

func (b *arealBackend) Execute(ctx context.Context, prompt string, opts ExecOptions) (*Session, error) {
	cli := b.cfg.Env["MULTICA_CLI_PATH"]
	root := b.cfg.Env["MULTICA_TASK_CONFIG_ROOT"]
	if !filepath.IsAbs(cli) || !filepath.IsAbs(root) {
		return nil, errors.New("areal requires absolute MULTICA_CLI_PATH and MULTICA_TASK_CONFIG_ROOT paths")
	}
	cwd, err := filepath.Abs(opts.Cwd)
	if err != nil {
		return nil, fmt.Errorf("areal working directory: %w", err)
	}
	servers, err := buildACPMcpServers(opts.McpConfig, b.cfg.Logger)
	if err != nil {
		return nil, fmt.Errorf("areal: invalid mcp_config: %w", err)
	}
	path := b.cfg.ExecutablePath
	if path == "" {
		path = "areal-harness"
	}
	// The daemon reuses the config root with the workdir, including on a
	// later resume. AReaL takes an exclusive lease and refreshes credentials
	// for each process. Session data stays outside the checkout.
	args := []string{"acp", "--data-dir", filepath.Join(root, "areal"), "--task-credential-command", cli, "--no-session-name"}
	args = append(args, filterCustomArgs(opts.ExtraArgs, arealBlockedArgs, b.cfg.Logger)...)
	args = append(args, filterCustomArgs(opts.CustomArgs, arealBlockedArgs, b.cfg.Logger)...)

	// Give session/cancel and stdin EOF a chance to drain the project host.
	// Bound the process tree even if a write blocks or the CLI ignores EOF.
	runCtx, cancel := runContext(ctx, opts.Timeout)
	processCtx, kill := context.WithCancel(context.WithoutCancel(ctx))
	cmd := b.cfg.commandAt(path).exec(processCtx, args...)
	hideAgentWindow(cmd)
	cmd.Dir = cwd
	cmd.Env = buildEnv(b.cfg.Env)
	cmd.WaitDelay = 2 * time.Second
	providerErr := newACPProviderErrorSniffer("areal")
	cmd.Stderr = io.MultiWriter(newLogWriter(b.cfg.Logger, "[areal:stderr] "), providerErr)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		kill()
		return nil, fmt.Errorf("areal stdin: %w", err)
	}
	stdout, writer := io.Pipe()
	cmd.Stdout = writer
	b.cfg.logAgentCommand(cmd, newAgentCommandLogArgs(args, trustAgentCommandPositional(0, "acp")))
	if err := startOwnedProcessTree(cmd, b.cfg.Logger); err != nil {
		cancel()
		kill()
		_ = stdin.Close()
		return nil, fmt.Errorf("start areal-harness: %w", err)
	}
	messages := make(chan Message, 256)
	results := make(chan Result, 1)
	var deliverable acpDeliverableTracker
	var streaming, terminal atomic.Bool
	var turn hermesPromptResult
	client := &hermesClient{
		cfg:                b.cfg,
		stdin:              stdin,
		pending:            make(map[int]*pendingRPC),
		pendingTools:       make(map[string]*pendingToolCall),
		onUsage:            opts.OnUsage,
		acceptNotification: func(string) bool { return streaming.Load() },
		onMessage: func(message Message) {
			deliverable.observe(message)
			trySend(messages, message)
		},
		onPromptDone: func(result hermesPromptResult) {
			turn = result
			terminal.Store(true)
		},
	}

	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		defer stdout.Close()
		scanner := newAgentStreamScanner(stdout)
		for scanner.Scan() {
			client.handleLine(scanner.Text())
		}
		client.closeAllPending(errors.New("areal ACP stream closed"))
	}()

	// Wait concurrently so an exit during a pending RPC closes the reader
	// immediately, even when this run has no prompt deadline.
	exited := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		_ = writer.Close()
		exited <- err
	}()
	stopCancelWatch := context.AfterFunc(runCtx, func() {
		select {
		case <-time.After(5 * time.Second):
			kill()
		case <-processCtx.Done():
		}
	})
	go func() {
		defer close(results)
		start := time.Now()
		argv, _ := json.Marshal([]string{cli, "status"})
		instructions := fmt.Sprintf("Invoke Multica directly via run_command with argv (example: %s). Pass each argument separately. Shell commands cannot access task credentials.\n\n", argv)
		result := b.runTurn(runCtx, client, &streaming, cwd, servers, instructions+prompt, opts)
		// A normal EOF gives the isolated host its full five-second stop
		// budget plus time to verify lock release. A cancelled RPC already
		// has a shorter watchdog, including while a write is blocked.
		if stopCancelWatch() {
			drain := time.AfterFunc(15*time.Second, kill)
			defer drain.Stop()
		}
		cancel()
		_ = stdin.Close()
		waitErr := <-exited
		kill()
		releaseProcessGroup(cmd)
		<-readerDone
		close(messages)
		result.DurationMs = time.Since(start).Milliseconds()
		output, full := deliverable.result()
		result.Output = output
		if turn.stopReason == "cancelled" && result.Status == "completed" {
			result.Status, result.Error = "aborted", "execution cancelled"
		}
		result.Status, result.Error = promoteACPResultOnProviderError(result.Status, result.Error, full, providerErr)
		result.Status, result.Error = failACPRunOnStopReason("areal", result.Status, result.Error, turn.stopReason)
		if waitErr != nil && terminal.Load() {
			b.cfg.Logger.Warn("areal exited abnormally after terminal response", "error", waitErr)
		} else if waitErr != nil && result.Status == "completed" {
			result.Status, result.Error = "failed", fmt.Sprintf("areal shutdown failed: %v", waitErr)
		}
		// Once a live snapshot has been published, keep its key for the
		// final upsert. Otherwise prefer the model billed by the runtime.
		if turn.modelID != "" && (client.onUsage == nil || !acpUsagePresent(client.accumulatedUsage())) {
			client.usageModel = turn.modelID
		}
		client.mergeUsage(turn.usage)
		result.Usage = client.liveUsage()
		results <- result
	}()
	return &Session{Messages: messages, Result: results, CleanupRequired: true, TerminalObserved: terminal.Load}, nil
}

func (b *arealBackend) runTurn(ctx context.Context, c *hermesClient, streaming *atomic.Bool, cwd string, servers []any, prompt string, opts ExecOptions) Result {
	failure := func(method string, err error) Result {
		switch ctx.Err() {
		case context.Canceled:
			return Result{Status: "aborted", Error: "execution cancelled"}
		case context.DeadlineExceeded:
			return Result{Status: "timeout", Error: "areal timed out during " + method}
		}
		return Result{Status: "failed", Error: fmt.Sprintf("areal %s failed: %v", method, err)}
	}
	init, err := c.request(ctx, "initialize", map[string]any{
		"protocolVersion":    1,
		"clientInfo":         map[string]string{"name": "multica-agent-sdk", "version": "0.2.0"},
		"clientCapabilities": map[string]any{},
	})
	if err != nil {
		return failure("initialize", err)
	}
	servers, notice := filterACPMcpServersForTurn(servers, extractACPMcpCapabilities(init), "areal", b.cfg)
	method := "session/new"
	params := map[string]any{"cwd": cwd, "mcpServers": servers}
	if opts.ResumeSessionID != "" {
		method = "session/resume"
		params["sessionId"] = opts.ResumeSessionID
	}
	options, err := c.request(ctx, method, params)
	if err != nil {
		if opts.ResumeSessionID == "" {
			return failure(method, err)
		}
		status, detail, rejected := classifyACPResumeFailure(ctx, "areal", method, err, opts.Timeout, b.cfg.Logger)
		var rpc *acpRPCError
		if status == "failed" && errors.As(err, &rpc) && rpc.Code == -32002 {
			var data struct{ Code string }
			if json.Unmarshal([]byte(rpc.Data), &data) == nil && data.Code == "session_in_other_folder" {
				rejected = true
			}
		}
		return Result{Status: status, Error: detail, ResumeRejected: rejected}
	}
	sessionID := extractACPSessionID(options)
	if opts.ResumeSessionID != "" {
		sessionID, _ = resolveResumedSessionID(opts.ResumeSessionID, options)
	}
	if sessionID == "" {
		return failure(method, errors.New("missing session ID"))
	}
	c.sessionID = sessionID
	setupFailure := func(method string, err error) Result {
		result := failure(method, err)
		if !setupFailureWithholdsSessionID(opts) {
			result.SessionID = sessionID
		}
		return result
	}
	model, _ := acpConfigOptionCurrentValue(options, "model")
	if opts.Model != "" && model != opts.Model {
		options, err = c.request(ctx, "session/set_config_option", map[string]any{
			"sessionId": sessionID, "configId": "model", "value": opts.Model,
		})
		if err == nil {
			model, _ = acpConfigOptionCurrentValue(options, "model")
			if model != opts.Model {
				err = fmt.Errorf("runtime did not confirm model %q", opts.Model)
			}
		}
		if err != nil {
			return setupFailure("session/set_config_option", err)
		}
	}
	applyACPEffortOption(ctx, c.request, "areal", b.cfg.Logger, sessionID, options, opts.ThinkingLevel, true)
	if ctx.Err() != nil {
		return setupFailure("session setup", ctx.Err())
	}
	c.usageMu.Lock()
	c.usageModel = model
	c.usageMu.Unlock()
	c.onMessage(Message{Type: MessageStatus, Status: "running", SessionID: sessionID})
	streaming.Store(true)
	_, err = c.request(ctx, "session/prompt", map[string]any{
		"sessionId": sessionID,
		"prompt":    []map[string]string{{"type": "text", "text": prompt + notice}},
	})
	result := Result{Status: "completed"}
	if err != nil {
		if ctx.Err() != nil {
			_ = opencodeACPNotify(c, "session/cancel", map[string]string{"sessionId": sessionID})
		}
		result = failure("session/prompt", err)
	}
	result.SessionID = sessionID
	return result
}

func discoverArealModels(ctx context.Context, runtimeCmd Command) (Catalog, error) {
	if runtimeCmd.Path == "" {
		runtimeCmd.Path = "areal-harness"
	}
	output, err := outputOwned(runtimeCmd.exec(ctx, "models", "--json"), runtimeCmd.logger)
	if err != nil {
		return Catalog{}, fmt.Errorf("areal-harness models: %w", err)
	}
	var response struct {
		DefaultModel string `json:"defaultModel"`
		Models       []struct {
			ID               string   `json:"id"`
			ProviderID       string   `json:"providerId"`
			Name             string   `json:"name"`
			Available        bool     `json:"available"`
			ReasoningEfforts []string `json:"reasoningEfforts"`
		} `json:"models"`
	}
	if err := json.Unmarshal(output, &response); err != nil {
		return Catalog{}, fmt.Errorf("areal-harness models: %w", err)
	}
	catalog := Catalog{Models: []Model{}}
	for _, entry := range response.Models {
		if entry.ID == "" {
			continue
		}
		if !entry.Available {
			catalog.Unavailable = append(catalog.Unavailable, UnavailableModel{ID: entry.ID, Label: entry.Name})
			continue
		}
		model := Model{ID: entry.ID, Label: entry.Name, Provider: entry.ProviderID, Default: entry.ID == response.DefaultModel}
		if len(entry.ReasoningEfforts) > 0 {
			model.Thinking = &ModelThinking{}
			for _, value := range entry.ReasoningEfforts {
				if value == "default" {
					model.Thinking.DefaultLevel = value
				}
				model.Thinking.SupportedLevels = append(model.Thinking.SupportedLevels, ThinkingLevel{
					Value: value,
					Label: strings.Title(value), //nolint:staticcheck
				})
			}
		}
		catalog.Models = append(catalog.Models, model)
	}
	return catalog, nil
}
