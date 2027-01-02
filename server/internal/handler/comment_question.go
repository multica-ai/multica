package handler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/agentquestion"
	"github.com/multica-ai/multica/server/internal/fieldlimit"
	"github.com/multica-ai/multica/server/internal/inbox"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Agent questions (MUL-7067).
//
// An agent asks by posting an ordinary comment that carries a structured
// question (CreateComment with `question`). A member answers through
// AnswerCommentQuestion, which records the first valid answer on the question
// and posts it as the member's reply directly under the question comment.
// That reply is a normal comment, so the existing reply routing
// (routeReplyToParentAuthor) starts exactly the asking agent, and the answer
// text becomes that run's trigger comment.

// jsonOrNil returns a stored JSONB value for a response, or nil so the field
// is omitted when the column is NULL.
func jsonOrNil(b []byte) json.RawMessage {
	if len(b) == 0 {
		return nil
	}
	return json.RawMessage(b)
}

// normalizeCommentQuestion validates a question from a create request. text
// is the request content, which becomes the text shown above the card. On
// failure it writes a 400 naming the problem and returns false.
func normalizeCommentQuestion(w http.ResponseWriter, in *agentquestion.Payload, text string) (agentquestion.Payload, []byte, bool) {
	p := *in
	if text != "" {
		p.Text = text
	}
	p.Text = sanitizeNullBytes(p.Text)
	question, err := agentquestion.Normalize(p)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid question: "+err.Error())
		return agentquestion.Payload{}, nil, false
	}
	encoded, err := json.Marshal(question)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encode question")
		return agentquestion.Payload{}, nil, false
	}
	return question, encoded, true
}

// AnswerCommentQuestionRequest is the body of POST
// /api/comments/{commentId}/question-answer.
type AnswerCommentQuestionRequest struct {
	Answers     []agentquestion.Answer     `json:"answers"`
	Annotations []agentquestion.Annotation `json:"annotations,omitempty"`
	Note        string                     `json:"note,omitempty"`
}

// AnswerCommentQuestionResponse returns both sides of the exchange so the
// client can update the card and append the answer without a refetch.
type AnswerCommentQuestionResponse struct {
	Question CommentResponse `json:"question"`
	Answer   CommentResponse `json:"answer"`
	// AgentStarted is false only when the answer is saved but the asking
	// agent could not be started and the answer could not be taken back
	// either. A reply under the answered question starts the agent.
	AgentStarted bool `json:"agent_started"`
}

