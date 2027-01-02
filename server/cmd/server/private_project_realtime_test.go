package main

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/extension"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/realtime"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const (
	ppWorkspace     = "00000000-0000-0000-0000-0000000000a1"
	ppPrivate       = "00000000-0000-0000-0000-0000000000b1"
	ppPublic        = "00000000-0000-0000-0000-0000000000b2"
	ppMember        = "00000000-0000-0000-0000-0000000000c1"
	ppShared        = "00000000-0000-0000-0000-0000000000c2" // member of both private projects
	ppSecretIssue   = "00000000-0000-0000-0000-0000000000d1"
	ppPublicIssue   = "00000000-0000-0000-0000-0000000000d2"
	ppSecretTask    = "00000000-0000-0000-0000-0000000000e1"
	ppSecretComment = "00000000-0000-0000-0000-0000000000f1"

	// A second private project with its own member, and issue-less runs.
	ppPrivate2         = "00000000-0000-0000-0000-0000000000b3"
	ppOther            = "00000000-0000-0000-0000-0000000000c3"
	ppSecretIssue2     = "00000000-0000-0000-0000-0000000000d3"
	ppAutopilotRun     = "00000000-0000-0000-0000-0000000000a3"
	ppAutopilot        = "00000000-0000-0000-0000-0000000000a4"
	ppAutopilotTask    = "00000000-0000-0000-0000-0000000000e2"
	ppQuickCreateTask  = "00000000-0000-0000-0000-0000000000e3"
	ppCrossProjectTask = "00000000-0000-0000-0000-0000000000e4"

	// Workspace members in no private project, and another issue in the
	// first private project.
	ppPlain         = "00000000-0000-0000-0000-0000000000c4"
	ppGuest         = "00000000-0000-0000-0000-0000000000c5"
	ppSecretSibling = "00000000-0000-0000-0000-0000000000d4"

	ppProjectChat       = "00000000-0000-0000-0000-000000000101"
	ppPublicProjectChat = "00000000-0000-0000-0000-000000000102"
	ppOrdinaryChat      = "00000000-0000-0000-0000-000000000103"
	ppBrokenChat        = "00000000-0000-0000-0000-000000000104"
	ppDeletedChat       = "00000000-0000-0000-0000-000000000105"
)

type fakeAudienceQuerier struct {
	fail bool
	// noPrivateProjects makes the workspace have no private project at all.
	noPrivateProjects bool
}

func ppUUID(s string) pgtype.UUID {
	id, err := util.ParseUUID(s)
	if err != nil {
		panic(err)
	}
	return id
}

func (f fakeAudienceQuerier) ListPrivateProjectAudience(context.Context, pgtype.UUID) ([]db.ListPrivateProjectAudienceRow, error) {
	if f.fail {
		return nil, errors.New("db down")
	}
	if f.noPrivateProjects {
		return nil, nil
	}
	// The audience is these rows and nothing else: nobody is added for their
	// workspace role.
	return []db.ListPrivateProjectAudienceRow{
		{ProjectID: ppUUID(ppPrivate), UserID: ppUUID(ppMember)},
		{ProjectID: ppUUID(ppPrivate), UserID: ppUUID(ppShared)},
		{ProjectID: ppUUID(ppPrivate2), UserID: ppUUID(ppShared)},
		{ProjectID: ppUUID(ppPrivate2), UserID: ppUUID(ppOther)},
	}, nil
}

func (fakeAudienceQuerier) GetIssueProjectID(_ context.Context, id pgtype.UUID) (pgtype.UUID, error) {
	switch util.UUIDToString(id) {
	case ppSecretIssue, ppSecretSibling:
		return ppUUID(ppPrivate), nil
	case ppPublicIssue:
		return ppUUID(ppPublic), nil
	case ppSecretIssue2:
		return ppUUID(ppPrivate2), nil
	}
	return pgtype.UUID{}, pgx.ErrNoRows
}

func (fakeAudienceQuerier) ListMembers(_ context.Context, ws pgtype.UUID) ([]db.Member, error) {
	var out []db.Member
	for _, id := range []string{ppMember, ppShared, ppOther, ppPlain} {
		out = append(out, db.Member{WorkspaceID: ws, UserID: ppUUID(id), Role: "member"})
	}
	return append(out, db.Member{WorkspaceID: ws, UserID: ppUUID(ppGuest), Role: "guest"}), nil
}

func (fakeAudienceQuerier) ListProjects(_ context.Context, arg db.ListProjectsParams) ([]db.Project, error) {
	return []db.Project{
		{ID: ppUUID(ppPublic), WorkspaceID: arg.WorkspaceID, Title: "Public"},
		{ID: ppUUID(ppPrivate), WorkspaceID: arg.WorkspaceID, Title: "Private"},
		{ID: ppUUID(ppPrivate2), WorkspaceID: arg.WorkspaceID, Title: "Private 2"},
	}, nil
}

