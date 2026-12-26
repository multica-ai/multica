package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/extension"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// privateProjectAudience narrows realtime fanout for events about a private
// project (MUL-8472): the project itself, its resources, its issues, their
// comments and their runs reach only project members; a workspace role
// adds nobody (MUL-9284). Every other event keeps workspace fanout, and so does an
// event whose project cannot be resolved (a deleted issue's id, a
// workspace-level object): narrowing anything wider is how #9133 silenced
// realtime for whole workspaces.
type privateProjectAudience interface {
	// Audience reports whether e belongs to a private project and, if so, the
	// user ids that may receive it. err means the decision could not be made;
	// the caller drops the event rather than widen it.
	Audience(ctx context.Context, e *outboundEvent) (userIDs []string, private bool, err error)
	// IssueRefReaders and Members narrow what an event says about issues other
	// than its own; see issue_ref_realtime.go.
	IssueRefReaders(ctx context.Context, e *outboundEvent) (map[string]map[string]bool, error)
	Members(ctx context.Context, workspaceID string) ([]string, error)
	// ChatOwnerMayRead reports whether the owner of e's chat session may still
	// read it; see chatOwnerMayReceive.
	ChatOwnerMayRead(ctx context.Context, e events.Event) (bool, error)
}

// chatOwnerMayReceive decides whether a chat event still goes to the session's
// owner. A project conversation belongs to its owner only while they can see
// the project: a run they started keeps going after they are removed from a
// private one, and its transcript and reply must not follow them out. Every
// other chat is its creator's alone. An unresolved lookup drops the event.
func chatOwnerMayReceive(audience privateProjectAudience, e events.Event) bool {
	if audience == nil {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), audienceResolveTimeout)
	defer cancel()
	ok, err := audience.ChatOwnerMayRead(ctx, e)
	if err != nil {
		logAudienceFailure(e, err)
		return false
	}
	return ok
}

type audienceQuerier interface {
	ListPrivateProjectAudience(ctx context.Context, workspaceID pgtype.UUID) ([]db.ListPrivateProjectAudienceRow, error)
	GetIssueProjectID(ctx context.Context, id pgtype.UUID) (pgtype.UUID, error)
	GetCommentIssueProjectID(ctx context.Context, id pgtype.UUID) (pgtype.UUID, error)
	GetAgentTask(ctx context.Context, id pgtype.UUID) (db.AgentTaskQueue, error)
	GetAutopilot(ctx context.Context, id pgtype.UUID) (db.Autopilot, error)
	GetChatSession(ctx context.Context, id pgtype.UUID) (db.ChatSession, error)
	ListMembers(ctx context.Context, workspaceID pgtype.UUID) ([]db.Member, error)
	ListProjects(ctx context.Context, arg db.ListProjectsParams) ([]db.Project, error)
	projectaccess.TaskQuerier
}

// dbPrivateProjectAudience caches each workspace's private projects and their
// audience for audienceTTL. Producers run on the replica that handles the
// write, which invalidates its own cache on project and member events; other
// replicas converge within the TTL.
type dbPrivateProjectAudience struct {
	q   audienceQuerier
	ttl time.Duration
	now func() time.Time

	mu         sync.Mutex
	workspaces map[string]workspaceAudience
	// tasks maps a run (id: task id) or a chat session (id: session id) to its
	// projects.
	tasks map[projectCacheKey]taskProjects
}

type projectCacheKey struct {
	workspaceID string
	id          string
}

type taskProjects struct {
	loadedAt   time.Time
	projectIDs []string
}

type workspaceAudience struct {
	loadedAt time.Time
	// projects maps a private project id to its member user ids.
	projects map[string][]string
}

const (
	audienceTTL            = 2 * time.Second
	audienceResolveTimeout = 2 * time.Second
	maxTaskProjectCache    = 4096
)

func newPrivateProjectAudience(q audienceQuerier) *dbPrivateProjectAudience {
	return &dbPrivateProjectAudience{q: q, ttl: audienceTTL, now: time.Now,
		workspaces: map[string]workspaceAudience{}, tasks: map[projectCacheKey]taskProjects{}}
}

// audienceInvalidatingEvents change who may see a private project.
func audienceInvalidatingEvent(eventType string) bool {
	return strings.HasPrefix(eventType, "project:") || strings.HasPrefix(eventType, "member:")
}

