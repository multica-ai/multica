package handler

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func projectSkillFixture(t *testing.T, project, name string) string {
	t.Helper()
	id := dbfx.Insert(t, "skill", testutil.Cols{"workspace_id": testWorkspaceID, "name": name, "description": "Project instructions", "content": "Use this project's conventions", "created_by": testUserID})
	dbfx.InsertNoID(t, "project_skill", testutil.Cols{"workspace_id": testWorkspaceID, "project_id": project, "skill_id": id}, "skill_id = $1", id)
	return id
}

func claimProjectSkillTask(t *testing.T, h *Handler, runtimeID string, refs bool) AgentTaskResponse {
	t.Helper()
	req := newOwnerDaemonRequest("POST", "/api/daemon/runtimes/"+runtimeID+"/tasks/claim", nil)
	if refs {
		req.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilitySkillBundlesV1)
	}
	var resp struct {
		Task AgentTaskResponse `json:"task"`
	}
	testutil.Call(t, h.ClaimTaskByRuntime, withURLParam(req, "runtimeId", runtimeID)).Want(http.StatusOK).JSON(&resp)
	return resp.Task
}

func TestProjectSkillClaim(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	project := dbfx.Project(t, "Frontend")
	skill := projectSkillFixture(t, project, "frontend-rules")
	runtimeID := createClaimReclaimRuntime(t, t.Context(), "project skill runtime")
	agent, issue := createClaimReclaimAgentAndIssue(t, t.Context(), runtimeID, "shared agent")
	dbfx.Exec(t, "UPDATE issue SET project_id=$1 WHERE id=$2", project, issue)
	task := dbfx.Task(t, agent, testutil.Cols{"runtime_id": runtimeID, "issue_id": issue})
	resp := claimProjectSkillTask(t, testHandler, runtimeID, true)
	count := 0
	for _, ref := range resp.Agent.SkillRefs {
		if ref.ID == skill {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("project skill occurred %d times in claim, want 1", count)
	}
	resolveBundles(t, testHandler, runtimeID, task, workspaceRef(skill)).Want(http.StatusOK)
}

func TestProjectSkillManagement(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	project := dbfx.Project(t, "API project")
	skill := dbfx.Insert(t, "skill", testutil.Cols{"workspace_id": testWorkspaceID, "name": "team-guide", "created_by": testUserID})
	member := dbfx.User(t, "Project member", "project-member@example.test")
	dbfx.Member(t, testWorkspaceID, member, "member")
	call := func(method, p, id, user, source string) *testutil.Response {
		req := withURLParams(newRequest(method, "/api/projects/"+p+"/skills", nil), "id", p, "skillId", id)
		req.Header.Set("X-User-ID", user)
		req.Header.Set("X-Actor-Source", source)
		fn := testHandler.SetProjectSkill
		if method == "GET" {
			fn = testHandler.ListProjectSkills
		}
		return testutil.Call(t, fn, req)
	}
	call("PUT", project, skill, member, "").Want(403)
	call("PUT", project, skill, testUserID, "task_token").Want(403)
	call("PUT", project, skill, testUserID, "mcp").Want(403)
	call("PUT", project, "bad", testUserID, "").Want(400)
	foreign := dbfx.Workspace(t, "Other workspace", "project-skill-foreign")
	foreignSkill := dbfx.Insert(t, "skill", testutil.Cols{"workspace_id": foreign, "name": "only-there", "created_by": testUserID})
	call("PUT", project, foreignSkill, testUserID, "").Want(404)
	private := dbfx.Project(t, "Private", testutil.Cols{"visibility": "private"})
	call("GET", private, skill, member, "").Want(404)
	call("PUT", private, skill, testUserID, "").Want(404)
	addProjectMemberRow(t, private, member)
	call("PUT", private, skill, member, "").Want(204)
	call("DELETE", private, skill, member, "").Want(204)
	for range 2 {
		call("PUT", project, skill, testUserID, "").Want(204)
	}
	var list struct {
		Skills []projectSkillSummary `json:"skills"`
		Manage bool                  `json:"can_manage"`
	}
	call("GET", project, skill, member, "").Want(200).JSON(&list)
	if len(list.Skills) != 1 || list.Skills[0].ID != skill || list.Manage {
		t.Fatalf("member list: %+v", list)
	}
	dbfx.Exec(t, `UPDATE skill SET visibility='members' WHERE id=$1`, skill)
	call("PUT", private, skill, member, "").Want(403)
	call("GET", project, skill, member, "").Want(200).JSON(&list)
	if len(list.Skills) != 0 {
		t.Fatal("restricted skill disclosed")
	}
	call("GET", project, skill, testUserID, "").Want(200).JSON(&list)
	if !list.Manage || len(list.Skills) != 1 {
		t.Fatalf("manager list: %+v", list)
	}
	call("DELETE", project, skill, member, "").Want(403)
	for range 2 {
		call("DELETE", project, skill, testUserID, "").Want(204)
	}
	call("GET", project, skill, testUserID, "").Want(200).JSON(&list)
	if len(list.Skills) != 0 {
		t.Fatal("skill still bound")
	}
}

func TestProjectSkillScopeAndResume(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	a, b := dbfx.Project(t, "Client"), dbfx.Project(t, "Server")
	client := projectSkillFixture(t, a, "client-guide")
	server := projectSkillFixture(t, b, "server-guide")
	runtimeID := createClaimReclaimRuntime(t, ctx, "scope runtime")
	agent, issue := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, "scope agent")
	setProject := func(p any) { dbfx.Exec(t, "UPDATE issue SET project_id=$1 WHERE id=$2", p, issue) }
	setProject(a)
	next := func(extra testutil.Cols, expected string, resume bool) string {
		t.Helper()
		extra["issue_id"] = issue
		extra["runtime_id"] = runtimeID
		task := dbfx.Task(t, agent, extra)
		resp := claimProjectSkillTask(t, testHandler, runtimeID, true)
		var got []string
		for _, ref := range resp.Agent.SkillRefs {
			if ref.Source == "workspace" {
				got = append(got, ref.ID)
			}
		}
		if (expected == "" && len(got) != 0) || (expected != "" && (len(got) != 1 || got[0] != expected)) {
			t.Fatalf("skills=%v, want %q", got, expected)
		}
		if (resp.PriorSessionID != "") != resume {
			t.Fatalf("session=%q, want resume %v", resp.PriorSessionID, resume)
		}
		return task
	}
	complete := func(id string) {
		dbfx.Exec(t, "UPDATE agent_task_queue SET status='completed',session_id=$1,started_at=now(),completed_at=now(),work_dir='/test/checkout' WHERE id=$2", "session-"+id, id)
	}
	first := next(testutil.Cols{}, client, false)
	resolveBundles(t, testHandler, runtimeID, first, workspaceRef(server)).Want(404)
	late := projectSkillFixture(t, a, "added-after-claim")
	resolveBundles(t, testHandler, runtimeID, first, workspaceRef(late)).Want(404)
	dbfx.Exec(t, "DELETE FROM project_skill WHERE skill_id=$1", late)
	complete(first)
	same := next(testutil.Cols{}, client, true)
	setProject(b)
	resolveBundles(t, testHandler, runtimeID, same, workspaceRef(client)).Want(404)
	resolveBundles(t, testHandler, runtimeID, same, workspaceRef(server)).Want(404)
	complete(same)
	moved := next(testutil.Cols{}, server, false)
	dbfx.Exec(t, "DELETE FROM project_skill WHERE skill_id=$1", server)
	resolveBundles(t, testHandler, runtimeID, moved, workspaceRef(server)).Want(404)
	complete(moved)
	retry := next(testutil.Cols{"rerun_of_task_id": moved}, "", false)
	complete(retry)
	setProject(nil)
	next(testutil.Cols{}, "", true)
}

