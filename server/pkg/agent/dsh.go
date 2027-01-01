package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

const (
	dshProfile = "multica"
	// DshProtocolVersion is the DSH stdio protocol this backend speaks. Exported
	// because the daemon's profile probe accepts or rejects a runtime profile on
	// this exact number, and a second copy of it there is a copy that can drift.
	DshProtocolVersion = 1
	dshCancelGrace     = 3 * time.Second
	dshTerminateGrace  = 2 * time.Second
	// dshMaxTokensError avoids "token" next to "limit": the shared failure
	// classifier reads that pair as context-window overflow, which an output
	// budget is not.
	dshMaxTokensError = "dsh reached the model's maximum generated tokens (max-tokens)"
)

// dshBackend drives the Multica DSH bundle over its versioned JSONL
// stdio protocol. The adapter is intentionally independent of ACP: DSH owns
// the agent loop, session store, model catalog, tools, and MCP clients, while
// this package only translates those events into Multica's Backend contract.
type dshBackend struct {
	cfg Config
}

type dshModelSelection struct {
	Provider        string `json:"provider"`
	ID              string `json:"id"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
}

type dshMCPServer struct {
	Name              string            `json:"name"`
	Transport         string            `json:"transport"`
	Command           string            `json:"command,omitempty"`
	Args              []string          `json:"args,omitempty"`
	Env               map[string]string `json:"env,omitempty"`
	Cwd               string            `json:"cwd,omitempty"`
	URL               string            `json:"url,omitempty"`
	Headers           map[string]string `json:"headers,omitempty"`
	ToolCallTimeoutMS int               `json:"tool_call_timeout_ms,omitempty"`
}

type dshExecuteCommand struct {
	Version         int                `json:"v"`
	Type            string             `json:"type"`
	RequestID       string             `json:"request_id"`
	Cwd             string             `json:"cwd"`
	Prompt          string             `json:"prompt"`
	ResumeSessionID string             `json:"resume_session_id,omitempty"`
	Model           *dshModelSelection `json:"model,omitempty"`
	ReasoningEffort string             `json:"reasoning_effort,omitempty"`
	MCPServers      []dshMCPServer     `json:"mcp_servers"`
}

type dshCancelCommand struct {
	Version   int    `json:"v"`
	Type      string `json:"type"`
	RequestID string `json:"request_id"`
}

type dshWireError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type dshFrame struct {
	Version          int             `json:"v"`
	Type             string          `json:"type"`
	Runtime          string          `json:"runtime,omitempty"`
	ProtocolVersion  int             `json:"protocol_version,omitempty"`
	RequestID        string          `json:"request_id,omitempty"`
	SessionID        string          `json:"session_id,omitempty"`
	Resumed          bool            `json:"resumed,omitempty"`
	Content          string          `json:"content,omitempty"`
	CallID           string          `json:"call_id,omitempty"`
	Name             string          `json:"name,omitempty"`
	Arguments        string          `json:"arguments,omitempty"`
	Output           string          `json:"output,omitempty"`
	IsError          bool            `json:"is_error,omitempty"`
	Provider         string          `json:"provider,omitempty"`
	Model            string          `json:"model,omitempty"`
	InputTokens      int64           `json:"input_tokens,omitempty"`
	OutputTokens     int64           `json:"output_tokens,omitempty"`
	CacheReadTokens  int64           `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens int64           `json:"cache_write_tokens,omitempty"`
	Status           string          `json:"status,omitempty"`
	StopReason       string          `json:"stop_reason,omitempty"`
	ResumeRejected   bool            `json:"resume_rejected,omitempty"`
	Error            *dshWireError   `json:"error,omitempty"`
	Code             string          `json:"code,omitempty"`
	Message          string          `json:"message,omitempty"`
	Models           []dshModelFrame `json:"models,omitempty"`
}

type dshThinkingFrame struct {
	SupportedLevels []ThinkingLevel `json:"supported_levels"`
	DefaultLevel    string          `json:"default_level,omitempty"`
}

type dshModelFrame struct {
	ID       string            `json:"id"`
	Label    string            `json:"label"`
	Provider string            `json:"provider,omitempty"`
	Default  bool              `json:"default,omitempty"`
	Thinking *dshThinkingFrame `json:"thinking,omitempty"`
}

func dshLaunchArgs() []string {
	return []string{"--profile", dshProfile, "--stdio"}
}