// AnswerCommentQuestion records a member's answer to an agent question.
//
// The first valid answer wins. The question row's conditional update and the
// answer comment's insert share one transaction, so two people answering at
// once produce one answer comment and one follow-up run; the second gets 409
// with the question as it now stands.
func (h *Handler) AnswerCommentQuestion(w http.ResponseWriter, r *http.Request) {
	r = h.withWakeupActor(r)
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	commentUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "commentId"), "comment id")
	if !ok {
		return
	}
	workspaceID := h.resolveWorkspaceID(r)
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	question, err := h.Queries.GetCommentInWorkspace(r.Context(), db.GetCommentInWorkspaceParams{
		ID:          commentUUID,
		WorkspaceID: wsUUID,
	})
	if err != nil || question.DeletedAt.Valid {
		writeError(w, http.StatusNotFound, "comment not found")
		return
	}
	// A comment in a private project the caller cannot see reads as missing,
	// exactly like an id that does not exist.
	if !h.requireIssueIDVisible(w, r, workspaceID, question.IssueID, http.StatusNotFound, "comment not found") {
		return
	}
	issue, ok := h.loadIssueForUser(w, r, uuidToString(question.IssueID))
	if !ok {
		return
	}
	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	if actorType != "member" {
		writeError(w, http.StatusForbidden, "only a member can answer a question")
		return
	}
	if question.Question == nil {
		writeError(w, http.StatusBadRequest, "comment is not a question")
		return
	}
	if question.QuestionAnsweredAt.Valid {
		h.writeQuestionAlreadyAnswered(w, r, question)
		return
	}
	// Only someone who may start the asking agent can close its question: an
	// accepted answer is a promise that the agent continues with it. Checked
	// before anything is written, so a refused answer leaves the card open for
	// someone who can (the same rule as replying to start that agent).
	agent, err := h.Queries.GetAgentInWorkspace(r.Context(), db.GetAgentInWorkspaceParams{
		ID:          question.AuthorID,
		WorkspaceID: issue.WorkspaceID,
	})
	if err != nil || question.AuthorType != "agent" || agent.ArchivedAt.Valid || !service.AgentHasRuntimeBinding(agent) {
		writeError(w, http.StatusConflict, "the agent that asked cannot continue right now")
		return
	}
	originatorUserID := h.invokeOriginatorFromRequest(r, actorType, actorID)
	if !h.canInvokeAgent(r.Context(), agent, actorType, actorID, originatorUserID, workspaceID) {
		h.writeDispatchBlocked(w, http.StatusForbidden, ReasonInvocationNotAllowed)
		return
	}
	if !agent.ShareRuntime {
		var runtimeOriginator pgtype.UUID
		if h.TaskService != nil {
			runtimeOriginator = h.TaskService.ResolveIssueDefaultRuntimeOwner(r.Context(), issue)
		}
		if !runtimeOriginator.Valid && originatorUserID != "" {
			runtimeOriginator = parseUUID(originatorUserID)
		}
		if ownerErr := service.ValidateIssueSmartRuntimeOwner(r.Context(), h.Queries, issue, runtimeOriginator); ownerErr != nil {
			if errors.Is(ownerErr, service.ErrProjectAccessDenied) {
				h.writeDispatchBlocked(w, http.StatusForbidden, ReasonProjectAccessBlocked)
				return
			}
			if reason, ok := service.RuntimeConfigDispatchReason(ownerErr); ok {
				h.writeDispatchBlocked(w, http.StatusConflict, reason)
				return
			}
			slog.Warn("answer question: validate agent runtime owner failed", append(logger.RequestAttrs(r),
				"error", ownerErr,
				"comment_id", uuidToString(question.ID),
				"agent_id", uuidToString(agent.ID),
			)...)
			writeError(w, http.StatusInternalServerError, "failed to validate agent runtime owner")
			return
		}
		effective, resolveErr := service.ResolveEffectiveRuntimeConfig(r.Context(), h.Queries, agent, runtimeOriginator, h.liveRuntimeModels())
		if resolveErr != nil {
			status, _, isResolution := service.RuntimeConfigResolutionFromError(resolveErr)
			if !isResolution {
				slog.Warn("answer question: resolve agent runtime failed", append(logger.RequestAttrs(r),
					"error", resolveErr,
					"comment_id", uuidToString(question.ID),
					"agent_id", uuidToString(agent.ID),
				)...)
				writeError(w, http.StatusInternalServerError, "failed to resolve agent runtime")
				return
			}
			if status != service.RuntimeConfigResolutionRuntimeOffline || !effective.RuntimeID.Valid {
				reason := ReasonAgentRuntimeRequired
				if mapped, ok := service.RuntimeConfigDispatchReason(resolveErr); ok {
					reason = mapped
				}
				h.writeDispatchBlocked(w, http.StatusConflict, reason)
				return
			}
		}
	}

	var req AnswerCommentQuestionRequest
	if !decodeCommentRequest(w, r, &req) {
		return
	}
	var payload agentquestion.Payload
	if err := json.Unmarshal(question.Question, &payload); err != nil {
		slog.Warn("stored question payload unreadable", append(logger.RequestAttrs(r), "error", err, "comment_id", uuidToString(question.ID))...)
		writeError(w, http.StatusInternalServerError, "failed to read question")
		return
	}
	for i := range req.Answers {
		req.Answers[i].Other = sanitizeNullBytes(req.Answers[i].Other)
	}
	answers, err := agentquestion.NormalizeAnswers(payload, req.Answers)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid answer: "+err.Error())
		return
	}
	note, err := agentquestion.NormalizeNote(sanitizeNullBytes(req.Note))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid note: "+err.Error())
		return
	}
	for i := range req.Annotations {
		req.Annotations[i].Quote = sanitizeNullBytes(req.Annotations[i].Quote)
		req.Annotations[i].Note = sanitizeNullBytes(req.Annotations[i].Note)
	}
	annotations, err := agentquestion.NormalizeAnnotations(req.Annotations)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid annotation: "+err.Error())
		return
	}
	if len(answers) == 0 && len(annotations) == 0 && note == "" {
		writeError(w, http.StatusBadRequest, "answer at least one question, or add an annotation or a note")
		return
	}
	answerPayload := agentquestion.AnswerPayload{
		QuestionCommentID: uuidToString(question.ID),
		Answers:           answers,
		Annotations:       annotations,
		Note:              note,
	}
	content := agentquestion.RenderAnswer(payload, answerPayload)
	if writeIfFieldTooLong(w, fieldlimit.CheckCommentContent(content, "")) {
		return
	}
	answerJSON, err := json.Marshal(answerPayload)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encode answer")
		return
	}

	scannedAnswer, answerSaved := h.scanCommentWrite(r.Context(), issue.WorkspaceID, CommentWrite{
		Content:         content,
		QuestionAnswer:  answerJSON,
		QuestionContext: question.Question,
		MaxRunes:        fieldlimit.CommentContentMaxChars,
	}, false)

	answerID := dbid.NewV7()
	type written struct {
		question db.Comment
		answer   db.CreateCommentRow
	}
	// CreateComment takes the issue row first and the conditional update takes
	// the question row second, keeping the issue -> comment lock order every
	// other comment write uses. When the question was answered or deleted in
	// the meantime the update matches nothing and the insert rolls back with
	// it.
	result, err := wakeupWrite(h, r, func(q *db.Queries) (written, error) {
		created, err := q.CreateComment(r.Context(), db.CreateCommentParams{
			ID:             answerID,
			IssueID:        issue.ID,
			WorkspaceID:    issue.WorkspaceID,
			AuthorType:     actorType,
			AuthorID:       parseUUID(actorID),
			Content:        scannedAnswer.Content,
			Type:           "comment",
			ParentID:       question.ID,
			QuestionAnswer: scannedAnswer.QuestionAnswer,
		})
		if err != nil {
			return written{}, err
		}
		marked, err := q.MarkCommentQuestionAnswered(r.Context(), db.MarkCommentQuestionAnsweredParams{
			AnswerCommentID: answerID,
			ID:              question.ID,
			WorkspaceID:     question.WorkspaceID,
		})
		if err != nil {
			return written{}, err
		}
		return written{question: marked, answer: created}, nil
	})
	if errors.Is(err, pgx.ErrNoRows) {
		// Answered or deleted between the read above and this write.
		current, getErr := h.Queries.GetCommentInWorkspace(r.Context(), db.GetCommentInWorkspaceParams{
			ID:          question.ID,
			WorkspaceID: question.WorkspaceID,
		})
		if getErr != nil || current.DeletedAt.Valid {
			writeError(w, http.StatusNotFound, "comment not found")
			return
		}
		h.writeQuestionAlreadyAnswered(w, r, current)
		return
	}
	if err != nil {
		slog.Warn("answer question failed", append(logger.RequestAttrs(r), "error", err, "comment_id", uuidToString(question.ID))...)
		writeError(w, http.StatusInternalServerError, "failed to answer question")
		return
	}

	answer := result.answer.Comment()

	// The answer is committed. From here the work must finish even if the
	// client goes away, so it runs on contexts detached from the request.
	startCtx, cancelStart := context.WithTimeout(context.WithoutCancel(r.Context()), questionStartTimeout)
	defer cancelStart()

	// Start the asking agent before anyone hears about the answer. If no run
	// takes it (the agent lost its runtime a moment ago, a store error), the
	// answer is taken back and the question reopened, so the card stays
	// answerable instead of closed with nothing acting on it.
	triggers, _ := h.computeCommentAgentTriggers(startCtx, issue, answer.Content, &result.question, actorType, actorID, commentTriggerComputeOptions{
		ExcludeTriggerCommentID: answer.ID,
		OriginatorUserID:        originatorUserID,
	})
	started := commentResultsTriggeredAgent(h.enqueueCommentAgentTriggers(startCtx, issue, commentDeliverySource{Comment: answer, ActorType: actorType, ActorID: actorID, OriginatorUserID: originatorUserID}, triggers))

	// Everything after the start attempt has its own deadline, so a start
	// that used up its time cannot also starve the follow-up.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), questionFollowUpTimeout)
	defer cancel()
	if !started {
		// The start may have failed only from our side: an enqueue that was
		// still committing when its deadline passed. A run that carries the
		// answer is a started agent.
		if taken, err := answerTakenByRun(ctx, h.Queries, issue, agent, answer.ID); err == nil && taken {
			started = true
		}
	}
	if !started {
		slog.Warn("answer question: asking agent not started; withdrawing the answer", append(logger.RequestAttrs(r),
			"question_comment_id", uuidToString(question.ID), "agent_id", uuidToString(agent.ID))...)
		switch err := h.withdrawQuestionAnswer(ctx, issue, agent, answer); {
		case err == nil:
			writeError(w, http.StatusServiceUnavailable, "the agent could not be started; your answer was not saved, try again")
			return
		case errors.Is(err, errAnswerTaken):
			// A run took the answer after all: the agent has started.
			started = true
		default:
			// The answer could not be taken back, so it stands. It is saved,
			// which is a success for the caller; agent_started says the agent
			// did not start, and a reply under the answered question starts it.
			slog.Error("answer question: withdraw failed; the answer stands", append(logger.RequestAttrs(r),
				"question_comment_id", uuidToString(question.ID), "answer_comment_id", uuidToString(answer.ID), "error", err)...)
		}
	}
	if started {
		h.archiveActorInboxOnAgentTrigger(ctx, workspaceID, uuidToString(issue.ID), actorType, actorID, answer.CreatedAt)
	}
	// Retire this question's own agent_question reminders before returning 201
	// so an immediate primary inbox read (`?fresh=1`) never sees the answered
	// question still active while the async comment listener catches up. The
	// listener's archiveAnsweredQuestionInbox remains as an idempotent fallback.
	if archivedQuestionRows, err := h.Queries.ArchiveInboxByIssueTypeAndComment(ctx, db.ArchiveInboxByIssueTypeAndCommentParams{
		WorkspaceID: result.question.WorkspaceID,
		IssueID:     result.question.IssueID,
		Type:        agentQuestionInboxType,
		CommentID:   uuidToString(result.question.ID),
	}); err != nil {
		slog.Warn("answer question: archive question reminders failed", append(logger.RequestAttrs(r), "error", err, "comment_id", uuidToString(question.ID))...)
	} else {
		h.publishArchivedQuestionReminder(result.question, archivedQuestionRows)
	}
	if answerSaved != nil {
		answerSaved(ctx, answer)
	}

	questionResp, answerResp := h.publishQuestionAnswer(r.WithContext(ctx), issue, result.question, result.answer, actorType, actorID)

	var root *db.Comment
	if rootRow, err := h.Queries.GetThreadRoot(ctx, db.GetThreadRootParams{
		CommentID:   question.ID,
		WorkspaceID: issue.WorkspaceID,
	}); err == nil {
		root = &rootRow
	}
	h.TaskService.AutoUnresolveThreadOnReply(ctx, root, workspaceID, actorType, actorID, h.wakeupSourceTaskID(r))

	slog.Info("question answered", append(logger.RequestAttrs(r),
		"question_comment_id", uuidToString(question.ID),
		"answer_comment_id", uuidToString(answer.ID),
		"issue_id", uuidToString(issue.ID),
	)...)
	writeJSON(w, http.StatusCreated, AnswerCommentQuestionResponse{
		Question:     questionResp,
		Answer:       answerResp,
		AgentStarted: started,
	})
}