func (fakeAudienceQuerier) GetCommentIssueProjectID(_ context.Context, id pgtype.UUID) (pgtype.UUID, error) {
	if util.UUIDToString(id) == ppSecretComment {
		return ppUUID(ppPrivate), nil
	}
	return pgtype.UUID{}, pgx.ErrNoRows
}

func (fakeAudienceQuerier) GetAgentTask(_ context.Context, id pgtype.UUID) (db.AgentTaskQueue, error) {
	switch util.UUIDToString(id) {
	case ppSecretTask:
		return db.AgentTaskQueue{ID: id, IssueID: ppUUID(ppSecretIssue)}, nil
	case ppAutopilotTask:
		return db.AgentTaskQueue{ID: id, AutopilotRunID: ppUUID(ppAutopilotRun)}, nil
	case ppQuickCreateTask:
		return db.AgentTaskQueue{ID: id, Context: []byte(`{"type":"quick_create","project_id":"` + ppPrivate + `"}`)}, nil
	case ppCrossProjectTask:
		return db.AgentTaskQueue{ID: id, Context: []byte(`{"type":"quick_create","project_id":"` + ppPrivate + `","parent_issue_id":"` + ppSecretIssue2 + `"}`)}, nil
	}
	return db.AgentTaskQueue{}, pgx.ErrNoRows
}

func (fakeAudienceQuerier) GetAutopilot(_ context.Context, id pgtype.UUID) (db.Autopilot, error) {
	if util.UUIDToString(id) == ppAutopilot {
		return db.Autopilot{ID: id, ProjectID: ppUUID(ppPrivate)}, nil
	}
	return db.Autopilot{}, pgx.ErrNoRows
}

func (f fakeAudienceQuerier) GetChatSession(_ context.Context, id pgtype.UUID) (db.ChatSession, error) {
	switch util.UUIDToString(id) {
	case ppProjectChat:
		return db.ChatSession{ID: id, ProjectID: ppUUID(ppPrivate), IsProjectMain: true}, nil
	case ppPublicProjectChat:
		return db.ChatSession{ID: id, ProjectID: ppUUID(ppPublic), IsProjectMain: true}, nil
	case ppOrdinaryChat:
		return db.ChatSession{ID: id}, nil
	case ppBrokenChat:
		return db.ChatSession{}, errors.New("db down")
	}
	return db.ChatSession{}, pgx.ErrNoRows
}

func (f fakeAudienceQuerier) ListIssueProjectIDs(ctx context.Context, ids []pgtype.UUID) ([]db.ListIssueProjectIDsRow, error) {
	var rows []db.ListIssueProjectIDsRow
	for _, id := range ids {
		projectID, err := f.GetIssueProjectID(ctx, id)
		if err == nil {
			rows = append(rows, db.ListIssueProjectIDsRow{ID: id, ProjectID: projectID})
		}
	}
	return rows, nil
}

func (fakeAudienceQuerier) ListAutopilotRunProjectIDs(_ context.Context, ids []pgtype.UUID) ([]db.ListAutopilotRunProjectIDsRow, error) {
	var rows []db.ListAutopilotRunProjectIDsRow
	for _, id := range ids {
		if id == ppUUID(ppAutopilotRun) {
			rows = append(rows, db.ListAutopilotRunProjectIDsRow{ID: id, ProjectID: ppUUID(ppPrivate)})
		}
	}
	return rows, nil
}

func privateAudienceScopes(fb *fakeBroadcaster) []string {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	var out []string
	for _, c := range fb.scopeCalls {
		if c.scopeType == realtime.ScopeWorkspaceMember {
			out = append(out, c.scopeID)
		}
	}
	sort.Strings(out)
	return out
}

