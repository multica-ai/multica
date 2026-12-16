package publicmcp

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

const (
	maxClientLabelRunes  = 60
	maxSummaryRunes      = 160
	maxErrorMessageRunes = 400
	callLogWriteTimeout  = 3 * time.Second
)

var sensitiveTokenPattern = regexp.MustCompile(`(?i)\b(?:bearer\s+[^\s"']+|(?:moa|mor|mul|mat|mocd|mocs)_[A-Za-z0-9._-]+)`)

func redactSensitiveText(s string) string {
	if s == "" {
		return ""
	}
	return sensitiveTokenPattern.ReplaceAllString(s, "[redacted]")
}

type callLogMeta struct {
	TargetType      string
	TargetID        string
	IssueID         string
	IssueIdentifier string
	Summary         string
	IdempotencyKey  string
}

// resolveMCPClientLabel returns a concise, human-readable external client name
// (e.g. "Claude Code", "Codex", "Cursor") for comment attribution badges and
// audit logs. Returns "" when no meaningful client identity is available.
func resolveMCPClientLabel(cc *callContext) string {
	if cc == nil {
		return ""
	}
	if name := sanitizeLabel(cc.pat.ClientName); name != "" {
		return name
	}
	if name := extractClientFromTokenName(cc.pat.TokenName); name != "" {
		return name
	}
	return normalizeClientHeader(cc.clientName)
}

func resolveLogTokenName(cc *callContext) string {
	if cc == nil {
		return ""
	}
	if name := sanitizeLabel(cc.pat.TokenName); name != "" {
		return name
	}
	if name := sanitizeLabel(cc.pat.ClientName); name != "" {
		return name
	}
	return normalizeClientHeader(cc.clientName)
}

// extractClientFromTokenName extracts the client prefix from PATs created in
// Settings → Multica MCP (formatted as "<Client> · <Workspace>").
func extractClientFromTokenName(tokenName string) string {
	trimmed := sanitizeLabel(tokenName)
	if trimmed == "" {
		return ""
	}
	if idx := strings.Index(trimmed, " · "); idx > 0 {
		prefix := strings.TrimSpace(trimmed[:idx])
		if prefix != "" {
			return prefix
		}
	}
	return trimmed
}

func normalizeClientHeader(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// Drop trailing version or product list (e.g. "claude-code/1.2.3 ...").
	if idx := strings.IndexAny(s, " \t"); idx > 0 {
		s = s[:idx]
	}
	if idx := strings.IndexByte(s, '/'); idx > 0 {
		s = s[:idx]
	}
	lower := strings.ToLower(strings.TrimSpace(s))
	switch lower {
	case "", "mozilla", "curl", "wget", "go-http-client", "python-httpx", "python-requests", "node", "undici", "axios", "fetch", "postmanruntime", "insomnia":
		return ""
	case "claude-code", "claude_code", "claudecode":
		return "Claude Code"
	case "claude-desktop", "claude_desktop":
		return "Claude Desktop"
	case "claude.ai", "claude-ai":
		return "Claude.ai"
	case "codex", "openai-codex", "codex-cli":
		return "Codex"
	case "cursor", "cursor-ide", "cursor-agent":
		return "Cursor"
	case "multica-cli-mcp":
		return "Multica CLI"
	default:
		return sanitizeLabel(s)
	}
}

func sanitizeLabel(s string) string {
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	return truncateRunes(cleaned, maxClientLabelRunes)
}

func summarizeText(s string, maxRunes int) string {
	cleaned := strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' || unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	return truncateRunes(cleaned, maxRunes)
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	count := 0
	for byteIdx := range s {
		if count == maxRunes {
			return strings.TrimSpace(s[:byteIdx]) + "…"
		}
		count++
	}
	return s
}

func isUUIDString(s string) bool {
	_, err := uuid.Parse(strings.TrimSpace(s))
	return err == nil
}

func parseOptionalUUID(s string) pgtype.UUID {
	u, err := uuid.Parse(strings.TrimSpace(s))
	if err != nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: u, Valid: true}
}

