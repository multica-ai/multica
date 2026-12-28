package handler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/dbreader"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/fieldlimit"
	obsmetrics "github.com/multica-ai/multica/server/internal/metrics"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/featureflag"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func (h *Handler) hydrateTaskSupplementMetadata(ctx context.Context, r *http.Request, workspaceID pgtype.UUID, tasks []db.AgentTaskQueue, resp []AgentTaskResponse) {
	if len(tasks) == 0 || len(tasks) != len(resp) {
		return
	}
	taskIDs := make([]pgtype.UUID, 0, len(tasks))
	var runningIDs []pgtype.UUID
	for i := range tasks {
		if tasks[i].IssueID.Valid || tasks[i].ChatSessionID.Valid {
			taskIDs = append(taskIDs, tasks[i].ID)
			if tasks[i].Status == "running" {
				runningIDs = append(runningIDs, tasks[i].ID)
			}
		}
	}
	if len(taskIDs) == 0 {
		return
	}
	// Run-history refetches carry these lookups, so they read the replica when
	// one is configured. A lagging replica can omit a just-started run's
	// capability or its newest steering comments; can_supplement is then false
	// until the next refetch. Steering writes re-check the run and its capability
	// on primary, so a stale true cannot add a message to a run that cannot take
	// it.
	commentRows, err := dbreader.Read(ctx, h.ReadSelector, dbreader.BusinessTaskSupplementMetadata, dbreader.EventualConsistency,
		func(ctx context.Context, q *db.Queries) ([]db.ListTaskSupplementCommentIDsRow, error) {
			return q.ListTaskSupplementCommentIDs(ctx, db.ListTaskSupplementCommentIDsParams{
				WorkspaceID: workspaceID,
				TaskIds:     taskIDs,
			})
		})
	if err != nil {
		return // metadata is optional and must fail closed
	}
	commentIDs := make(map[pgtype.UUID][]pgtype.UUID, len(commentRows))
	for _, row := range commentRows {
		commentIDs[row.TaskID] = row.CommentIds
	}
	for i, task := range tasks {
		resp[i].SupplementCommentIDs = uuidsToStrings(commentIDs[task.ID])
	}

	// A finished run cannot take a message, so its capability is not looked up.
	if len(runningIDs) == 0 {
		return
	}
	capabilityRows, err := dbreader.Read(ctx, h.ReadSelector, dbreader.BusinessTaskSupplementMetadata, dbreader.EventualConsistency,
		func(ctx context.Context, q *db.Queries) ([]db.ListTaskSupplementCapabilitiesRow, error) {
			return q.ListTaskSupplementCapabilities(ctx, db.ListTaskSupplementCapabilitiesParams{
				WorkspaceID:    workspaceID,
				RunningTaskIds: runningIDs,
			})
		})
	if err != nil {
		return
	}
	capabilities := make(map[pgtype.UUID]string, len(capabilityRows))
	for _, row := range capabilityRows {
		capabilities[row.TaskID] = row.Capability
	}

	userID := requestUserID(r)
	// can_supplement answers for the caller: an agent is judged as its
	// steering comment would be, never as the member it runs for.
	actorType, actorID := h.resolveActor(r, userID, uuidToString(workspaceID))
	originatorUserID := ""
	if actorType == "agent" {
		originatorUserID = h.invokeOriginatorFromRequest(r, actorType, actorID)
	}
	permission := make(map[string]bool)
	for i, task := range tasks {
		capability, ok := capabilities[task.ID]
		if !ok {
			continue
		}
		resp[i].SupplementCapability = capability
		if capability != protocol.DaemonCapabilityTaskSupplementV1 || userID == "" {
			continue
		}
		agentID := uuidToString(task.AgentID)
		allowed, checked := permission[agentID]
		if !checked {
			agent, loadErr := h.Queries.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{
				ID: task.AgentID, WorkspaceID: workspaceID,
			})
			switch {
			case loadErr != nil:
				allowed = false
			case actorType == "agent":
				allowed = h.agentMaySteer(ctx, agent, actorID, originatorUserID, uuidToString(workspaceID))
			default:
				allowed = h.canInvokeAgent(ctx, agent, "member", userID, userID, uuidToString(workspaceID))
			}
			permission[agentID] = allowed
		}
		resp[i].CanSupplement = allowed
	}
}

type taskSupplementReceiptResponse struct {
	TaskID        string  `json:"supplement_task_id"`
	Status        string  `json:"supplement_status"`
	FailureReason *string `json:"supplement_failure_reason,omitempty"`
	DeliveredAt   *string `json:"supplement_delivered_at,omitempty"`
}

// supplementFailureReason maps turn_missed, which only the server and daemon
// use, to what clients know: still in flight while the run is active, then the
// ordinary turn_ended failure with its manual resend.
func supplementFailureReason(status string, reason pgtype.Text) *string {
	if reason.String != protocol.TaskSupplementFailureTurnMissed {
		return textToPtr(reason)
	}
	if status != "failed" {
		return nil
	}
	ended := protocol.TaskSupplementFailureTurnEnded
	return &ended
}