func parseDshModelID(value string) (*dshModelSelection, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	providerPart, modelPart, ok := strings.Cut(value, "/")
	if !ok || providerPart == "" || modelPart == "" {
		return nil, fmt.Errorf("dsh model must use the provider/model ID advertised by DSH")
	}
	provider, err := url.PathUnescape(providerPart)
	if err != nil {
		return nil, fmt.Errorf("decode dsh model provider: %w", err)
	}
	if strings.TrimSpace(provider) == "" {
		return nil, errors.New("dsh model provider is empty")
	}
	model, err := url.PathUnescape(modelPart)
	if err != nil {
		return nil, fmt.Errorf("decode dsh model ID: %w", err)
	}
	if strings.TrimSpace(model) == "" {
		return nil, errors.New("dsh model ID is empty")
	}
	return &dshModelSelection{Provider: provider, ID: model}, nil
}

func buildDshMCPServers(raw json.RawMessage, logger interface {
	Warn(string, ...any)
}) ([]dshMCPServer, error) {
	servers, err := buildACPMcpServers(raw, nil)
	if err != nil {
		return nil, err
	}
	out := make([]dshMCPServer, 0, len(servers))
	for _, rawServer := range servers {
		server, ok := rawServer.(map[string]any)
		if !ok {
			continue
		}
		name, _ := server["name"].(string)
		if command, _ := server["command"].(string); command != "" {
			entry := dshMCPServer{Name: name, Transport: "stdio", Command: command, Args: []string{}, Env: map[string]string{}}
			if args, ok := server["args"].([]string); ok {
				entry.Args = args
			}
			if pairs, ok := server["env"].([]map[string]any); ok {
				for _, pair := range pairs {
					key, _ := pair["name"].(string)
					value, _ := pair["value"].(string)
					if key != "" {
						entry.Env[key] = value
					}
				}
			}
			out = append(out, entry)
			continue
		}

		transport, _ := server["type"].(string)
		if transport == "sse" {
			return nil, fmt.Errorf("dsh MCP server %q uses SSE, but the DSH runtime supports stdio and streamable HTTP only", name)
		}
		remoteURL, _ := server["url"].(string)
		if remoteURL == "" {
			if logger != nil {
				logger.Warn("skipping invalid DSH MCP server", "name", name)
			}
			continue
		}
		entry := dshMCPServer{Name: name, Transport: "streamable-http", URL: remoteURL, Headers: map[string]string{}}
		if pairs, ok := server["headers"].([]map[string]any); ok {
			for _, pair := range pairs {
				key, _ := pair["name"].(string)
				value, _ := pair["value"].(string)
				if key != "" {
					entry.Headers[key] = value
				}
			}
		}
		out = append(out, entry)
	}
	return out, nil
}

