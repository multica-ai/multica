package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/chattitle"
	"github.com/multica-ai/multica/server/internal/logger"
	obsmetrics "github.com/multica-ai/multica/server/internal/metrics"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const directChatHelpText = "Available commands:\n\n" +
	"- `/compact [focus]` — Summarize this conversation and start a fresh context window carrying the summary.\n" +
	"- `/clear [message]` — Reset the agent's context in this chat while keeping visible history.\n" +
	"- `/new [message]` — Start a new chat with this agent.\n" +
	"- `/plan [task]` — Ask the agent for a step-by-step plan before making edits.\n" +
	"- `/issue <title>` — Create an issue assigned to this agent (add optional description on following lines).\n" +
	"- `/help` — Show available commands."

const directChatIssueUsageText = "Usage: `/issue <title>` (add an optional description on the following lines)."

// handleDirectChatControlCommand executes a verified member's leading slash
// control command on an active direct chat session (MUL-11460 M2).
//
// All callers must have already verified session access, active status, agent
// archive/invoke permissions, and parsed attachmentIDs/submissionID.
func (h *Handler) handleDirectChatControlCommand(
	w http.ResponseWriter,
	r *http.Request,
	session db.ChatSession,
	agent db.Agent,
	userID, workspaceID, actorType, actorID string,
	req SendChatMessageRequest,
	attachmentIDs []pgtype.UUID,
	submissionID pgtype.UUID,
	cmd util.ParsedChatCommand,
) {
	ctx := r.Context()
	resolvedSessionID := uuidToString(session.ID)

	switch cmd.Kind {
	case util.ChatCommandHelp:
		writeJSON(w, http.StatusCreated, SendChatMessageResponse{
			Command:       string(util.ChatCommandHelp),
			CommandOutput: directChatHelpText,
			SupportsQueue: true,
		})
		return

	case util.ChatCommandClear:
		if cmd.Args == "" {
			res, err := h.TaskService.ClearDirectChatContextWithSubmission(
				ctx, session, parseUUID(userID), req.Content, attachmentIDs, actorType, parseUUID(actorID), submissionID, req.Steer, req.SupportsControlCommands,
			)
			if err != nil {
				switch {
				case errors.Is(err, service.ErrChatSubmissionConflict):
					h.writeChatSubmissionError(w, err)
				case errors.Is(err, service.ErrChatSessionNotFound):
					writeError(w, http.StatusNotFound, "chat session not found")
				case errors.Is(err, service.ErrChatSessionArchived):
					writeError(w, http.StatusConflict, "chat session is archived")
				default:
					slog.Warn("direct chat /clear failed", append(logger.RequestAttrs(r), "error", err)...)
					writeError(w, http.StatusInternalServerError, "failed to clear chat context")
				}
				return
			}
			if res.Replayed && res.Acceptance != nil {
				writeJSON(w, http.StatusCreated, *res.Acceptance)
				return
			}
			resetMsg := res.Message
			h.publishChat(protocol.EventChatMessage, workspaceID, "assistant", uuidToString(session.AgentID), resolvedSessionID, protocol.ChatMessagePayload{
				ChatSessionID: resolvedSessionID,
				MessageID:     uuidToString(resetMsg.ID),
				Role:          "assistant",
				Content:       "",
				MessageKind:   protocol.ChatMessageKindContextReset,
				CreatedAt:     timestampToString(resetMsg.CreatedAt),
			})
			writeJSON(w, http.StatusCreated, *res.Acceptance)
			return
		}

		// `/clear <message>` — enforce runtime readiness before creating a task.
		if verdict, err := service.AgentReadiness(ctx, h.runtimeLookup(obsmetrics.RuntimeLookupSourceChat), agent); err == nil && verdict.Blocked() {
			h.writeDispatchBlocked(w, http.StatusConflict, verdict.Reason)
			return
		}
		h.sendDirectChatWithOptions(w, r, session, agent, userID, workspaceID, actorType, actorID, cmd.Args, req.Content, attachmentIDs, submissionID, req.Steer, service.DirectChatSendOptions{
			ForceFresh:              true,
			ChatCommand:             string(util.ChatCommandClear),
			UseSubmissionPayload:    true,
			SubmissionContent:       req.Content,
			SubmissionSteer:         req.Steer,
			SupportsControlCommands: req.SupportsControlCommands,
		})
		return

	case util.ChatCommandNew:
		if cmd.Args != "" {
			if verdict, err := service.AgentReadiness(ctx, h.runtimeLookup(obsmetrics.RuntimeLookupSourceChat), agent); err == nil && verdict.Blocked() {
				h.writeDispatchBlocked(w, http.StatusConflict, verdict.Reason)
				return
			}
		}
		title := ""
		if cmd.Args != "" {
			title = chattitle.Derive(cmd.Args)
		}
		created, err := h.TaskService.CreateNewChatViaCommandWithSubmission(
			ctx, session, agent, parseUUID(userID), req.Content, cmd.Args, title, attachmentIDs, actorType, parseUUID(actorID), submissionID, req.Steer, req.SupportsControlCommands,
		)
		if err != nil {
			switch {
			case errors.Is(err, service.ErrChatSubmissionConflict):
				h.writeChatSubmissionError(w, err)
			case errors.Is(err, service.ErrChatSessionNotFound):
				writeError(w, http.StatusNotFound, "chat session not found")
			case errors.Is(err, service.ErrChatSessionArchived):
				writeError(w, http.StatusConflict, "chat session is archived")
			case errors.Is(err, service.ErrChatTaskAgentArchived):
				writeError(w, http.StatusConflict, "chat agent is archived")
			case errors.Is(err, service.ErrChatTaskAgentNoRuntime):
				writeError(w, http.StatusConflict, "chat agent has no runtime")
			default:
				slog.Warn("direct chat /new failed", append(logger.RequestAttrs(r), "error", err)...)
				writeError(w, http.StatusInternalServerError, "failed to create new chat session")
			}
			return
		}
		if created.Replayed && created.Acceptance != nil {
			writeJSON(w, http.StatusCreated, *created.Acceptance)
			return
		}
		newSession := created.NewSession
		newSessionID := uuidToString(newSession.ID)
		h.publishChat(protocol.EventChatSessionCreated, workspaceID, "member", userID, newSessionID, map[string]any{
			"session": chatSessionToResponse(newSession),
		})
		if created.HasOpeningMessage {
			h.publishChat(protocol.EventChatMessage, workspaceID, "member", userID, newSessionID, protocol.ChatMessagePayload{
				ChatSessionID: newSessionID,
				MessageID:     uuidToString(created.Message.ID),
				Role:          "user",
				Content:       cmd.Args,
				TaskID:        uuidToString(created.Message.TaskID),
				CreatedAt:     timestampToString(created.Message.CreatedAt),
			})
			if title != "" {
				h.maybeGenerateChatTitleAsync(workspaceID, userID, newSession.ID, title, cmd.Args)
			}
		}
		writeJSON(w, http.StatusCreated, *created.Acceptance)
		return

	case util.ChatCommandCompact:
		if verdict, err := service.AgentReadiness(ctx, h.runtimeLookup(obsmetrics.RuntimeLookupSourceChat), agent); err == nil && verdict.Blocked() {
			h.writeDispatchBlocked(w, http.StatusConflict, verdict.Reason)
			return
		}
		display := "/compact"
		if cmd.Args != "" {
			display = "/compact " + cmd.Args
		}
		h.sendDirectChatWithOptions(w, r, session, agent, userID, workspaceID, actorType, actorID, display, req.Content, attachmentIDs, submissionID, req.Steer, service.DirectChatSendOptions{
			ChatCommand:             string(util.ChatCommandCompact),
			CommandArgs:             cmd.Args,
			UseSubmissionPayload:    true,
			SubmissionContent:       req.Content,
			SubmissionSteer:         req.Steer,
			SupportsControlCommands: req.SupportsControlCommands,
		})
		return

	case util.ChatCommandPlan:
		if verdict, err := service.AgentReadiness(ctx, h.runtimeLookup(obsmetrics.RuntimeLookupSourceChat), agent); err == nil && verdict.Blocked() {
			h.writeDispatchBlocked(w, http.StatusConflict, verdict.Reason)
			return
		}
		display := "/plan"
		if cmd.Args != "" {
			display = "/plan " + cmd.Args
		}
		h.sendDirectChatWithOptions(w, r, session, agent, userID, workspaceID, actorType, actorID, display, req.Content, attachmentIDs, submissionID, req.Steer, service.DirectChatSendOptions{
			ChatCommand:             string(util.ChatCommandPlan),
			CommandArgs:             cmd.Args,
			UseSubmissionPayload:    true,
			SubmissionContent:       req.Content,
			SubmissionSteer:         req.Steer,
			SupportsControlCommands: req.SupportsControlCommands,
		})
		return

	case util.ChatCommandIssue:
		if cmd.Title == "" {
			writeJSON(w, http.StatusCreated, SendChatMessageResponse{
				Command:       "issue_usage",
				CommandOutput: directChatIssueUsageText,
				SupportsQueue: true,
			})
			return
		}
		// Fail-closed project boundary: if this chat session is bound to a
		// project, NEVER strip project_id and create a workspace-public issue
		// when the project is missing, access was revoked for the member or
		// agent owner, or the lookup fails. Reuse the exact visibility and
		// assignee gates from CreateIssue.
		var projectID pgtype.UUID
		if session.ProjectID.Valid {
			if !h.requireProjectVisible(w, r, workspaceID, session.ProjectID, http.StatusNotFound, "project not found") {
				return
			}
			if _, err := h.Queries.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{
				ID:          session.ProjectID,
				WorkspaceID: session.WorkspaceID,
			}); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					writeError(w, http.StatusNotFound, "project not found")
				} else {
					slog.Warn("direct chat /issue: load project failed", append(logger.RequestAttrs(r), "error", err)...)
					writeError(w, http.StatusInternalServerError, "failed to load project")
				}
				return
			}
			if !h.requireAssigneeCanAccessProject(w, r, session.WorkspaceID, pgtype.Text{String: "agent", Valid: true}, session.AgentID, session.ProjectID) {
				return
			}
			projectID = session.ProjectID
		}
		if m, ok := ctxMember(ctx); ok && projectaccess.IsGuestRole(m.Role) && !projectID.Valid {
			writeError(w, http.StatusForbidden, "guests can only create issues inside a project")
			return
		}
		platform, _, _ := middleware.ClientMetadataFromContext(ctx)
		prefix := h.getIssuePrefix(ctx, session.WorkspaceID)
		attachmentMode := attachmentURLModeFromRequest(r)

		var (
			confirmMsg   db.ChatMessage
			confirmBody  string
			createdResp  service.ChatSubmissionResponse
			replayedResp *service.ChatSubmissionResponse
		)
		// Run advisory lock, receipt lookup, issue creation, confirmation
		// message, and receipt storage inside IssueService.Create's SINGLE
		// database transaction (one connection, zero nested pool acquisition).
		_, err := h.IssueService.Create(ctx, service.IssueCreateParams{
			WorkspaceID:   session.WorkspaceID,
			Title:         cmd.Title,
			Description:   pgtype.Text{String: cmd.Description, Valid: cmd.Description != ""},
			Status:        "todo",
			Priority:      "medium",
			AssigneeType:  pgtype.Text{String: "agent", Valid: true},
			AssigneeID:    session.AgentID,
			CreatorType:   "member",
			CreatorID:     parseUUID(userID),
			ProjectID:     projectID,
			AttachmentIDs: attachmentIDs,
		}, service.IssueCreateOpts{
			ActorID:          userID,
			AnalyticsAgentID: uuidToString(session.AgentID),
			Platform:         platform,
			BroadcastPayload: func(iss db.Issue, attachments []db.Attachment, labels []db.IssueLabel) map[string]any {
				payload := issueToResponse(iss, prefix)
				if len(attachments) > 0 {
					attResps := make([]AttachmentResponse, len(attachments))
					for i, a := range attachments {
						attResps[i] = h.attachmentToResponse(a, attachmentMode)
					}
					payload.Attachments = attResps
				}
				labelResponses := labelsToResponse(labels)
				payload.Labels = &labelResponses
				return map[string]any{
					"issue": publicBlockerResponse(payload),
				}
			},
			BeforeCreate: func(txCtx context.Context, qtx *db.Queries) (bool, error) {
				if !submissionID.Valid {
					return false, nil
				}
				existing, lookupErr := service.LockAndLookupDirectChatSubmissionInTx(
					txCtx, qtx, session, parseUUID(userID), req.Content, attachmentIDs, actorType, parseUUID(actorID), submissionID, req.Steer, req.SupportsControlCommands,
				)
				if lookupErr != nil {
					return false, lookupErr
				}
				if existing != nil {
					replayedResp = existing
					return true, nil
				}
				return false, nil
			},
			BeforeCommit: func(txCtx context.Context, qtx *db.Queries, iss db.Issue) error {
				issueID := uuidToString(iss.ID)
				identifier := fmt.Sprintf("%s-%d", prefix, iss.Number)
				confirmBody = fmt.Sprintf("Created issue [%s](mention://issue/%s)", identifier, issueID)
				msgRow, merr := qtx.CreateChatMessage(txCtx, db.CreateChatMessageParams{
					ID:            dbid.NewV7(),
					ChatSessionID: session.ID,
					Role:          "assistant",
					Content:       confirmBody,
					MessageKind:   pgtype.Text{String: protocol.ChatMessageKindCommandResult, Valid: true},
				})
				if merr != nil {
					return fmt.Errorf("persist /issue confirmation message: %w", merr)
				}
				if terr := qtx.TouchChatSession(txCtx, session.ID); terr != nil {
					return fmt.Errorf("touch chat session after /issue: %w", terr)
				}
				if rerr := qtx.MarkChatSessionRead(txCtx, session.ID); rerr != nil {
					return fmt.Errorf("mark chat session read after /issue: %w", rerr)
				}
				confirmMsg = msgRow
				createdResp = service.ChatSubmissionResponse{
					Command:                string(util.ChatCommandIssue),
					CommandOutput:          confirmBody,
					CreatedIssueID:         issueID,
					CreatedIssueIdentifier: identifier,
					MessageID:              uuidToString(msgRow.ID),
					MessageCreatedAt:       timestampToString(msgRow.CreatedAt),
					SupportsQueue:          true,
				}
				if submissionID.Valid {
					if serr := service.StoreDirectChatCommandSubmissionInTx(
						txCtx, qtx, session, parseUUID(userID), req.Content, attachmentIDs, actorType, parseUUID(actorID), submissionID, req.Steer, req.SupportsControlCommands, createdResp,
					); serr != nil {
						return serr
					}
				}
				return nil
			},
		})
		if writeIfFieldTooLong(w, err) {
			return
		}
		if err != nil {
			switch {
			case errors.Is(err, service.ErrChatSubmissionConflict):
				h.writeChatSubmissionError(w, err)
			case errors.Is(err, service.ErrActiveDuplicate):
				writeError(w, http.StatusConflict, "an active issue with this title already exists")
			case errors.Is(err, service.ErrProjectNotFound):
				writeError(w, http.StatusNotFound, "project not found")
			case errors.Is(err, service.ErrProjectArchived):
				writeError(w, http.StatusConflict, "project is archived")
			default:
				slog.Warn("direct chat /issue: create failed", append(logger.RequestAttrs(r), "error", err)...)
				writeError(w, http.StatusInternalServerError, "failed to create issue")
			}
			return
		}
		if replayedResp != nil {
			writeJSON(w, http.StatusCreated, *replayedResp)
			return
		}
		if confirmMsg.ID.Valid {
			h.publishChat(protocol.EventChatMessage, workspaceID, "assistant", uuidToString(session.AgentID), resolvedSessionID, protocol.ChatMessagePayload{
				ChatSessionID: resolvedSessionID,
				MessageID:     uuidToString(confirmMsg.ID),
				Role:          "assistant",
				Content:       confirmBody,
				MessageKind:   protocol.ChatMessageKindCommandResult,
				CreatedAt:     timestampToString(confirmMsg.CreatedAt),
			})
		}
		writeJSON(w, http.StatusCreated, createdResp)
		return
	}
}