func supplementReceipt(s db.TaskSupplement) taskSupplementReceiptResponse {
	return taskSupplementReceiptResponse{
		TaskID:        uuidToString(s.TaskID),
		Status:        s.Status,
		FailureReason: supplementFailureReason(s.Status, s.FailureReason),
		DeliveredAt:   timestampToPtr(s.DeliveredAt),
	}
}

// CommentSupplementResponse is one delivery receipt of a comment that steered
// a running turn. A comment can steer several agents' turns at once.
type CommentSupplementResponse struct {
	TaskID        string  `json:"task_id"`
	AgentID       string  `json:"agent_id,omitempty"`
	Status        string  `json:"status"`
	FailureReason *string `json:"failure_reason,omitempty"`
	DeliveredAt   *string `json:"delivered_at,omitempty"`
}

// listCommentSupplements groups every receipt by comment id, oldest first.
// Receipts are optional metadata: a failed read leaves comments without them.
func (h *Handler) listCommentSupplements(ctx context.Context, workspaceID pgtype.UUID, commentIDs []pgtype.UUID) map[string][]CommentSupplementResponse {
	out := make(map[string][]CommentSupplementResponse)
	if len(commentIDs) == 0 {
		return out
	}
	rows, err := h.Queries.ListTaskSupplementsByCommentIDs(ctx, db.ListTaskSupplementsByCommentIDsParams{
		WorkspaceID: workspaceID, CommentIds: commentIDs,
	})
	if err != nil {
		return out
	}
	for _, row := range rows {
		if row.Status == "failed" && row.FailureReason.String == protocol.TaskSupplementFailureTurnMissed && row.AgentID.Valid {
			// While the comment is accepted input for the agent's next run it
			// has no failed receipt to act on. A refused hand-off drops the
			// obligation, and the receipt shows again.
			if _, err := h.Queries.GetCommentDeliveryObligation(ctx, db.GetCommentDeliveryObligationParams{
				WorkspaceID: workspaceID, CommentID: row.CommentID, AgentID: row.AgentID,
			}); !errors.Is(err, pgx.ErrNoRows) {
				continue
			}
		}
		id := uuidToString(row.CommentID)
		out[id] = append(out[id], CommentSupplementResponse{
			TaskID:        uuidToString(row.TaskID),
			AgentID:       uuidToString(row.AgentID),
			Status:        row.Status,
			FailureReason: supplementFailureReason(row.Status, row.FailureReason),
			DeliveredAt:   timestampToPtr(row.DeliveredAt),
		})
	}
	return out
}

// applyCommentSupplements sets the receipt list and mirrors its first entry
// into the single-receipt fields older clients read.
func applyCommentSupplements(resp *CommentResponse, receipts []CommentSupplementResponse) {
	if len(receipts) == 0 {
		return
	}
	resp.Supplements = receipts
	resp.SupplementTaskID = receipts[0].TaskID
	resp.SupplementStatus = receipts[0].Status
	resp.SupplementFailureReason = receipts[0].FailureReason
	resp.SupplementDeliveredAt = receipts[0].DeliveredAt
}

// Agent-authored steering is capped per running turn: in total, and per
// authoring agent. Two agents mentioning each other mid-run can then only
// add a bounded number of messages to each other's turns; past the cap the
// comment is an ordinary trigger. Member steering is not capped.
const (
	maxAgentSteersPerTurn         = 10
	maxAgentSteersPerAgentPerTurn = 3
)

// commentSteerRequest is how the author of a comment asked for it to reach
// running turns. TaskIDs name exact turns; All asks for the current running
// turn of every recipient that has no named turn.
type commentSteerRequest struct {
	TaskIDs []pgtype.UUID
	All     bool
}

func (s commentSteerRequest) empty() bool { return len(s.TaskIDs) == 0 && !s.All }

// agentMaySteer reports whether an agent author may add its comment to the
// target agent's running turn: exactly when its comment could start that
// agent. Steering only moves the comment into the turn the target is already
// running, so it grants nothing an @mention does not. An agent never steers
// itself.
func (h *Handler) agentMaySteer(ctx context.Context, target db.Agent, actorID, originatorUserID, workspaceID string) bool {
	if actorID == "" || uuidToString(target.ID) == actorID {
		return false
	}
	return h.canInvokeAgent(ctx, target, "agent", actorID, originatorUserID, workspaceID)
}

