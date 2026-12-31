package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/inbox"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Instructions decide what an agent does on its machine, so on one that asks
// for two-step verification only a verified person changes them. A run cannot
// verify. Its change is stored, and the person behind the run confirms or
// rejects it from their Inbox (MUL-12583).
//
// What they read is what takes effect: a stored change is never edited, a newer
// one replaces it under a new id, and it applies only to the instructions it
// was written against.

const inboxTypeInstructionChangeRequested = "instruction_change_requested"

var (
	// ErrInstructionChangeGone: it was decided, replaced or a day old.
	ErrInstructionChangeGone = errors.New("instruction change is no longer waiting")
	// ErrInstructionsChanged: the agent's instructions are no longer the ones
	// the change was written against.
	ErrInstructionsChanged = errors.New("the agent's instructions changed since")
	// ErrAgentMoved: the agent is not on the runtime the caller was checked for.
	ErrAgentMoved = errors.New("the agent moved to another runtime")
)

// SubmitInstructionChange stores what a run wants an agent's instructions to
// be and asks userID, the person behind the run, to confirm it.
func (s *TaskService) SubmitInstructionChange(ctx context.Context, agent db.Agent, run db.AgentTaskQueue, userID pgtype.UUID, instructions string) (db.AgentInstructionChange, error) {
	var change db.AgentInstructionChange
	var announce inbox.Deferred
	err := s.withAgentLocked(ctx, agent, func(q *db.Queries, current db.Agent) error {
		replaced, err := q.ListInstructionChangeIDs(ctx, db.ListInstructionChangeIDsParams{AgentID: agent.ID, UserID: userID})
		if err != nil {
			return err
		}
		if _, err := takeInstructionChanges(ctx, q, &announce, replaced); err != nil {
			return err
		}
		change, err = q.CreateInstructionChange(ctx, db.CreateInstructionChangeParams{
			WorkspaceID: agent.WorkspaceID, AgentID: agent.ID, UserID: userID,
			SubmittedByAgentID: run.AgentID, SubmittedByTaskID: run.ID,
			BaseInstructions: current.Instructions, Instructions: instructions,
		})
		if err != nil {
			return err
		}
		// Strings only: clients read details as a string map.
		details, _ := json.Marshal(map[string]string{
			"change_id": util.UUIDToString(change.ID),
			"agent_id":  util.UUIDToString(agent.ID),
		})
		_, delivered, err := inbox.Deliver(ctx, q, &announce, inbox.Notification{Params: db.CreateInboxItemParams{
			ID:            dbid.NewV7(),
			WorkspaceID:   agent.WorkspaceID,
			RecipientType: "member",
			RecipientID:   userID,
			Type:          inboxTypeInstructionChangeRequested,
			Severity:      "action_required",
			// For clients that do not know the type yet.
			Title:     "Confirm new instructions for " + agent.Name,
			Body:      pgtype.Text{String: "An agent run changed the instructions of " + agent.Name + ". Review and confirm the change in the Multica web app or an up-to-date desktop app within 24 hours.", Valid: true},
			ActorType: pgtype.Text{String: "agent", Valid: true},
			ActorID:   run.AgentID,
			Details:   details,
		}})
		if err == nil && !delivered {
			err = errors.New("the person cannot be notified")
		}
		return err
	})
	if err != nil {
		return db.AgentInstructionChange{}, fmt.Errorf("submit instruction change: %w", err)
	}
	announce.Flush(s.Bus)
	return change, nil
}

// ConfirmInstructionChange makes a stored change the agent's instructions. The
// caller has checked that its person may do this on runtimeID.
func (s *TaskService) ConfirmInstructionChange(ctx context.Context, change db.AgentInstructionChange, agent db.Agent) (db.Agent, error) {
	var updated db.Agent
	var announce inbox.Deferred
	err := s.withAgentLocked(ctx, agent, func(q *db.Queries, current db.Agent) error {
		taken, err := takeInstructionChanges(ctx, q, &announce, []pgtype.UUID{change.ID})
		switch {
		case err != nil:
			return err
		case taken == 0:
			return ErrInstructionChangeGone
		case current.RuntimeID != agent.RuntimeID:
			return ErrAgentMoved
		case current.Instructions != change.BaseInstructions:
			return ErrInstructionsChanged
		}
		updated, err = q.UpdateAgent(ctx, db.UpdateAgentParams{
			ID: agent.ID, Instructions: pgtype.Text{String: change.Instructions, Valid: true},
		})
		return err
	})
	if err != nil {
		return db.Agent{}, fmt.Errorf("confirm instruction change: %w", err)
	}
	announce.Flush(s.Bus)
	return updated, nil
}

// RejectInstructionChange drops a stored change.
func (s *TaskService) RejectInstructionChange(ctx context.Context, id pgtype.UUID) error {
	_, err := takeInstructionChanges(ctx, s.Queries, s.Bus, []pgtype.UUID{id})
	return err
}

// ExpireInstructionChanges drops changes nobody decided on for a day. It
// returns how many.
func (s *TaskService) ExpireInstructionChanges(ctx context.Context) (int, error) {
	ids, err := s.Queries.ListExpiredInstructionChangeIDs(ctx, expiredHoldBatch)
	if err != nil {
		return 0, fmt.Errorf("list expired instruction changes: %w", err)
	}
	return takeInstructionChanges(ctx, s.Queries, s.Bus, ids)
}

// withAgentLocked runs fn in a transaction that holds the agent's row, so
// changes to one agent are submitted and confirmed one at a time.
func (s *TaskService) withAgentLocked(ctx context.Context, agent db.Agent, fn func(q *db.Queries, current db.Agent) error) error {
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := s.Queries.WithTx(tx)
	// Workspace, then agent: the order UpdateAgent and workspace deletion use.
	if _, err := q.LockWorkspaceForChatSessionCreate(ctx, agent.WorkspaceID); err != nil {
		return err
	}
	current, err := q.GetAgentForUpdate(ctx, agent.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrInstructionChangeGone
	}
	if err != nil {
		return err
	}
	if err := fn(q, current); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// takeInstructionChanges ends stored changes, archives the Inbox rows that
// asked about them and tells their people's clients.
func takeInstructionChanges(ctx context.Context, q *db.Queries, pub inbox.Publisher, ids []pgtype.UUID) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	taken, err := q.TakeInstructionChanges(ctx, ids)
	if err != nil {
		return 0, fmt.Errorf("end instruction changes: %w", err)
	}
	for _, change := range taken {
		userID := util.UUIDToString(change.UserID)
		pub.Publish(events.Event{
			Type:        protocol.EventInboxBatchArchived,
			WorkspaceID: util.UUIDToString(change.WorkspaceID),
			ActorType:   "member",
			ActorID:     userID,
			Payload:     map[string]any{"recipient_id": userID, "count": int64(1)},
		})
	}
	return len(taken), nil
}