func TestRegisterListeners_PrivateProjectEventsReachOnlyItsAudience(t *testing.T) {
	want := []string{
		realtime.WorkspaceMemberScopeID(ppWorkspace, ppMember),
		realtime.WorkspaceMemberScopeID(ppWorkspace, ppShared),
	}
	sort.Strings(want)
	private := []events.Event{
		{Type: protocol.EventIssueUpdated, Payload: map[string]any{"issue": map[string]any{"id": ppSecretIssue, "project_id": ppPrivate}}},
		{Type: protocol.EventIssueUpdated, Payload: map[string]any{"issue_id": ppSecretIssue}},
		{Type: protocol.EventIssueStageOrderChanged, Payload: map[string]any{"issue_id": ppSecretIssue}},
		{Type: protocol.EventCommentCreated, Payload: map[string]any{"comment": map[string]any{"id": ppSecretComment, "issue_id": ppSecretIssue}}},
		{Type: protocol.EventWakeupChanged, Payload: map[string]any{"issue_id": ppSecretIssue}},
		{Type: protocol.EventProjectUpdated, Payload: map[string]any{"project": map[string]any{"id": ppPrivate}}},
		{Type: protocol.EventProjectMembersChanged, Payload: map[string]any{"project_id": ppPrivate}},
		{Type: protocol.EventTaskMessage, TaskID: ppSecretTask, Payload: map[string]any{"task_id": ppSecretTask}},
		// Autopilots bound to the project, by payload object and by bare id.
		{Type: protocol.EventAutopilotCreated, Payload: map[string]any{"autopilot": map[string]any{"id": ppAutopilot, "project_id": ppPrivate}}},
		{Type: protocol.EventAutopilotUpdated, Payload: map[string]any{"autopilot_id": ppAutopilot}},
		{Type: protocol.EventAutopilotRunStart, Payload: map[string]any{"autopilot_id": ppAutopilot, "run_id": "r"}},
		{Type: protocol.EventAutopilotRunDone, Payload: map[string]any{"autopilot_id": ppAutopilot, "run_id": "r"}},
		// Issue-less runs read the project too: a run-only autopilot and a
		// quick-create into it.
		{Type: protocol.EventTaskMessage, TaskID: ppAutopilotTask, Payload: map[string]any{"task_id": ppAutopilotTask}},
		{Type: protocol.EventTaskMessage, TaskID: ppQuickCreateTask, Payload: map[string]any{"task_id": ppQuickCreateTask}},
	}
	for _, e := range private {
		bus := events.New()
		fb := &fakeBroadcaster{}
		registerListeners(bus, fb, newPrivateProjectAudience(fakeAudienceQuerier{}))
		e.WorkspaceID = ppWorkspace
		bus.Publish(e)
		if len(fb.workspaceCalls) != 0 {
			t.Errorf("%s %v: broadcast to the whole workspace", e.Type, e.Payload)
		}
		if got := privateAudienceScopes(fb); len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
			t.Errorf("%s %v: delivered to %v, want %v", e.Type, e.Payload, got, want)
		}
	}

	public := []events.Event{
		{Type: protocol.EventIssueUpdated, Payload: map[string]any{"issue": map[string]any{"id": ppPublicIssue, "project_id": nil}}},
		{Type: protocol.EventIssueUpdated, Payload: map[string]any{"issue_id": ppPublicIssue}},
		{Type: protocol.EventIssueStageOrderChanged, Payload: map[string]any{"issue_id": ppPublicIssue}},
		// A deleted issue cannot be resolved: keep fanout, never go silent.
		{Type: protocol.EventIssueDeleted, Payload: map[string]any{"issue_id": "00000000-0000-0000-0000-00000000dead"}},
		{Type: protocol.EventAgentStatus, Payload: map[string]any{"agent_id": "a"}},
		{Type: protocol.EventWakeupChanged, Payload: map[string]any{"issue_id": ppPublicIssue}},
		// The workspace default changed: every issue's rules may follow it.
		{Type: protocol.EventWakeupChanged, Payload: map[string]any{}},
		{Type: protocol.EventAutopilotUpdated, Payload: map[string]any{"autopilot": map[string]any{"id": "x", "project_id": nil}}},
		{Type: protocol.EventAutopilotDeleted, Payload: map[string]any{"autopilot_id": "00000000-0000-0000-0000-00000000dead"}},
	}
	for _, e := range public {
		bus := events.New()
		fb := &fakeBroadcaster{}
		registerListeners(bus, fb, newPrivateProjectAudience(fakeAudienceQuerier{}))
		e.WorkspaceID = ppWorkspace
		bus.Publish(e)
		if len(fb.workspaceCalls) != 1 {
			t.Errorf("%s %v: workspace broadcasts = %d, want 1", e.Type, e.Payload, len(fb.workspaceCalls))
		}
	}
}