// steerCommentAgentTriggers binds a member or agent comment to a running turn
// of each recipient: the turn its author named, or with steer.All the
// recipient's current running turn. A bound agent leaves the enqueue list:
// that turn receives the comment instead of a follow-up run. A chosen turn
// that has ended, has not started, or cannot take additional input is never
// swapped for another turn of the same agent; that recipient keeps its normal
// queued / coalesced / deferred handling, so losing a race never drops or
// misdirects the comment. An agent author steers only agents it may invoke,
// within the per-turn caps.
func (h *Handler) steerCommentAgentTriggers(ctx context.Context, issue db.Issue, comment db.Comment, actorType, actorID, originatorUserID string, triggers []commentAgentTrigger, steer commentSteerRequest) ([]commentAgentTrigger, map[string]commentEnqueueResult) {
	if steer.empty() || len(triggers) == 0 || (actorType != "member" && actorType != "agent") {
		return triggers, nil
	}
	// Each chosen turn names its agent; only a turn of this issue counts.
	chosen := make(map[string]pgtype.UUID, len(steer.TaskIDs))
	for _, taskID := range steer.TaskIDs {
		task, err := h.Queries.GetAgentTask(ctx, taskID)
		if err != nil || task.IssueID != issue.ID {
			continue
		}
		chosen[uuidToString(task.AgentID)] = task.ID
	}
	kept := make([]commentAgentTrigger, 0, len(triggers))
	steered := make(map[string]commentEnqueueResult)
	for _, trigger := range triggers {
		agentID := uuidToString(trigger.Agent.ID)
		taskID, ok := chosen[agentID]
		if !ok && steer.All {
			running, err := h.Queries.GetRunningTaskForAgentOnIssue(ctx, db.GetRunningTaskForAgentOnIssueParams{
				IssueID: issue.ID, AgentID: trigger.Agent.ID,
			})
			taskID, ok = running, err == nil
		}
		if !ok {
			kept = append(kept, trigger)
			continue
		}
		// Some trigger routes (a worker's reply reaching its assigned leader)
		// do not pass the invoke gate, so an agent author is re-checked here.
		if actorType == "agent" && !h.agentMaySteer(ctx, trigger.Agent, actorID, originatorUserID, uuidToString(issue.WorkspaceID)) {
			kept = append(kept, trigger)
			continue
		}
		// The comment is its own request id: it binds to a turn at most once.
		var leaderSquadID pgtype.UUID
		if trigger.Squad != nil {
			leaderSquadID = trigger.Squad.ID
		}
		bound, err := h.bindCommentSteer(ctx, db.BindCommentTaskSupplementParams{
			RequiredLeaderSquadID: leaderSquadID,
			TaskID:                taskID, IssueID: issue.ID, AgentID: trigger.Agent.ID, WorkspaceID: issue.WorkspaceID,
			AuthorType: comment.AuthorType, MaxAgentBindings: maxAgentSteersPerTurn, MaxBindingsPerAgent: maxAgentSteersPerAgentPerTurn,
			CommentID: comment.ID, AuthorID: comment.AuthorID, ClientRequestID: comment.ID,
		})
		if err != nil {
			if !errors.Is(err, pgx.ErrNoRows) {
				slog.Warn("steer comment into running turn failed",
					"issue_id", uuidToString(issue.ID), "comment_id", uuidToString(comment.ID), "task_id", uuidToString(taskID), "error", err)
			}
			kept = append(kept, trigger)
			continue
		}
		steered[agentID] = commentEnqueueResult{status: DispatchSteered, reason: ReasonSteered}
		h.signalTaskSupplement(ctx, bound.RuntimeID, bound.TaskID)
	}
	if len(steered) > 0 {
		h.publishCommentSupplementUpdate(ctx, issue.WorkspaceID, comment.ID)
	}
	return kept, steered
}

// bindCommentSteer locks the turn in one statement and binds in the next, in
// one transaction, so the bind's cap count sees every binding committed by an
// earlier lock holder (see LockTaskForSupplementBind). pgx.ErrNoRows means
// nothing was bound.
func (h *Handler) bindCommentSteer(ctx context.Context, params db.BindCommentTaskSupplementParams) (db.BindCommentTaskSupplementRow, error) {
	if h.TxStarter == nil {
		return h.Queries.BindCommentTaskSupplement(ctx, params)
	}
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return db.BindCommentTaskSupplementRow{}, err
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)
	if _, err := qtx.LockTaskForSupplementBind(ctx, params.TaskID); err != nil {
		return db.BindCommentTaskSupplementRow{}, err
	}
	bound, err := qtx.BindCommentTaskSupplement(ctx, params)
	if err != nil {
		return db.BindCommentTaskSupplementRow{}, err
	}
	return bound, tx.Commit(ctx)
}

func (h *Handler) loadTaskSupplementTarget(w http.ResponseWriter, r *http.Request) (db.Issue, db.AgentTaskQueue, pgtype.UUID, bool) {
	issue, ok := h.loadIssueForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return db.Issue{}, db.AgentTaskQueue{}, pgtype.UUID{}, false
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return db.Issue{}, db.AgentTaskQueue{}, pgtype.UUID{}, false
	}
	authorID, ok := parseUUIDOrBadRequest(w, userID, "user id")
	if !ok {
		return db.Issue{}, db.AgentTaskQueue{}, pgtype.UUID{}, false
	}
	taskID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "taskId"), "task id")
	if !ok {
		return db.Issue{}, db.AgentTaskQueue{}, pgtype.UUID{}, false
	}
	task, err := h.Queries.GetAgentTask(r.Context(), taskID)
	if err != nil || uuidToString(task.IssueID) != uuidToString(issue.ID) {
		writeError(w, http.StatusNotFound, "task not found")
		return db.Issue{}, db.AgentTaskQueue{}, pgtype.UUID{}, false
	}
	agent, err := h.Queries.GetAgentInWorkspace(r.Context(), db.GetAgentInWorkspaceParams{
		ID: task.AgentID, WorkspaceID: issue.WorkspaceID,
	})
	if err != nil || !h.canInvokeAgent(r.Context(), agent, "member", userID, userID, uuidToString(issue.WorkspaceID)) {
		writeErrorCode(w, http.StatusForbidden, "invocation_not_allowed", "you cannot run this agent")
		return db.Issue{}, db.AgentTaskQueue{}, pgtype.UUID{}, false
	}
	return issue, task, authorID, true
}

