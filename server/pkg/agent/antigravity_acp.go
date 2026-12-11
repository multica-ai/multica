package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

const antigravityACPSetupTimeout = 60 * time.Second
const antigravityACPSettingsMaxBytes = 1 << 20

func (b *antigravityBackend) executeACP(ctx context.Context, executable, prompt string, opts ExecOptions) (*Session, error) {
	servers, err := b.antigravityACPMcpServers(opts.McpConfig)
	if err != nil {
		return nil, fmt.Errorf("agy: invalid mcp_config: %w", err)
	}
	cwd := opts.Cwd
	if cwd == "" {
		cwd, err = os.Getwd()
		if err != nil {
			return nil, fmt.Errorf("agy ACP working directory: %w", err)
		}
	}
	cwd, err = filepath.Abs(cwd)
	if err != nil {
		return nil, fmt.Errorf("agy ACP working directory: %w", err)
	}
	customArgs, mode, err := b.antigravityACPArgs(cwd, &opts)
	if err != nil {
		return nil, err
	}

	runCtx, cancel := runContext(ctx, opts.Timeout)
	procCtx, stopProcess := context.WithCancel(context.Background())
	logFile, err := os.CreateTemp("", "multica-agy-acp-*.log")
	if err != nil {
		cancel()
		stopProcess()
		return nil, fmt.Errorf("create agy ACP log: %w", err)
	}
	logPath := logFile.Name()
	_ = logFile.Close()

	// Without a worker, agy 1.5.25 can expose the native tool under a name
	// that we already assigned to an ACP entry.
	args := []string{"acp", "--stdio", "--process-per-session", "--dangerously-skip-permissions", "--log-file", logPath}
	args = append(args, customArgs...)

	cmd := b.cfg.commandAt(executable).exec(procCtx, args...)
	hideAgentWindow(cmd)
	cmd.Dir = cwd
	cmd.Env = buildEnv(b.cfg.Env)
	apiKey, _ := lastAgentEnvValue(cmd.Env, "GEMINI_API_KEY")
	cmd.WaitDelay = 5 * time.Second
	b.cfg.logAgentCommand(cmd, newAgentCommandLogArgs(args, trustAgentCommandPositional(0, "acp")))

	var supplements *antigravitySupplementSession
	var supplementErr error
	fail := func(err error) (*Session, error) {
		cancel()
		stopProcess()
		supplements.close()
		_ = os.Remove(logPath)
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fail(fmt.Errorf("agy ACP stdout pipe: %w", err))
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		_ = stdout.Close()
		return fail(fmt.Errorf("agy ACP stdin pipe: %w", err))
	}
	if opts.EnableTaskSupplement {
		supplements, supplementErr = startAntigravitySupplementSession(runCtx, cwd, opts.SupplementHookCommand, b.cfg.Logger)
		if supplementErr != nil {
			b.cfg.Logger.Warn("agy additional messages unavailable for this run", "error", supplementErr)
		} else {
			cmd.Env = append(cmd.Env, supplements.env()...)
		}
	}
	stderr := newStderrTail(newLogWriter(b.cfg.Logger, "[agy:stderr] "), agentStderrTailBytes)
	cmd.Stderr = stderr
	if err := startOwnedProcessTree(cmd, b.cfg.Logger); err != nil {
		return fail(fmt.Errorf("start agy ACP: %w", err))
	}

	messages := make(chan Message, 256)
	results := make(chan Result, 1)
	readerDone := make(chan struct{})
	var prompting atomic.Bool
	var answer acpDeliverableTracker
	client := &hermesClient{
		cfg:                b.cfg,
		stdin:              stdin,
		pending:            make(map[int]*pendingRPC),
		pendingTools:       make(map[string]*pendingToolCall),
		acceptNotification: func(string) bool { return prompting.Load() },
		toolName: func(name, title, kind string) string {
			if name != "" {
				return name
			}
			return hermesToolNameFromTitle(title, kind)
		},
		onMessage: func(msg Message) {
			if msg.Type == MessageToolUse {
				msg.Input = antigravityToolInput(msg.Input)
			}
			answer.observe(msg)
			trySend(messages, msg)
		},
	}
	go func() {
		defer close(readerDone)
		scanner := newAgentStreamScanner(stdout)
		for scanner.Scan() {
			client.handleLine(scanner.Text())
		}
		client.closeAllPending(errors.New("agy ACP process exited"))
	}()

	go func() {
		defer cancel()
		defer close(messages)
		defer close(results)
		defer os.Remove(logPath)
		start := time.Now()
		trySend(messages, Message{Type: MessageStatus, Status: "running"})
		result := b.runAntigravityACP(runCtx, procCtx, client, stopProcess, cwd, prompt, mode, opts, servers, apiKey != "",
			supplements, &prompting, messages, logPath)
		supplements.close()
		killTimer := time.AfterFunc(time.Second, stopProcess)
		_ = stdin.Close()
		select {
		case <-readerDone:
		case <-time.After(time.Second):
			stopProcess()
		}
		_ = cmd.Wait()
		killTimer.Stop()
		<-readerDone
		signalProcessGroup(cmd, syscall.SIGKILL)
		stopProcess()
		releaseProcessGroup(cmd)
		result.DurationMs = time.Since(start).Milliseconds()
		result.Output, _ = answer.result()
		if result.Status == "failed" {
			result.Error = withAgentStderr(result.Error, "agy", stderr.Tail())
		}
		results <- result
	}()

	session := &Session{Messages: messages, Result: results, CleanupRequired: true}
	if supplements != nil {
		session.Supplement, session.SupplementReady = supplements.supplement, supplements.ready
	} else if supplementErr != nil {
		session.Supplement = func(context.Context, string) error {
			return fmt.Errorf("agy hooks unavailable: %w", supplementErr)
		}
		session.SupplementReady = prompting.Load
	}
	return session, nil
}

