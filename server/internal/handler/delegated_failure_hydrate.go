package handler

import (
	"context"
	"net/http"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/attribution"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// hydrateTimelineDelegatedFailures attaches display-safe delegated-failure
// metadata to platform recovery signals and exhaustion comments so the UI can
// render cross-issue links, actor names, hover diagnostics, and retry controls
// without leaking private cross-project details (MUL-10854).
func (h *Handler) hydrateTimelineDelegatedFailures(
	ctx context.Context,
	issue db.Issue,
	hidden projectaccess.Hidden,
	entries []TimelineEntry,
) {
	canSee := hidden.CanSeeProject
	cache := make(map[string]*service.DelegatedFailureContext)

	for i := range entries {
		entry := &entries[i]
		if entry.Type != "comment" || entry.ActorType != "system" || entry.SourceTaskID == nil || *entry.SourceTaskID == "" || entry.CommentType == nil {
			continue
		}
		isRecovery := *entry.CommentType == "progress_update"
		isExhaustion := *entry.CommentType == "system"
		if !isRecovery && !isExhaustion {
			continue
		}
		failedTaskID := *entry.SourceTaskID
		cacheKey := failedTaskID
		if isExhaustion {
			cacheKey += ":exhausted"
		}
		if cached, ok := cache[cacheKey]; ok {
			entry.DelegatedFailure = cached
			continue
		}
		parsedID, err := util.ParseUUID(failedTaskID)
		if err != nil {
			cache[cacheKey] = nil
			continue
		}
		failed, err := h.Queries.GetAgentTask(ctx, parsedID)
		if err != nil {
			cache[cacheKey] = nil
			continue
		}
		coordinator := service.ResolveDelegatedFailureCoordinator(ctx, h.Queries, issue, failed)
		info := service.BuildDelegatedFailureContext(ctx, h.Queries, issue, failed, coordinator, canSee, false, isExhaustion)
		cache[cacheKey] = info
		entry.DelegatedFailure = info
	}
}

// hydrateTaskDelegatedFailures attaches display-safe delegated-failure metadata
// to recovery runs so coordinator reply headers can render the lightweight
// recovery chip ("Recovered <Agent/Issue> failure") across both same-issue and
// cross-issue delegations (MUL-10854).
func (h *Handler) hydrateTaskDelegatedFailures(
	ctx context.Context,
	r *http.Request,
	issue db.Issue,
	tasks []db.AgentTaskQueue,
	resp []AgentTaskResponse,
) {
	hasRecovery := false
	for _, t := range tasks {
		if t.TriggerEvidenceKind.Valid &&
			t.TriggerEvidenceKind.String == string(attribution.EvidenceDelegatedFailure) &&
			t.TriggerEvidenceRefID.Valid {
			hasRecovery = true
			break
		}
	}
	if !hasRecovery {
		return
	}

	hidden, err := h.hiddenProjects(r, uuidToString(issue.WorkspaceID))
	var canSee func(pgtype.UUID) bool
	if err == nil {
		canSee = hidden.CanSeeProject
	} else {
		// Fail closed on cross-project visibility if project access lookup fails.
		canSee = func(projectID pgtype.UUID) bool { return projectID == issue.ProjectID }
	}

	agents := make(map[string]*db.Agent)
	getAgent := func(id pgtype.UUID) *db.Agent {
		if !id.Valid {
			return nil
		}
		key := uuidToString(id)
		if cached, ok := agents[key]; ok {
			return cached
		}
		a, err := h.Queries.GetAgent(ctx, id)
		if err != nil {
			agents[key] = nil
			return nil
		}
		agents[key] = &a
		return &a
	}

	for i, t := range tasks {
		if !t.TriggerEvidenceKind.Valid ||
			t.TriggerEvidenceKind.String != string(attribution.EvidenceDelegatedFailure) ||
			!t.TriggerEvidenceRefID.Valid {
			continue
		}
		failed, err := h.Queries.GetAgentTask(ctx, t.TriggerEvidenceRefID)
		if err != nil {
			continue
		}
		coordinator := getAgent(t.AgentID)
		resp[i].DelegatedFailure = service.BuildDelegatedFailureContext(ctx, h.Queries, issue, failed, coordinator, canSee, false, false)
	}
}

// filterHiddenDelegatedFailureComments omits childless platform recovery
// outbox rows from comment list endpoints (such as `multica issue comment list`)
// unless the caller explicitly anchored `--thread` on that row or the row has
// legacy replies attached to it (MUL-10854).
func filterHiddenDelegatedFailureComments(
	comments []db.Comment,
	rootStats map[string]rootStat,
	args fetchCommentsArgs,
) []db.Comment {
	if len(comments) == 0 {
		return comments
	}
	hasRecovery := false
	for _, c := range comments {
		if service.IsDelegatedFailureRecoveryComment(c) {
			hasRecovery = true
			break
		}
	}
	if !hasRecovery {
		return comments
	}

	hasChild := make(map[string]bool)
	for _, c := range comments {
		if c.ParentID.Valid {
			hasChild[uuidToString(c.ParentID)] = true
		}
	}

	filtered := make([]db.Comment, 0, len(comments))
	for _, c := range comments {
		if !service.IsDelegatedFailureRecoveryComment(c) {
			filtered = append(filtered, c)
			continue
		}
		cid := uuidToString(c.ID)
		if args.ThreadAnchor != "" && cid == args.ThreadAnchor {
			filtered = append(filtered, c)
			continue
		}
		if hasChild[cid] {
			filtered = append(filtered, c)
			continue
		}
		if args.RootsOnly {
			if st, ok := rootStats[cid]; ok && st.ReplyCount > 0 {
				filtered = append(filtered, c)
				continue
			}
		}
	}
	return filtered
}
