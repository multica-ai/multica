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
		tasks := []db.ListIssueHandoffTasksRow{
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
		tasks := []db.ListIssueHandoffTasksRow{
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
		tasks := []db.ListIssueHandoffTasksRow{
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
		tasks := []db.ListIssueHandoffTasksRow{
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
		tasks := []db.ListIssueHandoffTasksRow{
			{ID: testPGUUID(tB), AgentID: testPGUUID(agentB), Status: "completed", TriggerCommentID: testPGUUID(cA)},
		}

		annotateTimelineHandoffFoldable(entries, tasks, cA)

		if *entries[0].HandoffFoldable {
			t.Fatalf("expected settled cursor comment to stay unfolded")
		}
	})

	t.Run("never folds when steering delivery to B failed even if B answered original request and C replied in parallel", func(t *testing.T) {
		const cD = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa5"
		const tC = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbb4"
		entries := []TimelineEntry{
			{Type: "comment", ID: cHuman, ActorType: "member", ActorID: humanID, Content: strPtr("Check both"), CreatedAt: "2026-01-01T00:00:00Z"},
			{
				Type: "comment", ID: cA, ActorType: "agent", ActorID: agentA, ParentID: strPtr(cHuman),
				SourceTaskID: strPtr(tA), Content: strPtr("Note for B"), CreatedAt: "2026-01-01T00:01:00Z",
				Supplements: []CommentSupplementResponse{{TaskID: tB, Status: "failed"}},
			},
			{Type: "comment", ID: cB, ActorType: "agent", ActorID: agentB, ParentID: strPtr(cHuman), SourceTaskID: strPtr(tB), Content: strPtr("B answers human"), CreatedAt: "2026-01-01T00:02:00Z"},
			{Type: "comment", ID: cD, ActorType: "agent", ActorID: leaderID, ParentID: strPtr(cHuman), SourceTaskID: strPtr(tC), Content: strPtr("C parallel reply"), CreatedAt: "2026-01-01T00:03:00Z"},
		}
		tasks := []db.ListIssueHandoffTasksRow{
			{ID: testPGUUID(tA), AgentID: testPGUUID(agentA), Status: "completed", TriggerCommentID: testPGUUID(cHuman)},
			{ID: testPGUUID(tB), AgentID: testPGUUID(agentB), Status: "completed", TriggerCommentID: testPGUUID(cHuman)},
			{ID: testPGUUID(tC), AgentID: testPGUUID(leaderID), Status: "completed", TriggerCommentID: testPGUUID(cHuman)},
		}

		annotateTimelineHandoffFoldable(entries, tasks, "")

		if *entries[1].HandoffFoldable {
			t.Fatalf("expected failed steer comment cA to stay unfolded")
		}
	})

	t.Run("never folds when steering arrived after B's only comment and B stayed silent afterwards", func(t *testing.T) {
		const cD = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa5"
		const tC = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbb4"
		entries := []TimelineEntry{
			{Type: "comment", ID: cHuman, ActorType: "member", ActorID: humanID, Content: strPtr("Check both"), CreatedAt: "2026-01-01T00:00:00Z"},
			{Type: "comment", ID: cB, ActorType: "agent", ActorID: agentB, ParentID: strPtr(cHuman), SourceTaskID: strPtr(tB), Content: strPtr("B early reply"), CreatedAt: "2026-01-01T00:01:00Z"},
			{
				Type: "comment", ID: cA, ActorType: "agent", ActorID: agentA, ParentID: strPtr(cHuman),
				SourceTaskID: strPtr(tA), Content: strPtr("Late steer for B"), CreatedAt: "2026-01-01T00:02:00Z",
				Supplements: []CommentSupplementResponse{{TaskID: tB, Status: "delivered", DeliveredAt: strPtr("2026-01-01T00:02:05Z")}},
			},
			{Type: "comment", ID: cD, ActorType: "agent", ActorID: leaderID, ParentID: strPtr(cHuman), SourceTaskID: strPtr(tC), Content: strPtr("C parallel reply"), CreatedAt: "2026-01-01T00:03:00Z"},
		}
		tasks := []db.ListIssueHandoffTasksRow{
			{ID: testPGUUID(tA), AgentID: testPGUUID(agentA), Status: "completed", TriggerCommentID: testPGUUID(cHuman)},
			{ID: testPGUUID(tB), AgentID: testPGUUID(agentB), Status: "completed", TriggerCommentID: testPGUUID(cHuman)},
			{ID: testPGUUID(tC), AgentID: testPGUUID(leaderID), Status: "completed", TriggerCommentID: testPGUUID(cHuman)},
		}

		annotateTimelineHandoffFoldable(entries, tasks, "")

		if *entries[2].HandoffFoldable {
			t.Fatalf("expected steer delivered after B's only comment to stay unfolded")
		}
	})

	t.Run("folds both coalesced ad-hoc dispatches delivered to B once B replies", func(t *testing.T) {
		const cA2 = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa5"
		entries := []TimelineEntry{
			{Type: "comment", ID: cHuman, ActorType: "member", ActorID: humanID, Content: strPtr("Start"), CreatedAt: "2026-01-01T00:00:00Z"},
			{Type: "comment", ID: cA, ActorType: "agent", ActorID: agentA, ParentID: strPtr(cHuman), SourceTaskID: strPtr(tA), Content: strPtr("Dispatch part 1"), CreatedAt: "2026-01-01T00:01:00Z"},
			{Type: "comment", ID: cA2, ActorType: "agent", ActorID: agentA, ParentID: strPtr(cHuman), SourceTaskID: strPtr(tA), Content: strPtr("Dispatch part 2"), CreatedAt: "2026-01-01T00:01:30Z"},
			{Type: "comment", ID: cB, ActorType: "agent", ActorID: agentB, ParentID: strPtr(cHuman), SourceTaskID: strPtr(tB), Content: strPtr("Handled both! [@Alice](mention://member/" + humanID + ")"), CreatedAt: "2026-01-01T00:03:00Z"},
		}
		tasks := []db.ListIssueHandoffTasksRow{
			{ID: testPGUUID(tA), AgentID: testPGUUID(agentA), Status: "completed", TriggerCommentID: testPGUUID(cHuman)},
			{
				ID:                  testPGUUID(tB),
				AgentID:             testPGUUID(agentB),
				Status:              "completed",
				TriggerCommentID:    testPGUUID(cA2),
				DeliveredCommentIds: []pgtype.UUID{testPGUUID(cA), testPGUUID(cA2)},
			},
		}

		annotateTimelineHandoffFoldable(entries, tasks, "")

		if !*entries[1].HandoffFoldable {
			t.Fatalf("expected earlier coalesced dispatch cA to be handoff_foldable=true")
		}
		if !*entries[2].HandoffFoldable {
			t.Fatalf("expected second coalesced dispatch cA2 to be handoff_foldable=true")
		}
		if *entries[3].HandoffFoldable {
			t.Fatalf("expected final human mention cB to stay unfolded")
		}
	})

	t.Run("handles 2000-deep human reply chain in linear time without eager bucket walk", func(t *testing.T) {
		entries := make([]TimelineEntry, 2000)
		for i := range entries {
			id := uuid.New().String()
			var parent *string
			if i > 0 {
				p := entries[i-1].ID
				parent = &p
			}
			entries[i] = TimelineEntry{
				Type:      "comment",
				ID:        id,
				ActorType: "member",
				ActorID:   humanID,
				ParentID:  parent,
				Content:   strPtr("human reply"),
				CreatedAt: "2026-01-01T00:00:00Z",
			}
		}
		annotateTimelineHandoffFoldable(entries, nil, "")
		for i := range entries {
			if entries[i].HandoffFoldable == nil || *entries[i].HandoffFoldable {
				t.Fatalf("entry %d should be handoff_foldable=false", i)
			}
		}
	})

	t.Run("does not fold undelivered coalesced comment when DeliveredCommentIds excludes it", func(t *testing.T) {
		cRoot := uuid.New().String()
		c1 := uuid.New().String()
		c2 := uuid.New().String()
		cB := uuid.New().String()
		tB := uuid.New().String()

		entries := []TimelineEntry{
			{Type: "comment", ID: cRoot, ActorType: "member", ActorID: humanID, Content: strPtr("go"), CreatedAt: "2026-01-01T00:00:00Z"},
			{Type: "comment", ID: c1, ActorType: "agent", ActorID: agentA, ParentID: &cRoot, Content: strPtr("batch 1"), CreatedAt: "2026-01-01T00:01:00Z"},
			{Type: "comment", ID: c2, ActorType: "agent", ActorID: agentA, ParentID: &cRoot, Content: strPtr("batch 2 dropped"), CreatedAt: "2026-01-01T00:01:10Z"},
			{Type: "comment", ID: cB, ActorType: "agent", ActorID: agentB, ParentID: &cRoot, SourceTaskID: &tB, Content: strPtr("handled batch 1"), CreatedAt: "2026-01-01T00:02:00Z"},
		}
		tasks := []db.ListIssueHandoffTasksRow{
			{
				ID:                  testPGUUID(tB),
				AgentID:             testPGUUID(agentB),
				Status:              "completed",
				TriggerCommentID:    testPGUUID(c1),
				CoalescedCommentIds: []pgtype.UUID{testPGUUID(c1), testPGUUID(c2)},
				DeliveredCommentIds: []pgtype.UUID{testPGUUID(c1)},
			},
		}

		annotateTimelineHandoffFoldable(entries, tasks, "")
		if !*entries[1].HandoffFoldable {
			t.Fatalf("expected delivered c1 to fold")
		}
		if *entries[2].HandoffFoldable {
			t.Fatalf("expected undelivered c2 (excluded from DeliveredCommentIds) to stay unfolded")
		}
	})

	t.Run("direct mode: never folds member report excluded from already-claimed leader run (running or cancelled with cleared planned inputs)", func(t *testing.T) {
		cRoot := uuid.New().String()
		cMember := uuid.New().String()
		cLeader := uuid.New().String()
		tMember := uuid.New().String()
		tLeader1 := uuid.New().String()

		handoffDetails, _ := json.Marshal(map[string]any{
			"comment_id": cMember,
			"kind":       "leader",
			"to_type":    "agent",
			"to_id":      leaderID,
		})

		makeEntries := func() []TimelineEntry {
			return []TimelineEntry{
				{Type: "comment", ID: cRoot, ActorType: "member", ActorID: humanID, Content: strPtr("Kick off"), CreatedAt: "2026-01-01T00:00:00Z"},
				{Type: "comment", ID: cMember, ActorType: "agent", ActorID: agentA, ParentID: &cRoot, SourceTaskID: &tMember, Content: strPtr("Work done, handing back"), CreatedAt: "2026-01-01T00:01:00Z"},
				{Type: "activity", ID: "act-direct-leader", ActorType: "agent", ActorID: agentA, Action: strPtr("squad_handoff"), Details: handoffDetails, CreatedAt: "2026-01-01T00:01:01Z"},
				{Type: "comment", ID: cLeader, ActorType: "agent", ActorID: leaderID, ParentID: &cRoot, SourceTaskID: &tLeader1, Content: strPtr("Answering original request"), CreatedAt: "2026-01-01T00:02:00Z"},
			}
		}

		// Phase A: Leader run already claimed cRoot (DeliveredCommentIds=[cRoot]),
		// cMember was only registered as planned follow-up (CoalescedCommentIds),
		// and Leader replied cLeader to cRoot.
		entriesRunning := makeEntries()
		tasksRunning := []db.ListIssueHandoffTasksRow{
			{ID: testPGUUID(tMember), AgentID: testPGUUID(agentA), Status: "completed", TriggerCommentID: testPGUUID(cRoot)},
			{
				ID:                  testPGUUID(tLeader1),
				AgentID:             testPGUUID(leaderID),
				Status:              "running",
				TriggerCommentID:    testPGUUID(cRoot),
				DeliveredCommentIds: []pgtype.UUID{testPGUUID(cRoot)},
				CoalescedCommentIds: []pgtype.UUID{testPGUUID(cRoot), testPGUUID(cMember)},
			},
		}
		annotateTimelineHandoffFoldable(entriesRunning, tasksRunning, "")
		if *entriesRunning[1].HandoffFoldable {
			t.Fatalf("expected member report excluded from claimed leader receipt to stay unfolded while leader replies to original request")
		}

		// Phase B: User cancels leader run and clears its planned queue (0 deliveries
		// of cMember, 0 follow-up tasks), while squad_handoff and cLeader remain.
		entriesCancelled := makeEntries()
		tasksCancelled := []db.ListIssueHandoffTasksRow{
			{ID: testPGUUID(tMember), AgentID: testPGUUID(agentA), Status: "completed", TriggerCommentID: testPGUUID(cRoot)},
			{
				ID:                  testPGUUID(tLeader1),
				AgentID:             testPGUUID(leaderID),
				Status:              "cancelled",
				TriggerCommentID:    testPGUUID(cRoot),
				DeliveredCommentIds: []pgtype.UUID{testPGUUID(cRoot)},
				CoalescedCommentIds: nil,
			},
		}
		annotateTimelineHandoffFoldable(entriesCancelled, tasksCancelled, "")
		if *entriesCancelled[1].HandoffFoldable {
			t.Fatalf("expected member report to stay unfolded after leader run is cancelled with cleared planned inputs and no follow-up task")
		}
	})

	t.Run("direct mode control: folds member report once a real follow-up leader task is enqueued or replies", func(t *testing.T) {
		cRoot := uuid.New().String()
		cMember := uuid.New().String()
		cLeader1 := uuid.New().String()
		cLeader2 := uuid.New().String()
		tMember := uuid.New().String()
		tLeader1 := uuid.New().String()
		tLeader2 := uuid.New().String()

		handoffDetails, _ := json.Marshal(map[string]any{
			"comment_id": cMember,
			"kind":       "leader",
			"to_type":    "agent",
			"to_id":      leaderID,
		})

		// Control A: Follow-up task tLeader2 is queued for cMember.
		entriesQueued := []TimelineEntry{
			{Type: "comment", ID: cRoot, ActorType: "member", ActorID: humanID, Content: strPtr("Kick off"), CreatedAt: "2026-01-01T00:00:00Z"},
			{Type: "comment", ID: cMember, ActorType: "agent", ActorID: agentA, ParentID: &cRoot, SourceTaskID: &tMember, Content: strPtr("Work done, handing back"), CreatedAt: "2026-01-01T00:01:00Z"},
			{Type: "activity", ID: "act-direct-leader-q", ActorType: "agent", ActorID: agentA, Action: strPtr("squad_handoff"), Details: handoffDetails, CreatedAt: "2026-01-01T00:01:01Z"},
			{Type: "comment", ID: cLeader1, ActorType: "agent", ActorID: leaderID, ParentID: &cRoot, SourceTaskID: &tLeader1, Content: strPtr("Answering original request"), CreatedAt: "2026-01-01T00:02:00Z"},
		}
		tasksQueued := []db.ListIssueHandoffTasksRow{
			{ID: testPGUUID(tMember), AgentID: testPGUUID(agentA), Status: "completed", TriggerCommentID: testPGUUID(cRoot)},
			{
				ID:                  testPGUUID(tLeader1),
				AgentID:             testPGUUID(leaderID),
				Status:              "completed",
				TriggerCommentID:    testPGUUID(cRoot),
				DeliveredCommentIds: []pgtype.UUID{testPGUUID(cRoot)},
				CoalescedCommentIds: []pgtype.UUID{testPGUUID(cRoot), testPGUUID(cMember)},
			},
			{
				ID:                  testPGUUID(tLeader2),
				AgentID:             testPGUUID(leaderID),
				Status:              "queued",
				TriggerCommentID:    testPGUUID(cMember),
				CoalescedCommentIds: []pgtype.UUID{testPGUUID(cMember)},
			},
		}
		annotateTimelineHandoffFoldable(entriesQueued, tasksQueued, "")
		if !*entriesQueued[1].HandoffFoldable {
			t.Fatalf("expected member report to fold once follow-up leader task tLeader2 is queued")
		}

		// Control B: Follow-up task tLeader2 delivered cMember and replied cLeader2.
		entriesDone := append(entriesQueued, TimelineEntry{
			Type: "comment", ID: cLeader2, ActorType: "agent", ActorID: leaderID, ParentID: &cRoot, SourceTaskID: &tLeader2, Content: strPtr("Reviewed member report"), CreatedAt: "2026-01-01T00:03:00Z",
		})
		tasksDone := []db.ListIssueHandoffTasksRow{
			tasksQueued[0],
			tasksQueued[1],
			{
				ID:                  testPGUUID(tLeader2),
				AgentID:             testPGUUID(leaderID),
				Status:              "completed",
				TriggerCommentID:    testPGUUID(cMember),
				DeliveredCommentIds: []pgtype.UUID{testPGUUID(cMember)},
			},
		}
		annotateTimelineHandoffFoldable(entriesDone, tasksDone, "")
		if !*entriesDone[1].HandoffFoldable {
			t.Fatalf("expected member report to fold once follow-up leader task tLeader2 delivered it and replied")
		}
	})
}

func BenchmarkAnnotateTimelineHandoffFoldable_2000HumanChain(b *testing.B) {
	humanID := uuid.New().String()
	entries := make([]TimelineEntry, 2000)
	for i := range entries {
		id := uuid.New().String()
		var parent *string
		if i > 0 {
			p := entries[i-1].ID
			parent = &p
		}
		entries[i] = TimelineEntry{
			Type:      "comment",
			ID:        id,
			ActorType: "member",
			ActorID:   humanID,
			ParentID:  parent,
			Content:   strPtr("human reply"),
			CreatedAt: "2026-01-01T00:00:00Z",
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		annotateTimelineHandoffFoldable(entries, nil, "")
	}
}
