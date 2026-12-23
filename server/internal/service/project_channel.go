package service

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// EnqueueProjectReplyTx shares the chat session's FIFO but never resumes a
// different member's provider conversation. The caller supplies public context.
func (s *TaskService) EnqueueProjectReplyTx(ctx context.Context, q *db.Queries, session db.ChatSession, caller pgtype.UUID, agent db.Agent) (db.AgentTaskQueue, error) {
	// Attribute the request without even loading the member's personal apps.
	prepared, err := s.prepareChatAttribution(ctx, q, agent, caller)
	if err != nil {
		return db.AgentTaskQueue{}, err
	}
	return s.enqueueChatTaskTx(ctx, q, session, caller, true, 0, false, pgtype.UUID{}, 0, prepared)
}

// NewProjectTopic starts an isolated public thread. The initiating user
// authorizes this turn only and never owns the thread.
func NewProjectTopic(ctx context.Context, q *db.Queries, p db.Project, user pgtype.UUID) (db.ChatSession, error) {
	if _, err := q.GetAgentForClaimUpdate(ctx, p.LeadAgentID); err != nil {
		return db.ChatSession{}, err
	}
	return q.CreateChatSession(ctx, db.CreateChatSessionParams{IsProjectChannel: true, WorkspaceID: p.WorkspaceID, ProjectID: p.ID, CreatorID: user, AgentID: p.LeadAgentID, Title: p.Title})
}