func (b *dshBackend) Execute(ctx context.Context, prompt string, opts ExecOptions) (*Session, error) {
	execPath := b.cfg.ExecutablePath
	if execPath == "" {
		execPath = "dsh"
	}
	if _, err := exec.LookPath(execPath); err != nil {
		return nil, fmt.Errorf("dsh executable not found at %q: %w", execPath, err)
	}
	model, err := parseDshModelID(opts.Model)
	if err != nil {
		return nil, err
	}
	mcpServers, err := buildDshMCPServers(opts.McpConfig, b.cfg.Logger)
	if err != nil {
		return nil, fmt.Errorf("dsh: invalid mcp_config: %w", err)
	}

	runCtx, cancel := runContext(ctx, opts.Timeout)
	args := dshLaunchArgs()
	cmd := b.cfg.commandAt(execPath).exec(runCtx, args...)
	hideAgentWindow(cmd)
	cmd.Cancel = func() error { return nil }
	cmd.WaitDelay = 10 * time.Second
	if opts.Cwd != "" {
		cmd.Dir = opts.Cwd
	}
	cmd.Env = buildEnv(b.cfg.Env)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("dsh stdout pipe: %w", err)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("dsh stdin pipe: %w", err)
	}
	// A parse failure can echo raw tool arguments on stderr. Delay logging
	// until the terminal frame tells us whether the tail is safe to include.
	stderrBuf := newStderrTail(io.Discard, agentStderrTailBytes)
	cmd.Stderr = stderrBuf
	if err := startOwnedProcessTree(cmd, b.cfg.Logger); err != nil {
		cancel()
		return nil, fmt.Errorf("start dsh: %w", err)
	}

	requestID := b.cfg.TaskID
	if requestID == "" {
		requestID = "multica-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	}
	command := dshExecuteCommand{
		Version: DshProtocolVersion, Type: "execute", RequestID: requestID,
		Cwd: opts.Cwd, Prompt: prompt, ResumeSessionID: opts.ResumeSessionID,
		Model: model, ReasoningEffort: opts.ThinkingLevel, MCPServers: mcpServers,
	}
	var writeMu sync.Mutex
	encoder := json.NewEncoder(stdin)
	writeFrame := func(value any) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return encoder.Encode(value)
	}
	if err := writeFrame(command); err != nil {
		signalProcessGroup(cmd, syscall.SIGKILL)
		_ = waitOwnedProcessTree(cmd)
		cancel()
		return nil, fmt.Errorf("send dsh execute command: %w", err)
	}

	b.cfg.Logger.Info("dsh started", "pid", cmd.Process.Pid, "cwd", opts.Cwd, "model", opts.Model)
	msgCh := make(chan Message, 256)
	resCh := make(chan Result, 1)
	procDone := make(chan struct{})

	go func() {
		select {
		case <-procDone:
			return
		case <-runCtx.Done():
		}
		_ = writeFrame(dshCancelCommand{Version: DshProtocolVersion, Type: "cancel", RequestID: requestID})
		timer := time.NewTimer(dshCancelGrace)
		defer timer.Stop()
		select {
		case <-procDone:
			return
		case <-timer.C:
		}
		signalProcessGroup(cmd, syscall.SIGTERM)
		if !waitProcessGroupGone(cmd, dshTerminateGrace) {
			signalProcessGroup(cmd, syscall.SIGKILL)
		}
		_ = stdout.Close()
	}()

	go func() {
		defer cancel()
		defer close(msgCh)
		defer close(resCh)
		defer func() { _ = stdin.Close() }()
		started := time.Now()
		state := dshRunState{usage: make(map[string]TokenUsage)}
		toolFree := opts.ResumeSessionID == ""
		scanner := newAgentStreamScanner(stdout)
		scanner.Split(func(data []byte, atEOF bool) (int, []byte, error) {
			advance, token, err := bufio.ScanLines(data, atEOF)
			// The bridge terminates every JSONL frame, including result.
			if token != nil && data[advance-1] != '\n' {
				toolFree = false
			}
			return advance, token, err
		})
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				toolFree = false
				continue
			}
			var frame dshFrame
			if err := json.Unmarshal([]byte(line), &frame); err != nil {
				state.invalidFrames++
				continue
			}
			state.frameCount++
			// Observe the native stream before the lossy message channel. Even a
			// fourth frame after a terminal result invalidates this proof.
			toolFree = toolFree && state.toolFreeFrame(line, frame, requestID)
			handleDshFrame(frame, requestID, msgCh, &state)
		}
		scanErr := scanner.Err()
		if scanErr != nil {
			_ = stdout.Close()
		}
		exitErr := waitOwnedProcessTree(cmd)
		close(procDone)

		result := state.result
		if result == nil {
			result = &Result{Status: "failed", SessionID: state.sessionID, Usage: state.usage}
			switch {
			case errors.Is(runCtx.Err(), context.DeadlineExceeded):
				result.Status = "timeout"
				result.Error = fmt.Sprintf("dsh timed out after %s", opts.Timeout)
			case errors.Is(runCtx.Err(), context.Canceled):
				result.Status = "cancelled"
				result.Error = "dsh execution cancelled"
			case scanErr != nil:
				result.Error = fmt.Sprintf("read dsh event stream: %v", scanErr)
			case state.protocolError != "":
				result.Error = state.protocolError
			case !state.ready:
				result.Error = "dsh exited before the runtime protocol became ready"
			case exitErr != nil:
				result.Error = fmt.Sprintf("dsh exited with error: %v", exitErr)
			default:
				result.Error = "dsh exited without a terminal result"
			}
		}
		tail := stderrBuf.Tail()
		diagnostic, sensitive := taskfailure.ToolFailureDiagnostic(result.Error)
		if !sensitive && tail != "" {
			// A clipped tail may contain only the echo, without the error code.
			if stderrBuf.TotalBytes() > agentStderrTailBytes {
				tail = "[truncated DSH diagnostic omitted]"
			}
			if safe, found := taskfailure.ToolFailureDiagnostic(tail); found {
				tail = ""
				if result.Error != "" {
					diagnostic, sensitive = safe, true
				}
			}
		}
		if sensitive {
			// The v1 bridge exits 1 after flushing a failed turn. A crash, a
			// cancellation or a partial transcript cannot certify non-execution.
			var exit *exec.ExitError
			result.NoToolCallsStarted = toolFree && state.frameCount == 3 && state.invalidFrames == 0 &&
				scanErr == nil && runCtx.Err() == nil && stderrBuf.TotalBytes() == 0 &&
				errors.As(exitErr, &exit) && exit.ExitCode() == 1
			result.Error = diagnostic
			result.Output = ""
			result.ResumeRejected = false
		} else if tail != "" {
			_, _ = newLogWriter(b.cfg.Logger, "[dsh:stderr] ").Write([]byte(tail))
			if result.Error != "" {
				result.Error = withAgentStderr(result.Error, "dsh", tail)
			}
		}
		result.DurationMs = time.Since(started).Milliseconds()
		b.cfg.Logger.Info("dsh finished", "pid", cmd.Process.Pid, "status", result.Status,
			"duration", time.Since(started).Round(time.Millisecond).String(), "frames", state.frameCount,
			"invalid_frames", state.invalidFrames)
		resCh <- *result
	}()

	return &Session{Messages: msgCh, Result: resCh}, nil
}

