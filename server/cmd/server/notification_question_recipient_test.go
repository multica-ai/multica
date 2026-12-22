package main

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/inbox"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// questionFixture is one issue handled by a squad, plus the members an agent
// question about it could reach. armed created the autopilot trigger: runs it
// starts carry them as originator although they never asked for anything.
type questionFixture struct {
	turnSettlementFixture
	bus                                       *events.Bus
	armed, asker, assignee, creator, ann, ben string
}

func newQuestionFixture(t *testing.T) *questionFixture {
	t.Helper()
	fx := &questionFixture{turnSettlementFixture: newTurnSettlementFixture(t), bus: newTurnTestBus(t)}
	for name, id := range map[string]*string{
		"armed": &fx.armed, "asker": &fx.asker, "assignee": &fx.assignee,
		"creator": &fx.creator, "ann": &fx.ann, "ben": &fx.ben,
	} {
		*id = fx.f.User(t, name, "question-"+name+"@multica.ai")
		fx.f.Member(t, testWorkspaceID, *id, "member")
		// Agent comments reach these members live, so a second row for the
		// same question cannot hide behind turn settlement.
		setNotificationPref(t, *id, inbox.SquadHandoffsPref, "all")
	}
	return fx
}

// issue is assigned to the squad and created by an agent unless overridden, so
// by default it names no member at all.
func (fx *questionFixture) issue(t *testing.T, over testutil.Cols) string {
	t.Helper()
	cols := testutil.Cols{
		"assignee_type": "squad", "assignee_id": fx.squadID,
		"creator_type": "agent", "creator_id": fx.leaderID,
	}
	for k, v := range over {
		cols[k] = v
	}
	issueID := fx.f.Issue(t, "question recipient", cols)
	for _, table := range []string{"inbox_item", "issue_subscriber", "issue_unread", "issue_notify_cursor"} {
		fx.f.Cleanup(t, `DELETE FROM `+table+` WHERE issue_id = $1`, issueID)
	}
	return issueID
}

func (fx *questionFixture) run(t *testing.T, issueID, originator, source string, over testutil.Cols) string {
	t.Helper()
	cols := testutil.Cols{
		"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "completed",
		"originator_user_id": originator, "accountable_user_id": originator, "originator_source": source,
	}
	for k, v := range over {
		cols[k] = v
	}
	return fx.f.Task(t, fx.workerA, cols)
}

func (fx *questionFixture) autopilotRun(t *testing.T, issueID string) string {
	return fx.run(t, issueID, fx.armed, "trigger_owner", testutil.Cols{"trigger_evidence_kind": "autopilot_run"})
}

// handOff adds agent handoffs below a run; each copies its originator.
func (fx *questionFixture) handOff(t *testing.T, issueID, originator, from string, hops int) string {
	for range hops {
		from = fx.run(t, issueID, originator, "delegation", testutil.Cols{"delegated_from_task_id": from})
	}
	return from
}

// wokenRun is the run of a wakeup registered by the run from, or by the member
// themselves when from is nil.
func (fx *questionFixture) wokenRun(t *testing.T, issueID, originator string, from any) string {
	return fx.run(t, issueID, originator, "trigger_owner", testutil.Cols{
		"trigger_evidence_kind": "issue_wakeup", "delegated_from_task_id": from,
		"context": `{"wakeup_id":"` + dbid.NewV7().String() + `"}`,
	})
}

// ask posts a question from taskID the way the HTTP handler does.
func (fx *questionFixture) ask(t *testing.T, issueID, taskID, content string, parentID *string) string {
	t.Helper()
	question := json.RawMessage(`{"questions":[{"id":"q","type":"single","title":"Merge?","options":[{"id":"a","label":"Yes"},{"id":"b","label":"No"}]}]}`)
	cols := testutil.Cols{
		"author_type": "agent", "author_id": fx.workerA, "source_task_id": taskID, "question": string(question),
	}
	if parentID != nil {
		cols["parent_id"] = *parentID
	}
	id := fx.f.Comment(t, issueID, content, cols)
	fx.publish(handler.CommentResponse{
		ID: id, IssueID: issueID, AuthorType: "agent", AuthorID: fx.workerA, Content: content,
		Type: "comment", ParentID: parentID, SourceTaskID: &taskID, Question: question,
	})
	return id
}