func extractCallMetadata(toolName string, args map[string]any, payload any) callLogMeta {
	meta := callLogMeta{
		IdempotencyKey: sanitizeLabel(stringArg(args, "idempotency_key")),
	}
	resMap, _ := payload.(map[string]any)

	switch toolName {
	case toolAddComment:
		meta.TargetType = "comment"
		meta.Summary = summarizeText(stringArg(args, "content"), maxSummaryRunes)
		issueRef := strings.TrimSpace(stringArg(args, "issue"))
		if issueRef != "" {
			if isUUIDString(issueRef) {
				meta.IssueID = issueRef
			} else {
				meta.IssueIdentifier = strings.ToUpper(issueRef)
			}
		}
		if resMap != nil {
			if c, ok := resMap["comment"].(map[string]any); ok {
				if id := stringVal(c["id"]); id != "" {
					meta.TargetID = id
				}
				if iid := stringVal(c["issue_id"]); iid != "" {
					meta.IssueID = iid
				}
			}
		}

	case toolCreateLabel:
		meta.TargetType = "label"
		if label, ok := resMap["label"].(map[string]any); ok {
			meta.TargetID = stringVal(label["id"])
		}

	case toolCreateIssue, toolUpdateIssue, toolGetIssue, toolAttachLabel, toolDetachLabel:
		meta.TargetType = "issue"
		issueRef := strings.TrimSpace(stringArg(args, "issue"))
		if issueRef != "" {
			if isUUIDString(issueRef) {
				meta.IssueID = issueRef
				meta.TargetID = issueRef
			} else {
				meta.IssueIdentifier = strings.ToUpper(issueRef)
			}
		}
		if title := stringArg(args, "title"); title != "" {
			meta.Summary = summarizeText(title, maxSummaryRunes)
		}
		if resMap != nil {
			if iss, ok := resMap["issue"].(map[string]any); ok {
				if id := stringVal(iss["id"]); id != "" {
					meta.TargetID = id
					meta.IssueID = id
				}
				if ident := stringVal(iss["identifier"]); ident != "" {
					meta.IssueIdentifier = ident
				}
				if title := stringVal(iss["title"]); title != "" {
					meta.Summary = summarizeText(title, maxSummaryRunes)
				}
			}
		}

	case toolCreateDoc, toolEditDoc, toolGetDoc:
		meta.TargetType = "doc"
		if docID := strings.TrimSpace(stringArg(args, "doc_id")); docID != "" {
			meta.TargetID = docID
		}
		if title := stringArg(args, "title"); title != "" {
			meta.Summary = summarizeText(title, maxSummaryRunes)
		}
		if resMap != nil {
			if doc, ok := resMap["doc"].(map[string]any); ok {
				if id := stringVal(doc["id"]); id != "" {
					meta.TargetID = id
				}
				if title := stringVal(doc["title"]); title != "" {
					meta.Summary = summarizeText(title, maxSummaryRunes)
				}
			}
		}

	case toolGetProjectContext:
		meta.TargetType = "project"
		meta.Summary = summarizeText(stringArg(args, "project"), maxSummaryRunes)
		if resMap != nil {
			if proj, ok := resMap["project"].(map[string]any); ok {
				if id := stringVal(proj["id"]); id != "" {
					meta.TargetID = id
				}
				if title := stringVal(proj["title"]); title != "" {
					meta.Summary = summarizeText(title, maxSummaryRunes)
				}
			}
		}

	case toolSearch:
		meta.Summary = summarizeText(stringArg(args, "query"), maxSummaryRunes)

	case toolListIssues:
		var parts []string
		if st := strings.TrimSpace(stringArg(args, "status")); st != "" {
			parts = append(parts, "status="+st)
		}
		if pr := strings.TrimSpace(stringArg(args, "priority")); pr != "" {
			parts = append(parts, "priority="+pr)
		}
		if resMap != nil {
			if items, ok := resMap["issues"].([]map[string]any); ok {
				parts = append(parts, fmt.Sprintf("%d issues", len(items)))
			}
		}
		meta.Summary = summarizeText(strings.Join(parts, " · "), maxSummaryRunes)

	case toolListDocs:
		if sc := strings.TrimSpace(stringArg(args, "scope")); sc != "" {
			meta.Summary = "scope=" + sc
		}

	case toolListMembers:
		if resMap != nil {
			if items, ok := resMap["members"].([]map[string]any); ok {
				total := intVal(resMap["total"])
				if total > len(items) {
					meta.Summary = fmt.Sprintf("%d of %d members", len(items), total)
				} else if len(items) == 1 {
					meta.Summary = "1 member"
				} else {
					meta.Summary = fmt.Sprintf("%d members", len(items))
				}
			}
		}
	}

	return meta
}

