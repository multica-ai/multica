package handler

import (
	"context"
	"slices"
	"testing"
)

// insertAccessTestAgent creates a user agent with the given owner and
// permission mode; targets are agent_invocation_target (type, id) pairs.
func insertAccessTestAgent(t *testing.T, name, ownerID, permissionMode string, archived bool, targets ...[2]string) string {
	t.Helper()
	ctx := context.Background()
	var agentID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent (
			workspace_id, name, description, runtime_mode, runtime_config,
			runtime_id, visibility, permission_mode, max_concurrent_tasks, owner_id,
			instructions, custom_env, custom_args, archived_at
		)
		VALUES ($1, $2, '', 'cloud', '{}'::jsonb, $3, 'private', $4, 1, $5, '', '{}'::jsonb, '[]'::jsonb,
		        CASE WHEN $6 THEN now() END)
		RETURNING id
	`, testWorkspaceID, name, handlerTestRuntimeID(t), permissionMode, ownerID, archived).Scan(&agentID); err != nil {
		t.Fatalf("create agent %s: %v", name, err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent_invocation_target WHERE agent_id = $1`, agentID)
		testPool.Exec(context.Background(), `DELETE FROM agent WHERE id = $1`, agentID)
	})
	for _, target := range targets {
		if _, err := testPool.Exec(ctx, `
			INSERT INTO agent_invocation_target (agent_id, target_type, target_id) VALUES ($1, $2, $3)
		`, agentID, target[0], target[1]); err != nil {
			t.Fatalf("add %s target to %s: %v", target[0], name, err)
		}
	}
	return agentID
}

// Each actor sees exactly the agents the visibility rules allow, archived ones
// included, from the narrow visibility rows.
func TestAccessibleAgentIDsVisibility(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	privateOther, ownerID, memberID := privateAgentTestFixture(t)
	sharedWithWorkspace := insertAccessTestAgent(t, "access-shared-workspace", ownerID, "public_to", false, [2]string{"workspace", testWorkspaceID})
	sharedWithOther := insertAccessTestAgent(t, "access-shared-other", ownerID, "public_to", false, [2]string{"member", ownerID})
	ownPrivate := insertAccessTestAgent(t, "access-own-private", memberID, "private", false)
	archivedShared := insertAccessTestAgent(t, "access-archived-shared", ownerID, "public_to", true, [2]string{"workspace", testWorkspaceID})
	fixture := []string{privateOther, sharedWithWorkspace, sharedWithOther, ownPrivate, archivedShared}

	for _, tc := range []struct {
		name                     string
		actorType, actorID, role string
		want                     []string
	}{
		{name: "plain member", actorType: "member", actorID: memberID, role: "member",
			want: []string{sharedWithWorkspace, ownPrivate, archivedShared}},
		{name: "workspace owner", actorType: "member", actorID: testUserID, role: "owner", want: fixture},
		{name: "agent", actorType: "agent", actorID: sharedWithWorkspace, role: "member", want: fixture},
	} {
		t.Run(tc.name, func(t *testing.T) {
			allowed, ok := testHandler.accessibleAgentIDs(context.Background(), testWorkspaceID, tc.actorType, tc.actorID, tc.role)
			if !ok {
				t.Fatal("accessibleAgentIDs failed")
			}
			var got []string
			for _, id := range fixture {
				if _, ok := allowed[id]; ok {
					got = append(got, id)
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("visible fixture agents = %v, want %v", got, tc.want)
			}
		})
	}
}