func (fx *questionFixture) publish(c handler.CommentResponse) {
	fx.bus.Publish(events.Event{
		Type: protocol.EventCommentCreated, WorkspaceID: testWorkspaceID, ActorType: c.AuthorType, ActorID: c.AuthorID,
		Payload: map[string]any{"comment": c, "issue_title": "question recipient", "issue_status": "in_progress"},
	})
}

// rows returns every inbox row on the issue by recipient, so a test states who
// was notified, of what, and that nobody else was.
func (fx *questionFixture) rows(t *testing.T, issueID string, archived bool) map[string][]string {
	t.Helper()
	got := map[string][]string{}
	r, err := testPool.Query(context.Background(),
		`SELECT recipient_id::text, type FROM inbox_item WHERE issue_id = $1 AND archived = $2 ORDER BY type`, issueID, archived)
	if err != nil {
		t.Fatalf("query inbox: %v", err)
	}
	defer r.Close()
	for r.Next() {
		var id, typ string
		if err := r.Scan(&id, &typ); err != nil {
			t.Fatalf("scan inbox: %v", err)
		}
		got[id] = append(got[id], typ)
	}
	if err := r.Err(); err != nil {
		t.Fatalf("read inbox: %v", err)
	}
	return got
}

func (fx *questionFixture) wantOnlyQuestion(t *testing.T, issueID string, recipients ...string) {
	t.Helper()
	want := map[string][]string{}
	for _, id := range recipients {
		want[id] = []string{agentQuestionInboxType}
	}
	if got := fx.rows(t, issueID, false); !reflect.DeepEqual(got, want) {
		t.Fatalf("inbox rows by recipient = %v, want %v", got, want)
	}
}