type dshRunState struct {
	ready         bool
	sessionID     string
	protocolError string
	frameCount    int
	invalidFrames int
	usage         map[string]TokenUsage
	result        *Result
}

// DSH v1 subscribes to session events before accepting a single execute.
// A fresh session is announced before followup, every tool/call is forwarded,
// and result is emitted only after quiescence, flush and disposal. Accept
// only that minimal failure transcript. Resumed sessions may have descendants
// outside this stream, and any intervening activity is deliberately excluded.
func (s *dshRunState) toolFreeFrame(line string, f dshFrame, requestID string) bool {
	// Bound proof decoding per trimmed JSONL frame, including the encoded
	// argument echo. Larger frames still go through normal redaction.
	if f.Version != DshProtocolVersion || len(line) > 4096 {
		return false
	}
	switch s.frameCount {
	case 1:
		if f.Type != "ready" || f.Runtime != "dsh" {
			return false
		}
		fields := dshProofFields(line, "v", "type", "runtime", "plugin_version", "capabilities")
		caps := dshProofFields(string(fields["capabilities"]))
		var version string
		return json.Unmarshal(fields["plugin_version"], &version) == nil &&
			strings.TrimSpace(version) != "" && string(caps["tools"]) == "true"
	case 2:
		if f.Type != "session" || f.RequestID != requestID || strings.TrimSpace(f.SessionID) == "" {
			return false
		}
		fields := dshProofFields(line, "v", "type", "request_id", "session_id", "resumed")
		return string(fields["resumed"]) == "false"
	case 3:
		if f.Type != "result" || f.RequestID != requestID || f.SessionID != s.sessionID ||
			f.Status != "failed" || f.StopReason != "error" || f.Error == nil ||
			!taskfailure.IsMalformedToolJSON(f.Error.Code, f.Error.Message) {
			return false
		}
		fields := dshProofFields(line, "v", "type", "request_id", "session_id", "status", "stop_reason", "resume_rejected", "output", "error")
		return string(fields["resume_rejected"]) == "false" && string(fields["output"]) == `""` &&
			dshProofFields(string(fields["error"]), "code", "message") != nil
	default:
		return false
	}
}

// The ordinary display decoder tolerates unknown, missing and duplicate
// fields. A duplicate type could hide a tool call, so proof is stricter.
func dshProofFields(line string, names ...string) map[string]json.RawMessage {
	d := json.NewDecoder(strings.NewReader(line))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return nil
	}
	fields := make(map[string]json.RawMessage, len(names))
	for d.More() {
		tok, err := d.Token()
		name, ok := tok.(string)
		if err != nil || !ok || fields[name] != nil {
			return nil
		}
		var value json.RawMessage
		if d.Decode(&value) != nil || string(value) == "null" {
			return nil
		}
		fields[name] = value
	}
	if len(names) > 0 && len(fields) != len(names) {
		return nil
	}
	for _, name := range names {
		if fields[name] == nil {
			return nil
		}
	}
	return fields
}

// Redact before retaining a diagnostic in run state. Trimming first could
// remove the last newline of the separator when the argument text is empty.
func dshDiagnostic(code, message string) string {
	text, _ := taskfailure.ToolFailureDiagnostic(code + ": " + message)
	return strings.TrimSpace(text)
}

