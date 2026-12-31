package agentinvoke

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Allowed is the shared invocation decision for request and queue-write gates.
// It fails closed: a check that could not be completed is a refusal.
func Allowed(ctx context.Context, q *db.Queries, agent db.Agent, actorType, actorID, originatorUserID, workspaceID string) bool {
	allowed, err := Check(ctx, q, agent, actorType, actorID, originatorUserID, workspaceID)
	return err == nil && allowed
}

// Check is Allowed for callers that act on a refusal for good, and so must not
// take a failed lookup for one.
func Check(ctx context.Context, q *db.Queries, agent db.Agent, actorType, actorID, originatorUserID, workspaceID string) (bool, error) {
	effectiveUser := actorID
	if actorType != "member" {
		// agent / system: never trust the immediate principal, only the
		// resolved human originator at the top of the chain.
		effectiveUser = originatorUserID
	}

	isWorkspaceMember := false
	if effectiveUser != "" {
		m, err := member(ctx, q, effectiveUser, workspaceID)
		if errors.Is(err, pgx.ErrNoRows) {
			// The human behind the chain has left the workspace. Nothing
			// they started may trigger new runs, including a server-side
			// replay of comments their agent posted while they were a
			// member, so the workspace-internal exception below must not
			// stand in for them.
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("load member: %w", err)
		}
		// Guests never run agents (MUL-9420), not even one they owned
		// before becoming a guest.
		if projectaccess.IsGuestRole(m.Role) {
			return false, nil
		}
		isWorkspaceMember = true
	}

	// The agent owner may always invoke their own agent.
	if effectiveUser != "" && util.UUIDToString(agent.OwnerID) == effectiveUser {
		return true, nil
	}

	if agent.PermissionMode != "public_to" {
		// private (or any unknown mode) is deny-by-default: no admin bypass,
		// no A2A bypass. Only the owner branch above passes.
		return false, nil
	}

	targets, err := q.ListAgentInvocationTargets(ctx, agent.ID)
	if err != nil {
		return false, fmt.Errorf("list invocation targets: %w", err)
	}

	// Agents and system triggers are workspace-internal principals: a
	// workspace target admits them even when no human originator resolved.
	// This is a DELIBERATE, product-approved exception (MUL-3963): webhook /
	// system / workspace-wide automation must be able to trigger a
	// `public_to workspace` agent even though there is no human at the top of
	// the chain. It is scoped tightly — it ONLY relaxes the *workspace* target.
	// member/team targets still require a resolved human originator to match,
	// so an unattributed agent/system trigger FAILS CLOSED against a
	// member-/team-scoped private-ish allow-list and can never smuggle itself
	// onto someone's specific-people grant.
	workspaceBroad := actorType == "agent" || actorType == "system"

	for _, t := range targets {
		switch t.TargetType {
		case "workspace":
			if isWorkspaceMember || workspaceBroad {
				return true, nil
			}
		case "member":
			// Requires a resolved human. agent/system triggers with no
			// originator (effectiveUser == "") never match here — fail closed.
			if effectiveUser != "" && util.UUIDToString(t.TargetID) == effectiveUser {
				return true, nil
			}
		case "team":
			// Reserved: team membership does not exist yet in V1, so team
			// targets never admit anyone (also fail-closed for system/agent).
		}
	}
	return false, nil
}

func member(ctx context.Context, q *db.Queries, userID, workspaceID string) (db.Member, error) {
	user, err := util.ParseUUID(userID)
	if err != nil {
		return db.Member{}, err
	}
	workspace, err := util.ParseUUID(workspaceID)
	if err != nil {
		return db.Member{}, err
	}
	m, err := q.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{UserID: user, WorkspaceID: workspace})
	if err != nil {
		return m, err
	}
	// A machine credential authenticates as its owner; its role is capped at
	// what the people behind it could do.
	return middleware.CapMachineRole(ctx, q, m)
}