// MUL-11905: the card went to whoever armed the autopilot instead of the member
// it named, because every run in the chain carries that person's authorization.
func TestAgentQuestionRecipient_WhoStartedTheChain(t *testing.T) {
	fx := newQuestionFixture(t)
	assigned := testutil.Cols{"assignee_type": "member", "assignee_id": fx.assignee}
	created := testutil.Cols{"creator_type": "member", "creator_id": fx.creator}
	both := testutil.Cols{"assignee_type": "member", "assignee_id": fx.assignee, "creator_type": "member", "creator_id": fx.creator}

	for _, tc := range []struct {
		name  string
		issue testutil.Cols
		run   func(t *testing.T, issueID string) string
		want  string
	}{
		{"autopilot, member assignee", both, func(t *testing.T, i string) string {
			return fx.handOff(t, i, fx.armed, fx.autopilotRun(t, i), 3)
		}, fx.assignee},
		{"autopilot, member creator", created, func(t *testing.T, i string) string {
			return fx.handOff(t, i, fx.armed, fx.autopilotRun(t, i), 3)
		}, fx.creator},
		{"autopilot, nobody else to ask", nil, func(t *testing.T, i string) string {
			return fx.handOff(t, i, fx.armed, fx.autopilotRun(t, i), 3)
		}, fx.armed},
		{"member asked, agents handed off", both, func(t *testing.T, i string) string {
			return fx.handOff(t, i, fx.asker, fx.run(t, i, fx.asker, "direct_human", nil), 3)
		}, fx.asker},
		{"member asked, the run set a wakeup", both, func(t *testing.T, i string) string {
			return fx.wokenRun(t, i, fx.asker, fx.run(t, i, fx.asker, "direct_human", nil))
		}, fx.asker},
		{"member asked, wakeup after wakeup, then a handoff", both, func(t *testing.T, i string) string {
			first := fx.wokenRun(t, i, fx.asker, fx.handOff(t, i, fx.asker, fx.run(t, i, fx.asker, "direct_human", nil), 1))
			return fx.handOff(t, i, fx.asker, fx.wokenRun(t, i, fx.asker, first), 1)
		}, fx.asker},
		// Each wake sets the next one, as an agent polling something does.
		{"member asked, forty wakeups ago", both, func(t *testing.T, i string) string {
			run := fx.run(t, i, fx.asker, "direct_human", nil)
			for range 40 {
				run = fx.wokenRun(t, i, fx.asker, run)
			}
			return run
		}, fx.asker},
		{"member set the wakeup themselves", both, func(t *testing.T, i string) string {
			return fx.wokenRun(t, i, fx.asker, nil)
		}, fx.asker},
		{"autopilot run set a wakeup", assigned, func(t *testing.T, i string) string {
			return fx.wokenRun(t, i, fx.armed, fx.handOff(t, i, fx.armed, fx.autopilotRun(t, i), 2))
		}, fx.assignee},
		// Same labels as a wakeup a member set, but the platform's own rule
		// started it on an issue the autopilot created.
		{"platform wakeup on an autopilot issue", assigned, func(t *testing.T, i string) string {
			return fx.run(t, i, fx.armed, "trigger_owner", testutil.Cols{
				"trigger_evidence_kind": "issue_wakeup",
				"context":               `{"wakeup_id":"` + dbid.NewV7().String() + `","wakeup_system":"child_done"}`,
			})
		}, fx.assignee},
		// The run that set the wakeup is gone, so nothing proves who asked.
		{"wakeup whose source run is gone", assigned, func(t *testing.T, i string) string {
			return fx.wokenRun(t, i, fx.armed, dbid.NewV7().String())
		}, fx.assignee},
	} {
		t.Run(tc.name, func(t *testing.T) {
			issueID := fx.issue(t, tc.issue)
			fx.ask(t, issueID, tc.run(t, issueID), "Merge?", nil)
			fx.wantOnlyQuestion(t, issueID, tc.want)
		})
	}
}

