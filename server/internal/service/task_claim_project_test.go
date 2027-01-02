package service

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func (f *claimDecisionFixture) projectLimit(t *testing.T, project string, cap int32) {
	t.Helper()
	f.fx.Cleanup(t, "DELETE FROM agent_project_admission WHERE agent_id = $1", f.agentID)
	_, err := f.svc.Queries.SetAgentProjectLimit(t.Context(), db.SetAgentProjectLimitParams{
		WorkspaceID: util.MustParseUUID(f.fx.WorkspaceID), AgentID: f.agentID, ProjectID: util.MustParseUUID(project), Cap: cap,
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (f *claimDecisionFixture) queueProjectRun(t *testing.T, project string, priority int, waited time.Duration) string {
	t.Helper()
	issue := f.fx.Issue(t, "project work", testutil.Cols{"project_id": project})
	return f.queueRun(t, util.UUIDToString(f.agentID), priority, waited, testutil.Cols{"issue_id": issue})
}

func TestClaimProjectConcurrentCapacity(t *testing.T) {
	f := newClaimDecisionFixture(t, 12)
	a, b := f.fx.Project(t, "A"), f.fx.Project(t, "B")
	f.projectLimit(t, a, 2)
	f.projectLimit(t, b, 1)
	projects := map[string]string{}
	for range 6 {
		projects[f.queueProjectRun(t, a, 3, time.Minute)] = a
		projects[f.queueProjectRun(t, b, 2, 0)] = b
	}

	// All pollers can have seen the same candidate before any dispatch.
	start := make(chan struct{})
	claimed := make(chan string, len(projects))
	var wg sync.WaitGroup
	for range len(projects) {
		wg.Go(func() {
			<-start
			task, err := f.svc.ClaimTask(t.Context(), f.agentID)
			if err != nil {
				t.Errorf("claim: %v", err)
			} else if task != nil {
				claimed <- util.UUIDToString(task.ID)
			}
		})
	}
	close(start)
	wg.Wait()
	close(claimed)
	counts := map[string]int{}
	for id := range claimed {
		counts[projects[id]]++
	}
	if counts[a] != 2 || counts[b] != 1 || len(counts) != 2 {
		t.Fatalf("claimed %v, want two A and one B", counts)
	}
}

func TestClaimProjectReleaseAndUnscopedWork(t *testing.T) {
	f := newClaimDecisionFixture(t, 6)
	a := f.fx.Project(t, "A")
	f.projectLimit(t, a, 1)
	first := f.queueProjectRun(t, a, 4, time.Minute)
	next := f.queueProjectRun(t, a, 4, 0)
	agent := util.UUIDToString(f.agentID)
	unscoped := f.queueRun(t, agent, 0, 0)
	if got := f.claimNext(t, true); got != first {
		t.Fatalf("claimed %s, want %s", got, first)
	}
	if got := f.claimNext(t, false); got != unscoped {
		t.Fatalf("full project blocked unscoped work, got %s", got)
	}
	mustWait := func() {
		t.Helper()
		if got, err := f.svc.ClaimTask(t.Context(), f.agentID); err != nil || got != nil {
			t.Fatalf("expected no free project slot, got %v, %v", got, err)
		}
	}
	mustWait()
	if _, err := f.svc.CancelTask(t.Context(), util.MustParseUUID(first)); err != nil {
		t.Fatal(err)
	}
	if got := f.claimNext(t, true); got != next {
		t.Fatalf("after cancellation got %s, want %s", got, next)
	}
	id := util.MustParseUUID(next)
	if _, err := f.svc.StartTask(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	chat := f.fx.ChatSession(t, agent, testutil.Cols{"project_id": a})
	message := f.queueRun(t, agent, 3, 0, testutil.Cols{"chat_session_id": chat})
	mustWait()
	f.fx.Exec(t, "UPDATE agent_task_queue SET status = 'waiting_local_directory' WHERE id = $1", id)
	mustWait()
	f.fx.Exec(t, "UPDATE agent_task_queue SET status = 'running' WHERE id = $1", id)
	if _, err := f.svc.CompleteTask(t.Context(), id, []byte("{}"), "", "", "", false, "", ""); err != nil {
		t.Fatal(err)
	}
	if got := f.claimNext(t, false); got != message {
		t.Fatalf("after completion got %s, want %s", got, message)
	}
}

func TestClaimProjectRotation(t *testing.T) {
	for _, configured := range []bool{false, true} {
		t.Run(fmt.Sprintf("configured=%v", configured), func(t *testing.T) {
			f := newClaimDecisionFixture(t, 1)
			a, b := f.fx.Project(t, "A"), f.fx.Project(t, "B")
			if configured {
				f.projectLimit(t, a, 2)
			}
			a1 := f.queueProjectRun(t, a, 2, 30*time.Minute)
			a2 := f.queueProjectRun(t, a, 2, 20*time.Minute)
			b1 := f.queueProjectRun(t, b, 2, time.Minute)
			b2 := f.queueProjectRun(t, b, 2, 0)
			order := []string{a1, a2, b1, b2}
			if configured {
				order = []string{a1, b1, a2, b2}
			}
			for i, want := range order {
				got := f.claimNext(t, i%2 == 0)
				if got != want {
					t.Fatalf("turn %d got %s, want %s", i, got, want)
				}
				if task, err := f.svc.ClaimTask(t.Context(), f.agentID); err != nil || task != nil {
					t.Fatalf("agent cap bypassed: %v, %v", task, err)
				}
				if _, err := f.svc.CancelTask(t.Context(), util.MustParseUUID(got)); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestClaimProjectRankAndAgentIsolation(t *testing.T) {
	for _, batch := range []bool{false, true} {
		t.Run(fmt.Sprintf("batch=%v", batch), func(t *testing.T) {
			f := newClaimDecisionFixture(t, 6)
			a, b := f.fx.Project(t, "A"), f.fx.Project(t, "B")
			f.projectLimit(t, a, 1)
			f.queueProjectRun(t, a, 1, 12*time.Hour)
			f.claimNext(t, batch)
			f.queueProjectRun(t, a, 4, 10*time.Hour)
			urgent := f.queueProjectRun(t, b, 4, 0)
			other := f.fx.Agent(t, "other", util.UUIDToString(f.runtimeID))
			issue := f.fx.Issue(t, "same project", testutil.Cols{"project_id": a})
			aged := f.queueRun(t, other, 0, 5*time.Hour, testutil.Cols{"issue_id": issue})
			if got := f.claimNext(t, batch); got != aged {
				t.Fatalf("full project lent its age to the first agent, got %s", got)
			}
			if got := f.claimNext(t, batch); got != urgent {
				t.Fatalf("full project not skipped, got %s", got)
			}
			// Held work must keep this runtime out of the empty cache.
			candidates, err := f.svc.listClaimCandidates(t.Context(), []pgtype.UUID{f.runtimeID})
			if err != nil || len(candidates) != 1 || candidates[0].AgentID != f.agentID {
				t.Fatalf("candidates = %v, %v", candidates, err)
			}
		})
	}
}

func TestClaimProjectRechecksStaleCandidate(t *testing.T) {
	f := newClaimDecisionFixture(t, 5)
	a, b := f.fx.Project(t, "A"), f.fx.Project(t, "B")
	f.projectLimit(t, a, 2)
	f.queueProjectRun(t, a, 4, time.Minute)
	f.claimNext(t, true)
	second := f.queueProjectRun(t, a, 4, 0)
	alt := f.queueProjectRun(t, b, 1, 0)
	candidates, err := f.svc.listClaimCandidates(t.Context(), []pgtype.UUID{f.runtimeID})
	if err != nil || len(candidates) != 1 {
		t.Fatalf("candidates %v, %v", candidates, err)
	}

	// The previous head no longer fits. The dispatch must see the new limit.
	f.projectLimit(t, a, 1)
	got, err := f.svc.claimTask(t.Context(), candidates[0].AgentID, candidates[0].RuntimeID, claimScope{})
	if err != nil || got == nil || got.ID != util.MustParseUUID(alt) {
		t.Fatalf("stale poll got %v, %v, want B", got, err)
	}
	f.setRuntimeCap(t, int32Ptr(2))
	if _, err := f.svc.Queries.ClearAgentProjectLimit(t.Context(), db.ClearAgentProjectLimitParams{
		WorkspaceID: util.MustParseUUID(f.fx.WorkspaceID), AgentID: f.agentID, ProjectID: util.MustParseUUID(a),
	}); err != nil {
		t.Fatal(err)
	}
	if got, err := f.svc.ClaimTask(t.Context(), f.agentID); err != nil || got != nil {
		t.Fatalf("runtime limit bypassed: %v, %v", got, err)
	}
	f.setRuntimeCap(t, nil)
	if got := f.claimNext(t, true); got != second {
		t.Fatalf("clearing limit did not release %s, got %s", second, got)
	}
}

func TestClaimProjectAgingAndSessionFence(t *testing.T) {
	f := newClaimDecisionFixture(t, 6)
	a, b := f.fx.Project(t, "A"), f.fx.Project(t, "B")
	f.projectLimit(t, a, 3)
	agent := util.UUIDToString(f.agentID)
	chat := f.fx.ChatSession(t, agent, testutil.Cols{"project_id": a})
	turn := testutil.Cols{"chat_session_id": chat}
	f.queueRun(t, agent, 1, 8*time.Hour, turn)
	sendNow := f.queueRun(t, agent, 4, 0, turn)
	aged := f.queueProjectRun(t, b, 0, 5*time.Hour)
	if got := f.claimNext(t, false); got != aged {
		t.Fatalf("aged work should precede urgent work: got %s", got)
	}
	if got := f.claimNext(t, true); got != sendNow {
		t.Fatalf("chat order changed, got %s", got)
	}
	if got, err := f.svc.ClaimTask(t.Context(), f.agentID); err != nil || got != nil {
		t.Fatalf("chat overlapped: %v, %v", got, err)
	}
}

func TestClaimProjectQuickCreateAndAutopilot(t *testing.T) {
	f := newClaimDecisionFixture(t, 5)
	project := f.fx.Project(t, "limited")
	f.projectLimit(t, project, 1)
	f.queueProjectRun(t, project, 1, 0)
	f.claimNext(t, true)
	agent := util.UUIDToString(f.agentID)
	runtime := util.UUIDToString(f.runtimeID)
	pilot := f.fx.Insert(t, "autopilot", testutil.Cols{
		"workspace_id": f.fx.WorkspaceID, "project_id": project, "title": "limited",
		"assignee_id": agent, "created_by_id": f.fx.UserID, "created_by_type": "member",
	})
	run := f.fx.Insert(t, "autopilot_run", testutil.Cols{"autopilot_id": pilot, "source": "manual", "status": "running"})
	f.fx.Task(t, agent, testutil.Cols{"runtime_id": runtime, "autopilot_run_id": run})
	f.fx.Task(t, agent, testutil.Cols{"runtime_id": runtime, "context": fmt.Sprintf(`{"type":"quick_create","project_id":%q}`, project)})
	if got, err := f.svc.ClaimTask(t.Context(), f.agentID); err != nil || got != nil {
		t.Fatalf("project-bound task bypassed cap: %v, %v", got, err)
	}
}