// sendDirectChatWithOptions runs the normal direct-chat turn pipeline with
// explicit DirectChatSendOptions (used by /clear <msg>, /compact, /plan).
func (h *Handler) sendDirectChatWithOptions(
	w http.ResponseWriter,
	r *http.Request,
	session db.ChatSession,
	agent db.Agent,
	userID, workspaceID, actorType, actorID string,
	content, rawSubmittedContent string,
	attachmentIDs []pgtype.UUID,
	submissionID pgtype.UUID,
	rawSteer bool,
	opts service.DirectChatSendOptions,
) {
	ctx := r.Context()
	hadUserMessage := true
	if existed, err := h.Queries.ChatSessionHasPublicUserMessage(ctx, session.ID); err == nil {
		hadUserMessage = existed
	}
	channelBacked := false
	channelSourceKnown := true
	if !hadUserMessage {
		if _, err := h.Queries.GetChannelChatSessionBindingBySessionAny(ctx, session.ID); err == nil {
			channelBacked = true
		} else if !errors.Is(err, pgx.ErrNoRows) {
			channelSourceKnown = false
		}
	}

	// Pass submissionID directly into SendDirectChatMessageWithOptions so the
	// chat_session row lock, receipt lookup, turn persistence, and receipt
	// insert all execute atomically inside one transaction.
	sent, err := h.TaskService.SendDirectChatMessageWithOptions(
		ctx, session, agent, parseUUID(userID), content, attachmentIDs, actorType, parseUUID(actorID), submissionID, false, opts,
	)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrChatSubmissionConflict):
			h.writeChatSubmissionError(w, err)
		case errors.Is(err, service.ErrChatSessionNotFound):
			writeError(w, http.StatusNotFound, "chat session not found")
		case errors.Is(err, service.ErrChatSessionArchived):
			writeError(w, http.StatusConflict, "chat session is archived")
		case errors.Is(err, service.ErrChatTaskAgentArchived):
			writeError(w, http.StatusConflict, "chat agent is archived")
		case errors.Is(err, service.ErrChatTaskAgentNoRuntime):
			writeError(w, http.StatusConflict, "chat agent has no runtime")
		default:
			slog.Warn("send chat command message failed", append(logger.RequestAttrs(r), "error", err)...)
			writeError(w, http.StatusInternalServerError, "failed to send chat message")
		}
		return
	}
	if sent.Replayed && sent.Acceptance != nil {
		writeJSON(w, http.StatusCreated, *sent.Acceptance)
		return
	}

	resolvedSessionID := uuidToString(session.ID)
	if sent.ContextResetMessage != nil {
		h.publishChat(protocol.EventChatMessage, workspaceID, "assistant", uuidToString(session.AgentID), resolvedSessionID, protocol.ChatMessagePayload{
			ChatSessionID: resolvedSessionID,
			MessageID:     uuidToString(sent.ContextResetMessage.ID),
			Role:          "assistant",
			Content:       "",
			MessageKind:   protocol.ChatMessageKindContextReset,
			CreatedAt:     timestampToString(sent.ContextResetMessage.CreatedAt),
		})
	}

	msg := sent.Message
	task := sent.Task
	var boundAttachmentIDs []string
	if len(attachmentIDs) > 0 {
		boundAttachmentIDs = make([]string, 0, len(sent.BoundAttachmentIDs))
		for _, id := range sent.BoundAttachmentIDs {
			boundAttachmentIDs = append(boundAttachmentIDs, uuidToString(id))
		}
	}

	taskContext := h.TaskService.AnalyticsContextForTask(ctx, task)
	platform, _, _ := middleware.ClientMetadataFromContext(ctx)
	obsmetrics.RecordEvent(h.Analytics, h.Metrics, analytics.ChatMessageSent(
		userID, workspaceID, resolvedSessionID, uuidToString(task.ID),
		uuidToString(session.AgentID), taskContext.RuntimeMode, taskContext.Provider, platform,
	))

	h.publishChat(protocol.EventChatMessage, workspaceID, "member", userID, resolvedSessionID, protocol.ChatMessagePayload{
		ChatSessionID: resolvedSessionID,
		MessageID:     uuidToString(msg.ID),
		Role:          "user",
		Content:       content,
		TaskID:        uuidToString(msg.TaskID),
		CreatedAt:     timestampToString(msg.CreatedAt),
	})

	currentTitle := session.Title
	if sent.InitialTitle != "" {
		currentTitle = sent.InitialTitle
		h.ChannelChatTitleInitialized(session.WorkspaceID, session.CreatorID, session.ID, sent.InitialTitle)
	}
	if shouldGenerateFirstMessageTitle(hadUserMessage, currentTitle, sent.InitialTitle, channelBacked, channelSourceKnown) {
		h.maybeGenerateChatTitleAsync(workspaceID, userID, session.ID, currentTitle, content)
	}

	resp := SendChatMessageResponse{
		Command:          opts.ChatCommand,
		MessageID:        uuidToString(msg.ID),
		TaskID:           uuidToString(task.ID),
		SupportsQueue:    true,
		Queued:           sent.Queued,
		Steered:          sent.Steered,
		MessageTaskID:    uuidToString(msg.TaskID),
		MessageCreatedAt: timestampToString(msg.CreatedAt),
		CreatedAt:        timestampToString(task.CreatedAt),
		AttachmentIDs:    boundAttachmentIDs,
	}
	if sent.Acceptance != nil {
		resp = *sent.Acceptance
	}
	_ = rawSubmittedContent
	_ = rawSteer
	writeJSON(w, http.StatusCreated, resp)
}