func TestAgentQuestionRecipient_MentionedMembersComeFirst(t *testing.T) {
	fx := newQuestionFixture(t)

	// The reported case: a squad issue an agent created, several handoffs into
	// an autopilot's chain.
	t.Run("autopilot chain, one member named", func(t *testing.T) {
		issueID := fx.issue(t, nil)
		addTestSubscriber(t, issueID, "member", fx.ann, "manual")
		fx.ask(t, issueID, fx.handOff(t, issueID, fx.armed, fx.autopilotRun(t, issueID), 3),
			memberMention(fx.ann)+" Merge?", nil)
		fx.wantOnlyQuestion(t, issueID, fx.ann)
	})

	t.Run("named member outranks the comment it replies to", func(t *testing.T) {
		issueID := fx.issue(t, nil)
		parent := fx.f.Comment(t, issueID, "please merge", testutil.Cols{"author_id": fx.asker})
		fx.ask(t, issueID, fx.run(t, issueID, fx.asker, "direct_human", nil), memberMention(fx.ann)+" Merge?", &parent)
		fx.wantOnlyQuestion(t, issueID, fx.ann)
	})

	// @all addresses nobody in particular: the recipient rule falls through,
	// and that recipient gets the card instead of a second, `mentioned` row.
	t.Run("@all names nobody", func(t *testing.T) {
		issueID := fx.issue(t, testutil.Cols{"assignee_type": "member", "assignee_id": fx.assignee})
		fx.ask(t, issueID, fx.autopilotRun(t, issueID), "[@all](mention://all/all) Merge?", nil)
		rows := fx.rows(t, issueID, false)
		if got := rows[fx.assignee]; !slices.Equal(got, []string{agentQuestionInboxType}) {
			t.Fatalf("assignee rows = %v, want one %s", got, agentQuestionInboxType)
		}
		if got := rows[fx.armed]; !slices.Equal(got, []string{"mentioned"}) {
			t.Fatalf("@all rows = %v, want one mentioned", got)
		}
	})

	t.Run("several members, one answer retires every card", func(t *testing.T) {
		issueID := fx.issue(t, nil)
		addTestSubscriber(t, issueID, "member", fx.ann, "manual")
		addTestSubscriber(t, issueID, "member", fx.ben, "manual")
		questionID := fx.ask(t, issueID, fx.autopilotRun(t, issueID),
			memberMention(fx.ann)+" "+memberMention(fx.ben)+" Merge?", nil)
		fx.wantOnlyQuestion(t, issueID, fx.ann, fx.ben)

		fx.publish(handler.CommentResponse{
			ID: dbid.NewV7().String(), IssueID: issueID, AuthorType: "member", AuthorID: fx.ann,
			Content: "Yes", Type: "comment", ParentID: &questionID,
			QuestionAnswer: json.RawMessage(`{"question_comment_id":"` + questionID + `","answers":[{"question_id":"q","option_ids":["a"]}]}`),
		})
		for _, id := range []string{fx.ann, fx.ben} {
			if active := fx.rows(t, issueID, false)[id]; slices.Contains(active, agentQuestionInboxType) {
				t.Fatalf("card still active after the answer: %v", active)
			}
			if got := fx.rows(t, issueID, true)[id]; !slices.Contains(got, agentQuestionInboxType) {
				t.Fatalf("archived rows = %v, want the card", got)
			}
		}
	})

	// MUL-11687: naming someone who left still directs the question. Neither
	// the inbox nor the unread dot spills over to quiet subscribers.
	t.Run("named member left the workspace", func(t *testing.T) {
		issueID := fx.issue(t, testutil.Cols{"assignee_type": "member", "assignee_id": fx.assignee})
		left := fx.f.User(t, "left", "question-left@multica.ai")
		quiet := fx.f.User(t, "quiet", "question-quiet@multica.ai")
		fx.f.Member(t, testWorkspaceID, quiet, "member")
		addTestSubscriber(t, issueID, "member", quiet, "manual")
		taskID := fx.autopilotRun(t, issueID)
		fx.ask(t, issueID, taskID, memberMention(left)+" Merge?", nil)
		publishTaskCompletedEvent(fx.bus, issueID, fx.workerA, taskID)
		fx.wantOnlyQuestion(t, issueID)
		if unread := issueUnreadRows(t, issueID); len(unread) != 0 {
			t.Fatalf("unread dots = %v, want none", unread)
		}
	})
}

// The unread dot follows the same recipient rule as the card.
func TestAgentQuestionRecipient_UnreadDotFollowsTheCard(t *testing.T) {
	fx := newQuestionFixture(t)
	issueID := fx.issue(t, testutil.Cols{"assignee_type": "member", "assignee_id": fx.assignee})
	for _, id := range []string{fx.armed, fx.assignee} {
		addTestSubscriber(t, issueID, "member", id, "manual")
		setNotificationPref(t, id, inbox.SquadHandoffsPref, "muted")
	}
	taskID := fx.handOff(t, issueID, fx.armed, fx.autopilotRun(t, issueID), 1)
	fx.ask(t, issueID, taskID, "Merge?", nil)
	publishTaskCompletedEvent(fx.bus, issueID, fx.workerA, taskID)

	fx.wantOnlyQuestion(t, issueID, fx.assignee)
	unread := issueUnreadRows(t, issueID)
	if _, ok := unread[fx.assignee]; !ok || len(unread) != 1 {
		t.Fatalf("unread dots = %v, want only the assignee %s", unread, fx.assignee)
	}
}