func (s *Service) resolveDeniedWorkspace(ctx context.Context, cc *callContext, argWorkspace string) workspaceSummary {
	if cc == nil {
		return workspaceSummary{}
	}
	if cc.pat.WorkspaceID != "" {
		return workspaceSummary{ID: cc.pat.WorkspaceID, Slug: cc.urlWorkspace}
	}
	if s.queries == nil {
		return workspaceSummary{}
	}
	userUUID := parseOptionalUUID(cc.pat.UserID)
	if !userUUID.Valid {
		return workspaceSummary{}
	}
	for _, selector := range []string{cc.urlWorkspace, argWorkspace, cc.headerWorkspace} {
		selector = strings.TrimSpace(selector)
		if selector == "" {
			continue
		}
		var (
			wsUUID pgtype.UUID
			wsSlug string
			wsName string
		)
		if isUUIDString(selector) {
			wsUUID = parseOptionalUUID(selector)
		} else {
			lookupCtx, cancel := context.WithTimeout(ctx, callLogWriteTimeout)
			ws, err := s.queries.GetWorkspaceBySlug(lookupCtx, selector)
			cancel()
			if err != nil || !ws.ID.Valid {
				continue
			}
			wsUUID = ws.ID
			wsSlug = ws.Slug
			wsName = ws.Name
		}
		// Verify membership so an unbound PAT cannot inject log entries into
		// another tenant's workspace.
		memberCtx, cancel := context.WithTimeout(ctx, callLogWriteTimeout)
		member, err := s.queries.GetMemberByUserAndWorkspace(memberCtx, db.GetMemberByUserAndWorkspaceParams{
			UserID:      userUUID,
			WorkspaceID: wsUUID,
		})
		cancel()
		if err != nil || member.Role == "guest" {
			return workspaceSummary{}
		}
		return workspaceSummary{
			ID:   uuid.UUID(wsUUID.Bytes).String(),
			Slug: wsSlug,
			Name: wsName,
		}
	}
	return workspaceSummary{}
}

func (s *Service) recordToolCall(
	ctx context.Context,
	cc *callContext,
	ws workspaceSummary,
	toolName string,
	actionKind string,
	status string,
	errMsg string,
	durationMS int64,
	meta callLogMeta,
) {
	if cc == nil {
		return
	}
	wsID := ws.ID
	if wsID == "" && cc.pat.WorkspaceID != "" {
		wsID = cc.pat.WorkspaceID
	}
	authType := cc.pat.AuthType
	if authType == "" {
		authType = "pat"
	}

	params := db.InsertMCPCallLogParams{
		ID:              dbid.NewV7(),
		WorkspaceID:     parseOptionalUUID(wsID),
		UserID:          parseOptionalUUID(cc.pat.UserID),
		AuthType:        authType,
		TokenID:         parseOptionalUUID(cc.pat.TokenID),
		GrantID:         parseOptionalUUID(cc.pat.GrantID),
		TokenName:       resolveLogTokenName(cc),
		TokenPrefix:     cc.pat.TokenPrefix,
		ClientName:      resolveMCPClientLabel(cc),
		ToolName:        toolName,
		ActionKind:      actionKind,
		Status:          status,
		ErrorMessage:    summarizeText(redactSensitiveText(errMsg), maxErrorMessageRunes),
		DurationMs:      int32(durationMS),
		TargetType:      meta.TargetType,
		TargetID:        meta.TargetID,
		IssueID:         parseOptionalUUID(meta.IssueID),
		IssueIdentifier: meta.IssueIdentifier,
		Summary:         meta.Summary,
		IdempotencyKey:  meta.IdempotencyKey,
	}

	if s.onCallLogged != nil {
		s.onCallLogged(params)
	}
	if s.queries == nil || !params.UserID.Valid {
		return
	}

	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), callLogWriteTimeout)
	defer cancel()
	if _, err := s.queries.InsertMCPCallLog(writeCtx, params); err != nil {
		slog.WarnContext(ctx, "publicmcp: failed to persist mcp_call_log",
			"user_id", cc.pat.UserID,
			"workspace_id", wsID,
			"tool", toolName,
			"error", err,
		)
	}
}
