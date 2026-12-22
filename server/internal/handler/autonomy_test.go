package handler

import (
	"context"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"testing"
)

func TestAutonomyConsent(t *testing.T) {
	if testHandler == nil {
		t.Skip("database unavailable")
	}
	h, _ := newWorkbenchHandler(t, true)
	ctx := context.Background()
	b := book{parseUUID(testWorkspaceID), "agent", parseUUID(createHandlerTestAgent(t, "Approval", []byte("[]")))}
	user := parseUUID(testUserID)
	defer testPool.Exec(ctx, "DELETE FROM notebook_preference WHERE subject_id=$1", b.id)
	defer testPool.Exec(ctx, "DELETE FROM action_consent WHERE subject_id=$1", b.id)
	task := db.AgentTaskQueue{AgentID: b.id, ID: user}
	send := func(s string) bool { return h.AppAutonomy(ctx, b.ws, task, user, "send", "Mail", []byte(s)) }
	create := func() bool {
		return h.permit(ctx, b.ws, task, user, writeCategory("POST", "/api/issues"), "Create", nil)
	}
	if !create() || send("first") {
		t.Fatal("balanced")
	}
	reqs, e := h.consents(ctx, b, user)
	if e != nil || len(reqs) != 1 {
		t.Fatal(reqs, e)
	}
	c := bookChange{Action: "approve", ID: reqs[0].ID}
	if h.decide(ctx, b, b.id, c) == nil || h.decide(ctx, b, user, c) != nil {
		t.Fatal("wrong approver")
	}
	if send("different") || !send("first") || send("first") {
		t.Fatal("approval must match exactly and be single-use")
	}
	if h.savePolicy(ctx, b, bookChange{Mode: "full", Grants: []string{"send"}}) != nil || !send("first") || h.AppAutonomy(ctx, b.ws, task, user, "delete", "Mail", nil) {
		t.Fatal("grant limits")
	}
	if h.savePolicy(ctx, b, bookChange{Mode: "cautious"}) != nil || send("first") || create() {
		t.Fatal("revoked")
	}
	if h.savePolicy(ctx, b, bookChange{Mode: "full", Grants: []string{"anything"}}) == nil {
		t.Fatal("unknown grant accepted")
	}
	task.SquadID = user
	squad := book{b.ws, "squad", user}
	defer testPool.Exec(ctx, "DELETE FROM notebook_preference WHERE kind='squad' AND subject_id=$1", user)
	defer testPool.Exec(ctx, "DELETE FROM action_consent WHERE kind='squad' AND subject_id=$1", user)
	if h.savePolicy(ctx, squad, bookChange{Mode: "cautious"}) != nil || create() {
		t.Fatal("squad restriction")
	}
}