// questionDismissed reports a question a member closed without answering
// (MUL-11760): closed like an answered one, but with no answer comment.
func questionDismissed(c db.Comment) bool {
	return c.Question != nil && c.QuestionAnsweredAt.Valid && !c.QuestionAnswerCommentID.Valid
}

// DismissCommentQuestion closes an open agent question without answering it
// (MUL-11760), for when the people would rather keep discussing than pick an
// option. Nothing is posted and no agent is started: the card collapses, the
// prompt goes away, the issue stays in the inbox, and discussion carries on in
// comments, which start agents the usual way.
//
// The same people who may answer may dismiss, also while the asking agent is
// archived. Once the agent is deleted nobody can answer, and any member who
// can see the issue may dismiss, so such a question never stays open for good.
//
// Closing the question and converting its reminder commit together. The
// question row serializes this with a concurrent answer delete, which reopens
// the question and restores the reminder in its own transaction: whichever
// commits last decides both, so a closed question never asks for an answer.
func (h *Handler) DismissCommentQuestion(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	commentUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "commentId"), "comment id")
	if !ok {
		return
	}
	workspaceID := h.resolveWorkspaceID(r)
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	question, err := h.Queries.GetCommentInWorkspace(r.Context(), db.GetCommentInWorkspaceParams{
		ID:          commentUUID,
		WorkspaceID: wsUUID,
	})
	if err != nil || question.DeletedAt.Valid {
		writeError(w, http.StatusNotFound, "comment not found")
		return
	}
	if !h.requireIssueIDVisible(w, r, workspaceID, question.IssueID, http.StatusNotFound, "comment not found") {
		return
	}
	issue, ok := h.loadIssueForUser(w, r, uuidToString(question.IssueID))
	if !ok {
		return
	}
	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	if actorType != "member" {
		writeError(w, http.StatusForbidden, "only a member can dismiss a question")
		return
	}
	if question.Question == nil {
		writeError(w, http.StatusBadRequest, "comment is not a question")
		return
	}
	if question.QuestionAnsweredAt.Valid {
		h.writeQuestionAlreadyAnswered(w, r, question)
		return
	}
	// Dismissing cannot be undone, so while the agent's record exists the
	// caller needs the same invoke permission an answer needs, even when the
	// agent is archived: archiving can be undone, and a member who could not
	// have answered must not close the question for its owner. Only a deleted
	// agent opens it to any member who can see the issue.
	agent, err := h.Queries.GetAgentInWorkspace(r.Context(), db.GetAgentInWorkspaceParams{
		ID:          question.AuthorID,
		WorkspaceID: issue.WorkspaceID,
	})
	switch {
	case err == nil:
		if question.AuthorType == "agent" {
			originatorUserID := h.invokeOriginatorFromRequest(r, actorType, actorID)
			if !h.canInvokeAgent(r.Context(), agent, actorType, actorID, originatorUserID, workspaceID) {
				h.writeDispatchBlocked(w, http.StatusForbidden, ReasonInvocationNotAllowed)
				return
			}
		}
	case !errors.Is(err, pgx.ErrNoRows):
		slog.Warn("dismiss question: load asking agent failed", append(logger.RequestAttrs(r), "error", err, "comment_id", uuidToString(question.ID))...)
		writeError(w, http.StatusInternalServerError, "failed to dismiss question")
		return
	}

	type written struct {
		question   db.Comment
		recipients []pgtype.UUID
	}
	result, err := wakeupWrite(h, r, func(q *db.Queries) (written, error) {
		dismissed, err := q.DismissCommentQuestion(r.Context(), db.DismissCommentQuestionParams{
			ID:          question.ID,
			WorkspaceID: question.WorkspaceID,
		})
		if err != nil {
			return written{}, err
		}
		recipients, err := q.FollowUpDismissedQuestion(r.Context(), db.FollowUpDismissedQuestionParams{
			WorkspaceID: dismissed.WorkspaceID,
			IssueID:     dismissed.IssueID,
			DismissedBy: parseUUID(actorID),
			CommentID:   uuidToString(dismissed.ID),
		})
		if err != nil {
			return written{}, err
		}
		return written{question: dismissed, recipients: recipients}, nil
	})
	if errors.Is(err, pgx.ErrNoRows) {
		// Answered, dismissed or deleted between the read above and this write.
		current, getErr := h.Queries.GetCommentInWorkspace(r.Context(), db.GetCommentInWorkspaceParams{
			ID:          question.ID,
			WorkspaceID: question.WorkspaceID,
		})
		if getErr != nil || current.DeletedAt.Valid {
			writeError(w, http.StatusNotFound, "comment not found")
			return
		}
		h.writeQuestionAlreadyAnswered(w, r, current)
		return
	}
	if err != nil {
		slog.Warn("dismiss question failed", append(logger.RequestAttrs(r), "error", err, "comment_id", uuidToString(question.ID))...)
		writeError(w, http.StatusInternalServerError, "failed to dismiss question")
		return
	}

	// The dismissal is committed; telling clients must finish even if the
	// client goes away.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), questionFollowUpTimeout)
	defer cancel()
	resp := h.questionCommentResponse(r.WithContext(ctx), result.question)
	h.publish(protocol.EventCommentUpdated, workspaceID, actorType, actorID, map[string]any{"comment": resp})
	for _, recipient := range result.recipients {
		h.publishInboxRefreshForRecipient(r, workspaceID, uuidToString(recipient))
	}

	slog.Info("question dismissed", append(logger.RequestAttrs(r),
		"question_comment_id", uuidToString(question.ID),
		"issue_id", uuidToString(issue.ID),
	)...)
	writeJSON(w, http.StatusOK, resp)
}