type createTaskSupplementRequest struct {
	Content         string `json:"content"`
	ClientRequestID string `json:"client_request_id"`
}

// CreateTaskSupplement adds one ordinary historical comment to one exact run.
// The SQL statement owns the terminal race: when completion wins, no comment,
// binding, or coverage marker is created.
func (h *Handler) CreateTaskSupplement(w http.ResponseWriter, r *http.Request) {
	issue, task, authorID, ok := h.loadTaskSupplementTarget(w, r)
	if !ok {
		return
	}
	var req createTaskSupplementRequest
	if !decodeCommentRequest(w, r, &req) {
		return
	}
	req.Content = sanitizeNullBytes(req.Content)
	if writeIfFieldTooLong(w, fieldlimit.CheckCommentContent(req.Content, "")) {
		return
	}
	if strings.TrimSpace(req.Content) == "" {
		writeError(w, http.StatusBadRequest, "content is required")
		return
	}
	requestID, ok := parseUUIDOrBadRequest(w, req.ClientRequestID, "client_request_id")
	if !ok {
		return
	}
	lookup := db.GetTaskSupplementByRequestParams{
		TaskID: task.ID, WorkspaceID: issue.WorkspaceID, AuthorID: authorID, ClientRequestID: requestID,
	}
	if existing, err := h.Queries.GetTaskSupplementByRequest(r.Context(), lookup); err == nil {
		h.notifyTaskSupplementAvailable(r.Context(), task)
		h.writeExistingTaskSupplement(w, r, existing)
		return
	} else if !errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, "failed to check additional message")
		return
	}
	if task.Status != "running" {
		writeErrorCode(w, http.StatusConflict, "task_supplement_turn_ended", "this run has ended")
		return
	}
	capability, err := h.Queries.GetTaskSupplementCapability(r.Context(), task.ID)
	if errors.Is(err, pgx.ErrNoRows) || capability.Capability != protocol.DaemonCapabilityTaskSupplementV1 {
		writeErrorCode(w, http.StatusPreconditionFailed, "task_supplement_unsupported", "this run does not support additional messages")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to check additional-message support")
		return
	}

	// The steering message is an ordinary comment: it is scanned like one
	// before it is stored, broadcast, or handed to the running turn.
	scanned, commentSaved := h.scanCommentWrite(r.Context(), issue.WorkspaceID, CommentWrite{
		Content:  req.Content,
		MaxRunes: fieldlimit.CommentContentMaxChars,
	}, false)
	created, err := h.Queries.CreateTaskSupplement(r.Context(), db.CreateTaskSupplementParams{
		TaskID: task.ID, IssueID: issue.ID, WorkspaceID: issue.WorkspaceID,
		AuthorID: authorID, Content: scanned.Content, ClientRequestID: requestID,
	})
	if isUniqueViolation(err) {
		if existing, loadErr := h.Queries.GetTaskSupplementByRequest(r.Context(), lookup); loadErr == nil {
			h.notifyTaskSupplementAvailable(r.Context(), task)
			h.writeExistingTaskSupplement(w, r, existing)
			return
		} else if !errors.Is(loadErr, pgx.ErrNoRows) {
			writeError(w, http.StatusInternalServerError, "failed to check additional message")
			return
		}
		writeError(w, http.StatusConflict, "client_request_id is already in use")
		return
	}
	if errors.Is(err, pgx.ErrNoRows) {
		writeErrorCode(w, http.StatusConflict, "task_supplement_turn_ended", "this run has ended")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create additional message")
		return
	}
	comment := db.Comment{
		ID: created.ID, IssueID: created.IssueID, AuthorType: created.AuthorType,
		AuthorID: created.AuthorID, Content: created.Content, Type: created.Type,
		CreatedAt: created.CreatedAt, UpdatedAt: created.UpdatedAt, ParentID: created.ParentID,
		WorkspaceID: created.WorkspaceID, ResolvedAt: created.ResolvedAt,
		ResolvedByType: created.ResolvedByType, ResolvedByID: created.ResolvedByID,
		PinnedAt: created.PinnedAt, PinnedByType: created.PinnedByType, PinnedByID: created.PinnedByID,
		SourceTaskID: created.SourceTaskID, QuickActionID: created.QuickActionID,
		ViaPluginID: created.ViaPluginID, ActorSource: created.ActorSource,
		ActorSourceLabel: created.ActorSourceLabel, Revision: created.Revision,
		RecoverySettledAt: created.RecoverySettledAt, DeletedAt: created.DeletedAt,
	}
	if commentSaved != nil {
		commentSaved(r.Context(), comment)
	}
	resp := commentToResponse(comment, nil, nil)
	resp.IssueRevision = created.IssueRevision
	applyCommentSupplements(&resp, []CommentSupplementResponse{{
		TaskID:        uuidToString(created.SupplementTaskID),
		AgentID:       uuidToString(task.AgentID),
		Status:        created.SupplementStatus,
		FailureReason: textToPtr(created.SupplementFailureReason),
		DeliveredAt:   timestampToPtr(created.SupplementDeliveredAt),
	}})
	payload := map[string]any{
		"comment": resp, "issue_title": issue.Title, "issue_revision": created.IssueRevision,
	}
	service.AddCommentIssueTouch(payload, created.IssueUpdatedAt, created.IssueLastActivityAt)
	h.publish(protocol.EventCommentCreated, uuidToString(issue.WorkspaceID), "member", uuidToString(authorID), payload)
	h.notifyTaskSupplementAvailable(r.Context(), task)
	h.archiveActorInboxOnAgentComment(r.Context(), uuidToString(issue.WorkspaceID), uuidToString(issue.ID), "member", uuidToString(authorID), comment.CreatedAt)
	writeJSON(w, http.StatusCreated, resp)
}

