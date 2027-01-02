package handler

import (
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// A member who keeps notifications when they trigger an agent still has what
// those asked settled, for good and not only while the run is active.
func TestAgentTriggerSettlesKeptInbox(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	agentID := seededReadyAgentID(t)
	otherID := dbfx.User(t, "Settle Other", "settle-other@multica.test")
	dbfx.Exec(t, `
		INSERT INTO notification_preference (workspace_id, user_id, preferences)
		VALUES ($1, $2, '{"auto_archive_on_agent_trigger": "muted"}'::jsonb)
		ON CONFLICT (workspace_id, user_id) DO UPDATE SET preferences = EXCLUDED.preferences
	`, testWorkspaceID, testUserID)
	dbfx.Cleanup(t, `DELETE FROM notification_preference WHERE workspace_id = $1 AND user_id = $2`, testWorkspaceID, testUserID)

	var refreshes atomic.Int32
	testHandler.Bus.Subscribe(protocol.EventInboxBatchRead, func(e events.Event) {
		if payload, _ := e.Payload.(map[string]any); payload["recipient_id"] == testUserID {
			refreshes.Add(1)
		}
	})

	issue := createIssueForTest(t, map[string]any{"title": "settle kept inbox", "status": "backlog"})
	updateIssueForOutcome(t, issue.ID, map[string]any{"assignee_type": "agent", "assignee_id": agentID})
	dbfx.Cleanup(t, `DELETE FROM inbox_item WHERE issue_id = $1`, issue.ID)
	seed := func(recipientID, notifType string) string {
		t.Helper()
		id := uuidToString(dbid.NewV7())
		dbfx.Exec(t, `
			INSERT INTO inbox_item (id, workspace_id, recipient_type, recipient_id, type, severity, issue_id, title, details)
			VALUES ($1, $2, 'member', $3, $4, 'action_required', $5, 'settle test', '{}'::jsonb)
		`, id, testWorkspaceID, recipientID, notifType, issue.ID)
		return id
	}
	settled := func(id string) (is, read, archived bool) {
		t.Helper()
		if err := testPool.QueryRow(t.Context(),
			`SELECT settled_at IS NOT NULL, read, archived FROM inbox_item WHERE id = $1`, id).Scan(&is, &read, &archived); err != nil {
			t.Fatalf("read inbox row: %v", err)
		}
		return is, read, archived
	}
	comment := func(body map[string]any) {
		t.Helper()
		testutil.Call(t, testHandler.CreateComment,
			withURLParam(newRequest("POST", "/api/issues/"+issue.ID+"/comments", body), "id", issue.ID)).Want(http.StatusCreated)
	}

	mention := seed(testUserID, "mentioned")
	question := seed(testUserID, "agent_question")
	others := seed(otherID, "mentioned")

	comment(map[string]any{"content": "/note only a note"})
	for _, id := range []string{mention, question} {
		if is, _, _ := settled(id); is {
			t.Fatal("a comment that starts no agent settled a notification")
		}
	}

	refreshes.Store(0)
	comment(map[string]any{"content": "please go on"})
	if is, read, archived := settled(mention); !is || read || archived {
		t.Fatalf("mention settled=%v read=%v archived=%v, want settled, still unread and in the inbox", is, read, archived)
	}
	if is, read, archived := settled(question); !is || read || archived {
		t.Fatalf("question settled=%v read=%v archived=%v, want set aside, still unread and open", is, read, archived)
	}
	if is, _, _ := settled(others); is {
		t.Fatal("another member's mention was settled")
	}
	if refreshes.Load() == 0 {
		t.Fatal("no inbox refresh was sent")
	}

	// The list carries it, only on the row that is settled.
	later := seed(testUserID, "mentioned")
	var listed []InboxItemResponse
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListInbox), inboxRequest(http.MethodGet, "/api/inbox?fresh=1", testWorkspaceID)).Want(http.StatusOK).JSON(&listed)
	got := map[string]bool{}
	for _, item := range listed {
		got[item.ID] = item.SettledAt != nil
	}
	for id, want := range map[string]bool{mention: true, question: true, later: false} {
		if is, ok := got[id]; !ok || is != want {
			t.Fatalf("row %s listed=%v settled=%v, want settled=%v", id, ok, is, want)
		}
	}

	// A snooze that ended since brings the row back until the next reply.
	dbfx.Exec(t, `UPDATE inbox_item SET settled_at = now() - interval '2 hours', snoozed_until = now() - interval '1 hour' WHERE id = $1`, mention)
	comment(map[string]any{"content": "and once more"})
	var after bool
	if err := testPool.QueryRow(t.Context(), `SELECT settled_at > snoozed_until FROM inbox_item WHERE id = $1`, mention).Scan(&after); err != nil || !after {
		t.Fatalf("reply after the snooze settled=%v err=%v, want settled again", after, err)
	}
}