func TestRegisterListeners_ExtensionProjectEventReachesOnlyItsAudience(t *testing.T) {
	const filed = "test_extension:filed"
	extension.RegisterProjectEvent(filed)

	publish := func(eventType, projectID string) *fakeBroadcaster {
		bus := events.New()
		fb := &fakeBroadcaster{}
		registerListeners(bus, fb, newPrivateProjectAudience(fakeAudienceQuerier{}))
		bus.Publish(events.Event{Type: eventType, WorkspaceID: ppWorkspace, Payload: map[string]any{"project_id": projectID, "folder_id": "f"}})
		return fb
	}

	fb := publish(filed, ppPrivate)
	want := []string{
		realtime.WorkspaceMemberScopeID(ppWorkspace, ppMember),
		realtime.WorkspaceMemberScopeID(ppWorkspace, ppShared),
	}
	sort.Strings(want)
	if got := privateAudienceScopes(fb); len(fb.workspaceCalls) != 0 || len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("private project: workspace=%d delivered=%v, want only %v", len(fb.workspaceCalls), got, want)
	}
	if fb := publish(filed, ppPublic); len(fb.workspaceCalls) != 1 {
		t.Fatalf("public project: workspace broadcasts = %d, want 1", len(fb.workspaceCalls))
	}
	if fb := publish("test_extension:unregistered", ppPrivate); len(fb.workspaceCalls) != 1 {
		t.Fatalf("unregistered event: workspace broadcasts = %d, want 1", len(fb.workspaceCalls))
	}
}

func TestRegisterListeners_PrivateProjectAudienceFailureDropsEvent(t *testing.T) {
	bus := events.New()
	fb := &fakeBroadcaster{}
	registerListeners(bus, fb, newPrivateProjectAudience(fakeAudienceQuerier{fail: true}))
	bus.Publish(events.Event{Type: protocol.EventIssueUpdated, WorkspaceID: ppWorkspace, Payload: map[string]any{"issue_id": ppSecretIssue}})
	if len(fb.workspaceCalls) != 0 || len(privateAudienceScopes(fb)) != 0 {
		t.Fatalf("an unresolved audience must drop the event, got workspace=%d scoped=%v", len(fb.workspaceCalls), privateAudienceScopes(fb))
	}
}

func TestRegisterListeners_PrivateTaskLifecycleKeepsWorkspaceFanout(t *testing.T) {
	for _, eventType := range []string{
		protocol.EventTaskQueued, protocol.EventTaskDispatch, protocol.EventTaskRunning,
		protocol.EventTaskCompleted, protocol.EventTaskFailed, protocol.EventTaskCancelled,
	} {
		bus := events.New()
		fb := &fakeBroadcaster{}
		registerListeners(bus, fb, newPrivateProjectAudience(fakeAudienceQuerier{}))
		bus.Publish(events.Event{Type: eventType, WorkspaceID: ppWorkspace, TaskID: ppSecretTask,
			Payload: map[string]any{"task_id": ppSecretTask, "issue_id": ppSecretIssue, "agent_id": "agent", "status": "x"}})
		if len(fb.workspaceCalls) != 1 || len(privateAudienceScopes(fb)) != 0 {
			t.Errorf("%s: workspace=%d scoped=%v; lifecycle events must reach every member", eventType, len(fb.workspaceCalls), privateAudienceScopes(fb))
		}
	}
	// Run content stays with the project audience; internal-only task:progress
	// is never broadcast externally (and triggers no audience DB lookup).
	bus := events.New()
	fb := &fakeBroadcaster{}
	registerListeners(bus, fb, newPrivateProjectAudience(fakeAudienceQuerier{}))
	bus.Publish(events.Event{Type: protocol.EventTaskMessage, WorkspaceID: ppWorkspace, TaskID: ppSecretTask,
		Payload: map[string]any{"task_id": ppSecretTask, "content": "secret step"}})
	if len(fb.workspaceCalls) != 0 || len(privateAudienceScopes(fb)) != 2 {
		t.Errorf("task:message: workspace=%d scoped=%v; want only the project audience", len(fb.workspaceCalls), privateAudienceScopes(fb))
	}

	bus = events.New()
	fb = &fakeBroadcaster{}
	registerListeners(bus, fb, newPrivateProjectAudience(fakeAudienceQuerier{fail: true}))
	bus.Publish(events.Event{Type: protocol.EventTaskProgress, WorkspaceID: ppWorkspace, TaskID: ppSecretTask,
		Payload: protocol.TaskProgressPayload{TaskID: ppSecretTask, Summary: "secret step"}})
	if len(fb.workspaceCalls) != 0 || len(privateAudienceScopes(fb)) != 0 {
		t.Errorf("task:progress: workspace=%d scoped=%v; want zero external broadcasts", len(fb.workspaceCalls), privateAudienceScopes(fb))
	}
}

func TestRegisterListeners_RunAcrossPrivateProjectsReachesOnlyTheirCommonAudience(t *testing.T) {
	bus := events.New()
	fb := &fakeBroadcaster{}
	registerListeners(bus, fb, newPrivateProjectAudience(fakeAudienceQuerier{}))
	bus.Publish(events.Event{Type: protocol.EventTaskMessage, WorkspaceID: ppWorkspace, TaskID: ppCrossProjectTask,
		Payload: map[string]any{"task_id": ppCrossProjectTask}})
	want := []string{realtime.WorkspaceMemberScopeID(ppWorkspace, ppShared)}
	if got := privateAudienceScopes(fb); len(fb.workspaceCalls) != 0 || len(got) != 1 || got[0] != want[0] {
		t.Fatalf("workspace=%d scoped=%v, want only %v: a member of one project must not read a run that also reads the other", len(fb.workspaceCalls), got, want)
	}
}