// agentQuestionInboxType is the inbox item an agent question leaves for the
// member it is addressed to (MUL-7067).
const agentQuestionInboxType = "agent_question"

// publishArchivedQuestionReminder tells each member whose "Waiting for your
// answer" item a committed answer retired.
func (h *Handler) publishArchivedQuestionReminder(question db.Comment, rows []db.ArchiveInboxByIssueTypeAndCommentRow) {
	workspaceID := uuidToString(question.WorkspaceID)
	issueID := uuidToString(question.IssueID)
	counts := map[string]int64{}
	for _, row := range rows {
		if row.RecipientType == "member" {
			counts[uuidToString(row.RecipientID)]++
		}
	}
	for recipientID, count := range counts {
		h.publish(protocol.EventInboxBatchArchived, workspaceID, "member", recipientID, map[string]any{
			"recipient_id": recipientID,
			"count":        count,
			"issue_id":     issueID,
			"reason":       "actor_acted",
		})
	}
}

// questionStartTimeout bounds starting the asking agent after an answer
// commits; questionFollowUpTimeout bounds what comes after: confirming the
// start, taking the answer back, telling clients. Separate budgets, so a slow
// start cannot leave no time to undo it.
const (
	questionStartTimeout    = 2 * time.Minute
	questionFollowUpTimeout = 30 * time.Second
)