// taskContextResetID extracts the context_reset_id epoch stamped on a chat
// task's JSON context (empty string for turns before any /clear or /compact).
func taskContextResetID(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var meta struct {
		ContextResetID string `json:"context_reset_id"`
	}
	if json.Unmarshal(raw, &meta) != nil {
		return ""
	}
	return meta.ContextResetID
}

// applyChatCommandPromptContext augments a claimed direct-chat task's prompt
// message for /compact, /plan, and post-compaction fresh-session handoffs.
// Applied server-side in ClaimNextTask so every provider and already-installed
// daemon gets identical behavior with zero coordinated rollout.
func (h *Handler) applyChatCommandPromptContext(
	ctx context.Context,
	task *db.AgentTaskQueue,
	chatSessionID pgtype.UUID,
	parts []string,
	hasPriorSession bool,
) string {
	message := strings.Join(parts, "\n\n")
	if task == nil || len(task.Context) == 0 {
		return message
	}
	var meta struct {
		ChatCommand         string `json:"chat_command"`
		ChatCommandArgs     string `json:"chat_command_args"`
		CompactedFromTaskID string `json:"compacted_from_task_id"`
		ContextResetID      string `json:"context_reset_id"`
	}
	if json.Unmarshal(task.Context, &meta) != nil {
		return message
	}

	// Defense-in-depth for multi-message batches (e.g., crash-recovered IM
	// channel bursts where an earlier plain message was sealed into the same
	// batch as a trailing /plan or /compact command): only replace the command
	// message itself, keeping any non-command messages ahead of it intact.
	var nonCommandParts []string
	if meta.ChatCommand == string(util.ChatCommandCompact) || meta.ChatCommand == string(util.ChatCommandPlan) {
		for _, p := range parts {
			if cmd, ok := util.ParseChatControlCommand(p); ok && string(cmd.Kind) == meta.ChatCommand {
				continue
			}
			if strings.TrimSpace(p) != "" {
				nonCommandParts = append(nonCommandParts, p)
			}
		}
	}

	out := message
	switch meta.ChatCommand {
	case string(util.ChatCommandCompact):
		focusLine := ""
		if strings.TrimSpace(meta.ChatCommandArgs) != "" {
			focusLine = "\nFocus especially on: " + strings.TrimSpace(meta.ChatCommandArgs)
		}
		out = "[Conversation Compaction Request]\n" +
			"The user ran `/compact` to compress this conversation before starting a fresh context window. " +
			"Produce a concise, information-dense handoff summary capturing: (1) core goal, (2) key decisions & constraints, " +
			"(3) relevant files, issues, or artifacts, and (4) current state & immediate next steps. " +
			"Do not execute tools or modify files — output only the compacted summary." + focusLine
		if len(nonCommandParts) > 0 {
			out = strings.Join(nonCommandParts, "\n\n") + "\n\n" + out
		}
	case string(util.ChatCommandPlan):
		taskText := strings.TrimSpace(meta.ChatCommandArgs)
		if taskText == "" {
			out = "[Plan Mode]\n" +
				"The user switched to planning mode (`/plan`). Review the current conversation and propose a clear, concrete step-by-step plan covering architecture, trade-offs, and open questions. " +
				"Do NOT edit files, run mutating commands, or create PRs until the user approves the plan."
		} else {
			out = "[Plan Mode]\n" +
				"The user invoked `/plan`. Analyze the request below and produce a clear, concrete step-by-step plan covering architecture, key trade-offs, and open questions. " +
				"Do NOT edit files, run mutating commands, or create PRs until the user approves the plan.\n\n" + taskText
		}
		if len(nonCommandParts) > 0 {
			out = strings.Join(nonCommandParts, "\n\n") + "\n\n" + out
		}
	}

	// Inject the compacted summary ONLY when this turn is starting a fresh
	// provider session (no prior session exists in this reset epoch yet).
	// Resolving via ContextResetID guarantees retries, queue removals, and
	// "Send Now" prioritization all hand the summary to whichever turn opens
	// the fresh post-compaction session, without ever re-injecting it once a
	// new session ID has been established.
	if !hasPriorSession && h.Queries != nil {
		var srcTaskID pgtype.UUID
		if meta.CompactedFromTaskID != "" {
			if parsed, err := util.ParseUUID(meta.CompactedFromTaskID); err == nil {
				srcTaskID = parsed
			}
		} else if meta.ContextResetID != "" {
			if resetID, err := util.ParseUUID(meta.ContextResetID); err == nil {
				if divider, err := h.Queries.GetChatMessage(ctx, resetID); err == nil &&
					divider.ChatSessionID == chatSessionID &&
					divider.MessageKind == protocol.ChatMessageKindContextReset &&
					matchesTaskChannelContextRevision(divider.ChannelContextRevision, task.ChannelContextRevision) &&
					divider.TaskID.Valid {
					srcTaskID = divider.TaskID
				}
			}
		}
		if srcTaskID.Valid {
			if summary, err := h.Queries.GetChatAssistantReplyByTask(ctx, db.GetChatAssistantReplyByTaskParams{
				ChatSessionID:          chatSessionID,
				TaskID:                 srcTaskID,
				ChannelContextRevision: task.ChannelContextRevision,
			}); err == nil && strings.TrimSpace(summary) != "" {
				out = "[Compacted context from earlier in this conversation]\n" +
					strings.TrimSpace(summary) +
					"\n[End of compacted context]\n\n" + out
			}
		}
	}
	return out
}

func matchesTaskChannelContextRevision(rowRev, taskRev pgtype.Int8) bool {
	if !taskRev.Valid {
		return !rowRev.Valid
	}
	if rowRev.Valid {
		return rowRev.Int64 == taskRev.Int64
	}
	return taskRev.Int64 == 1
}