// Commenting to put an agent to work sets the member's open questions aside,
// whether or not that archives the rest: they leave Needs me and can still be
// answered. Nothing else that starts an agent says anything about them.
func TestOnlyAnAgentCommentSetsOpenQuestionsAside(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	otherID := dbfx.User(t, "Aside Other", "aside-other@multica.test")
	dbfx.Member(t, testWorkspaceID, otherID, "member")
	setPref := func(t *testing.T, pref string) {
		dbfx.Exec(t, `
			INSERT INTO notification_preference (workspace_id, user_id, preferences)
			VALUES ($1, $2, jsonb_build_object('auto_archive_on_agent_trigger', $3::text))
			ON CONFLICT (workspace_id, user_id) DO UPDATE SET preferences = EXCLUDED.preferences
		`, testWorkspaceID, testUserID, pref)
		dbfx.Cleanup(t, `DELETE FROM notification_preference WHERE workspace_id = $1 AND user_id = $2`, testWorkspaceID, testUserID)
	}
	comment := func(t *testing.T, f supplementFixture, userID, content string) {
		body := map[string]any{"content": content + " [@Agent](mention://agent/" + f.agentID + ")"}
		testutil.Call(t, testHandler.CreateComment,
			withURLParam(newRequestAsUser(userID, http.MethodPost, "/api/issues/"+f.issueID+"/comments", body), "id", f.issueID)).Want(http.StatusCreated)
	}

	for _, tc := range []struct {
		name  string
		act   func(t *testing.T, f supplementFixture, otherQuestion string)
		aside bool
	}{
		{"a comment", func(t *testing.T, f supplementFixture, _ string) { comment(t, f, testUserID, "please look into it") }, true},
		{"a message to the running turn", func(t *testing.T, f supplementFixture, _ string) {
			supplementRequest(t, f, "0199a4e8-22ce-7b01-bba5-444444444444", "check this too").Want(http.StatusCreated)
		}, true},
		{"a note", func(t *testing.T, f supplementFixture, _ string) { comment(t, f, testUserID, "/note for later") }, false},
		{"another member's comment", func(t *testing.T, f supplementFixture, _ string) { comment(t, f, otherID, "please look into it") }, false},
		{"answering another question", func(t *testing.T, _ supplementFixture, otherQuestion string) {
			answerQuestion(t, otherQuestion, []map[string]any{{"question_id": "scope", "option_ids": []string{"all"}}}).Want(http.StatusCreated)
		}, false},
		{"assigning the agent", func(t *testing.T, f supplementFixture, _ string) {
			updateIssueForOutcome(t, f.issueID, map[string]any{"status": "todo", "assignee_type": "agent", "assignee_id": f.agentID})
		}, false},
		{"a rerun", func(t *testing.T, f supplementFixture, _ string) {
			dbfx.Exec(t, `UPDATE issue SET assignee_type = 'agent', assignee_id = $2 WHERE id = $1`, f.issueID, f.agentID)
			testutil.Call(t, testHandler.RerunIssue,
				withURLParam(newRequest(http.MethodPost, "/api/issues/"+f.issueID+"/rerun", map[string]any{}), "id", f.issueID)).Want(http.StatusAccepted)
		}, false},
	} {
		for _, pref := range []string{"muted", "all"} {
			t.Run(tc.name+", auto-archive "+pref, func(t *testing.T) {
				setPref(t, pref)
				f := newSupplementFixture(t, "claude", "running", true)
				dbfx.Cleanup(t, testutil.DeleteTasksWhere("issue_id = $1"), f.issueID)
				dbfx.Cleanup(t, `DELETE FROM inbox_item WHERE issue_id = $1`, f.issueID)
				seed := func(notifType, commentID string) string {
					id := uuidToString(dbid.NewV7())
					dbfx.Exec(t, `
						INSERT INTO inbox_item (id, workspace_id, recipient_type, recipient_id, type, severity, issue_id, title, details)
						VALUES ($1, $2, 'member', $3, $4, 'action_required', $5, 'aside test', jsonb_build_object('comment_id', $6::text))
					`, id, testWorkspaceID, testUserID, notifType, f.issueID, commentID)
					return id
				}
				state := func(id string) (settled, read, archived bool) {
					if err := testPool.QueryRow(t.Context(),
						`SELECT settled_at IS NOT NULL, read, archived FROM inbox_item WHERE id = $1`, id).Scan(&settled, &read, &archived); err != nil {
						t.Fatalf("read inbox row: %v", err)
					}
					return settled, read, archived
				}
				question := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
				other := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
				open := seed("agent_question", question.ID)
				seed("agent_question", other.ID)
				mention := seed("mentioned", f.triggerID)

				tc.act(t, f, other.ID)
				if settled, read, archived := state(open); settled != tc.aside || read || archived {
					t.Fatalf("question settled=%v read=%v archived=%v, want settled=%v, unread and open", settled, read, archived, tc.aside)
				}
				if !tc.aside {
					return
				}
				// The same comment clears the mention the way the preference says.
				if settled, _, archived := state(mention); archived != (pref == "all") || settled != (pref == "muted") {
					t.Fatalf("mention settled=%v archived=%v with auto-archive %s", settled, archived, pref)
				}
				later := seed("agent_question", question.ID)
				if settled, _, _ := state(later); settled {
					t.Fatal("a question that arrived afterwards is set aside")
				}
				// Set aside is not closed.
				answerQuestion(t, question.ID, []map[string]any{{"question_id": "scope", "option_ids": []string{"all"}}}).Want(http.StatusCreated)
				if _, _, archived := state(open); !archived {
					t.Fatal("answering a question set aside did not retire its notification")
				}
			})
		}
	}
}