func (h *Handler) notifyTaskSupplementAvailable(ctx context.Context, task db.AgentTaskQueue) {
	runtimeID := task.RuntimeID
	if task.Status != "running" {
		// Only a running task's daemon takes the hint. The claim gate still
		// learns that this task's queue changed, in case the snapshot is stale.
		runtimeID = pgtype.UUID{}
	}
	h.signalTaskSupplement(ctx, runtimeID, task.ID)
}

// TaskSupplementAttachment is one attachment on a steered comment or chat
// message. The mirror struct on the daemon side lives in
// internal/daemon/types.go and uses the same JSON field names; the agent
// fetches each file with `multica attachment download <id>`.
type TaskSupplementAttachment struct {
	ID          string `json:"id"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type,omitempty"`
	SizeBytes   int64  `json:"size_bytes,omitempty"`
}

func supplementAttachmentMetas(atts []db.Attachment) []TaskSupplementAttachment {
	metas := make([]TaskSupplementAttachment, 0, len(atts))
	for _, a := range atts {
		metas = append(metas, TaskSupplementAttachment{
			ID:          uuidToString(a.ID),
			Filename:    a.Filename,
			ContentType: a.ContentType,
			SizeBytes:   a.SizeBytes,
		})
	}
	return metas
}

// inlineSupplementAttachmentMarkdown renders the same reference shape the
// channel ingest uses: images inline, everything else a labeled link.
func inlineSupplementAttachmentMarkdown(a db.Attachment) string {
	path := util.AttachmentDownloadPath(uuidToString(a.ID))
	if strings.HasPrefix(a.ContentType, "image/") {
		return "![](" + path + ")"
	}
	return "[" + a.Filename + "](" + path + ")"
}