func TestProjectSkillMergeAndRevocation(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	for _, refs := range []bool{false, true} {
		t.Run(fmt.Sprintf("refs=%v", refs), func(t *testing.T) {
			runtime := createClaimReclaimRuntime(t, t.Context(), "merge runtime")
			agent, issue := createClaimReclaimAgentAndIssue(t, t.Context(), runtime, "merge agent")
			project := dbfx.Project(t, "Merge")
			dbfx.Exec(t, "UPDATE issue SET project_id=$1 WHERE id=$2", project, issue)
			resident := projectSkillFixture(t, project, "merge-resident")
			disabled := projectSkillFixture(t, project, "merge-disabled")
			bound := projectSkillFixture(t, project, "merge-project")
			explicit := dbfx.Insert(t, "skill", testutil.Cols{"workspace_id": testWorkspaceID, "name": "merge-explicit", "created_by": testUserID})
			for _, id := range []string{resident, disabled} {
				dbfx.InsertNoID(t, "agent_skill", testutil.Cols{"agent_id": agent, "skill_id": id, "enabled": id == resident}, "skill_id=$1", id)
			}
			comment := dbfx.Comment(t, issue, "[$merge-project](slash://skill/"+bound+") [$merge-explicit](slash://skill/"+explicit+")")
			task := dbfx.Task(t, agent, testutil.Cols{"runtime_id": runtime, "issue_id": issue, "trigger_comment_id": comment})
			resp := claimProjectSkillTask(t, testHandler, runtime, refs)
			got := map[string]int{}
			for _, ref := range resp.Agent.SkillRefs {
				got[ref.ID]++
			}
			for _, skill := range resp.Agent.Skills {
				got[skill.ID]++
			}
			if got[resident] != 1 || got[disabled] != 0 || got[bound] != 1 || got[explicit] != 1 {
				t.Fatalf("merged IDs: %v", got)
			}
			if !refs {
				return
			}
			resolveBundles(t, testHandler, runtime, task, workspaceRef(disabled)).Want(404)
			resolveBundles(t, testHandler, runtime, task, workspaceRef(explicit)).Want(200)
			other := dbfx.User(t, "Another originator", "another-project-run@example.test")
			dbfx.Member(t, testWorkspaceID, other, "member")
			dbfx.Exec(t, "UPDATE agent_task_queue SET originator_user_id=$1, accountable_user_id=$1 WHERE id=$2", other, task)
			dbfx.Exec(t, "UPDATE skill SET visibility='members' WHERE id=$1", bound)
			resolveBundles(t, testHandler, runtime, task, workspaceRef(bound)).Want(404)
		})
	}
}