// publishQuestionAnswer tells clients about an accepted answer: the question
// now answered, and the member's answer comment.
func (h *Handler) publishQuestionAnswer(r *http.Request, issue db.Issue, question db.Comment, created db.CreateCommentRow, actorType, actorID string) (CommentResponse, CommentResponse) {
	workspaceID := uuidToString(issue.WorkspaceID)
	answerResp := commentToResponse(created.Comment(), nil, nil)
	answerResp.IssueRevision = created.IssueRevision
	createdPayload := map[string]any{
		"comment":             answerResp,
		"issue_title":         issue.Title,
		"issue_assignee_type": textToPtr(issue.AssigneeType),
		"issue_assignee_id":   uuidToPtr(issue.AssigneeID),
		"issue_status":        issue.Status,
		"issue_revision":      created.IssueRevision,
	}
	service.AddCommentIssueTouch(createdPayload, created.IssueUpdatedAt, created.IssueLastActivityAt)
	questionResp := h.questionCommentResponse(r, question)
	h.publish(protocol.EventCommentUpdated, workspaceID, actorType, actorID, map[string]any{"comment": questionResp})
	h.publish(protocol.EventCommentCreated, workspaceID, actorType, actorID, createdPayload)
	return questionResp, answerResp
}

// answerTakenByRun reports whether a run of the asking agent has taken the
// answer: one will act on it, or one already received it, even if that run
// has since finished. Only an answer no run ever took may be withdrawn and
// asked again; withdrawing one the agent already acted on would have it act
// on a second answer too.
func answerTakenByRun(ctx context.Context, q *db.Queries, issue db.Issue, agent db.Agent, answerID pgtype.UUID) (bool, error) {
	n, err := q.CountRunsTakingComment(ctx, db.CountRunsTakingCommentParams{
		IssueID:   issue.ID,
		AgentID:   agent.ID,
		CommentID: answerID,
	})
	return n > 0, err
}

