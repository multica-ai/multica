package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// ErrAgentLeadsSquad refuses to delete an agent that a squad still names as
// its leader. It stands in for squad.leader_id's ON DELETE RESTRICT, so the
// delete fails instead of leaving the squad pointing at nothing.
var ErrAgentLeadsSquad = errors.New("agent still leads a squad")

// deleteAgentBuilderCarrier deletes the hidden carrier agent of a Builder
// session whose session has just been deleted. Any other agent is left alone:
// only a kind = 'system' agent with an agent_builder system key is a carrier.
func deleteAgentBuilderCarrier(ctx context.Context, qtx *db.Queries, agentID pgtype.UUID, out *ChatSessionDeletion) error {
	if _, err := qtx.LockAgentBuilderCarrierForDelete(ctx, agentID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	}
	return deleteSystemAgents(ctx, qtx, []pgtype.UUID{agentID}, out)
}

// deleteSystemAgents deletes system agents and every row keyed by them, in the
// caller's transaction. Only system agents (Builder carriers) are ever hard
// deleted outside workspace teardown; user agents are archived or unbound.
//
// The caller holds each agent FOR UPDATE, which every write naming an agent
// conflicts with: task writes take FOR KEY SHARE on it (lock_task_owner_rows),
// and so do CreateChatSession and AddAgentSkill. So nothing new can reference
// these agents before the delete commits, and what this finds is complete.
//
// No foreign key does any of this (MUL-11575):
//   - squad.leader_id was RESTRICT: an agent that leads a squad is refused;
//   - its chat sessions go through the chat session delete. A Builder carrier
//     has none left here: its own session was deleted first, and chats cannot
//     be started with a system agent (GetAgentInWorkspace is kind = 'user');
//   - its tasks, with their messages, usage and tokens, go through the shared
//     task sweep (DeleteOwnerTasks), as an issue's do;
//   - agent_skill, daemon_connection and task_token rows that name it
//     directly go with the agent rows (DeleteSystemAgents).
//
// lark_installation.agent_id needs nothing: no code has written that table
// since migration 124 moved installations to channel_installation, and system
// agents only exist since migration 163 (TestNoCodeWritesLegacyLarkTables).
func deleteSystemAgents(ctx context.Context, qtx *db.Queries, agentIDs []pgtype.UUID, out *ChatSessionDeletion) error {
	if len(agentIDs) == 0 {
		return nil
	}
	led, err := qtx.CountSquadsLedByAgents(ctx, agentIDs)
	if err != nil {
		return fmt.Errorf("check squad leaders: %w", err)
	}
	if led > 0 {
		return fmt.Errorf("%w: %d squad(s)", ErrAgentLeadsSquad, led)
	}

	sessions, err := qtx.ListChatSessionsByAgents(ctx, agentIDs)
	if err != nil {
		return fmt.Errorf("list agent chat sessions: %w", err)
	}
	for _, session := range sessions {
		deleted, err := deleteChatSession(ctx, qtx, session, deleteWithAgent)
		if errors.Is(err, ErrChatSessionAlreadyDeleted) {
			continue
		}
		if err != nil {
			return fmt.Errorf("delete agent chat session: %w", err)
		}
		out.add(deleted)
	}

	for _, agentID := range agentIDs {
		if err := DeleteOwnerTasks(ctx, qtx, AgentTasks, agentID); err != nil {
			return err
		}
	}
	return qtx.DeleteSystemAgents(ctx, agentIDs)
}

// deleteRuntimeSystemAgents deletes the system agents bound to a runtime that
// is being torn down. The caller has already locked their chat sessions
// (LockRuntimeTeardowns, or the retirement/GC gate): sessions before agents is the order
// Builder sends and runtime switches use.
func deleteRuntimeSystemAgents(ctx context.Context, qtx *db.Queries, runtimeID pgtype.UUID, out *ChatSessionDeletion) error {
	agentIDs, err := qtx.LockSystemAgentsByRuntime(ctx, runtimeID)
	if err != nil {
		return fmt.Errorf("lock system agents: %w", err)
	}
	return deleteSystemAgents(ctx, qtx, agentIDs, out)
}
