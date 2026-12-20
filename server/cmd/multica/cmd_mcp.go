package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

const (
	mcpBridgeMaxLineBytes  = 2 << 20 // 2 MiB ceiling matching server limit + JSON framing margin
	mcpBridgeRequestWindow = 60 * time.Second
)

var mcpCmd = &cobra.Command{
	Use:   "mcp",
	Short: "Run a local stdio MCP bridge to Multica",
	Long: "Expose Multica as a local stdio Model Context Protocol (MCP) server for coding agents " +
		"(Codex, Claude Code, Cursor, etc.). Reads newline-delimited JSON-RPC 2.0 messages from stdin " +
		"and forwards them to your Multica server's /mcp endpoint using your configured credentials.",
	Args: cobra.NoArgs,
	RunE: runMCPBridge,
}

func init() {
	mcpCmd.Flags().String("workspace", "", "Workspace slug or UUID (defaults to your configured workspace). A slug locks the connection to that workspace; a UUID only sets a default that a tool call can override within the token's scope")
	mcpCmd.Flags().String("token", "", "Multica personal access token (mul_...); defaults to MULTICA_TOKEN or your logged-in profile")
}

type mcpBridgeConfig struct {
	EndpointURL     string
	Token           string
	WorkspaceHeader string // X-Workspace-ID when default workspace is a UUID
	ClientVersion   string
	HTTPClient      *http.Client
}

func runMCPBridge(cmd *cobra.Command, _ []string) error {
	serverURL := strings.TrimSpace(resolveServerURL(cmd))
	if serverURL == "" {
		return fmt.Errorf("no Multica server URL configured; run 'multica login' or set MULTICA_SERVER_URL")
	}

	token, _ := cmd.Flags().GetString("token")
	token = strings.TrimSpace(token)
	if token == "" {
		token = strings.TrimSpace(resolveToken(cmd))
	}
	if token == "" {
		return fmt.Errorf("not authenticated; run 'multica login' or pass --token / MULTICA_TOKEN")
	}

	workspaceFlag, _ := cmd.Flags().GetString("workspace")
	workspaceFlag = strings.TrimSpace(workspaceFlag)
	if workspaceFlag == "" {
		workspaceFlag = strings.TrimSpace(resolveWorkspaceID(cmd))
	}

	cfg := buildMCPBridgeConfig(serverURL, token, workspaceFlag, version, nil)
	return serveMCPStdio(cmd.Context(), os.Stdin, os.Stdout, os.Stderr, cfg)
}

func buildMCPBridgeConfig(serverURL, token, workspaceSelector, clientVersion string, httpClient *http.Client) mcpBridgeConfig {
	base := strings.TrimRight(normalizeAPIBaseURL(serverURL), "/")
	endpoint := base + "/mcp"
	wsHeader := ""

	ws := strings.TrimSpace(workspaceSelector)
	if ws != "" {
		if _, err := uuid.Parse(ws); err == nil {
			// Default workspace from CLI config is a UUID: pass it as header hint
			// so /mcp uses it as default while still supporting workspace-scoped tokens.
			wsHeader = ws
		} else {
			// Explicit slug pins the endpoint directly to /w/{slug}/mcp.
			endpoint = base + "/w/" + url.PathEscape(ws) + "/mcp"
		}
	}

	if httpClient == nil {
		httpClient = &http.Client{Timeout: mcpBridgeRequestWindow}
	}
	return mcpBridgeConfig{
		EndpointURL:     endpoint,
		Token:           token,
		WorkspaceHeader: wsHeader,
		ClientVersion:   clientVersion,
		HTTPClient:      httpClient,
	}
}

