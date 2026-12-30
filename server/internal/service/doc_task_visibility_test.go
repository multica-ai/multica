package service

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// docRunMayPostOn restates in Go the rule CancelAgentTasksByDocExceptOriginator
// applies in SQL when a doc becomes private. The fallback reply relies on the
// two agreeing: a run the reclaim leaves running may post, a run it cancels
// may not. Each case runs both against the same rows.
func TestDocRunMayPostOnMatchesReclaimCancel(t *testing.T) {
	pool := sharedTestPool(t)
	ctx := t.Context()
	suffix := uuid.NewString()
	fx := testutil.New(pool, "", "")
	alice := fx.User(t, "Alice", "alice-may-post-"+suffix+"@example.test")
	bob := fx.User(t, "Bob", "bob-may-post-"+suffix+"@example.test")
	fx.WorkspaceID = fx.Workspace(t, "doc may post", "doc-may-post-"+suffix)
	fx.UserID = alice
	fx.Member(t, fx.WorkspaceID, alice, "member")
	fx.Member(t, fx.WorkspaceID, bob, "member")
	runtime := fx.Runtime(t, "may-post-rt")
	agents := map[string]string{
		"alice":  fx.Agent(t, "Alice Bot", runtime),
		"bob":    fx.Agent(t, "Bob Bot", runtime, testutil.Cols{"owner_id": bob}),
		"nobody": fx.Agent(t, "Shared Bot", runtime, testutil.Cols{"owner_id": nil}),
	}
	users := map[string]any{"alice": alice, "bob": bob, "nobody": nil}
	docID := fx.Insert(t, "doc", testutil.Cols{
		"workspace_id": fx.WorkspaceID, "title": "shared",
		"created_by_type": "member", "created_by_id": alice, "updated_by_type": "member", "updated_by_id": alice,
	})

	cases := []struct {
		name, originator, agent string
		mayPost                 bool
	}{
		{"owner on own agent", "alice", "alice", true},
		{"owner on unowned agent", "alice", "nobody", true},
		{"owner on another member's agent", "alice", "bob", false},
		{"another member on the owner's agent", "bob", "alice", false},
		{"another member on own agent", "bob", "bob", false},
		{"no originator", "nobody", "alice", false},
	}
	taskCase := map[string]int{}
	for i, c := range cases {
		id := fx.Task(t, agents[c.agent], testutil.Cols{
			"doc_id": docID, "runtime_id": runtime, "status": "running", "originator_user_id": users[c.originator],
			"accountable_user_id": users[c.originator],
		})
		taskCase[id] = i
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	q := db.New(pool).WithTx(tx)
	wsUUID, docUUID, aliceUUID := util.MustParseUUID(fx.WorkspaceID), util.MustParseUUID(docID), util.MustParseUUID(alice)
	doc, err := q.MoveDoc(ctx, db.MoveDocParams{ID: docUUID, WorkspaceID: wsUUID, Visibility: "private", OwnerID: aliceUUID})
	if err != nil {
		t.Fatal(err)
	}
	cancelled, err := q.CancelAgentTasksByDocExceptOriginator(ctx, db.CancelAgentTasksByDocExceptOriginatorParams{DocID: docUUID, OwnerID: aliceUUID})
	if err != nil {
		t.Fatal(err)
	}
	wasCancelled := map[string]bool{}
	for _, task := range cancelled {
		wasCancelled[util.UUIDToString(task.ID)] = true
	}
	for id, i := range taskCase {
		c := cases[i]
		task, err := q.GetAgentTask(ctx, util.MustParseUUID(id))
		if err != nil {
			t.Fatal(err)
		}
		agent, err := q.GetAgent(ctx, task.AgentID)
		if err != nil {
			t.Fatal(err)
		}
		if got := docRunMayPostOn(doc, task, agent); got != c.mayPost {
			t.Errorf("%s: docRunMayPostOn = %v, want %v", c.name, got, c.mayPost)
		}
		if wasCancelled[id] == c.mayPost {
			t.Errorf("%s: reclaim cancelled = %v, want %v", c.name, wasCancelled[id], !c.mayPost)
		}
	}
}