// supplementContentWithAttachments appends a reference for every attachment
// the message content does not already name. The web/desktop composer and the
// CLI inline the reference themselves; this is the fallback for API callers
// that bind attachments without referencing them, so a steered turn always
// SEES each file (the daemon adds the download instructions from the
// metadata, and daemons predating the metadata field — which read only the
// content — still carry the references into the provider).
func supplementContentWithAttachments(content string, atts []db.Attachment) string {
	missing := make([]db.Attachment, 0, len(atts))
	for _, a := range atts {
		if !strings.Contains(content, util.AttachmentDownloadPath(uuidToString(a.ID))) {
			missing = append(missing, a)
		}
	}
	if len(missing) == 0 {
		return content
	}
	var b strings.Builder
	b.WriteString(content)
	b.WriteString("\n\nAttachments on this steered message:\n")
	for _, a := range missing {
		b.WriteString(inlineSupplementAttachmentMarkdown(a))
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// loadSupplementClaimAttachments reads the attachments bound to a claimed
// comment (issue carrier). A failed read is non-fatal: the steer still
// delivers, minus its attachment metadata.
func (h *Handler) loadSupplementClaimAttachments(ctx context.Context, commentID, workspaceID pgtype.UUID) ([]db.Attachment, bool) {
	atts, err := h.Queries.ListAttachmentsByComment(ctx, db.ListAttachmentsByCommentParams{
		CommentID: commentID, WorkspaceID: workspaceID,
	})
	if err != nil {
		slog.Warn("load comment attachments for supplement claim failed", "error", err, "comment_id", uuidToString(commentID))
		return nil, false
	}
	return atts, true
}

// loadChatSupplementAttachments is the chat-carrier variant: attachments bind
// to the ingested chat message instead of a comment.
func loadChatSupplementAttachments(ctx context.Context, q *db.Queries, messageID, workspaceID pgtype.UUID) ([]db.Attachment, bool) {
	atts, err := q.ListAttachmentsByChatMessage(ctx, db.ListAttachmentsByChatMessageParams{
		ChatMessageID: messageID, WorkspaceID: workspaceID,
	})
	if err != nil {
		slog.Warn("load chat attachments for supplement claim failed", "error", err, "message_id", uuidToString(messageID))
		return nil, false
	}
	return atts, true
}

func (h *Handler) writeExistingTaskSupplement(w http.ResponseWriter, r *http.Request, existing db.TaskSupplement) {
	comment, err := h.Queries.GetCommentInWorkspace(r.Context(), db.GetCommentInWorkspaceParams{
		ID: existing.CommentID, WorkspaceID: existing.WorkspaceID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load additional message")
		return
	}
	resp := commentToResponse(comment, nil, nil)
	applyCommentSupplements(&resp, h.listCommentSupplements(r.Context(), existing.WorkspaceID, []pgtype.UUID{existing.CommentID})[uuidToString(existing.CommentID)])
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) RetryTaskSupplement(w http.ResponseWriter, r *http.Request) {
	issue, task, _, ok := h.loadTaskSupplementTarget(w, r)
	if !ok {
		return
	}
	commentID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "commentId"), "comment id")
	if !ok {
		return
	}
	row, err := h.Queries.RetryTaskSupplement(r.Context(), db.RetryTaskSupplementParams{
		CommentID: commentID, WorkspaceID: issue.WorkspaceID, TaskID: task.ID, IssueID: issue.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		existing, loadErr := h.Queries.GetTaskSupplementForRun(r.Context(), db.GetTaskSupplementForRunParams{
			CommentID: commentID, TaskID: task.ID, WorkspaceID: issue.WorkspaceID,
		})
		if loadErr == nil && existing.Status == "pending" {
			row = existing // duplicate retry is an idempotent success
			err = nil
		}
	}
	if errors.Is(err, pgx.ErrNoRows) {
		writeErrorCode(w, http.StatusConflict, "task_supplement_not_retryable", "this message cannot be retried")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to retry additional message")
		return
	}
	h.publishTaskSupplementUpdate(r, row)
	h.notifyTaskSupplementAvailable(r.Context(), task)
	writeJSON(w, http.StatusOK, supplementReceipt(row))
}

type ackTaskSupplementRequest struct {
	Delivered bool   `json:"delivered"`
	Error     string `json:"error,omitempty"`
}

// ClaimTaskSupplement hands the daemon the next message for a running task.
// Every running task polls it, and almost every poll finds nothing
// (MUL-10995). An idle poll is answered from the claim gate when it can be,
// and otherwise costs one read (GetTaskSupplementClaimState). The claiming
// write runs only when that read finds something to claim.
func (h *Handler) ClaimTaskSupplement(w http.ResponseWriter, r *http.Request) {
	taskID := chi.URLParam(r, "taskId")
	taskUUID, ok := parseUUIDOrBadRequest(w, taskID, "task_id")
	if !ok {
		return
	}
	var req struct {
		Capabilities []string `json:"capabilities"`
	}
	// Older daemons send {} and frame every message as a human's, so they are
	// never handed an agent's message (see ClaimNextTaskSupplement). A
	// malformed body only loses the capability. Chat guidance is always a
	// member's message, so the chat queue ignores it.
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req)
	rendersAuthorType := slices.Contains(req.Capabilities, protocol.DaemonCapabilityTaskSupplementAuthorV1)

	gateVersion, idle, gateOK := h.loadTaskSupplementGate(r.Context(), taskID)
	if gateOK && idle != nil && idle.Version == gateVersion &&
		idle.IncludeAgentAuthored == rendersAuthorType && h.taskSupplementIdleAuthorized(r, *idle) {
		h.Metrics.RecordTaskSupplementClaim(obsmetrics.TaskSupplementClaimGateHit)
		writeJSON(w, http.StatusOK, map[string]any{})
		return
	}

	state, err := h.Queries.GetTaskSupplementClaimState(r.Context(), db.GetTaskSupplementClaimStateParams{
		TaskID: taskUUID, IncludeAgentAuthored: rendersAuthorType,
	})
	if err != nil {
		// The daemon interrupts the run on 404, so only a missing row may
		// produce it (same rule as requireDaemonTaskAccessWithScope).
		if isNotFound(err) {
			writeError(w, http.StatusNotFound, "task not found")
			return
		}
		slog.Warn("get task supplement claim state failed", "task_id", taskID, "error", err)
		writeError(w, http.StatusInternalServerError, "failed to load task")
		return
	}
	if !state.ScopeWorkspaceID.Valid {
		// Neither an issue nor a chat session resolves the task's workspace:
		// a run of another kind, or its source row is gone. Keep the full
		// resolver's answer for it.
		task, workspaceID, ok := h.requireDaemonTaskAccessWithWorkspace(w, r, taskID)
		if !ok {
			return
		}
		h.claimTaskSupplement(w, r, task.ID, task.ChatSessionID.Valid && !task.IssueID.Valid, parseUUID(workspaceID), rendersAuthorType)
		return
	}
	// The same checks as requireDaemonTaskAccessWithScope, on the same facts.
	workspaceID := uuidToString(state.ScopeWorkspaceID)
	if !h.requireDaemonWorkspaceAccess(w, r, workspaceID) {
		return
	}
	if !state.RuntimeID.Valid || uuidToString(state.RuntimeWorkspaceID) != workspaceID ||
		!daemonRuntimeBindingAllowed(r, state.RuntimeDaemonID, state.RuntimeOwnerID) {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	if state.ChatSessionIsProjectMain {
		wsCtx := featureflag.WithEvalContext(r.Context(), featureflag.EvalContext{
			WorkspaceID: workspaceID,
		})
		if !featureflags.ProjectWorkbenchEnabled(wsCtx, h.FeatureFlags) {
			h.Metrics.RecordTaskSupplementClaim(obsmetrics.TaskSupplementClaimEmpty)
			writeJSON(w, http.StatusOK, map[string]any{})
			return
		}
	}
	if !state.HasClaimable {
		// Only a running task's empty queue is worth remembering. Before the
		// run starts nothing can be claimed yet, and after it ends the daemon
		// stops polling.
		if gateOK && state.Status == "running" {
			h.markTaskSupplementIdle(r.Context(), taskID, TaskSupplementIdleMarker{
				Version:              gateVersion,
				IncludeAgentAuthored: rendersAuthorType,
				WorkspaceID:          workspaceID,
				RuntimeDaemonID:      state.RuntimeDaemonID.String,
				RuntimeOwnerID:       uuidToString(state.RuntimeOwnerID),
			})
		}
		h.Metrics.RecordTaskSupplementClaim(obsmetrics.TaskSupplementClaimEmpty)
		writeJSON(w, http.StatusOK, map[string]any{})
		return
	}
	h.claimTaskSupplement(w, r, taskUUID, state.ChatSessionID.Valid && !state.IssueID.Valid, state.ScopeWorkspaceID, rendersAuthorType)
}

// claimTaskSupplement runs the claiming write for an authorized caller.
func (h *Handler) claimTaskSupplement(w http.ResponseWriter, r *http.Request, taskID pgtype.UUID, chatOnly bool, wsUUID pgtype.UUID, rendersAuthorType bool) {
	if chatOnly {
		row, err := h.claimNextChatSupplement(r.Context(), taskID, wsUUID)
		if errors.Is(err, pgx.ErrNoRows) {
			h.Metrics.RecordTaskSupplementClaim(obsmetrics.TaskSupplementClaimEmpty)
			writeJSON(w, http.StatusOK, map[string]any{})
		} else if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to claim chat guidance")
		} else {
			h.Metrics.RecordTaskSupplementClaim(obsmetrics.TaskSupplementClaimClaimed)
			content := row.Content
			atts, attsOK := loadChatSupplementAttachments(r.Context(), h.Queries, row.MessageID, wsUUID)
			if attsOK {
				content = supplementContentWithAttachments(content, atts)
			}
			body := map[string]any{"comment_id": uuidToString(row.MessageID), "author_type": "member", "author_name": row.AuthorName, "content": content}
			if attsOK && len(atts) > 0 {
				body["attachments"] = supplementAttachmentMetas(atts)
			}
			// Keep the daemon wire contract: this opaque id names a chat message.
			writeJSON(w, http.StatusOK, body)
		}
		return
	}
	row, err := h.Queries.ClaimNextTaskSupplement(r.Context(), db.ClaimNextTaskSupplementParams{
		TaskID: taskID, IncludeAgentAuthored: rendersAuthorType,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		h.Metrics.RecordTaskSupplementClaim(obsmetrics.TaskSupplementClaimEmpty)
		writeJSON(w, http.StatusOK, map[string]any{})
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to claim additional message")
		return
	}
	h.Metrics.RecordTaskSupplementClaim(obsmetrics.TaskSupplementClaimClaimed)
	content := row.Content
	atts, attsOK := h.loadSupplementClaimAttachments(r.Context(), row.CommentID, wsUUID)
	if attsOK {
		content = supplementContentWithAttachments(content, atts)
	}
	body := map[string]any{
		"comment_id": uuidToString(row.CommentID), "author_type": row.AuthorType, "author_name": row.AuthorName,
		"content": content,
	}
	if attsOK && len(atts) > 0 {
		body["attachments"] = supplementAttachmentMetas(atts)
	}
	writeJSON(w, http.StatusOK, body)
}

// claimNextChatSupplement claims the next guidance message with its quote. One
// transaction covers both: if the quoted message cannot be read, the claim
// rolls back and the next poll delivers the message whole.
func (h *Handler) claimNextChatSupplement(ctx context.Context, taskID, workspaceID pgtype.UUID) (db.ClaimNextChatTaskSupplementRow, error) {
	if h.TxStarter == nil {
		return claimQuotedChatSupplement(ctx, h.Queries, taskID, workspaceID)
	}
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return db.ClaimNextChatTaskSupplementRow{}, err
	}
	defer tx.Rollback(ctx)
	row, err := claimQuotedChatSupplement(ctx, h.Queries.WithTx(tx), taskID, workspaceID)
	if err != nil {
		return db.ClaimNextChatTaskSupplementRow{}, err
	}
	return row, tx.Commit(ctx)
}

func claimQuotedChatSupplement(ctx context.Context, q *db.Queries, taskID, workspaceID pgtype.UUID) (db.ClaimNextChatTaskSupplementRow, error) {
	row, err := q.ClaimNextChatTaskSupplement(ctx, taskID)
	if err != nil {
		return row, err
	}
	message := []db.ChatMessage{{ID: row.MessageID, Content: row.Content, QuotedMessageID: row.QuotedMessageID}}
	if err := prependChatQuotes(ctx, q, row.ChatSessionID, workspaceID, message); err != nil {
		return row, err
	}
	row.Content = message[0].Content
	return row, nil
}

func (h *Handler) AckTaskSupplement(w http.ResponseWriter, r *http.Request) {
	taskID := chi.URLParam(r, "taskId")
	task, ok := h.requireDaemonTaskAccess(w, r, taskID)
	if !ok {
		return
	}
	commentID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "commentId"), "comment id")
	if !ok {
		return
	}
	var req ackTaskSupplementRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if task.ChatSessionID.Valid && !task.IssueID.Valid {
		h.ackChatTaskSupplement(w, r, task, commentID, req.Delivered)
		return
	}
	var row db.TaskSupplement
	var err error
	if req.Delivered {
		row, err = h.Queries.AckTaskSupplementDelivered(r.Context(), db.AckTaskSupplementDeliveredParams{
			TaskID: parseUUID(taskID), CommentID: commentID,
		})
	} else {
		reason := stableTaskSupplementFailureReason(req.Error)
		row, err = h.Queries.AckTaskSupplementFailed(r.Context(), db.AckTaskSupplementFailedParams{
			TaskID: parseUUID(taskID), CommentID: commentID,
			FailureReason: pgtype.Text{String: reason, Valid: true},
		})
	}
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusConflict, "additional message is no longer deliverable")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to acknowledge additional message")
		return
	}
	h.publishTaskSupplementUpdate(r, row)
	writeJSON(w, http.StatusOK, supplementReceipt(row))
}

