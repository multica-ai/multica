package handler

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const maxIssueSummaryBatchSize = 100

// GetIssueSummariesRequest accepts issue UUIDs and/or workspace identifiers
// (e.g. "ENG-123") for lightweight batch summary lookup.
type GetIssueSummariesRequest struct {
	IDs         []string `json:"ids"`
	Identifiers []string `json:"identifiers"`
}

// IssueSummaryResponse carries only the lightweight fields needed by inline
// issue chips, autolinks, sidebar pins, inbox rows, chat context lists, and
// activity/trace rows.
type IssueSummaryResponse struct {
	ID             string  `json:"id"`
	WorkspaceID    string  `json:"workspace_id"`
	Number         int32   `json:"number"`
	Identifier     string  `json:"identifier"`
	Title          string  `json:"title"`
	Status         string  `json:"status"`
	StatusCategory string  `json:"status_category,omitempty"`
	StatusName     string  `json:"status_name"`
	Priority       string  `json:"priority"`
	AssigneeType   *string `json:"assignee_type"`
	AssigneeID     *string `json:"assignee_id"`
	ProjectID      *string `json:"project_id"`
	Revision       int64   `json:"revision"`
}

// GetIssueSummariesResponse wraps the visible issue summaries for the batch.
type GetIssueSummariesResponse struct {
	Summaries []IssueSummaryResponse `json:"summaries"`
}

// GetIssueSummaries resolves up to 100 issue UUIDs and/or identifiers in one
// lightweight SQL query scoped to the request workspace and caller visibility.
// Missing, cross-workspace, wrong-prefix, or inaccessible private/guest items
// are silently omitted so callers cannot distinguish absence from hidden rows.
func (h *Handler) GetIssueSummaries(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireUserID(w, r); !ok {
		return
	}

	workspaceID := h.resolveWorkspaceID(r)
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace_id")
	if !ok {
		return
	}

	var req GetIssueSummariesRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	seenRawIDs := make(map[string]struct{}, len(req.IDs))
	for _, raw := range req.IDs {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		seenRawIDs[strings.ToLower(s)] = struct{}{}
	}

	seenRawIdentifiers := make(map[string]struct{}, len(req.Identifiers))
	for _, raw := range req.Identifiers {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		seenRawIdentifiers[strings.ToUpper(s)] = struct{}{}
	}

	if len(seenRawIDs)+len(seenRawIdentifiers) > maxIssueSummaryBatchSize {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("at most %d ids and identifiers may be requested at once", maxIssueSummaryBatchSize))
		return
	}

	idList := make([]pgtype.UUID, 0, len(seenRawIDs))
	requestedIDs := make(map[[16]byte]struct{}, len(seenRawIDs))
	for rawID := range seenRawIDs {
		parsed, err := util.ParseUUID(rawID)
		if err != nil {
			continue
		}
		if _, dup := requestedIDs[parsed.Bytes]; dup {
			continue
		}
		requestedIDs[parsed.Bytes] = struct{}{}
		idList = append(idList, parsed)
	}

	numbers := make([]int32, 0, len(seenRawIdentifiers))
	prefixesByNumber := make(map[int32][]string, len(seenRawIdentifiers))
	for rawIdentifier := range seenRawIdentifiers {
		parts := splitIdentifier(rawIdentifier)
		if parts == nil {
			continue
		}
		if _, exists := prefixesByNumber[parts.number]; !exists {
			numbers = append(numbers, parts.number)
		}
		prefixesByNumber[parts.number] = append(prefixesByNumber[parts.number], parts.prefix)
	}

	if len(idList) == 0 && len(numbers) == 0 {
		writeJSON(w, http.StatusOK, GetIssueSummariesResponse{
			Summaries: []IssueSummaryResponse{},
		})
		return
	}

	hidden, ok := h.requestHiddenProjects(w, r, workspaceID)
	if !ok {
		return
	}

	rows, err := h.Queries.ListIssueSummariesByIDsOrNumbers(r.Context(), db.ListIssueSummariesByIDsOrNumbersParams{
		HiddenProjectIds: hidden.Param(),
		WorkspaceID:      wsUUID,
		Ids:              idList,
		Numbers:          numbers,
	})
	if writeQueryCancellation(w, r, err) {
		return
	}
	if err != nil {
		slog.Warn("list issue summaries failed", append(logger.RequestAttrs(r), "workspace_id", workspaceID, "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to load issue summaries")
		return
	}

	summaries := make([]IssueSummaryResponse, 0, len(rows))
	for _, row := range rows {
		prefix := issuePrefixForWorkspace(db.Workspace{
			IssuePrefix: row.IssuePrefix,
			Name:        row.WorkspaceName,
		})
		_, matchedByID := requestedIDs[row.ID.Bytes]
		if !matchedByID && !matchesRequestedPrefix(prefixesByNumber[row.Number], prefix) {
			continue
		}

		statusName := ""
		if !issuestatus.IsBuiltIn(row.Status) {
			statusName = row.StatusRawName
		}

		summaries = append(summaries, IssueSummaryResponse{
			ID:             uuidToString(row.ID),
			WorkspaceID:    uuidToString(row.WorkspaceID),
			Number:         row.Number,
			Identifier:     prefix + "-" + strconv.Itoa(int(row.Number)),
			Title:          row.Title,
			Status:         row.Status,
			StatusCategory: issuestatus.WireCategory(row.Status, row.StatusRawCategory),
			StatusName:     statusName,
			Priority:       row.Priority,
			AssigneeType:   textToPtr(row.AssigneeType),
			AssigneeID:     uuidToPtr(row.AssigneeID),
			ProjectID:      uuidToPtr(row.ProjectID),
			Revision:       row.Revision,
		})
	}

	if writeQueryCancellation(w, r, r.Context().Err()) {
		return
	}
	writeJSON(w, http.StatusOK, GetIssueSummariesResponse{
		Summaries: summaries,
	})
}

func matchesRequestedPrefix(requestedPrefixes []string, workspacePrefix string) bool {
	if workspacePrefix == "" {
		return false
	}
	for _, reqPrefix := range requestedPrefixes {
		if strings.EqualFold(reqPrefix, workspacePrefix) {
			return true
		}
	}
	return false
}