type countingTaskAudienceQuerier struct {
	fakeAudienceQuerier
	taskCalls, projectCalls int
	projectID               pgtype.UUID
	memberID                pgtype.UUID
	failProjects            bool
}

func (q *countingTaskAudienceQuerier) GetAgentTask(ctx context.Context, id pgtype.UUID) (db.AgentTaskQueue, error) {
	q.taskCalls++
	return q.fakeAudienceQuerier.GetAgentTask(ctx, id)
}

func (q *countingTaskAudienceQuerier) ListAutopilotRunProjectIDs(_ context.Context, ids []pgtype.UUID) ([]db.ListAutopilotRunProjectIDsRow, error) {
	q.projectCalls++
	if q.failProjects {
		return nil, errors.New("db down")
	}
	return []db.ListAutopilotRunProjectIDsRow{{ID: ids[0], ProjectID: q.projectID}}, nil
}

func (q *countingTaskAudienceQuerier) ListPrivateProjectAudience(ctx context.Context, ws pgtype.UUID) ([]db.ListPrivateProjectAudienceRow, error) {
	rows, err := q.fakeAudienceQuerier.ListPrivateProjectAudience(ctx, ws)
	rows[0].UserID = q.memberID
	return rows, err
}

func testOutbound(t *testing.T, e events.Event) *outboundEvent {
	t.Helper()
	data, err := json.Marshal(map[string]any{"type": e.Type, "payload": projectOutbound(e.Type, e.Payload)})
	if err != nil {
		t.Fatal(err)
	}
	return &outboundEvent{Event: e, frame: data}
}

func TestPrivateProjectTaskAudienceCachesProjectLookups(t *testing.T) {
	q := &countingTaskAudienceQuerier{projectID: ppUUID(ppPrivate), memberID: ppUUID(ppMember)}
	a := newPrivateProjectAudience(q)
	e := events.Event{Type: protocol.EventTaskMessage, WorkspaceID: ppWorkspace, TaskID: ppAutopilotTask}
	for range 200 {
		members, private, err := a.Audience(context.Background(), testOutbound(t, e))
		if err != nil || !private || len(members) != 2 {
			t.Fatalf("audience = %v, %v, %v", members, private, err)
		}
	}
	if q.taskCalls != 1 || q.projectCalls != 1 {
		t.Fatalf("200 messages did %d task and %d project lookups, want one each", q.taskCalls, q.projectCalls)
	}
}

func TestPrivateProjectTaskAudienceInvalidatesCachedProjects(t *testing.T) {
	for _, eventType := range []string{
		protocol.EventIssueUpdated, protocol.EventAutopilotUpdated, protocol.EventProjectUpdated,
		protocol.EventTaskCompleted, protocol.EventTaskFailed, protocol.EventTaskCancelled,
	} {
		t.Run(eventType, func(t *testing.T) {
			q := &countingTaskAudienceQuerier{projectID: ppUUID(ppPrivate), memberID: ppUUID(ppMember)}
			a := newPrivateProjectAudience(q)
			e := events.Event{Type: protocol.EventTaskMessage, WorkspaceID: ppWorkspace, TaskID: ppAutopilotTask}
			if _, _, err := a.Audience(context.Background(), testOutbound(t, e)); err != nil {
				t.Fatal(err)
			}
			q.projectID = ppUUID(ppPrivate2)
			if _, _, err := a.Audience(context.Background(), testOutbound(t, events.Event{Type: eventType, WorkspaceID: ppWorkspace, TaskID: ppAutopilotTask})); err != nil {
				t.Fatal(err)
			}
			members, private, err := a.Audience(context.Background(), testOutbound(t, e))
			if err != nil || !private || len(members) != 2 || members[1] != ppOther {
				t.Fatalf("moved run audience = %v, %v, %v; want the new project's two members", members, private, err)
			}
		})
	}
}

func TestPrivateProjectTaskCacheDoesNotCacheMembership(t *testing.T) {
	q := &countingTaskAudienceQuerier{projectID: ppUUID(ppPrivate), memberID: ppUUID(ppMember)}
	a := newPrivateProjectAudience(q)
	e := events.Event{Type: protocol.EventTaskMessage, WorkspaceID: ppWorkspace, TaskID: ppAutopilotTask}
	if _, _, err := a.Audience(context.Background(), testOutbound(t, e)); err != nil {
		t.Fatal(err)
	}
	q.memberID = pgtype.UUID{}
	if _, _, err := a.Audience(context.Background(), testOutbound(t, events.Event{Type: protocol.EventProjectMembersChanged, WorkspaceID: ppWorkspace})); err != nil {
		t.Fatal(err)
	}
	members, private, err := a.Audience(context.Background(), testOutbound(t, e))
	if err != nil || !private || len(members) != 1 || members[0] != ppShared {
		t.Fatalf("revoked member still receives run: %v, %v, %v", members, private, err)
	}
}