// errAnswerTaken reports that a run took the answer while it was being
// withdrawn, so the answer stands and the agent has started.
var errAnswerTaken = errors.New("a run has taken the answer")

// withdrawQuestionAnswer takes back an answer whose agent could not be
// started. Nobody has been told about the answer yet. Deleting it goes
// through the comment delete transaction, which reopens the question in the
// same commit and leaves the inbox reminders delivered before the answer as
// they are: the answer never retired them, so one that is archived was
// archived by its recipient. Reminders written while the answer held the
// question closed come back in that commit and are announced after it, for the
// first time. Inside that transaction, with the answer row locked, it checks
// once more whether a run has taken the answer meanwhile (a completion replay
// of the asking run can): then the answer stands and errAnswerTaken is
// returned. A run cannot take the answer after that check, because linking a
// task to the answer waits for the row lock and then finds it gone. A
// transient store error is retried.
func (h *Handler) withdrawQuestionAnswer(ctx context.Context, issue db.Issue, agent db.Agent, answer db.Comment) error {
	taken := func(qtx *db.Queries, target db.Comment) error {
		taken, err := answerTakenByRun(ctx, qtx, issue, agent, target.ID)
		if err != nil {
			return err
		}
		if taken {
			return errAnswerTaken
		}
		return nil
	}
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt) * 200 * time.Millisecond):
			}
		}
		var deleted commentDeletion
		deleted, err = h.deleteCommentWith(ctx, answer.ID, issue.WorkspaceID, commentDeleteOptions{
			guards:            []commentDeleteGuard{taken},
			unannouncedAnswer: true,
		})
		if err == nil {
			for _, item := range deleted.UndeliveredReminders {
				inbox.Announce(h.Bus, item, &issue.Status)
			}
			return nil
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if errors.Is(err, errAnswerTaken) {
			return err
		}
	}
	return err
}