func (h *Handler) ackChatTaskSupplement(w http.ResponseWriter, r *http.Request, task db.AgentTaskQueue, messageID pgtype.UUID, delivered bool) {
	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to acknowledge chat guidance")
		return
	}
	defer tx.Rollback(r.Context())
	q := h.Queries.WithTx(tx)
	if _, err = q.LockChatSessionForTask(r.Context(), task.ID); err != nil {
		writeError(w, http.StatusConflict, "chat session has ended")
		return
	}
	if _, err = q.LockTaskForSupplementBind(r.Context(), task.ID); err != nil {
		writeError(w, http.StatusConflict, "chat turn has ended")
		return
	}
	// Reload the task under its row lock so sticky flags written concurrently
	// (such as project_lead_cleared from clearing Lead Agent) are always seen.
	freshTask, err := q.GetAgentTask(r.Context(), task.ID)
	if err != nil {
		writeError(w, http.StatusConflict, "chat turn has ended")
		return
	}
	var settlement service.ChatSupplementSettlement
	if delivered {
		_, err = q.AckChatTaskSupplement(r.Context(), db.AckChatTaskSupplementParams{TaskID: freshTask.ID, MessageID: messageID})
	} else {
		settlement, err = h.TaskService.RequeueChatTaskSupplementsTx(r.Context(), q, freshTask, messageID)
	}
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusConflict, "chat guidance is no longer deliverable")
		} else {
			writeError(w, http.StatusInternalServerError, "failed to acknowledge chat guidance")
		}
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to acknowledge chat guidance")
		return
	}
	h.TaskService.PublishChatSupplementSettlement(r.Context(), settlement)
	writeJSON(w, http.StatusOK, map[string]any{})
}