func TestPrivateProjectTaskCacheExpiresAndRetriesFailures(t *testing.T) {
	q := &countingTaskAudienceQuerier{projectID: ppUUID(ppPrivate), memberID: ppUUID(ppMember), failProjects: true}
	a := newPrivateProjectAudience(q)
	now := time.Now()
	a.now = func() time.Time { return now }
	e := events.Event{Type: protocol.EventTaskMessage, WorkspaceID: ppWorkspace, TaskID: ppAutopilotTask}
	if _, _, err := a.Audience(context.Background(), testOutbound(t, e)); err == nil {
		t.Fatal("project lookup failure must drop the event")
	}
	q.failProjects = false
	if _, private, err := a.Audience(context.Background(), testOutbound(t, e)); err != nil || !private {
		t.Fatalf("retry = %v, %v", private, err)
	}
	q.projectID = ppUUID(ppPrivate2)
	now = now.Add(a.ttl)
	members, private, err := a.Audience(context.Background(), testOutbound(t, e))
	if err != nil || !private || len(members) != 2 || members[1] != ppOther {
		t.Fatalf("expired cache audience = %v, %v, %v", members, private, err)
	}
}

type countingIssueAudienceQuerier struct {
	fakeAudienceQuerier
	issueCalls int
	projectID  pgtype.UUID
}

func (q *countingIssueAudienceQuerier) GetIssueProjectID(context.Context, pgtype.UUID) (pgtype.UUID, error) {
	q.issueCalls++
	return q.projectID, nil
}

func ppRunMessage() events.Event {
	return events.Event{Type: protocol.EventTaskMessage, WorkspaceID: ppWorkspace, TaskID: ppSecretTask,
		Payload: protocol.TaskMessagePayload{TaskID: ppSecretTask, IssueID: ppSecretIssue, Type: "text"}}
}

// A transcript batch states the project its own request read (MUL-11337):
// its messages are narrowed by that project and read nothing here.
func TestPrivateProjectRunIssueUsesPublishedProject(t *testing.T) {
	ctx := context.Background()
	// The database would answer the public project; the event's own read wins.
	q := &countingIssueAudienceQuerier{projectID: ppUUID(ppPublic)}
	a := newPrivateProjectAudience(q)
	for _, tc := range []struct {
		project string
		want    []string
	}{
		{ppPrivate, []string{ppMember, ppShared}},
		{ppPrivate2, []string{ppShared, ppOther}},
		{ppPublic, nil},
		{"", nil}, // an issue in no project
	} {
		msg := ppRunMessage()
		msg.IssueProjectKnown, msg.IssueProjectID = true, tc.project
		members, private, err := a.Audience(ctx, testOutbound(t, msg))
		if err != nil || private != (tc.want != nil) || len(members) != len(tc.want) {
			t.Fatalf("project %q: audience = %v, %v, %v; want %v", tc.project, members, private, err, tc.want)
		}
		for i := range tc.want {
			if members[i] != tc.want[i] {
				t.Fatalf("project %q: audience = %v, want %v", tc.project, members, tc.want)
			}
		}
	}
	if q.issueCalls != 0 {
		t.Fatalf("messages that state their project read the issue %d times, want 0", q.issueCalls)
	}
}

func TestPrivateProjectPublishedProjectSkipsPayloadOnlyForTaskEvents(t *testing.T) {
	a := newPrivateProjectAudience(fakeAudienceQuerier{})
	for _, eventType := range []string{protocol.EventTaskMessage, protocol.EventTaskOwnerCompleted, protocol.EventIssueUpdated} {
		pid := ppPrivate
		out := testOutbound(t, events.Event{
			Type: eventType, WorkspaceID: ppWorkspace, IssueProjectKnown: true,
			Payload: map[string]any{"issue": handler.IssueResponse{ID: ppSecretIssue, ProjectID: &pid}},
		})
		_, private, err := a.Audience(t.Context(), out)
		wantPrivate := eventType == protocol.EventIssueUpdated
		if err != nil || private != wantPrivate || (out.parsed != nil) != wantPrivate {
			t.Errorf("%s: private=%v parsed=%v err=%v", eventType, private, out.parsed != nil, err)
		}
	}
}

