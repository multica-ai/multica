package main

import (
	"testing"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/inbox"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func setTestNotifyLevel(t *testing.T, issue, user, level string) {
	t.Helper()
	q := db.New(testPool)
	ws, id, uid := util.MustParseUUID(testWorkspaceID), util.MustParseUUID(issue), util.MustParseUUID(user)
	if level == "default" {
		if err := q.ResetIssueNotificationLevel(t.Context(), db.ResetIssueNotificationLevelParams{WorkspaceID: ws, IssueID: id, UserID: uid}); err != nil {
			t.Fatal(err)
		}
		return
	}
	if n, err := q.SetIssueNotificationLevel(t.Context(), db.SetIssueNotificationLevelParams{WorkspaceID: ws, IssueID: id, UserID: uid, Level: level}); err != nil || n != 1 {
		t.Fatalf("set level %s: %d, %v", level, n, err)
	}
	workspaceFixture(t).Cleanup(t, `DELETE FROM issue_notification_level WHERE issue_id=$1 AND user_id=$2`, issue, user)
}

func TestIssueNotifyLevelFanout(t *testing.T) {
	fx := newRequestFixture(t, nil)
	project := createTestProject(t)
	fx.f.Exec(t, "UPDATE issue SET project_id=$1,assignee_type='squad',assignee_id=$2 WHERE id=$3", project, fx.squadID, fx.issueID)
	quiet := fx.member(t, "mentions", "creator")
	muted := fx.member(t, "muted", "manual")
	all := fx.member(t, "all", "commenter")
	normal := fx.member(t, "normal", "commenter")
	addProjectSubscribers(t, project, quiet, muted)
	enableStatusChanges(t, quiet, muted, all, normal)
	setTestNotifyLevel(t, fx.issueID, quiet, "mentions")
	setTestNotifyLevel(t, fx.issueID, muted, "mute")
	setTestNotifyLevel(t, fx.issueID, all, "all")
	want := func(user, kind string, n int) {
		t.Helper()
		if got := countInboxRowsByType(t, user, fx.issueID, kind); got != n {
			t.Errorf("%s: got %d %s, want %d", user, got, kind, n)
		}
	}
	comment := func(content string) {
		id := fx.f.Comment(t, fx.issueID, content, testutil.Cols{"author_type": "agent", "author_id": fx.workerA})
		publishAgentCommentEvent(fx.bus, fx.issueID, id, fx.workerA, content, "comment", nil)
	}
	comment("Progress")
	want(all, "new_comment", 1)
	want(normal, "new_comment", 0)
	comment("[@all](mention://all/all)")
	want(quiet, "mentioned", 0)
	comment(memberMention(quiet) + " " + memberMention(quiet) + " " + memberMention(muted))
	want(quiet, "mentioned", 1)
	want(muted, "mentioned", 0)
	comment("More progress")
	want(quiet, "new_comment", 0)
	want(muted, "new_comment", 0)
	q := db.New(testPool)
	event := events.Event{WorkspaceID: testWorkspaceID, ActorType: "agent", ActorID: fx.workerA}
	notify := func(kind string, details string) {
		notifySubscribers(t.Context(), q, fx.bus, fx.issueID, "in_review", testWorkspaceID, event, nil, kind, "info", "Report", "", []byte(details))
	}
	notify("status_changed", "{}")
	want(quiet, "status_changed", 0)
	want(muted, "status_changed", 0)
	want(normal, "status_changed", 1)
	want(all, "status_changed", 1)
	notify("new_comment", `{"squad_handoff":"true"}`)
	want(all, "new_comment", 3)
	setNotificationPref(t, all, "comments", "muted")
	comment("Comments disabled")
	want(all, "new_comment", 3)
	setTestNotifyLevel(t, fx.issueID, all, "default")
	setNotificationPref(t, all, "comments", "all")
	comment("Back to key updates")
	want(all, "new_comment", 3)
	_, runs := fx.ask(t, quiet, "", fx.workerA)
	fx.end(t, runs[0], "failed")
	publishTaskFailedEvent(fx.bus, fx.issueID, fx.workerA, runs[0], true)
	want(quiet, "task_failed", 0)
	publishTaskFailedEvent(fx.bus, fx.issueID, fx.workerA, runs[0], false)
	want(quiet, "task_failed", 1)
	want(muted, "task_failed", 0)
	_, runs = fx.ask(t, normal, "", fx.workerB)
	fx.end(t, runs[0], "failed")
	publishTaskFailedEvent(fx.bus, fx.issueID, fx.workerB, runs[0], false)
	want(quiet, "task_failed", 1)
	setNotificationPref(t, quiet, "mentions", "muted")
	comment(memberMention(quiet))
	want(quiet, "mentioned", 1)
	want(quiet, "new_comment", 0)
}

