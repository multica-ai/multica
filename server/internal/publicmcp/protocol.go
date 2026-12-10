package publicmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	maxRequestBodyBytes = 1 << 20 // 1 MiB
	maxToolResultBytes  = 60_000  // ~15k tokens cap to protect external agent context windows
	defaultMCPVersion   = "2025-03-26"
	serverName          = "multica"
	serverVersion       = "1.0.0"
)

const serverInstructions = "Multica is the team workspace for human and AI agent work (issues, projects, docs, agents, squads). " +
	"Use search or get_project_context to load team context before acting. " +
	"Issue identifiers like MUL-123 are accepted wherever an issue ID is expected. " +
	"Use edit_doc with find-and-replace edits (or base_revision) so you do not overwrite teammate edits. " +
	"Use add_comment with idempotency_key when retrying writes."

// Config configures the public Multica MCP gateway.
type Config struct {
	// Backend serves ONLY the curated internal allowlist of Multica domain
	// routes (issues, docs, projects, agents, squads, workspaces). It is called
	// in-process with X-Actor-Source: mcp already stamped on every request.
	Backend http.Handler
	// AppURL is the user-facing web app origin (e.g. https://multica.ai) used
	// to attach clickable deep links to returned entities. Optional.
	AppURL string
	// Queries serves read queries for GET /api/mcp/audit-logs. Optional.
	Queries *db.Queries
	// Audit records sanitized external MCP tool calls and resource reads.
	// Optional; nil disables audit persistence.
	Audit AuditRecorder
}

// Service implements Multica's public Streamable HTTP MCP endpoint.
type Service struct {
	backend http.Handler
	appURL  string
	queries *db.Queries
	audit   AuditRecorder
}

// New constructs a public MCP Service.
func New(cfg Config) *Service {
	return &Service{
		backend: cfg.Backend,
		appURL:  strings.TrimRight(strings.TrimSpace(cfg.AppURL), "/"),
		queries: cfg.Queries,
		audit:   cfg.Audit,
	}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type callContext struct {
	pat             middleware.PATAuth
	urlWorkspace    string // from /w/{slug}/mcp when mounted on workspace-scoped URL
	headerWorkspace string // optional X-Workspace-Slug / X-Workspace-ID hint (e.g. from `multica mcp`)
	clientName      string // optional MCP-Client-Name or User-Agent for audit logs
}

// ServeHTTP handles Streamable HTTP MCP requests (JSON responses).
// Mounted at POST /mcp, POST /w/{slug}/mcp, POST /api/mcp, and POST /api/w/{slug}/mcp.
func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	pat, ok := middleware.PersonalAccessTokenFromContext(r.Context())
	if !ok || pat.UserID == "" {
		http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBodyBytes+1))
	if err != nil {
		http.Error(w, `{"error":"failed to read request body"}`, http.StatusBadRequest)
		return
	}
	if len(body) > maxRequestBodyBytes {
		http.Error(w, `{"error":"request too large"}`, http.StatusRequestEntityTooLarge)
		return
	}

	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		writeRPCJSON(w, rpcResponse{
			JSONRPC: "2.0",
			ID:      json.RawMessage("null"),
			Error:   &rpcError{Code: -32700, Message: "parse error"},
		})
		return
	}

	var reqs []rpcRequest
	batch := strings.HasPrefix(trimmed, "[")
	if batch {
		err = json.Unmarshal(body, &reqs)
		if err == nil && len(reqs) == 0 {
			writeRPCJSON(w, rpcResponse{
				JSONRPC: "2.0",
				ID:      json.RawMessage("null"),
				Error:   &rpcError{Code: -32600, Message: "empty batch"},
			})
			return
		}
	} else {
		var one rpcRequest
		err = json.Unmarshal(body, &one)
		reqs = []rpcRequest{one}
	}
	if err != nil {
		writeRPCJSON(w, rpcResponse{
			JSONRPC: "2.0",
			ID:      json.RawMessage("null"),
			Error:   &rpcError{Code: -32700, Message: "parse error"},
		})
		return
	}

	headerWS := strings.TrimSpace(r.Header.Get("X-Workspace-Slug"))
	if headerWS == "" {
		headerWS = strings.TrimSpace(r.Header.Get("X-Workspace-ID"))
	}
	clientName := strings.TrimSpace(pat.ClientName)
	if clientName == "" {
		clientName = strings.TrimSpace(r.Header.Get("X-MCP-Client"))
	}
	if clientName == "" {
		clientName = strings.TrimSpace(r.UserAgent())
	}

	cc := &callContext{
		pat:             pat,
		urlWorkspace:    strings.TrimSpace(chi.URLParam(r, "slug")),
		headerWorkspace: headerWS,
		clientName:      clientName,
	}

	var out []rpcResponse
	for _, req := range reqs {
		resp, notify := s.dispatch(r.Context(), cc, req)
		if !notify {
			out = append(out, resp)
		}
	}
	if len(out) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if batch {
		writeRPCJSON(w, out)
		return
	}
	writeRPCJSON(w, out[0])
}

func writeRPCJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Service) dispatch(ctx context.Context, cc *callContext, req rpcRequest) (rpcResponse, bool) {
	resp := rpcResponse{JSONRPC: "2.0", ID: req.ID}
	notification := len(req.ID) == 0 || string(req.ID) == "null"

	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
			ClientInfo      struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			} `json:"clientInfo"`
		}
		_ = json.Unmarshal(req.Params, &p)
		version := negotiateProtocolVersion(p.ProtocolVersion)
		slog.InfoContext(ctx, "publicmcp: initialize",
			"user_id", cc.pat.UserID,
			"token_prefix", cc.pat.TokenPrefix,
			"client_name", p.ClientInfo.Name,
			"client_version", p.ClientInfo.Version,
			"protocol_version", version,
			"url_workspace", cc.urlWorkspace,
		)
		resp.Result = map[string]any{
			"protocolVersion": version,
			"capabilities": map[string]any{
				"tools": map[string]any{},
				"resources": map[string]any{
					"subscribe":   false,
					"listChanged": false,
				},
			},
			"serverInfo": map[string]any{
				"name":    serverName,
				"version": serverVersion,
			},
			"instructions": serverInstructions,
		}

	case "ping":
		resp.Result = map[string]any{}

	case "tools/list":
		resp.Result = map[string]any{
			"tools": toolsForScopes(cc.pat.Scopes),
		}

	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil || strings.TrimSpace(p.Name) == "" {
			resp.Error = &rpcError{Code: -32602, Message: "invalid params: tool name is required"}
			break
		}
		if p.Arguments == nil {
			p.Arguments = map[string]any{}
		}
		resp.Result = s.executeTool(ctx, cc, p.Name, p.Arguments)

	case "resources/templates/list":
		resp.Result = map[string]any{
			"resourceTemplates": resourceTemplates(),
		}

	case "resources/list":
		res, rpcErr := s.handleListResources(ctx, cc)
		if rpcErr != nil {
			resp.Error = rpcErr
		} else {
			resp.Result = res
		}

	case "resources/read":
		var p struct {
			URI string `json:"uri"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil || strings.TrimSpace(p.URI) == "" {
			resp.Error = &rpcError{Code: -32602, Message: "invalid params: uri is required"}
			break
		}
		res, rpcErr := s.handleReadResource(ctx, cc, p.URI)
		if rpcErr != nil {
			resp.Error = rpcErr
		} else {
			resp.Result = res
		}

	default:
		if strings.HasPrefix(req.Method, "notifications/") {
			return resp, true
		}
		resp.Error = &rpcError{Code: -32601, Message: fmt.Sprintf("method not found: %s", req.Method)}
	}

	return resp, notification
}

func negotiateProtocolVersion(requested string) string {
	switch strings.TrimSpace(requested) {
	case "2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25":
		return strings.TrimSpace(requested)
	default:
		return defaultMCPVersion
	}
}

func (s *Service) executeTool(ctx context.Context, cc *callContext, name string, args map[string]any) map[string]any {
	start := time.Now()
	spec, ok := lookupTool(name)
	if !ok {
		slog.WarnContext(ctx, "publicmcp: unknown tool",
			"user_id", cc.pat.UserID,
			"token_prefix", cc.pat.TokenPrefix,
			"tool", name,
		)
		msg := fmt.Sprintf("unknown tool: %s", name)
		s.recordAudit(ctx, cc, s.bestEffortAuditWorkspaceID(ctx, cc, stringArg(args, "workspace")),
			"tools/call", name, AuditStatusError, "unknown_tool", msg, time.Since(start))
		return toolError(msg)
	}

	if spec.write && !auth.PATAllowsMCPWrite(cc.pat.Scopes) {
		slog.WarnContext(ctx, "publicmcp: write tool denied by scope",
			"user_id", cc.pat.UserID,
			"token_prefix", cc.pat.TokenPrefix,
			"tool", name,
			"scopes", cc.pat.Scopes,
		)
		msg := fmt.Sprintf("tool %q requires mcp:write scope; this token is read-only", name)
		s.recordAudit(ctx, cc, s.bestEffortAuditWorkspaceID(ctx, cc, stringArg(args, "workspace")),
			"tools/call", name, AuditStatusScopeDenied, "scope_denied", msg, time.Since(start))
		return toolError(msg)
	}

	payload, ws, err := s.runTool(ctx, cc, name, args)
	duration := time.Since(start)
	durationMS := duration.Milliseconds()
	auditWorkspaceID := ws.ID
	if auditWorkspaceID == "" {
		auditWorkspaceID = s.bestEffortAuditWorkspaceID(ctx, cc, stringArg(args, "workspace"))
	}
	if err != nil {
		slog.InfoContext(ctx, "publicmcp: tool call failed",
			"user_id", cc.pat.UserID,
			"token_prefix", cc.pat.TokenPrefix,
			"workspace", ws.Slug,
			"tool", name,
			"client", cc.clientName,
			"duration_ms", durationMS,
			"error", err.Error(),
		)
		s.recordAudit(ctx, cc, auditWorkspaceID,
			"tools/call", name, AuditStatusError, classifyAuditError(err.Error()), err.Error(), duration)
		return toolError(err.Error())
	}

	slog.InfoContext(ctx, "publicmcp: tool call ok",
		"user_id", cc.pat.UserID,
		"token_prefix", cc.pat.TokenPrefix,
		"workspace", ws.Slug,
		"tool", name,
		"client", cc.clientName,
		"duration_ms", durationMS,
	)
	s.recordAudit(ctx, cc, auditWorkspaceID, "tools/call", name, AuditStatusOK, "", "", duration)
	return toolJSONResult(payload)
}

func (s *Service) bestEffortAuditWorkspaceID(ctx context.Context, cc *callContext, argWorkspace string) string {
	if s.audit == nil {
		return ""
	}
	if cc.pat.WorkspaceID != "" {
		return cc.pat.WorkspaceID
	}
	// Never invoke s.backend for denied/failed calls; resolve slug directly
	// through queries and verify workspace membership so an unbound PAT cannot
	// inject audit entries into another tenant's workspace.
	if s.queries == nil {
		return ""
	}
	userUUID, err := util.ParseUUID(cc.pat.UserID)
	if err != nil {
		return ""
	}
	for _, candidate := range []string{cc.urlWorkspace, argWorkspace, cc.headerWorkspace} {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" {
			continue
		}
		wsUUID, err := util.ParseUUID(candidate)
		if err != nil {
			ws, lookupErr := s.queries.GetWorkspaceBySlug(ctx, candidate)
			if lookupErr != nil {
				continue
			}
			wsUUID = ws.ID
		}
		member, memberErr := s.queries.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{
			UserID:      userUUID,
			WorkspaceID: wsUUID,
		})
		if memberErr != nil || member.Role == "guest" {
			return ""
		}
		return util.UUIDToString(wsUUID)
	}
	return ""
}

func (s *Service) recordAudit(
	_ context.Context,
	cc *callContext,
	workspaceID string,
	method string,
	target string,
	status string,
	errorCode string,
	errorMessage string,
	duration time.Duration,
) {
	if s.audit == nil || workspaceID == "" {
		return
	}
	authType := cc.pat.AuthType
	if authType == "" {
		authType = "pat"
	}
	credID := cc.pat.TokenID
	if authType == "oauth" {
		credID = cc.pat.GrantID
	}
	ms := duration.Milliseconds()
	if ms < 0 {
		ms = 0
	}
	s.audit.Record(AuditEvent{
		WorkspaceID:  workspaceID,
		UserID:       cc.pat.UserID,
		AuthType:     authType,
		CredentialID: credID,
		ClientName:   cc.clientName,
		Method:       method,
		Target:       target,
		Status:       status,
		ErrorCode:    errorCode,
		ErrorMessage: errorMessage,
		DurationMS:   int32(ms),
		CreatedAt:    time.Now().UTC(),
	})
}

func toolError(msg string) map[string]any {
	return map[string]any{
		"isError": true,
		"content": []map[string]any{
			{"type": "text", "text": msg},
		},
	}
}

func toolJSONResult(v any) map[string]any {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return toolError(fmt.Sprintf("failed to encode tool result: %v", err))
	}
	text := strings.TrimSpace(buf.String())
	if len(text) > maxToolResultBytes {
		text = truncateUTF8(text, maxToolResultBytes-120) + "\n... [truncated to fit context budget; use narrower filters or pagination]"
	}
	return map[string]any{
		"content": []map[string]any{
			{"type": "text", "text": text},
		},
	}
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && (s[cut]&0xc0) == 0x80 {
		cut--
	}
	return s[:cut]
}