// workspaceVisibleTaskEvents carry only ids and status (task:failed has its
// error stripped by projectOutbound), and every member's agent presence,
// workload and run-history views refresh on them, so they keep workspace
// fanout for runs on private issues too. task:message and task:progress
// carry run content and stay narrowed.
var workspaceVisibleTaskEvents = map[string]bool{
	protocol.EventTaskQueued:                true,
	protocol.EventTaskCoalesced:             true,
	protocol.EventTaskDispatch:              true,
	protocol.EventTaskRunning:               true,
	protocol.EventTaskWaitingLocalDirectory: true,
	protocol.EventTaskUsage:                 true,
	protocol.EventTaskCompleted:             true,
	protocol.EventTaskFailed:                true,
	protocol.EventTaskCancelled:             true,
	protocol.EventTaskStopChanged:           true,
}

func (a *dbPrivateProjectAudience) Audience(ctx context.Context, e *outboundEvent) ([]string, bool, error) {
	if e.WorkspaceID == "" {
		return nil, false, nil
	}
	a.invalidateTaskProjects(e.Event)
	if workspaceVisibleTaskEvents[e.Type] {
		return nil, false, nil
	}
	if audienceInvalidatingEvent(e.Type) {
		a.mu.Lock()
		delete(a.workspaces, e.WorkspaceID)
		a.mu.Unlock()
	}
	ws, err := a.workspace(ctx, e.WorkspaceID)
	if err != nil {
		return nil, false, err
	}
	if len(ws.projects) == 0 {
		return nil, false, nil
	}
	projectIDs, err := a.eventProjectIDs(ctx, e)
	if err != nil {
		return nil, false, err
	}
	// A run can read more than one project (a quick-create into one project
	// under a parent in another), and a pull request can be linked to issues in
	// several; only members of every private one may see it.
	var members []string
	private := false
	for _, projectID := range projectIDs {
		projectMembers, ok := ws.projects[projectID]
		if !ok {
			continue
		}
		if !private {
			members, private = projectMembers, true
			continue
		}
		members = intersect(members, projectMembers)
	}
	if !private {
		return nil, false, nil
	}
	return members, true, nil
}

func (a *dbPrivateProjectAudience) ChatOwnerMayRead(ctx context.Context, e events.Event) (bool, error) {
	ws, err := a.workspace(ctx, e.WorkspaceID)
	if err != nil {
		return false, err
	}
	if len(ws.projects) == 0 {
		return true, nil
	}
	projectIDs, err := a.cachedProjects(ctx, projectCacheKey{workspaceID: e.WorkspaceID, id: e.ChatSessionID}, func(ctx context.Context) ([]string, error) {
		sessionID, err := util.ParseUUID(e.ChatSessionID)
		if err != nil {
			return nil, nil
		}
		session, err := a.q.GetChatSession(ctx, sessionID)
		// A deleted session still tells its owner's clients it is gone.
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !session.IsProjectMain) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return []string{util.UUIDToString(session.ProjectID)}, nil
	})
	if err != nil {
		return false, err
	}
	for _, projectID := range projectIDs {
		if members, private := ws.projects[projectID]; private && !slices.Contains(members, e.ChatSessionOwnerID) {
			return false, nil
		}
	}
	return true, nil
}

func intersect(a, b []string) []string {
	in := make(map[string]struct{}, len(b))
	for _, id := range b {
		in[id] = struct{}{}
	}
	out := a[:0:0]
	for _, id := range a {
		if _, ok := in[id]; ok {
			out = append(out, id)
		}
	}
	return out
}

func (a *dbPrivateProjectAudience) workspace(ctx context.Context, workspaceID string) (workspaceAudience, error) {
	a.mu.Lock()
	cached, ok := a.workspaces[workspaceID]
	a.mu.Unlock()
	if ok && a.now().Sub(cached.loadedAt) < a.ttl {
		return cached, nil
	}
	wsUUID, err := util.ParseUUID(workspaceID)
	if err != nil {
		return workspaceAudience{}, nil
	}
	rows, err := a.q.ListPrivateProjectAudience(ctx, wsUUID)
	if err != nil {
		return workspaceAudience{}, err
	}
	loaded := workspaceAudience{loadedAt: a.now(), projects: map[string][]string{}}
	for _, row := range rows {
		pid := util.UUIDToString(row.ProjectID)
		members := loaded.projects[pid]
		if row.UserID.Valid {
			members = append(members, util.UUIDToString(row.UserID))
		}
		loaded.projects[pid] = members
	}
	a.mu.Lock()
	a.workspaces[workspaceID] = loaded
	a.mu.Unlock()
	return loaded, nil
}

