package handler

import (
	"context"
	"errors"
	"testing"
)

// TestApplySquadMemberEnv_ReadFailureDoesNotFallBackToAgentEnv pins the
// difference between "this agent is not a member of that squad" and "the
// member row could not be read". Only the former may keep the agent's own
// env: when a squad exists to give an agent different credentials, a
// transient read error must reach the claim as a failure instead of
// launching the run on the agent's global ones.
func TestApplySquadMemberEnv_ReadFailureDoesNotFallBackToAgentEnv(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := newSquadMemberEnvClaimFixture(t, "member env read failure")
	squadID := fx.addSquad(t, "read failure squad", `{"SHARED":"member"}`)
	// A squad the agent leads but has no member row in: the lookup finds
	// nothing, which is the only case that may fall back silently.
	emptySquadID := dbfx.Squad(t, "read failure empty squad", fx.AgentID)

	agent, err := testHandler.Queries.GetAgent(context.Background(), parseUUID(fx.AgentID))
	if err != nil {
		t.Fatalf("get agent: %v", err)
	}

	payload := &TaskAgentData{CustomEnv: map[string]string{"SHARED": "agent"}}
	if err := testHandler.applySquadMemberEnv(context.Background(), parseUUID(emptySquadID), agent, payload); err != nil {
		t.Fatalf("non-member lookup returned %v, want nil", err)
	}
	if payload.CustomEnv["SHARED"] != "agent" {
		t.Fatalf("non-member lookup changed the payload env: %v", payload.CustomEnv)
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	payload = &TaskAgentData{CustomEnv: map[string]string{"SHARED": "agent"}}
	err = testHandler.applySquadMemberEnv(canceled, parseUUID(squadID), agent, payload)
	var loadErr *squadMemberEnvLoadError
	if !errors.As(err, &loadErr) {
		t.Fatalf("read failure returned %v, want a squadMemberEnvLoadError", err)
	}
	if payload.CustomEnv["SHARED"] != "agent" {
		t.Fatalf("read failure changed the payload env: %v", payload.CustomEnv)
	}
}