func stableTaskSupplementFailureReason(reason string) string {
	reason = strings.TrimSpace(sanitizeNullBytes(reason))
	switch reason {
	case protocol.TaskSupplementFailureTurnNotStarted, protocol.TaskSupplementFailureTimeout,
		protocol.TaskSupplementFailureTurnEnded, protocol.TaskSupplementFailureTurnMissed,
		protocol.TaskSupplementFailureProviderRejected:
		return reason
	default:
		// Provider and Go errors are private daemon diagnostics. Never persist or
		// rebroadcast them to workspace members, and never byte-truncate UTF-8.
		return protocol.TaskSupplementFailureProviderRejected
	}
}

func (h *Handler) publishTaskSupplementUpdate(r *http.Request, row db.TaskSupplement) {
	h.publishCommentSupplementUpdate(r.Context(), row.WorkspaceID, row.CommentID)
}

// publishCommentSupplementUpdate rebroadcasts a comment with every receipt it
// carries, so a change to one run's delivery never hides another run's.
func (h *Handler) publishCommentSupplementUpdate(ctx context.Context, workspaceID, commentID pgtype.UUID) {
	comment, err := h.Queries.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{
		ID: commentID, WorkspaceID: workspaceID,
	})
	if err != nil {
		return
	}
	// Clients replace their cached comment with this payload, so it carries the
	// comment's reactions and attachments, not just the receipts.
	var reactions []ReactionResponse
	if rows, err := h.Queries.ListReactionsByCommentIDs(ctx, []pgtype.UUID{commentID}); err == nil {
		for _, rx := range rows {
			reactions = append(reactions, reactionToResponse(rx))
		}
	} else {
		slog.Warn("load reactions for comment supplement update failed", "error", err, "comment_id", uuidToString(commentID))
	}
	var attachments []AttachmentResponse
	if rows, err := h.Queries.ListAttachmentsByCommentIDs(ctx, db.ListAttachmentsByCommentIDsParams{
		Column1: []pgtype.UUID{commentID}, WorkspaceID: workspaceID,
	}); err == nil {
		for _, a := range rows {
			attachments = append(attachments, h.attachmentToResponse(a, attachmentURLModeSigned))
		}
	} else {
		slog.Warn("load attachments for comment supplement update failed", "error", err, "comment_id", uuidToString(commentID))
	}
	resp := commentToResponse(comment, reactions, attachments)
	applyCommentSupplements(&resp, h.listCommentSupplements(ctx, workspaceID, []pgtype.UUID{commentID})[uuidToString(commentID)])
	h.publish(protocol.EventCommentUpdated, uuidToString(workspaceID), "system", "", map[string]any{"comment": resp})
}