func TestExtractEventRefs_ExplicitNullProject(t *testing.T) {
	out := testOutbound(t, events.Event{Type: protocol.EventIssueCreated, Payload: map[string]any{
		"issue": &handler.IssueResponse{ID: ppPublicIssue},
	}})
	payload, err := out.payload()
	if err != nil {
		t.Fatal(err)
	}
	if refs := extractEventRefs(out.Type, payload); !refs.projectKnown || refs.projectID != "" {
		t.Fatalf("project_id null should be authoritative: %+v", refs)
	}
}

// A replica that did not handle a move never sees the issue event that would
// clear a cache, so run events that do not state their project read the
// issue every time: the first one after a move into a private project, or on
// to another one, already reaches only that project's members (MUL-11337).
func TestPrivateProjectRunIssueMoveOnAnotherReplicaNarrowsAtOnce(t *testing.T) {
	ctx := context.Background()
	q := &countingIssueAudienceQuerier{projectID: ppUUID(ppPublic)}
	a := newPrivateProjectAudience(q)
	now := time.Now()
	a.now = func() time.Time { return now } // well inside every cache TTL
	msg := ppRunMessage()
	if members, private, err := a.Audience(ctx, testOutbound(t, msg)); err != nil || private {
		t.Fatalf("public issue audience = %v, %v, %v; want workspace fanout", members, private, err)
	}

	// Moved into the private project elsewhere; no issue event reaches here.
	q.projectID = ppUUID(ppPrivate)
	members, private, err := a.Audience(ctx, testOutbound(t, msg))
	if err != nil || !private || len(members) != 2 || members[0] != ppMember || members[1] != ppShared {
		t.Fatalf("first message after the move: audience = %v, %v, %v; want only the private project's members", members, private, err)
	}

	// And on to the other private project.
	q.projectID = ppUUID(ppPrivate2)
	members, private, err = a.Audience(ctx, testOutbound(t, msg))
	if err != nil || !private || len(members) != 2 || members[0] != ppShared || members[1] != ppOther {
		t.Fatalf("first message after the second move: audience = %v, %v, %v; want only the new project's members", members, private, err)
	}
	if q.issueCalls != 3 {
		t.Fatalf("3 messages read the issue %d times, want 3", q.issueCalls)
	}
}