// eventProjectIDs resolves the projects an event is about, or none. It uses
// the request project or outbound references and falls back to the database for
// a bare issue, comment, autopilot or task id, or the issues a pull request is
// linked to.
func (a *dbPrivateProjectAudience) eventProjectIDs(ctx context.Context, e *outboundEvent) ([]string, error) {
	// Only these publishers state the issue's project from the same
	// request. A known empty project is authoritative too (MUL-11337).
	if e.IssueProjectKnown && (e.Type == protocol.EventTaskMessage || e.Type == protocol.EventTaskOwnerCompleted) {
		return []string{e.IssueProjectID}, nil
	}
	payload, err := e.payload()
	if err != nil {
		return nil, err
	}
	refs := extractEventRefs(e.Type, payload)
	if refs.projectKnown {
		return []string{refs.projectID}, nil
	}
	lookup := func(id string, get func(context.Context, pgtype.UUID) (pgtype.UUID, error)) ([]string, error) {
		uid, err := util.ParseUUID(id)
		if err != nil {
			return nil, nil
		}
		projectID, err := get(ctx, uid)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return []string{util.UUIDToString(projectID)}, nil
	}
	if refs.issueID != "" {
		// A move on another replica does not invalidate this one's cache.
		return lookup(refs.issueID, a.q.GetIssueProjectID)
	}
	if refs.commentID != "" {
		return lookup(refs.commentID, a.q.GetCommentIssueProjectID)
	}
	if len(refs.linkedIssueIDs) > 0 {
		var out []string
		for _, id := range refs.linkedIssueIDs {
			projects, err := lookup(id, a.q.GetIssueProjectID)
			if err != nil {
				return nil, err
			}
			out = append(out, projects...)
		}
		return out, nil
	}
	if refs.autopilotID != "" {
		return lookup(refs.autopilotID, func(ctx context.Context, id pgtype.UUID) (pgtype.UUID, error) {
			ap, err := a.q.GetAutopilot(ctx, id)
			return ap.ProjectID, err
		})
	}
	if e.TaskID != "" && e.ChatSessionID == "" {
		return a.taskProjectIDs(ctx, e.Event)
	}
	return nil, nil
}

