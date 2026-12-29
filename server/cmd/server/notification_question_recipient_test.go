package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/inbox"
	"github.com/multica-ai/multica/server/internal/realtime"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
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
	question := fx.store(t, issueID, taskID, content, parentID)
	fx.publish(question)
	return question.ID
}

// store saves a question without telling anyone yet, so a test can act on it
// before or while its cards go out.
func (fx *questionFixture) store(t *testing.T, issueID, taskID, content string, parentID *string) handler.CommentResponse {
	t.Helper()
	question := json.RawMessage(`{"questions":[{"id":"q","type":"single","title":"Merge?","options":[{"id":"a","label":"Yes"},{"id":"b","label":"No"}]}]}`)
	cols := testutil.Cols{
		"author_type": "agent", "author_id": fx.workerA, "source_task_id": taskID, "question": string(question),
	}
	if parentID != nil {
		cols["parent_id"] = *parentID
	}
	return handler.CommentResponse{
		ID: fx.f.Comment(t, issueID, content, cols), IssueID: issueID, AuthorType: "agent", AuthorID: fx.workerA, Content: content,
		Type: "comment", ParentID: parentID, SourceTaskID: &taskID, Question: question,
	}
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

// A mention link may spell a UUID in any case. It is still one member, who gets
// one row.
func TestAgentQuestionRecipient_OneCardHoweverTheMentionIsSpelled(t *testing.T) {
	fx := newQuestionFixture(t)
	upper := strings.ToUpper(fx.ann)
	for name, mentions := range map[string]string{
		"canonical": memberMention(fx.ann),
		"uppercase": memberMention(upper),
		"both":      memberMention(upper) + " " + memberMention(fx.ann),
	} {
		t.Run(name, func(t *testing.T) {
			issueID := fx.issue(t, nil)
			addTestSubscriber(t, issueID, "member", fx.ann, "manual")
			fx.ask(t, issueID, fx.autopilotRun(t, issueID), mentions+" Merge?", nil)
			fx.wantOnlyQuestion(t, issueID, fx.ann)
		})
	}
}

// Dismissing keeps delivered rows for follow-up, and never creates new work
// for recipients who had not received the question yet.
func TestAgentQuestionRecipient_ClosedAroundDelivery(t *testing.T) {
	fx := newQuestionFixture(t)
	var announced []string
	onAnnounce := func() {}
	fx.bus.Subscribe(protocol.EventInboxNew, func(e events.Event) {
		item := e.Payload.(map[string]any)["item"].(map[string]any)
		announced = append(announced, item["recipient_id"].(string))
		onAnnounce()
	})
	// setup stores a question for ann and ben without delivering it.
	setup := func(t *testing.T) handler.CommentResponse {
		t.Helper()
		announced, onAnnounce = nil, func() {}
		issueID := fx.issue(t, nil)
		addTestSubscriber(t, issueID, "member", fx.ann, "manual")
		return fx.store(t, issueID, fx.autopilotRun(t, issueID), memberMention(fx.ann)+" "+memberMention(fx.ben)+" Merge?", nil)
	}
	// Mirror the dismiss endpoint while controlling the commit boundary.
	dismiss := func(t *testing.T, q *db.Queries, question handler.CommentResponse) int {
		t.Helper()
		dismissed, err := q.DismissCommentQuestion(t.Context(), db.DismissCommentQuestionParams{
			ID: parseUUID(question.ID), WorkspaceID: parseUUID(testWorkspaceID),
		})
		if err != nil {
			t.Fatalf("dismiss: %v", err)
		}
		rows, err := q.FollowUpDismissedQuestion(t.Context(), db.FollowUpDismissedQuestionParams{
			WorkspaceID: dismissed.WorkspaceID, IssueID: dismissed.IssueID, DismissedBy: parseUUID(fx.ann), CommentID: question.ID,
		})
		if err != nil {
			t.Fatalf("convert cards: %v", err)
		}
		return len(rows)
	}
	// wantRetired is both cards archived and no other row standing in for them.
	wantRetired := func(t *testing.T, issueID string) {
		t.Helper()
		fx.wantOnlyQuestion(t, issueID)
		want := map[string][]string{fx.ann: {agentQuestionInboxType}, fx.ben: {agentQuestionInboxType}}
		if got := fx.rows(t, issueID, true); !reflect.DeepEqual(got, want) {
			t.Fatalf("archived rows = %v, want %v", got, want)
		}
	}

	t.Run("while cards are announced", func(t *testing.T) {
		question := setup(t)
		converted := -1
		onAnnounce = func() {
			if converted < 0 {
				converted = dismiss(t, db.New(testPool), question)
			}
		}
		fx.publish(question)
		want := map[string][]string{fx.ann: {"question_follow_up"}, fx.ben: {"question_follow_up"}}
		if got := fx.rows(t, question.IssueID, false); converted != 2 || !reflect.DeepEqual(got, want) {
			t.Fatalf("converted %d cards, rows = %v, want %v", converted, got, want)
		}
		if n := fx.f.Count(t, `SELECT count(*) FROM inbox_item WHERE issue_id = $1 AND read <> (recipient_id = $2)`, question.IssueID, fx.ann); n != 0 {
			t.Fatalf("%d incorrect read states, only the dismisser should have read the card", n)
		}
	})

	t.Run("dismissal still committing", func(t *testing.T) {
		question := setup(t)
		tx, pid := beginBlocker(t)
		dismiss(t, db.New(tx), question)
		done := make(chan struct{})
		go func() { defer close(done); fx.publish(question) }()
		waitBlockedBy(t, pid)
		if err := tx.Commit(t.Context()); err != nil {
			t.Fatalf("commit dismissal: %v", err)
		}
		<-done
		wantRetired(t, question.IssueID)
		if len(announced) != 0 {
			t.Fatalf("announced a closed question to %v", announced)
		}
	})

	// Deleting the answer opens the question again and brings its cards back,
	// so they have to exist.
	t.Run("answered first", func(t *testing.T) {
		question := setup(t)
		answerID := fx.f.Comment(t, question.IssueID, "Yes", testutil.Cols{"author_id": fx.asker, "parent_id": question.ID})
		if _, err := db.New(testPool).MarkCommentQuestionAnswered(t.Context(), db.MarkCommentQuestionAnsweredParams{
			ID: parseUUID(question.ID), WorkspaceID: parseUUID(testWorkspaceID), AnswerCommentID: parseUUID(answerID),
		}); err != nil {
			t.Fatalf("answer: %v", err)
		}
		fx.publish(question)
		wantRetired(t, question.IssueID)
		if len(announced) != 0 {
			t.Fatalf("announced a closed question to %v", announced)
		}
	})

	// A workspace delete locks the workspace, then its issues. Delivery takes
	// them in the same order, so the two cannot deadlock.
	t.Run("workspace delete in progress", func(t *testing.T) {
		question := setup(t)
		tx, pid := beginBlocker(t)
		if _, err := tx.Exec(t.Context(), `SELECT id FROM workspace WHERE id = $1 FOR UPDATE`, testWorkspaceID); err != nil {
			t.Fatalf("lock workspace: %v", err)
		}
		done := make(chan struct{})
		go func() { defer close(done); fx.publish(question) }()
		waitBlockedBy(t, pid)
		if _, err := tx.Exec(t.Context(), `SELECT id FROM issue WHERE id = $1 FOR UPDATE`, question.IssueID); err != nil {
			t.Fatalf("lock issue: %v", err)
		}
		if err := tx.Rollback(t.Context()); err != nil {
			t.Fatalf("release: %v", err)
		}
		<-done
		fx.wantOnlyQuestion(t, question.IssueID, fx.ann, fx.ben)
	})
}

// An answer is taken back when the asking agent cannot be started, which opens
// the question again. Everyone it is for then needs their card, including those
// whose card was written while the answer held the question closed. These cases
// go through the real answer endpoint, with only the start made to fail.
func TestAgentQuestionRecipient_AnswerTakenBack(t *testing.T) {
	fx := newQuestionFixture(t)
	hub := realtime.NewHub()
	go hub.Run()
	router, _ := NewRouterWithOptions(testPool, hub, fx.bus, analytics.NoopClient{}, nil, RouterOptions{})
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)

	// Starting this fixture's agent first waits for an advisory lock a test
	// may hold, then fails.
	trigger := "test_fail_start_" + strings.ReplaceAll(fx.workerA, "-", "")
	if err := testutil.ExecDDL(t.Context(), testPool, `
		CREATE FUNCTION `+trigger+`() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			PERFORM pg_advisory_xact_lock(hashtextextended(NEW.agent_id::text, 0));
			RAISE EXCEPTION 'injected start failure';
		END $$;
		CREATE TRIGGER `+trigger+` BEFORE INSERT ON comment_delivery_obligation
		FOR EACH ROW WHEN (NEW.agent_id = '`+fx.workerA+`') EXECUTE FUNCTION `+trigger+`();
	`); err != nil {
		t.Fatalf("inject start failure: %v", err)
	}
	t.Cleanup(func() {
		if err := testutil.ExecDDL(context.Background(), testPool, `
			DROP TRIGGER IF EXISTS `+trigger+` ON comment_delivery_obligation;
			DROP FUNCTION IF EXISTS `+trigger+`();
		`); err != nil {
			t.Errorf("remove injected start failure: %v", err)
		}
	})

	var mu sync.Mutex
	var announced []string
	fx.bus.Subscribe(protocol.EventInboxNew, func(e events.Event) {
		mu.Lock()
		defer mu.Unlock()
		announced = append(announced, e.Payload.(map[string]any)["item"].(map[string]any)["recipient_id"].(string))
	})
	wantAnnounced := func(t *testing.T, want ...string) {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		got := slices.Sorted(slices.Values(announced))
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatalf("announced to %v, want %v", got, want)
		}
	}
	setup := func(t *testing.T) handler.CommentResponse {
		t.Helper()
		mu.Lock()
		announced = nil
		mu.Unlock()
		issueID := fx.issue(t, nil)
		return fx.store(t, issueID, fx.autopilotRun(t, issueID), memberMention(fx.ann)+" "+memberMention(fx.ben)+" Merge?", nil)
	}
	answer := func(questionID string) (int, error) {
		req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/comments/"+questionID+"/question-answer",
			strings.NewReader(`{"answers":[{"question_id":"q","option_ids":["a"]}]}`))
		if err != nil {
			return 0, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+testToken)
		req.Header.Set("X-Workspace-ID", testWorkspaceID)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, err
		}
		return resp.StatusCode, resp.Body.Close()
	}
	wantTakenBack := func(t *testing.T, questionID string, status int, err error) {
		t.Helper()
		if err != nil || status != http.StatusServiceUnavailable {
			t.Fatalf("answer = %d, %v; want 503", status, err)
		}
		if n := fx.f.Count(t, `SELECT count(*) FROM comment WHERE id = $1 AND question_answered_at IS NULL`, questionID); n != 1 {
			t.Fatal("the question did not open again")
		}
	}

	t.Run("cards written after the answer", func(t *testing.T) {
		question := setup(t)
		tx, pid := beginBlocker(t)
		if _, err := tx.Exec(t.Context(), `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, fx.workerA); err != nil {
			t.Fatalf("hold the start: %v", err)
		}
		var status int
		var answerErr error
		done := make(chan struct{})
		go func() { defer close(done); status, answerErr = answer(question.ID) }()
		waitBlockedBy(t, pid)

		fx.publish(question)
		fx.wantOnlyQuestion(t, question.IssueID)
		wantAnnounced(t)

		if err := tx.Rollback(t.Context()); err != nil {
			t.Fatalf("release the start: %v", err)
		}
		<-done
		wantTakenBack(t, question.ID, status, answerErr)
		fx.wantOnlyQuestion(t, question.IssueID, fx.ann, fx.ben)
		wantAnnounced(t, fx.ann, fx.ben)
	})

	t.Run("card its recipient archived before the answer", func(t *testing.T) {
		question := setup(t)
		fx.publish(question)
		fx.f.Exec(t, `UPDATE inbox_item SET archived = true WHERE issue_id = $1 AND recipient_id = $2`, question.IssueID, fx.ann)

		status, err := answer(question.ID)
		wantTakenBack(t, question.ID, status, err)
		fx.wantOnlyQuestion(t, question.IssueID, fx.ben)
		// Both heard of it on delivery, and neither hears of it again.
		wantAnnounced(t, fx.ann, fx.ben)
	})
}

// beginBlocker opens a transaction other connections can be made to wait on.
func beginBlocker(t *testing.T) (pgx.Tx, int) {
	t.Helper()
	tx, err := testPool.Begin(t.Context())
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	t.Cleanup(func() { tx.Rollback(context.Background()) })
	var pid int
	if err := tx.QueryRow(t.Context(), `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		t.Fatalf("backend pid: %v", err)
	}
	return tx, pid
}

func waitBlockedBy(t *testing.T, pid int) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		var blocked bool
		if err := testPool.QueryRow(t.Context(), `SELECT EXISTS (
			SELECT 1 FROM pg_stat_activity WHERE $1::int = ANY(pg_blocking_pids(pid)))`, pid).Scan(&blocked); err != nil {
			t.Fatalf("poll blocked backends: %v", err)
		}
		if blocked {
			return
		}
	}
	t.Fatal("nothing waited on the held locks, so the interleaving under test did not happen")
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