func TestProjectSkillReadBudget(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	project := dbfx.Project(t, "Batch")
	runtime := createClaimReclaimRuntime(t, t.Context(), "batch runtime")
	agent, issue := createClaimReclaimAgentAndIssue(t, t.Context(), runtime, "batch agent")
	dbfx.Exec(t, "UPDATE issue SET project_id=$1 WHERE id=$2", project, issue)
	task := dbfx.Task(t, agent, testutil.Cols{"runtime_id": runtime, "issue_id": issue})
	var id string
	for i := range 8 {
		id = projectSkillFixture(t, project, fmt.Sprintf("batch-skill-%d", i))
		dbfx.InsertNoID(t, "skill_file", testutil.Cols{"skill_id": id, "path": "rules.md", "content": "rule"}, "skill_id=$1", id)
	}
	spy := &skillQuerySpy{inner: testPool}
	h := newSpyHandler(t, spy)
	claimProjectSkillTask(t, h, runtime, true)
	var resp struct {
		Bundles []service.AgentSkillData `json:"bundles"`
	}
	resolveBundles(t, h, runtime, task, workspaceRef(id)).Want(200).JSON(&resp)
	if len(resp.Bundles) != 1 || len(resp.Bundles[0].Files) != 1 {
		t.Fatal("missing requested file")
	}
	full, scoped, files := spy.snapshot()
	if full != 1 || !slices.Equal(scoped, []int{1}) || !slices.Equal(files, []int{8, 1}) || !slices.Equal(spy.projectSkillIDs, []int{0, 1}) {
		t.Fatalf("agent full=%d scoped=%v project=%v files=%v", full, scoped, spy.projectSkillIDs, files)
	}
}

func TestProjectSkillConcurrentAddAndCleanup(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	project := dbfx.Project(t, "Concurrency")
	skill := dbfx.Insert(t, "skill", testutil.Cols{"workspace_id": testWorkspaceID, "name": "concurrent", "created_by": testUserID})
	s, err := testHandler.Queries.GetSkill(ctx, parseUUID(skill))
	if err != nil {
		t.Fatal(err)
	}
	args := db.AddProjectSkillParams{WorkspaceID: s.WorkspaceID, ProjectID: parseUUID(project), SkillID: s.ID, Revision: s.Revision, Visibility: s.Visibility, VisibleTo: s.VisibleTo}
	count := func(want int) {
		t.Helper()
		if n := dbfx.Count(t, "SELECT count(*) FROM project_skill WHERE skill_id=$1", skill); n != want {
			t.Fatalf("%d bindings, want %d", n, want)
		}
	}
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if inserted, err := testHandler.Queries.WithTx(tx).AddProjectSkill(ctx, args); err != nil || !inserted {
		t.Fatalf("transactional insert = %v, %v", inserted, err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	count(0)
	stale := args
	stale.Revision++
	if _, err := testHandler.Queries.AddProjectSkill(ctx, stale); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("stale insert: %v", err)
	}
	type result struct {
		added bool
		err   error
	}
	results := make(chan result, 4)
	inserts := 0
	for range cap(results) {
		go func() { added, err := testHandler.Queries.AddProjectSkill(ctx, args); results <- result{added, err} }()
	}
	for range cap(results) {
		r := <-results
		if r.err != nil {
			t.Error(r.err)
		}
		if r.added {
			inserts++
		}
	}
	if inserts != 1 {
		t.Fatalf("got %d inserts, want 1", inserts)
	}
	count(1)
	req := withURLParam(newRequest("DELETE", "/api/skills/"+skill, nil), "id", skill)
	testutil.Call(t, testHandler.DeleteSkill, req).Want(204)
	count(0)
	if _, err := testHandler.Queries.AddProjectSkill(ctx, args); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("deleted skill insert: %v", err)
	}
	count(0)
}