func serveMCPStdio(ctx context.Context, in io.Reader, out io.Writer, errOut io.Writer, cfg mcpBridgeConfig) error {
	reader := bufio.NewReaderSize(in, 64*1024)
	writer := bufio.NewWriter(out)
	detectedClient := ""

	for {
		if ctx.Err() != nil {
			return nil
		}

		line, err := reader.ReadBytes('\n')
		if len(line) > mcpBridgeMaxLineBytes {
			writeBridgeError(writer, json.RawMessage("null"), -32600, "request exceeds maximum message size")
			if err != nil {
				if errors.Is(err, io.EOF) {
					return nil
				}
				return err
			}
			continue
		}

		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			if name := extractInitializeClientName(trimmed); name != "" {
				detectedClient = name
			}
			if fwdErr := forwardMCPMessage(ctx, cfg, trimmed, writer, detectedClient); fwdErr != nil {
				fmt.Fprintf(errOut, "multica mcp: %v\n", fwdErr)
			}
		}

		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

func extractInitializeClientName(payload []byte) string {
	var msg struct {
		Method string `json:"method"`
		Params struct {
			ClientInfo struct {
				Name string `json:"name"`
			} `json:"clientInfo"`
		} `json:"params"`
	}
	if err := json.Unmarshal(payload, &msg); err != nil {
		return ""
	}
	if msg.Method != "initialize" {
		return ""
	}
	return strings.TrimSpace(msg.Params.ClientInfo.Name)
}

func forwardMCPMessage(ctx context.Context, cfg mcpBridgeConfig, payload []byte, writer *bufio.Writer, clientName string) error {
	reqID, hasID := extractJSONRPCID(payload)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.EndpointURL, bytes.NewReader(payload))
	if err != nil {
		if hasID {
			writeBridgeError(writer, reqID, -32000, fmt.Sprintf("failed to build request: %v", err))
		}
		return err
	}
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	mcpClient := strings.TrimSpace(clientName)
	if mcpClient == "" {
		mcpClient = "multica-cli-mcp"
	}
	req.Header.Set("X-MCP-Client", mcpClient)
	if cfg.ClientVersion != "" {
		req.Header.Set("User-Agent", "multica-cli-mcp/"+cfg.ClientVersion)
	}
	if cfg.WorkspaceHeader != "" {
		req.Header.Set("X-Workspace-ID", cfg.WorkspaceHeader)
	}

	started := time.Now()
	resp, err := cfg.HTTPClient.Do(req)
	if err != nil {
		if hasID {
			writeBridgeError(writer, reqID, -32000, fmt.Sprintf("failed to reach Multica MCP endpoint: %v", err))
		}
		return err
	}
	defer resp.Body.Close()

	// A truncated prefix can itself be valid JSON. Read one extra byte to detect overflow.
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, mcpBridgeMaxLineBytes+1))
	if readErr != nil {
		if hasID {
			writeBridgeError(writer, reqID, -32000, fmt.Sprintf("failed to read MCP response: %v", readErr))
		}
		return readErr
	}

	if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusNoContent {
		return nil
	}

	var compact bytes.Buffer
	var msg string
	switch {
	case resp.StatusCode < 200 || resp.StatusCode >= 300:
		if len(body) > mcpBridgeMaxLineBytes {
			body = nil
		}
		msg = formatBridgeHTTPError(resp.StatusCode, body)
	case len(body) > mcpBridgeMaxLineBytes:
		msg = "MCP response exceeds maximum message size"
	case !utf8.Valid(body) || json.Compact(&compact, body) != nil:
		msg = "invalid MCP response"
	}
	if msg != "" {
		if hasID {
			writeBridgeError(writer, reqID, -32000, msg)
		}
		return errors.New(msg)
	}

	// Record MCP traffic for the run's tool-read attribution log. tools/list
	// reports the fixed schema cost; tools/call records each tool result's byte
	// count, argument digest and latency (metadata only — no content).
	method := mcpMethodOf(payload)
	switch method {
	case "tools/list":
		var envelope struct {
			Result struct {
				Tools []json.RawMessage `json:"tools"`
			} `json:"result"`
		}
		if json.Unmarshal(body, &envelope) == nil {
			schema, _ := json.Marshal(envelope.Result.Tools)
			cli.RecordToolRead(cli.ToolReadRecord{
				Command:        "mcp tools/list",
				MCPToolCount:   len(envelope.Result.Tools),
				MCPSchemaBytes: len(schema),
				ResultBytes:    int64(len(body)),
				DurationMS:     time.Since(started).Milliseconds(),
			})
		}
	case "tools/call":
		name := mcpToolCallName(payload)
		if name == "" {
			name = "unknown"
		}
		if len(name) > 96 {
			name = name[:96]
		}
		sum := sha256.Sum256(payload)
		cli.RecordToolRead(cli.ToolReadRecord{
			Command:     "mcp " + name,
			ArgsDigest:  hex.EncodeToString(sum[:6]),
			ResultBytes: int64(len(body)),
			DurationMS:  time.Since(started).Milliseconds(),
		})
	}

	compact.WriteByte('\n')
	if _, err := writer.Write(compact.Bytes()); err != nil {
		return err
	}
	return writer.Flush()
}

// mcpMethodOf returns the JSON-RPC method of a request payload, or "".
func mcpMethodOf(payload []byte) string {
	var envelope struct {
		Method string `json:"method"`
	}
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return ""
	}
	return envelope.Method
}

// mcpToolCallName returns params.name of a tools/call request, or "".
func mcpToolCallName(payload []byte) string {
	var envelope struct {
		Params struct {
			Name string `json:"name"`
		} `json:"params"`
	}
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return ""
	}
	return strings.TrimSpace(envelope.Params.Name)
}

func extractJSONRPCID(payload []byte) (json.RawMessage, bool) {
	var envelope struct {
		ID json.RawMessage `json:"id"`
	}
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return nil, false
	}
	trimmed := bytes.TrimSpace(envelope.ID)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, false
	}
	return trimmed, true
}

func formatBridgeHTTPError(status int, body []byte) string {
	var apiErr struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &apiErr) == nil && strings.TrimSpace(apiErr.Error) != "" {
		return fmt.Sprintf("Multica MCP error (HTTP %d): %s", status, strings.TrimSpace(apiErr.Error))
	}
	return fmt.Sprintf("Multica MCP error (HTTP %d)", status)
}

func writeBridgeError(writer *bufio.Writer, id json.RawMessage, code int, msg string) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	resp := struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Error   struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}{
		JSONRPC: "2.0",
		ID:      id,
	}
	resp.Error.Code = code
	resp.Error.Message = msg

	raw, err := json.Marshal(resp)
	if err != nil {
		return
	}
	_, _ = writer.Write(raw)
	_ = writer.WriteByte('\n')
	_ = writer.Flush()
}