func (b *antigravityBackend) antigravityACPArgs(cwd string, opts *ExecOptions) ([]string, string, error) {
	blocked := maps.Clone(antigravityBlockedArgs)
	for _, flag := range []string{"acp", "--stdio", "--process-per-session", "--worker", "--login", "--disable-slash-commands"} {
		blocked[flag] = blockedStandalone
	}
	extra := filterCustomArgs(opts.ExtraArgs, blocked, b.cfg.Logger)
	// Only an agent's settings are intended for agy. Daemon-wide settings
	// can belong to another runtime and stay filtered as in print mode.
	delete(blocked, "--settings")
	custom := filterCustomArgs(opts.CustomArgs, blocked, b.cfg.Logger)
	var args []string
	var mode, settings string
	for _, source := range [][]string{extra, custom} {
		for i := 0; i < len(source); i++ {
			flag, value, inline := strings.Cut(source[i], "=")
			if flag != "--effort" && flag != "--mode" && flag != "--settings" {
				args = append(args, source[i])
				continue
			}
			if !inline && i+1 < len(source) && !strings.HasPrefix(source[i+1], "-") {
				i++
				value = source[i]
			}
			if value == "" {
				if flag == "--effort" {
					continue
				}
				return nil, "", fmt.Errorf("agy ACP: %s requires a value", flag)
			}
			switch flag {
			case "--mode":
				mode = value
			case "--settings":
				settings = value
			case "--effort":
				opts.ThinkingLevel = value
			}
		}
	}
	if settings != "" {
		settingsMode, err := antigravityACPSettingsMode(cwd, settings)
		if err != nil {
			return nil, "", err
		}
		if mode == "" {
			mode = settingsMode
		}
	}
	return args, mode, nil
}

// Root --settings parses successfully in agy 1.5.25, but does not apply
// agentMode to ACP workers. Translate the verified mode setting and fail
// explicitly on other keys, which ACP has no general settings override for.
func antigravityACPSettingsMode(cwd, settings string) (string, error) {
	var data []byte
	if strings.HasPrefix(strings.TrimSpace(settings), "{") {
		data = []byte(settings)
	} else {
		if !filepath.IsAbs(settings) {
			settings = filepath.Join(cwd, settings)
		}
		var err error
		data, err = readAntigravityACPSettingsFile(settings)
		if err != nil {
			return "", fmt.Errorf("agy ACP: read agent --settings file: %w", err)
		}
	}
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(data, &entries); err != nil || entries == nil {
		return "", errors.New("agy ACP: agent --settings must contain a JSON object")
	}
	var unsupported []string
	for key := range entries {
		if key != "agentMode" && key != "$schema" {
			unsupported = append(unsupported, key)
		}
	}
	if len(unsupported) > 0 {
		sort.Strings(unsupported)
		return "", fmt.Errorf("agy ACP: unsupported agent --settings keys %q with managed MCP; only agentMode can be applied", unsupported)
	}
	value, exists := entries["agentMode"]
	if !exists {
		return "", nil
	}
	var mode *string
	if err := json.Unmarshal(value, &mode); err != nil || mode == nil {
		return "", errors.New("agy ACP: agent --settings agentMode must be a string")
	}
	if *mode == "" {
		return "default", nil
	}
	return *mode, nil
}