func handleDshFrame(frame dshFrame, requestID string, ch chan<- Message, state *dshRunState) {
	if frame.Version != DshProtocolVersion {
		state.protocolError = fmt.Sprintf("dsh returned unsupported protocol version %d", frame.Version)
		return
	}
	if frame.RequestID != "" && frame.RequestID != requestID {
		return
	}
	switch frame.Type {
	case "ready":
		state.ready = frame.Runtime == "dsh"
	case "session":
		state.sessionID = frame.SessionID
		trySend(ch, Message{Type: MessageStatus, Status: "running", SessionID: frame.SessionID})
	case "text":
		if frame.Content != "" {
			trySend(ch, Message{Type: MessageText, Content: frame.Content})
		}
	case "thinking":
		if frame.Content != "" {
			trySend(ch, Message{Type: MessageThinking, Content: frame.Content})
		}
	case "tool_call":
		input := map[string]any{}
		if frame.Arguments != "" && json.Unmarshal([]byte(frame.Arguments), &input) != nil {
			// Malformed arguments can include arbitrary secrets. Keep the
			// activity itself visible without forwarding the raw payload.
			input = map[string]any{}
		}
		trySend(ch, Message{Type: MessageToolUse, Tool: frame.Name, CallID: frame.CallID, Input: input})
	case "tool_result":
		trySend(ch, Message{Type: MessageToolResult, Tool: frame.Name, CallID: frame.CallID, Output: frame.Output})
	case "usage":
		key := frame.Model
		if frame.Provider != "" {
			key = frame.Provider + "/" + frame.Model
		}
		if key != "" {
			usage := state.usage[key]
			usage.InputTokens += frame.InputTokens
			usage.OutputTokens += frame.OutputTokens
			usage.CacheReadTokens += frame.CacheReadTokens
			usage.CacheWriteTokens += frame.CacheWriteTokens
			state.usage[key] = usage
		}
	case "protocol_error":
		state.protocolError = dshDiagnostic(frame.Code, frame.Message)
	case "result":
		// A second result is a protocol violation. It must not replace a
		// rejected call with a retryable transport error.
		if state.result != nil {
			if _, sensitive := taskfailure.ToolFailureDiagnostic(state.result.Error); sensitive {
				return
			}
		}
		errorText := ""
		if frame.Error != nil {
			errorText = dshDiagnostic(frame.Error.Code, frame.Error.Message)
		}
		state.result = &Result{
			Status: frame.Status, Output: frame.Output, Error: errorText,
			SessionID: frame.SessionID, Usage: state.usage, ResumeRejected: frame.ResumeRejected,
		}
		if state.result.SessionID == "" {
			state.result.SessionID = state.sessionID
		}
		// The bridge maps a max-tokens turn to status=completed and keeps the
		// stop reason beside it. A turn cut at the output budget did not finish,
		// so report it the way the Grok and OpenCode adapters report the same
		// stop: failed, with output, session and usage kept (GH #12273).
		if frame.Status == "completed" && frame.StopReason == "max-tokens" {
			state.result.Status = "failed"
			state.result.Error = dshMaxTokensError
		}
	}
}

func discoverDshModels(ctx context.Context, runtimeCmd Command) ([]Model, error) {
	if runtimeCmd.Path == "" {
		runtimeCmd.Path = "dsh"
	}
	cmd := runtimeCmd.exec(ctx, "--profile", dshProfile, "--list-models")
	hideAgentWindow(cmd)
	cmd.WaitDelay = time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = io.Discard
	if err := startOwnedProcessTree(cmd, runtimeCmd.logger); err != nil {
		return nil, err
	}
	var models []Model
	scanner := newAgentStreamScanner(stdout)
	for scanner.Scan() {
		var frame dshFrame
		if json.Unmarshal(scanner.Bytes(), &frame) != nil || frame.Version != DshProtocolVersion || frame.Type != "models" {
			continue
		}
		for _, item := range frame.Models {
			model := Model{ID: item.ID, Label: item.Label, Provider: item.Provider, Default: item.Default}
			if item.Thinking != nil && len(item.Thinking.SupportedLevels) > 0 {
				model.Thinking = &ModelThinking{SupportedLevels: item.Thinking.SupportedLevels, DefaultLevel: item.Thinking.DefaultLevel}
			}
			models = append(models, model)
		}
	}
	scanErr := scanner.Err()
	exitErr := waitOwnedProcessTree(cmd)
	if scanErr != nil {
		return nil, scanErr
	}
	if exitErr != nil {
		return nil, exitErr
	}
	if len(models) == 0 {
		return nil, errors.New("dsh returned an empty model catalog")
	}
	return models, nil
}