// announceReopenedQuestions tells clients about the questions a committed
// delete opened again and the reminders it brought back with them. Both were
// written in the delete's transaction; this is only the notification side, so
// it can never restore a reminder a later dismissal has retired.
func (h *Handler) announceReopenedQuestions(r *http.Request, deleted commentDeletion, actorType, actorID string) {
	if len(deleted.ReopenedQuestions) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), questionFollowUpTimeout)
	defer cancel()
	for _, question := range deleted.ReopenedQuestions {
		h.publish(protocol.EventCommentUpdated, uuidToString(question.WorkspaceID), actorType, actorID, map[string]any{
			"comment": h.questionCommentResponse(r.WithContext(ctx), question),
		})
	}
	h.publishRestoredQuestionReminders(deleted.RestoredReminders)
}

// restoredQuestionReminder is a "Waiting for your answer" inbox item a delete
// brought back when it reopened the item's question.
type restoredQuestionReminder struct {
	Question db.Comment
	Row      db.UnarchiveInboxByIssueTypeAndCommentRow
}

func (h *Handler) publishRestoredQuestionReminders(reminders []restoredQuestionReminder) {
	for _, reminder := range reminders {
		if reminder.Row.RecipientType != "member" {
			continue
		}
		h.publish(protocol.EventInboxUnarchived, uuidToString(reminder.Question.WorkspaceID), "member", uuidToString(reminder.Row.RecipientID), map[string]any{
			"item_id":      uuidToString(reminder.Row.ID),
			"issue_id":     uuidToString(reminder.Question.IssueID),
			"recipient_id": uuidToString(reminder.Row.RecipientID),
		})
	}
}

func (h *Handler) questionCommentResponse(r *http.Request, c db.Comment) CommentResponse {
	cid := uuidToString(c.ID)
	reactions := h.groupReactions(r, []pgtype.UUID{c.ID})
	attachments := h.groupAttachments(r, []pgtype.UUID{c.ID})
	resp := commentToResponse(c, reactions[cid], attachments[cid])
	h.decorateCommentReplyAction(r, uuidToString(c.WorkspaceID), &resp)
	return resp
}

// writeQuestionAlreadyAnswered answers 409 with the question as it stands, so
// a client that lost the race can show the accepted answer.
func (h *Handler) writeQuestionAlreadyAnswered(w http.ResponseWriter, r *http.Request, c db.Comment) {
	writeJSON(w, http.StatusConflict, map[string]any{
		"error":    "this question has already been answered",
		"question": h.questionCommentResponse(r, c),
	})
}