func TestRegisterListeners_TaskOwnerCompletedEnforcesPrivateProjectReadAccess(t *testing.T) {
	t.Run("authorized private-project owner receives task:owner_completed while outsider gets only stripped task:completed", func(t *testing.T) {
		bus := events.New()
		fb := &fakeBroadcaster{}
		registerListeners(bus, fb, newPrivateProjectAudience(fakeAudienceQuerier{}))

		// Workspace-wide task:completed carries no user IDs.
		bus.Publish(events.Event{
			Type:        protocol.EventTaskCompleted,
			WorkspaceID: ppWorkspace,
			TaskID:      ppSecretTask,
			Payload: map[string]any{
				"task_id":        ppSecretTask,
				"issue_id":       ppSecretIssue,
				"agent_id":       "agent-1",
				"status":         "completed",
				"issue_revision": int64(2),
			},
		})
		// Member-private owner attribution targets only the creator who is in ppPrivate.
		bus.Publish(events.Event{
			Type:                protocol.EventTaskOwnerCompleted,
			WorkspaceID:         ppWorkspace,
			TaskID:              ppSecretTask,
			MemberPrivateUserID: ppMember,
			IssueProjectKnown:   true,
			IssueProjectID:      ppPrivate,
			Payload: map[string]any{
				"task_id":  ppSecretTask,
				"issue_id": ppSecretIssue,
				"agent_id": "agent-1",
			},
		})

		if len(fb.workspaceCalls) != 1 {
			t.Fatalf("workspaceCalls = %d, want 1 (only task:completed)", len(fb.workspaceCalls))
		}
		wsFrame := string(fb.workspaceCalls[0].msg)
		if containsAny(wsFrame, ppMember, "issue_creator_id", "issue_requester_id") {
			t.Fatalf("workspace task:completed leaked owner metadata: %s", wsFrame)
		}
		wantScopes := []string{realtime.WorkspaceMemberScopeID(ppWorkspace, ppMember)}
		if got := privateAudienceScopes(fb); len(got) != 1 || got[0] != wantScopes[0] {
			t.Fatalf("scoped recipients = %v, want %v (outsider %s must never receive task:owner_completed)", got, wantScopes, ppPlain)
		}
	})

	t.Run("creator or requester outside the private project receives nothing", func(t *testing.T) {
		for _, unauthorized := range []string{ppPlain, ppOther} {
			bus := events.New()
			fb := &fakeBroadcaster{}
			registerListeners(bus, fb, newPrivateProjectAudience(fakeAudienceQuerier{}))

			bus.Publish(events.Event{
				Type:                protocol.EventTaskOwnerCompleted,
				WorkspaceID:         ppWorkspace,
				TaskID:              ppSecretTask,
				MemberPrivateUserID: unauthorized,
				IssueProjectKnown:   true,
				IssueProjectID:      ppPrivate,
				Payload: map[string]any{
					"task_id":  ppSecretTask,
					"issue_id": ppSecretIssue,
					"agent_id": "agent-1",
				},
			})

			if len(fb.workspaceCalls) != 0 || len(privateAudienceScopes(fb)) != 0 {
				t.Fatalf("unauthorized user %s got workspace=%d scoped=%v, want 0", unauthorized, len(fb.workspaceCalls), privateAudienceScopes(fb))
			}
		}
	})

	t.Run("missing MemberPrivateUserID or audience lookup failure drops event fail-closed", func(t *testing.T) {
		bus := events.New()
		fb := &fakeBroadcaster{}
		registerListeners(bus, fb, newPrivateProjectAudience(fakeAudienceQuerier{}))
		bus.Publish(events.Event{
			Type:              protocol.EventTaskOwnerCompleted,
			WorkspaceID:       ppWorkspace,
			TaskID:            ppSecretTask,
			IssueProjectKnown: true,
			IssueProjectID:    ppPrivate,
			Payload:           map[string]any{"task_id": ppSecretTask, "issue_id": ppSecretIssue},
		})
		if len(fb.workspaceCalls) != 0 || len(privateAudienceScopes(fb)) != 0 {
			t.Fatalf("missing recipient must drop, got workspace=%d scoped=%v", len(fb.workspaceCalls), privateAudienceScopes(fb))
		}

		busFail := events.New()
		fbFail := &fakeBroadcaster{}
		registerListeners(busFail, fbFail, newPrivateProjectAudience(fakeAudienceQuerier{fail: true}))
		busFail.Publish(events.Event{
			Type:                protocol.EventTaskOwnerCompleted,
			WorkspaceID:         ppWorkspace,
			TaskID:              ppSecretTask,
			MemberPrivateUserID: ppMember,
			IssueProjectKnown:   true,
			IssueProjectID:      ppPrivate,
			Payload:             map[string]any{"task_id": ppSecretTask, "issue_id": ppSecretIssue},
		})
		if len(fbFail.workspaceCalls) != 0 || len(privateAudienceScopes(fbFail)) != 0 {
			t.Fatalf("audience error must fail closed, got workspace=%d scoped=%v", len(fbFail.workspaceCalls), privateAudienceScopes(fbFail))
		}
	})

	t.Run("public issue delivers task:owner_completed only to the owner's member scope", func(t *testing.T) {
		bus := events.New()
		fb := &fakeBroadcaster{}
		registerListeners(bus, fb, newPrivateProjectAudience(fakeAudienceQuerier{}))
		bus.Publish(events.Event{
			Type:                protocol.EventTaskOwnerCompleted,
			WorkspaceID:         ppWorkspace,
			TaskID:              ppSecretTask,
			MemberPrivateUserID: ppPlain,
			IssueProjectKnown:   true,
			IssueProjectID:      ppPublic,
			Payload:             map[string]any{"task_id": ppSecretTask, "issue_id": ppPublicIssue, "agent_id": "agent-1"},
		})
		wantScopes := []string{realtime.WorkspaceMemberScopeID(ppWorkspace, ppPlain)}
		if len(fb.workspaceCalls) != 0 || len(privateAudienceScopes(fb)) != 1 || privateAudienceScopes(fb)[0] != wantScopes[0] {
			t.Fatalf("public issue owner event got workspace=%d scoped=%v, want workspace=0 scoped=%v", len(fb.workspaceCalls), privateAudienceScopes(fb), wantScopes)
		}
	})
}

func containsAny(s string, needles ...string) bool {
	for _, n := range needles {
		if n != "" && len(s) >= len(n) {
			for i := 0; i <= len(s)-len(n); i++ {
				if s[i:i+len(n)] == n {
					return true
				}
			}
		}
	}
	return false
}

func TestPrivateProjectAudienceRejectsInvalidOutboundFrame(t *testing.T) {
	a := newPrivateProjectAudience(fakeAudienceQuerier{})
	out := &outboundEvent{Event: events.Event{Type: protocol.EventIssueUpdated, WorkspaceID: ppWorkspace}, frame: []byte(`{"payload":`)}
	if _, _, err := a.Audience(t.Context(), out); err == nil {
		t.Fatal("could not determine audience from incomplete frame")
	}
	if _, err := a.IssueRefReaders(t.Context(), out); err == nil {
		t.Fatal("could not determine reference readers from incomplete frame")
	}
}