// A notification that arrives while the agent is being dispatched is not one the
// member acted on: it stays in the inbox, unsettled, however their preference
// clears the ones before it.
func TestAgentTriggerKeepsWhatArrivesDuringDispatch(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	agentID := seededReadyAgentID(t)
	dbfx.Cleanup(t, `DELETE FROM notification_preference WHERE workspace_id = $1 AND user_id = $2`, testWorkspaceID, testUserID)

	mention := func(t *testing.T, issueID string) string {
		id := uuidToString(dbid.NewV7())
		dbfx.Exec(t, `
			INSERT INTO inbox_item (id, workspace_id, recipient_type, recipient_id, type, severity, issue_id, title, details)
			VALUES ($1, $2, 'member', $3, 'mentioned', 'action_required', $4, 'dispatch test', '{}'::jsonb)
		`, id, testWorkspaceID, testUserID, issueID)
		return id
	}
	row := func(t *testing.T, id string) (settledAt *time.Time, archived bool) {
		t.Helper()
		if err := testPool.QueryRow(t.Context(), `SELECT settled_at, archived FROM inbox_item WHERE id = $1`, id).Scan(&settledAt, &archived); err != nil {
			t.Fatalf("read inbox row: %v", err)
		}
		return settledAt, archived
	}
	comment := func(t *testing.T, issueID string, parentID ...string) CommentResponse {
		body := map[string]any{"content": "please go on"}
		if len(parentID) > 0 {
			body["parent_id"] = parentID[0]
		}
		var created CommentResponse
		testutil.Call(t, testHandler.CreateComment,
			withURLParam(newRequest("POST", "/api/issues/"+issueID+"/comments", body), "id", issueID)).
			Want(http.StatusCreated).JSON(&created)
		return created
	}
	rerun := func(t *testing.T, issueID string) {
		testutil.Call(t, testHandler.RerunIssue,
			withURLParam(newRequest("POST", "/api/issues/"+issueID+"/rerun", map[string]any{}), "id", issueID)).Want(http.StatusAccepted)
	}
	assign := func(t *testing.T, issueID string) {
		updateIssueForOutcome(t, issueID, map[string]any{"status": "todo"})
	}

	// arriveOn runs insert once, inside the next event of the type on the issue.
	arriveOn := func(eventType, issueID string, insert func()) {
		var done atomic.Bool
		testHandler.Bus.Subscribe(eventType, func(e events.Event) {
			if payload, _ := e.Payload.(map[string]any); payload["issue_id"] == issueID && done.CompareAndSwap(false, true) {
				insert()
			}
		})
	}

	for _, tc := range []struct {
		name, pref, during string
		act                func(t *testing.T, issueID string)
	}{
		{"comment, notifications kept", "muted", protocol.EventTaskQueued, func(t *testing.T, id string) { comment(t, id) }},
		{"comment, notifications archived", "all", protocol.EventInboxBatchArchived, func(t *testing.T, id string) { comment(t, id) }},
		{"comment, archived while the run is queued", "all", protocol.EventTaskQueued, func(t *testing.T, id string) { comment(t, id) }},
		{"rerun", "muted", protocol.EventTaskQueued, rerun},
		{"status change", "muted", protocol.EventTaskQueued, assign},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dbfx.Exec(t, `
				INSERT INTO notification_preference (workspace_id, user_id, preferences)
				VALUES ($1, $2, jsonb_build_object('auto_archive_on_agent_trigger', $3::text))
				ON CONFLICT (workspace_id, user_id) DO UPDATE SET preferences = EXCLUDED.preferences
			`, testWorkspaceID, testUserID, tc.pref)
			issue := createIssueForTest(t, map[string]any{"title": "arrives during dispatch", "status": "backlog"})
			updateIssueForOutcome(t, issue.ID, map[string]any{"assignee_type": "agent", "assignee_id": agentID})
			dbfx.Cleanup(t, `DELETE FROM inbox_item WHERE issue_id = $1`, issue.ID)

			before := mention(t, issue.ID)
			var during string
			arriveOn(tc.during, issue.ID, func() { during = mention(t, issue.ID) })
			tc.act(t, issue.ID)

			if during == "" {
				t.Fatalf("no %s event while dispatching", tc.during)
			}
			if at, archived := row(t, during); at != nil || archived {
				t.Fatalf("mention during dispatch settled=%v archived=%v, want neither", at, archived)
			}
			at, archived := row(t, before)
			if wantArchived := tc.pref == "all"; archived != wantArchived || (at != nil) == wantArchived {
				t.Fatalf("earlier mention settled=%v archived=%v, want archived=%v", at, archived, wantArchived)
			}
		})
	}

	// A reply that joins a run already queued settles by its own time, not the
	// run's: the mention came after the run was created.
	t.Run("comment merged into a queued run", func(t *testing.T) {
		dbfx.Exec(t, `UPDATE notification_preference SET preferences = '{"auto_archive_on_agent_trigger": "muted"}' WHERE workspace_id = $1 AND user_id = $2`, testWorkspaceID, testUserID)
		issue := createIssueForTest(t, map[string]any{"title": "merged into a queued run", "status": "backlog"})
		updateIssueForOutcome(t, issue.ID, map[string]any{"assignee_type": "agent", "assignee_id": agentID})
		dbfx.Cleanup(t, `DELETE FROM inbox_item WHERE issue_id = $1`, issue.ID)

		first := comment(t, issue.ID)
		id := mention(t, issue.ID)
		merged := comment(t, issue.ID, first.ID)

		var runs int
		if err := testPool.QueryRow(t.Context(), `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&runs); err != nil || runs != 1 {
			t.Fatalf("runs = %d err=%v, want the reply to join the first run", runs, err)
		}
		var commentedAt time.Time
		if err := testPool.QueryRow(t.Context(), `SELECT created_at FROM comment WHERE id = $1`, merged.ID).Scan(&commentedAt); err != nil {
			t.Fatalf("read comment: %v", err)
		}
		if at, _ := row(t, id); at == nil || !at.Equal(commentedAt) {
			t.Fatalf("settled_at = %v, want the comment's time %v", at, commentedAt)
		}
	})
}

// The client orders a reply and the end of a snooze by these two times, so the
// list and a single row both have to tell them apart within one second.
func TestInboxResponsesKeepSettleOrderWithinASecond(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	issue := createIssueForTest(t, map[string]any{"title": "same second", "status": "backlog"})
	dbfx.Cleanup(t, `DELETE FROM inbox_item WHERE issue_id = $1`, issue.ID)
	second := time.Now().Add(-time.Hour).Truncate(time.Second)
	settledAt, snoozedUntil := second.Add(100*time.Millisecond), second.Add(900*time.Millisecond)
	id := uuidToString(dbid.NewV7())
	dbfx.Exec(t, `
		INSERT INTO inbox_item (id, workspace_id, recipient_type, recipient_id, type, severity, issue_id, title, details, created_at, settled_at, snoozed_until)
		VALUES ($1, $2, 'member', $3, 'mentioned', 'action_required', $4, 'same second', '{}'::jsonb, $5, $6, $7)
	`, id, testWorkspaceID, testUserID, issue.ID, second.Add(-time.Hour), settledAt, snoozedUntil)

	check := func(from string, item InboxItemResponse) {
		t.Helper()
		if item.SettledAt == nil || item.SnoozedUntil == nil {
			t.Fatalf("%s: settled_at=%v snoozed_until=%v, want both", from, item.SettledAt, item.SnoozedUntil)
		}
		for got, want := range map[string]time.Time{*item.SettledAt: settledAt, *item.SnoozedUntil: snoozedUntil} {
			if at, err := time.Parse(time.RFC3339Nano, got); err != nil || !at.Equal(want) {
				t.Fatalf("%s: got %q (err %v), want %v", from, got, err, want)
			}
		}
	}

	var listed []InboxItemResponse
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListInbox), inboxRequest(http.MethodGet, "/api/inbox?fresh=1", testWorkspaceID)).
		Want(http.StatusOK).JSON(&listed)
	found := false
	for _, item := range listed {
		if item.ID == id {
			found = true
			check("list", item)
		}
	}
	if !found {
		t.Fatal("the row is not in the list")
	}
	var single InboxItemResponse
	testutil.Call(t, testHandler.MarkInboxRead,
		withURLParam(newRequest(http.MethodPost, "/api/inbox/"+id+"/read", nil), "id", id)).Want(http.StatusOK).JSON(&single)
	check("single", single)
}

// A reply to a person need not dispatch an agent or opt into auto-archive.
func TestPlainReplySettlesOnlyEarlierDirectMentions(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	issue := createIssueForTest(t, map[string]any{"title": "Reply to a person"})
	other := dbfx.User(t, "Other recipient", "other-reply@multica.test")
	dbfx.Cleanup(t, "DELETE FROM inbox_item WHERE issue_id = $1", issue.ID)
	seed := func(recipient, via string, at time.Time) string {
		return insertOldInboxRow(t, testWorkspaceID, "Mention", testutil.Cols{
			"recipient_id": recipient, "type": "mentioned", "issue_id": issue.ID,
			"details": `{"comment_id":"source","mention_via":"` + via + `"}`, "created_at": at,
		})
	}
	before := time.Now().Add(-time.Minute)
	cases := []struct {
		name        string
		id          string
		wantSettled bool
	}{
		{"my direct mention", seed(testUserID, "member", before), true},
		{"another recipient", seed(other, "member", before), false},
		{"broadcast", seed(testUserID, "all", before), false},
		{"later mention", seed(testUserID, "member", time.Now().Add(time.Hour)), false},
		{"open question", insertOldInboxRow(t, testWorkspaceID, "Question", testutil.Cols{"issue_id": issue.ID, "type": "agent_question"}), false},
	}
	testutil.Call(t, testHandler.CreateComment, withURLParam(newRequest("POST", "/api/issues/"+issue.ID+"/comments",
		map[string]any{"content": "Approved."}), "id", issue.ID)).Want(http.StatusCreated)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var settled, read, archived bool
			dbfx.QueryRow(t, "SELECT settled_at IS NOT NULL, read, archived FROM inbox_item WHERE id = $1", tc.id).Scan(&settled, &read, &archived)
			if settled != tc.wantSettled || read || archived {
				t.Errorf("settled=%v read=%v archived=%v, want settled=%v, unread and active", settled, read, archived, tc.wantSettled)
			}
		})
	}
}