func TestIssueNotifyLevelDirectAndSnooze(t *testing.T) {
	fx := newRequestFixture(t, nil)
	user := fx.member(t, "snoozed", "manual")
	q := db.New(testPool)
	emit := func(kind, details string, want bool) {
		t.Helper()
		n := issueNotification(events.Event{}, "member", user, testWorkspaceID, fx.issueID, "todo", kind, "info", "Update", "", []byte(details), inbox.Preferences{})
		_, ok, err := inbox.Deliver(t.Context(), q, fx.bus, n)
		if err != nil || ok != want {
			t.Fatalf("%s %s: inserted=%v err=%v", kind, details, ok, err)
		}
	}
	emit("new_comment", "{}", true)
	fx.f.Exec(t, `UPDATE inbox_item SET snoozed_at=now(),snoozed_until=now()+interval '1 hour' WHERE issue_id=$1`, fx.issueID)
	checkSnooze := func(want int) {
		t.Helper()
		if got := fx.f.Count(t, `SELECT count(*) FROM inbox_item WHERE issue_id=$1 AND snoozed_until>now()`, fx.issueID); got != want {
			t.Fatalf("snoozed=%d want %d", got, want)
		}
	}
	setTestNotifyLevel(t, fx.issueID, user, "mute")
	emit("mentioned", `{"mention_via":"member"}`, false)
	emit("issue_assigned", "{}", false)
	checkSnooze(1)
	setTestNotifyLevel(t, fx.issueID, user, "mentions")
	emit("mentioned", `{"mention_via":"all"}`, false)
	emit("mentioned", "{}", false)
	emit("assignee_changed", "{}", false)
	emit("new_comment", `{"squad_result":"true"}`, false)
	checkSnooze(1)
	emit("mentioned", `{"mention_via":"member"}`, true)
	checkSnooze(0)
	emit("issue_assigned", "{}", true)
	emit("unassigned", "{}", true)
	setTestNotifyLevel(t, fx.issueID, user, "mute")
	emit("agent_question", "{}", true)
	emit("app_action_requested", "{}", true)
	emit("children_done", "{}", true)
}

func TestIssueNotifyLevelSurvivesSubscriptionChanges(t *testing.T) {
	fx := newRequestFixture(t, nil)
	q := db.New(testPool)
	user := fx.member(t, "rejoin", "creator")
	id, uid := util.MustParseUUID(fx.issueID), util.MustParseUUID(user)
	setTestNotifyLevel(t, fx.issueID, user, "mute")
	if err := q.RemoveIssueSubscriber(t.Context(), db.RemoveIssueSubscriberParams{IssueID: id, UserType: "member", UserID: uid}); err != nil {
		t.Fatal(err)
	}
	post := func(content string) {
		commentID := fx.f.Comment(t, fx.issueID, content, testutil.Cols{"author_type": "agent", "author_id": fx.workerA})
		publishAgentCommentEvent(fx.bus, fx.issueID, commentID, fx.workerA, content, "comment", nil)
	}
	post(memberMention(user))
	if active, err := q.IsIssueSubscriber(t.Context(), db.IsIssueSubscriberParams{IssueID: id, UserType: "member", UserID: uid}); err != nil || active {
		t.Fatalf("mention re-subscribed user: %v %v", active, err)
	}
	if err := q.SubscribeToIssueExplicitly(t.Context(), db.SubscribeToIssueExplicitlyParams{IssueID: id, UserType: "member", UserID: uid, Reason: "manual"}); err != nil {
		t.Fatal(err)
	}
	post("Agent handoff")
	post(memberMention(user))
	if got := fx.f.Count(t, "SELECT count(*) FROM inbox_item WHERE issue_id=$1 AND recipient_id=$2", id, uid); got != 0 {
		t.Fatalf("mute lost across subscription changes: %d", got)
	}
	setTestNotifyLevel(t, fx.issueID, user, "default")
	post("Final result")
	if got := countInboxRowsByType(t, user, fx.issueID, "new_comment"); got != 1 {
		t.Fatalf("reset lost manual subscription: %d", got)
	}
}

func TestIssueNotifyLevelParentBubble(t *testing.T) {
	fx := newRequestFixture(t, nil)
	user := fx.member(t, "parent", "manual")
	enableStatusChanges(t, user)
	child := fx.f.Issue(t, "Ship release", testutil.Cols{"parent_issue_id": fx.issueID})
	t.Cleanup(func() { cleanupInboxForIssue(t, child) })
	q := db.New(testPool)
	status := func(want int) {
		t.Helper()
		notifySubscribers(t.Context(), q, fx.bus, child, "in_review", testWorkspaceID, events.Event{ActorType: "agent", ActorID: fx.workerA}, nil, "status_changed", "info", "Ready", "", []byte("{}"))
		if got := countInboxRowsByType(t, user, child, "status_changed"); got != want {
			t.Fatalf("bubbled %d rows, want %d", got, want)
		}
	}
	setTestNotifyLevel(t, fx.issueID, user, "mentions")
	status(0)
	setTestNotifyLevel(t, fx.issueID, user, "default")
	status(1)
	setTestNotifyLevel(t, child, user, "mute")
	status(1)
}

func TestIssueNotifyLevelDoesNotCrossWorkspaces(t *testing.T) {
	fx := newRequestFixture(t, nil)
	user := fx.member(t, "two-workspaces", "manual")
	other := fx.f.Workspace(t, "Second", "other-"+fx.issueID)
	fx.f.Member(t, other, user, "member")
	setTestNotifyLevel(t, fx.issueID, user, "mute")
	n := issueNotification(events.Event{}, "member", user, other, fx.issueID, "todo", "new_comment", "info", "Comment", "", []byte("{}"), inbox.Preferences{})
	if _, ok, err := inbox.Deliver(t.Context(), db.New(testPool), fx.bus, n); err != nil || ok {
		t.Fatalf("mismatched workspace inserted=%v err=%v", ok, err)
	}
}