func (a *dbPrivateProjectAudience) taskProjectIDs(ctx context.Context, e events.Event) ([]string, error) {
	return a.cachedProjects(ctx, projectCacheKey{workspaceID: e.WorkspaceID, id: e.TaskID}, func(ctx context.Context) ([]string, error) {
		taskUUID, err := util.ParseUUID(e.TaskID)
		if err != nil {
			return nil, nil
		}
		task, err := a.q.GetAgentTask(ctx, taskUUID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		projects, err := projectaccess.TaskProjects(ctx, a.q, task)
		if err != nil {
			return nil, err
		}
		ids := make([]string, 0, len(projects))
		for _, id := range projects {
			ids = append(ids, util.UUIDToString(id))
		}
		return ids, nil
	})
}

// cachedProjects answers key's projects from cache, loading and storing them
// on a miss. Cache only project references; membership is always taken from
// workspace(). The short TTL also bounds staleness on replicas that did not
// handle a move. A failed load is not cached.
func (a *dbPrivateProjectAudience) cachedProjects(ctx context.Context, key projectCacheKey, load func(context.Context) ([]string, error)) ([]string, error) {
	a.mu.Lock()
	cached, ok := a.tasks[key]
	a.mu.Unlock()
	if ok && a.now().Sub(cached.loadedAt) < a.ttl {
		return cached.projectIDs, nil
	}
	ids, err := load(ctx)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	// Bound memory even when completed runs never emit another event here.
	if len(a.tasks) >= maxTaskProjectCache {
		clear(a.tasks)
	}
	a.tasks[key] = taskProjects{loadedAt: a.now(), projectIDs: ids}
	a.mu.Unlock()
	return ids, nil
}

func (a *dbPrivateProjectAudience) invalidateTaskProjects(e events.Event) {
	if strings.HasPrefix(e.Type, "issue:") || strings.HasPrefix(e.Type, "autopilot:") || audienceInvalidatingEvent(e.Type) {
		a.mu.Lock()
		for key := range a.tasks {
			if key.workspaceID == e.WorkspaceID {
				delete(a.tasks, key)
			}
		}
		a.mu.Unlock()
		return
	}
	switch e.Type {
	case protocol.EventTaskQueued, protocol.EventTaskCompleted, protocol.EventTaskFailed, protocol.EventTaskCancelled:
		a.mu.Lock()
		delete(a.tasks, projectCacheKey{workspaceID: e.WorkspaceID, id: e.TaskID})
		a.mu.Unlock()
	}
}

type eventRefs struct {
	// projectKnown is set when the payload states the project outright,
	// including an issue that states it has none.
	projectKnown bool
	projectID    string
	issueID      string
	commentID    string
	autopilotID  string
	// linkedIssueIDs are the issues a pull_request:updated event names.
	linkedIssueIDs []string
}

// extractEventRefs reads the primary audience from the outbound payload.
func extractEventRefs(eventType string, payload *outboundPayload) eventRefs {
	var refs eventRefs
	top := payload.top
	str := func(m map[string]json.RawMessage, key string) (string, bool) {
		v, ok := m[key]
		if !ok {
			return "", false
		}
		var s *string
		if json.Unmarshal(v, &s) != nil {
			return "", false
		}
		if s == nil {
			return "", true
		}
		return *s, true
	}
	isProjectEvent := strings.HasPrefix(eventType, "project:") || strings.HasPrefix(eventType, "project_resource:")
	if isProjectEvent {
		if p := jsonObject(top["project"]); p != nil {
			if id, ok := str(p, "id"); ok && id != "" {
				return eventRefs{projectKnown: true, projectID: id}
			}
		}
	}
	// A deleted issue states its project, since its row is gone by now, and
	// commercial packages declare their own project events.
	if id, ok := str(top, "project_id"); ok && id != "" && (isProjectEvent || eventType == protocol.EventProjectMembersChanged || eventType == protocol.EventIssueDeleted || extension.IsProjectEvent(eventType)) {
		return eventRefs{projectKnown: true, projectID: id}
	}
	// An autopilot bound to a private project carries its prompt and runs.
	if strings.HasPrefix(eventType, "autopilot:") {
		if ap := jsonObject(top["autopilot"]); ap != nil {
			if pid, ok := str(ap, "project_id"); ok {
				return eventRefs{projectKnown: true, projectID: pid}
			}
		}
		if id, ok := str(top, "autopilot_id"); ok && id != "" {
			return eventRefs{autopilotID: id}
		}
	}
	if issue := payload.issue; issue != nil {
		if pid, ok := str(issue, "project_id"); ok {
			return eventRefs{projectKnown: true, projectID: pid}
		}
		if id, ok := str(issue, "id"); ok {
			refs.issueID = id
		}
	}
	if refs.issueID == "" {
		if id, ok := str(top, "issue_id"); ok {
			refs.issueID = id
		}
	}
	if refs.issueID == "" {
		if c := jsonObject(top["comment"]); c != nil {
			if id, ok := str(c, "issue_id"); ok && id != "" {
				refs.issueID = id
			} else if id, ok := str(c, "id"); ok {
				refs.commentID = id
			}
		}
	}
	if refs.issueID == "" && refs.commentID == "" {
		if id, ok := str(top, "comment_id"); ok {
			refs.commentID = id
		}
	}
	if refs.issueID == "" && refs.commentID == "" {
		if v, ok := top["linked_issue_ids"]; ok {
			_ = json.Unmarshal(v, &refs.linkedIssueIDs)
		}
	}
	return refs
}

func logAudienceFailure(e events.Event, err error) {
	slog.Warn("realtime: dropping event, private project audience unresolved",
		"event_type", e.Type, "workspace_id", e.WorkspaceID, "task_id", e.TaskID, "error", err)
}