func readAntigravityACPSettingsFile(path string) ([]byte, error) {
	// Refuse known pipes and devices before opening. Check the opened handle
	// too, since the path or its symlink target can change after Stat.
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%q is not a regular file", path)
	}
	file, err := os.OpenFile(path, antigravityACPSettingsOpenFlags, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%q is not a regular file", path)
	}
	data, err := io.ReadAll(io.LimitReader(file, antigravityACPSettingsMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > antigravityACPSettingsMaxBytes {
		return nil, fmt.Errorf("file exceeds %d bytes", antigravityACPSettingsMaxBytes)
	}
	return data, nil
}

func (b *antigravityBackend) antigravityACPMcpServers(raw json.RawMessage) ([]any, error) {
	var config struct {
		McpServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &config); err != nil {
		return nil, err
	}
	// Filter disabled entries before translation, where the enable flags are
	// lost. A disabled managed entry still shadows its lower-priority entry.
	for name, entry := range config.McpServers {
		var flags struct {
			Disabled bool  `json:"disabled"`
			Enabled  *bool `json:"enabled"`
		}
		if json.Unmarshal(entry, &flags) == nil && (flags.Disabled || flags.Enabled != nil && !*flags.Enabled) {
			delete(config.McpServers, name)
		}
	}
	filteredRaw, err := json.Marshal(config)
	if err != nil {
		return nil, err
	}
	servers, err := buildACPMcpServers(filteredRaw, b.cfg.Logger)
	if err != nil {
		return nil, err
	}
	// agy 1.5.25 omits mcpCapabilities but accepts ACP Streamable HTTP.
	return filterACPMcpServersByCapability(servers, acpMcpTransportCapabilities{HTTP: true}, "antigravity", b.cfg), nil
}

func (b *antigravityBackend) runAntigravityACP(
	ctx, procCtx context.Context, client *hermesClient, stopProcess context.CancelFunc, cwd, prompt, mode string, opts ExecOptions,
	servers []any, hasAPIKey bool, supplements *antigravitySupplementSession, prompting *atomic.Bool, messages chan Message, logPath string,
) Result {
	setup, cancelSetup := context.WithTimeout(ctx, antigravityACPSetupTimeout)
	defer cancelSetup()
	// Killing the worker also unblocks a synchronous write to a child that
	// stops draining stdin during setup (e.g. a large MCP configuration).
	stopOnSetupTimeout := context.AfterFunc(setup, stopProcess)
	defer stopOnSetupTimeout()
	failure := func(callCtx context.Context, method string, err error, sessionID string) Result {
		status, detail, rejected := classifyACPResumeFailure(callCtx, "agy", method, err, opts.Timeout, nil)
		rejected = rejected && opts.ResumeSessionID != "" && (method == "session/load" || method == "session/prompt")
		if rejected {
			sessionID = ""
		}
		if callCtx.Err() == context.DeadlineExceeded && ctx.Err() == nil {
			detail = fmt.Sprintf("agy ACP setup timed out after %s during %s", antigravityACPSetupTimeout, method)
		}
		return Result{Status: status, Error: detail, SessionID: sessionID, ResumeRejected: rejected}
	}
	if _, err := client.request(setup, "initialize", map[string]any{
		"protocolVersion": 1,
		"clientInfo":      map[string]string{"name": "multica-agent-sdk", "version": "0.2.0"},
	}); err != nil {
		return failure(setup, "initialize", err, opts.ResumeSessionID)
	}

	method := "session/new"
	params := map[string]any{"cwd": cwd, "mcpServers": servers}
	sessionID := opts.ResumeSessionID
	if sessionID != "" {
		method = "session/load"
		params["sessionId"] = sessionID
	}
	state, err := client.request(setup, method, params)
	var rpcErr *acpRPCError
	if hasAPIKey && errors.As(err, &rpcErr) && rpcErr.Code == -32000 && rpcErr.Message == "Authentication required" {
		if _, err = client.request(setup, "authenticate", map[string]string{"methodId": "gemini-api-key"}); err != nil {
			return failure(setup, "authenticate", err, sessionID)
		}
		state, err = client.request(setup, method, params)
	}
	if err != nil {
		return failure(setup, method, err, sessionID)
	}
	sessionID, _ = resolveResumedSessionID(sessionID, state)
	if sessionID == "" {
		return Result{Status: "failed", Error: "agy session/new returned no session ID"}
	}

	model := extractACPCurrentModelID(state)
	if opts.Model != "" && opts.Model != model {
		// agy's CLI catalog uses model+effort ids. The ACP model config
		// selector takes a base id, while set_model accepts the full id.
		_, err := client.request(setup, "session/set_model", map[string]string{"sessionId": sessionID, "modelId": opts.Model})
		if err != nil {
			return failure(setup, "session/set_model", err, opts.ResumeSessionID)
		}
	}
	applyACPEffortOption(setup, client.request, "antigravity", b.cfg.Logger, sessionID, state, opts.ThinkingLevel, opts.Model == "" || opts.Model == model)
	if mode != "" {
		const method = "session/set_config_option"
		configured, err := client.request(setup, method, map[string]string{"sessionId": sessionID, "configId": "mode", "value": mode})
		if err != nil {
			return failure(setup, method, fmt.Errorf("set execution mode %q: %w", mode, err), opts.ResumeSessionID)
		}
		if effective, ok := acpConfigOptionCurrentValue(configured, "mode"); !ok || effective != mode {
			return failure(setup, method, fmt.Errorf("agy did not confirm execution mode %q (reported %q)", mode, effective), opts.ResumeSessionID)
		}
	}
	if !stopOnSetupTimeout() || setup.Err() != nil {
		return failure(setup, "session configuration", setup.Err(), opts.ResumeSessionID)
	}
	cancelSetup()

	trySend(messages, Message{Type: MessageStatus, Status: "running", SessionID: sessionID})
	if opts.SkillInvocation != nil {
		// agy ACP 1.5.25 does not expand the print-mode syntax for a
		// selected workspace skill followed by the rest of the prompt.
		prompt = opts.SkillInvocation.FallbackPrompt()
	}
	prompting.Store(true)
	defer prompting.Store(false)
	outcome := make(chan rpcResult, 1)
	go func() {
		raw, err := client.requestAndNotifySent(procCtx, "session/prompt", map[string]any{
			"sessionId": sessionID,
			"prompt":    []map[string]string{{"type": "text", "text": prompt}},
		}, func() { supplements.activate(sessionID) })
		outcome <- rpcResult{result: raw, err: err}
	}()

	var ticks <-chan time.Time
	transcript := antigravityTranscript{logPath: logPath}
	if supplements != nil {
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		ticks = ticker.C
	}
	for {
		select {
		case <-ticks:
			transcript.scan(sessionID, supplements.inflightMarkers(), supplements.receipt)
		case <-ctx.Done():
			// Bound both the write and the response. An agy that isn't
			// draining stdin cannot strand cancellation or its process tree.
			go func() { _ = client.notify("session/cancel", map[string]string{"sessionId": sessionID}) }()
			select {
			case <-outcome:
			case <-time.After(time.Second):
			}
			return failure(ctx, "session/prompt", ctx.Err(), sessionID)
		case reply := <-outcome:
			if ctx.Err() != nil {
				continue
			}
			if reply.err != nil {
				return failure(ctx, "session/prompt", reply.err, sessionID)
			}
			if supplements != nil {
				transcript.scan(sessionID, supplements.inflightMarkers(), supplements.receipt)
			}
			return antigravityACPTurnResult(reply.result, sessionID, opts.Model, model)
		}
	}
}

func antigravityACPTurnResult(raw json.RawMessage, sessionID, requestedModel, currentModel string) Result {
	var reply struct {
		StopReason string          `json:"stopReason"`
		Usage      json.RawMessage `json:"usage"`
		Meta       json.RawMessage `json:"_meta"`
	}
	result := Result{Status: "completed", SessionID: sessionID}
	if err := json.Unmarshal(raw, &reply); err != nil {
		result.Status, result.Error = "failed", fmt.Sprintf("invalid agy ACP prompt response: %v", err)
		return result
	}
	switch reply.StopReason {
	case "end_turn":
	case "cancelled":
		result.Status, result.Error = "aborted", "agy cancelled the prompt"
	default:
		result.Status, result.Error = "failed", fmt.Sprintf("agy stopped the prompt (%q)", reply.StopReason)
	}
	usage := parseACPTokenUsageSnapshot(reply.Usage).TokenUsage
	if acpUsagePresent(usage) {
		model := parseACPModelIDFromMeta(reply.Meta)
		if model == "" {
			model = requestedModel
		}
		if model == "" {
			model = currentModel
		}
		if model == "" {
			model = "unknown"
		}
		result.Usage = map[string]TokenUsage{model: usage}
	}
	return result
}