func TestProjectSkillResolveRechecksPrivateProject(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	f := newPrivateProjectFixture(t)
	id := projectSkillFixture(t, f.projectID, "private-scope")
	runtime := createClaimReclaimRuntime(t, t.Context(), "private project skill runtime")
	agent := dbfx.Agent(t, "private project agent", runtime)
	task := dbfx.Task(t, agent, testutil.Cols{"runtime_id": runtime, "issue_id": f.secretIssue, "originator_user_id": f.insider, "accountable_user_id": f.insider})
	claimProjectSkillTask(t, testHandler, runtime, true)
	resolveBundles(t, testHandler, runtime, task, workspaceRef(id)).Want(200)
	removeProjectMemberRow(t, f.projectID, f.insider)
	resolveBundles(t, testHandler, runtime, task, workspaceRef(id)).Want(404)
}

func TestProjectSkillChangedBeforeDelivery(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	project := dbfx.Project(t, "Delivery")
	id := projectSkillFixture(t, project, "release-policy")
	runtimeID := createClaimReclaimRuntime(t, ctx, "delivery runtime")
	agent := dbfx.Agent(t, "delivery agent", runtimeID)
	issue := dbfx.Issue(t, "Delivery", testutil.Cols{"project_id": project})
	taskID := dbfx.Task(t, agent, testutil.Cols{"runtime_id": runtimeID, "issue_id": issue})
	task, err := testHandler.TaskService.ClaimTaskForRuntime(ctx, parseUUID(runtimeID))
	if err != nil || task == nil || uuidToString(task.ID) != taskID {
		t.Fatalf("claim: %v, %v", task, err)
	}
	runtime, err := testHandler.Queries.GetAgentRuntimeForWorkspace(ctx, db.GetAgentRuntimeForWorkspaceParams{
		ID: parseUUID(runtimeID), WorkspaceID: parseUUID(testWorkspaceID),
	})
	if err != nil {
		t.Fatal(err)
	}
	req := newOwnerDaemonRequest("POST", "/api/daemon/runtimes/"+runtimeID+"/tasks/claim", nil)
	resp, ids, snapshot, _, _, failure := testHandler.buildClaimedTaskResponse(req, task, runtime, runtimeID, testWorkspaceID)
	if failure != nil {
		t.Fatalf("build response: %+v", failure)
	}
	// The same skill with the same revision but a new binding is a new grant.
	dbfx.Exec(t, "DELETE FROM project_skill WHERE skill_id=$1", id)
	dbfx.InsertNoID(t, "project_skill", testutil.Cols{"project_id": project, "skill_id": id, "workspace_id": testWorkspaceID}, "skill_id=$1", id)
	_, _, err = testHandler.finalizeClaimDelivery(ctx, task, runtime, runtimeID, testWorkspaceID, &resp, db.CreateTaskTokenParams{}, ids, false, snapshot)
	if err == nil || !strings.Contains(err.Error(), "project skills changed before delivery") {
		t.Fatalf("delivery should refuse the stale grant, got %v", err)
	}
	if dbfx.Count(t, "SELECT count(*) FROM task_token WHERE task_id=$1", taskID) != 0 {
		t.Fatal("stale claim received a token")
	}
}

func TestProjectSkillStaleACLAndProjectDeletion(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	project := dbfx.Project(t, "Removal")
	id := dbfx.Insert(t, "skill", testutil.Cols{"workspace_id": testWorkspaceID, "name": "remove-project", "created_by": testUserID})
	s, err := testHandler.Queries.GetSkill(ctx, parseUUID(id))
	if err != nil {
		t.Fatal(err)
	}
	args := db.AddProjectSkillParams{
		WorkspaceID: s.WorkspaceID, ProjectID: parseUUID(project), SkillID: s.ID,
		Revision: s.Revision, Visibility: s.Visibility, VisibleTo: s.VisibleTo,
	}
	dbfx.Exec(t, "UPDATE skill SET visibility='members' WHERE id=$1", id)
	if _, err := testHandler.Queries.AddProjectSkill(ctx, args); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("changed access list: %v", err)
	}
	args.Visibility = "members"
	if ok, err := testHandler.Queries.AddProjectSkill(ctx, args); err != nil || !ok {
		t.Fatalf("insert = %v, %v", ok, err)
	}
	req := withURLParam(newRequest("DELETE", "/api/projects/"+project, nil), "id", project)
	testutil.Call(t, testHandler.DeleteProject, req).Want(204)
	if dbfx.Count(t, "SELECT count(*) FROM project_skill WHERE skill_id=$1", id) != 0 || dbfx.Count(t, "SELECT count(*) FROM skill WHERE id=$1", id) != 1 {
		t.Fatal("deleting the project must remove only the binding")
	}
}
