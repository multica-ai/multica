package handler

import (
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type SearchChatResponse struct {
	ChatSessionResponse
	MatchedSnippet string `json:"matched_snippet"`
}

// A query keeps at most this many distinct terms, so a pasted paragraph does
// not fan out into an unbounded LIKE ALL scan over every message.
const maxChatSearchTerms = 6

// Search only the caller's sessions, best matching message per session.
// All terms must occur in the same message. Anchor the bounded window on
// the full phrase when present, otherwise on the first term. Only the kinds
// the transcript shows are searched: a new internal kind stays out until it
// is listed here. A message holding the whole phrase outranks a newer one
// that merely holds its terms, both inside a session and across sessions.
const chatSearchSQL = `
SELECT cs.id, cs.workspace_id, cs.agent_id, cs.creator_id, cs.project_id,
       cs.title, cs.status, cs.pinned_at, cs.created_at, cs.updated_at,
       substring(hit.content FROM greatest(1, coalesce(
           nullif(strpos(lower(hit.content), $5), 0),
           strpos(lower(hit.content), $6)
       ) - 200) FOR 600)
FROM chat_session cs
JOIN LATERAL (
    SELECT m.content, m.created_at, strpos(lower(m.content), $5) > 0 AS phrase_hit
    FROM chat_message m
    WHERE m.chat_session_id = cs.id
      AND m.message_kind IN ('message', 'onboarding_opening')
      AND lower(m.content) LIKE ALL ($4::text[])
    ORDER BY phrase_hit DESC, m.created_at DESC, m.id DESC
    LIMIT 1
) hit ON true
WHERE cs.creator_id = $1 AND cs.workspace_id = $2 AND cs.agent_id = ANY($3::uuid[])
  AND cs.is_project_main = FALSE AND NOT cs.is_project_channel
ORDER BY hit.phrase_hit DESC, hit.created_at DESC, cs.id DESC
LIMIT $7`

// chatSearchTerms keeps each term once, in order, up to maxChatSearchTerms.
func chatSearchTerms(phrase string) []string {
	terms := splitSearchTerms(phrase)
	seen := make(map[string]struct{}, maxChatSearchTerms)
	kept := terms[:0]
	for _, term := range terms {
		if _, dup := seen[term]; dup {
			continue
		}
		seen[term] = struct{}{}
		kept = append(kept, term)
		if len(kept) == maxChatSearchTerms {
			break
		}
	}
	return kept
}

func (h *Handler) SearchChatSessions(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	workspaceID := ctxWorkspaceID(ctx)
	if !h.requireChatOwnerAccess(w, r, userID, workspaceID) {
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeError(w, http.StatusBadRequest, "q parameter is required")
		return
	}
	limit := 20
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 {
		limit = min(v, 50)
	}

	member, ok := h.workspaceMember(w, r, workspaceID)
	if !ok {
		return
	}
	// The route layer refuses a guest and the session list answers it with
	// nothing: a direct call refuses too, so the chats a demoted member kept
	// on an agent it can still reach stay unsearchable.
	if projectaccess.IsGuestRole(member.Role) {
		middleware.RefuseGuest(w, r)
		return
	}
	// Even a verified task token searches with the owner's member permissions.
	allowed, ok := h.accessibleAgentIDs(ctx, workspaceID, "member", userID, member.Role)
	if !ok {
		if !writeQueryCancellation(w, r, ctx.Err()) {
			writeError(w, http.StatusInternalServerError, "failed to resolve agent access")
		}
		return
	}
	hits := []SearchChatResponse{}
	if len(allowed) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"chats": hits})
		return
	}
	agentIDs := make([]pgtype.UUID, 0, len(allowed))
	for id := range allowed {
		agentIDs = append(agentIDs, parseUUID(id))
	}
	phrase := strings.ToLower(q)
	terms := chatSearchTerms(phrase)
	patterns := make([]string, len(terms))
	for i, term := range terms {
		patterns[i] = "%" + escapeLike(term) + "%"
	}
	user, workspace := parseUUID(userID), parseUUID(workspaceID)
	args := []any{user, workspace, agentIDs, patterns, phrase, terms[0], limit}
	err := runSearchQuery(ctx, h.TxStarter, chatSearchSQL, args, func(rows pgx.Rows) error {
		for rows.Next() {
			var session db.ChatSession
			var window string
			if err := rows.Scan(&session.ID, &session.WorkspaceID, &session.AgentID, &session.CreatorID,
				&session.ProjectID, &session.Title, &session.Status, &session.PinnedAt, &session.CreatedAt,
				&session.UpdatedAt, &window); err != nil {
				return err
			}
			hits = append(hits, SearchChatResponse{
				ChatSessionResponse: chatSessionToResponse(session),
				MatchedSnippet:      extractSnippet(window, q),
			})
		}
		return rows.Err()
	})
	if err != nil {
		if writeQueryCancellation(w, r, err) {
			return
		}
		if isSearchStatementTimeout(err) {
			writeError(w, http.StatusServiceUnavailable, "search timed out; please refine your query or try again")
			return
		}
		slog.Warn("search chats failed", "workspace_id", workspaceID, "error", err)
		writeError(w, http.StatusInternalServerError, "failed to search chats")
		return
	}
	if !writeQueryCancellation(w, r, ctx.Err()) {
		writeJSON(w, http.StatusOK, map[string]any{"chats": hits})
	}
}
