package handler

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func testPGUUID(s string) pgtype.UUID {
	parsed := uuid.MustParse(s)
	return pgtype.UUID{Bytes: parsed, Valid: true}
}

func TestAnnotateTimelineHandoffFoldable(t *testing.T) {
	const (
		humanID  = "11111111-1111-4111-8111-111111111111"
		agentA   = "22222222-2222-4222-8222-222222222222"
		agentB   = "33333333-3333-4333-8333-333333333333"
		leaderID = "44444444-4444-4444-8444-444444444444"
		cHuman   = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa1"
		cA       = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa2"
		cB       = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa3"
		cC       = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa4"
		tA       = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbb1"
		tB       = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbb2"
		tLeader  = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbb3"
	)

	t.Run("keeps both independent answers when two agents reply to the same human request", func(t *testing.T) {
		entries := []TimelineEntry{
			{Type: "comment", ID: cHuman, ActorType: "member", ActorID: humanID, Content: strPtr("Please both check"), CreatedAt: "2026-01-01T00:00:00Z"},
			{Type: "comment", ID: cA, ActorType: "agent", ActorID: agentA, ParentID: strPtr(cHuman), SourceTaskID: strPtr(tA), Content: strPtr("Agent A analysis"), CreatedAt: "2026-01-01T00:01:00Z"},
			{Type: "comment", ID: cB, ActorType: "agent", ActorID: agentB, ParentID: strPtr(cHuman), SourceTaskID: strPtr(tB), Content: strPtr("Agent B analysis"), CreatedAt: "2026-01-01T00:02:00Z"},
		}
		tasks := []db.AgentTaskQueue{
			{ID: testPGUUID(tA), AgentID: testPGUUID(agentA), Status: "completed", TriggerCommentID: testPGUUID(cHuman)},
			{ID: testPGUUID(tB), AgentID: testPGUUID(agentB), Status: "completed", TriggerCommentID: testPGUUID(cHuman)},
		}

		annotateTimelineHandoffFoldable(entries, tasks, "")

		if entries[1].HandoffFoldable == nil || *entries[1].HandoffFoldable {
			t.Fatalf("expected agent A independent answer to stay unfolded, got %v", entries[1].HandoffFoldable)
		}
		if entries[2].HandoffFoldable == nil || *entries[2].HandoffFoldable {
			t.Fatalf("expected agent B independent answer to stay unfolded, got %v", entries[2].HandoffFoldable)
		}
	})

	t.Run("keeps two standalone top-level agent reports without source_task_id unfolded", func(t *testing.T) {
		entries := []TimelineEntry{
			{Type: "comment", ID: cA, ActorType: "agent", ActorID: agentA, Content: strPtr("Weekly report A"), CreatedAt: "2026-01-01T00:01:00Z"},
			{Type: "comment", ID: cB, ActorType: "agent", ActorID: agentB, Content: strPtr("Weekly report B"), CreatedAt: "2026-01-01T00:02:00Z"},
		}

		annotateTimelineHandoffFoldable(entries, nil, "")

		if *entries[0].HandoffFoldable || *entries[1].HandoffFoldable {
			t.Fatalf("expected standalone reports to stay unfolded: A=%v B=%v", *entries[0].HandoffFoldable, *entries[1].HandoffFoldable)
		}
	})

	t.Run("keeps final report unfolded when leader task completes silently with no comment", func(t *testing.T) {
		handoffDetails, _ := json.Marshal(map[string]any{
			"comment_id": cA,
			"kind":       "leader",
			"to_type":    "agent",
			"to_id":      leaderID,
		})
		entries := []TimelineEntry{
			{Type: "comment", ID: cHuman, ActorType: "member", ActorID: humanID, Content: strPtr("Run task"), CreatedAt: "2026-01-01T00:00:00Z"},
			{Type: "comment", ID: cA, ActorType: "agent", ActorID: agentA, ParentID: strPtr(cHuman), SourceTaskID: strPtr(tA), Content: strPtr("All done, PR merged."), CreatedAt: "2026-01-01T00:01:00Z"},
			{Type: "activity", ID: "act-1", ActorType: "agent", ActorID: agentA, Action: strPtr("squad_handoff"), Details: handoffDetails, CreatedAt: "2026-01-01T00:01:01Z"},
		}
		tasks := []db.AgentTaskQueue{
			{ID: testPGUUID(tA), AgentID: testPGUUID(agentA), Status: "completed", TriggerCommentID: testPGUUID(cHuman)},
			{ID: testPGUUID(tLeader), AgentID: testPGUUID(leaderID), Status: "completed", TriggerCommentID: testPGUUID(cA)},
		}

		annotateTimelineHandoffFoldable(entries, tasks, "")

		if *entries[1].HandoffFoldable {
			t.Fatalf("expected final report with silent leader completion to stay unfolded")
		}
	})

	t.Run("never folds member mention with inline-code label or squad_handoff kind=human", func(t *testing.T) {
		humanHandoffDetails, _ := json.Marshal(map[string]any{
			"comment_id": cA,
			"kind":       "human",
			"to_type":    "member",
			"to_id":      humanID,
		})
		entries := []TimelineEntry{
			{Type: "comment", ID: cHuman, ActorType: "member", ActorID: humanID, Content: strPtr("Start"), CreatedAt: "2026-01-01T00:00:00Z"},
			{Type: "comment", ID: cA, ActorType: "agent", ActorID: agentA, ParentID: strPtr(cHuman), SourceTaskID: strPtr(tA), Content: strPtr("Ready for [@`Alice`](mention://member/" + humanID + ")"), CreatedAt: "2026-01-01T00:01:00Z"},
			{Type: "activity", ID: "act-h", ActorType: "agent", ActorID: agentA, Action: strPtr("squad_handoff"), Details: humanHandoffDetails, CreatedAt: "2026-01-01T00:01:01Z"},
			{Type: "comment", ID: cB, ActorType: "agent", ActorID: agentB, ParentID: strPtr(cHuman), SourceTaskID: strPtr(tB), Content: strPtr("Follow-up note"), CreatedAt: "2026-01-01T00:02:00Z"},
		}
		tasks := []db.AgentTaskQueue{
			{ID: testPGUUID(tA), AgentID: testPGUUID(agentA), Status: "completed", TriggerCommentID: testPGUUID(cHuman)},
			{ID: testPGUUID(tB), AgentID: testPGUUID(agentB), Status: "completed", TriggerCommentID: testPGUUID(cA)},
		}

		annotateTimelineHandoffFoldable(entries, tasks, "")

		if *entries[1].HandoffFoldable {
			t.Fatalf("expected inline-code member mention / kind=human comment to stay unfolded")
		}
	})

	t.Run("marks genuine carried-forward agent-to-agent handoffs foldable while keeping final human mention visible", func(t *testing.T) {
		entries := []TimelineEntry{
			{Type: "comment", ID: cHuman, ActorType: "member", ActorID: humanID, Content: strPtr("Build feature"), CreatedAt: "2026-01-01T00:00:00Z"},
			{Type: "comment", ID: cA, ActorType: "agent", ActorID: agentA, ParentID: strPtr(cHuman), SourceTaskID: strPtr(tA), Content: strPtr("PR ready for [@Reviewer](mention://agent/" + agentB + ")"), CreatedAt: "2026-01-01T00:01:00Z"},
			{Type: "comment", ID: cB, ActorType: "agent", ActorID: agentB, ParentID: strPtr(cHuman), SourceTaskID: strPtr(tB), Content: strPtr("Approved! [@Alice](mention://member/" + humanID + ")"), CreatedAt: "2026-01-01T00:02:00Z"},
		}
		tasks := []db.AgentTaskQueue{
			{ID: testPGUUID(tA), AgentID: testPGUUID(agentA), Status: "completed", TriggerCommentID: testPGUUID(cHuman)},
			{ID: testPGUUID(tB), AgentID: testPGUUID(agentB), Status: "completed", TriggerCommentID: testPGUUID(cA)},
		}

		annotateTimelineHandoffFoldable(entries, tasks, "")

		if !*entries[1].HandoffFoldable {
			t.Fatalf("expected carried-forward handoff cA to be handoff_foldable=true")
		}
		if *entries[2].HandoffFoldable {
			t.Fatalf("expected final human mention cB to be handoff_foldable=false")
		}
	})

	t.Run("keeps settled cursor comment unfolded even if downstream activity existed", func(t *testing.T) {
		entries := []TimelineEntry{
			{Type: "comment", ID: cA, ActorType: "agent", ActorID: agentA, SourceTaskID: strPtr(tA), Content: strPtr("Settled summary"), CreatedAt: "2026-01-01T00:01:00Z"},
			{Type: "comment", ID: cC, ActorType: "agent", ActorID: agentB, SourceTaskID: strPtr(tB), Content: strPtr("Later run"), CreatedAt: "2026-01-01T00:02:00Z"},
		}
		tasks := []db.AgentTaskQueue{
			{ID: testPGUUID(tB), AgentID: testPGUUID(agentB), Status: "completed", TriggerCommentID: testPGUUID(cA)},
		}

		annotateTimelineHandoffFoldable(entries, tasks, cA)

		if *entries[0].HandoffFoldable {
			t.Fatalf("expected settled cursor comment to stay unfolded")
		}
	})
}
