package handler

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestTaskSkillReadsUseTokenBindingAndCurrentVersion(t *testing.T) {
	ctx := t.Context()
	runtimeID, taskA, ids := resolveScopeFixture(t, ctx, "task download", "task-download-probe")
	task, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(taskA))
	if err != nil {
		t.Fatal(err)
	}
	agentA := uuidToString(task.AgentID)
	agentB := dbfx.Agent(t, "other assistant", runtimeID)
	taskB := dbfx.Task(t, agentB, testutil.Cols{"runtime_id": runtimeID, "issue_id": uuidToString(task.IssueID), "status": "running"})
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='running' WHERE id=$1", taskA)

	mint := func(agentID, taskID string) string {
		t.Helper()
		token, err := auth.GenerateAgentTaskToken()
		if err != nil {
			t.Fatal(err)
		}
		dbfx.Insert(t, "task_token", testutil.Cols{"token_hash": auth.HashToken(token), "agent_id": agentID,
			"task_id": taskID, "workspace_id": testWorkspaceID, "user_id": testUserID, "expires_at": testutil.Raw("now() + interval '1 hour'")})
		return token
	}
	tokenA, tokenB := mint(agentA, taskA), mint(agentB, taskB)
	skills, err := testHandler.TaskService.LoadAgentSkills(ctx, task.AgentID)
	if err != nil {
		t.Fatal(err)
	}
	_, refs := service.BuildAgentSkillBundles(skills)
	if len(refs) != 1 {
		t.Fatalf("unexpected task skill refs: %v", refs)
	}
	hash := refs[0].Hash
	check := func(handler http.HandlerFunc, token, taskID, hash, include string, status int) *testutil.Response {
		t.Helper()
		q := url.Values{"task_id": {taskID}, "hash": {hash}, "include": {include}}
		req := withURLParam(newRequest("GET", "/?"+q.Encode(), nil), "id", ids[0])
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Agent-ID", agentA)
		req.Header.Set("X-Task-ID", taskA)
		protected := middleware.Auth(testHandler.Queries, nil, nil)(handler)
		res := testutil.Call(t, protected.ServeHTTP, req).Want(status)
		if status != 200 && strings.Contains(res.Text(), "task-download-probe rules") {
			t.Fatal("denied response disclosed skill content")
		}
		return res
	}
	for _, handler := range []http.HandlerFunc{testHandler.DownloadTaskSkill, testHandler.GetSkill, testHandler.ListSkillFiles} {
		if !strings.Contains(check(handler, tokenA, taskA, hash, "content", 200).Text(), "task-download-probe rules") {
			t.Fatal("missing supporting file")
		}
		check(handler, tokenB, taskB, hash, "content", 403)
		check(handler, tokenA, taskA, "", "content", 400)
		check(handler, tokenA, taskA, "old", "metadata", 409)
	}
	check(testHandler.DownloadTaskSkill, tokenA, taskB, hash, "content", 403)
	check(testHandler.DownloadTaskSkill, mint(agentB, taskA), taskA, hash, "content", 403)
	check(testHandler.DownloadTaskSkill, "mat_expired", taskA, hash, "content", 401)
	check(testHandler.GetSkillVersion, tokenA, taskA, hash, "content", 403)
	for _, handler := range []http.HandlerFunc{testHandler.GetSkill, testHandler.ListSkillFiles} {
		if strings.Contains(check(handler, tokenA, taskA, hash, "metadata", 200).Text(), "task-download-probe rules") {
			t.Fatal("metadata included file content")
		}
	}
	// The same authenticated read without download parameters follows the
	// regular visibility rules only for non-Agents API runtimes.
	checkPlainRead := func(status int) {
		t.Helper()
		for _, handler := range []http.HandlerFunc{testHandler.GetSkill, testHandler.ListSkillFiles} {
			req := withURLParam(newRequest("GET", "/?include=content", nil), "id", ids[0])
			req.Header.Set("Authorization", "Bearer "+tokenA)
			protected := middleware.Auth(testHandler.Queries, nil, nil)(handler)
			testutil.Call(t, protected.ServeHTTP, req).Want(status)
		}
	}
	checkPlainRead(http.StatusOK)
	dbfx.Exec(t, "UPDATE agent_runtime SET provider=$1 WHERE id=$2", agentsAPIProviderID, runtimeID)
	checkPlainRead(http.StatusBadRequest)

	chat := dbfx.ChatSession(t, agentA)
	next := dbfx.Task(t, agentA, testutil.Cols{"runtime_id": runtimeID, "chat_session_id": chat, "status": "running"})
	nextToken := mint(agentA, next)
	check(testHandler.DownloadTaskSkill, nextToken, next, hash, "content", http.StatusOK)
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", next)
	// A terminal task invalidates its token in Auth, before the skill handler.
	check(testHandler.DownloadTaskSkill, nextToken, next, hash, "content", http.StatusUnauthorized)

	dbfx.Exec(t, "UPDATE skill_file SET content='new receipt' WHERE skill_id=$1", ids[0])
	check(testHandler.DownloadTaskSkill, tokenA, taskA, hash, "content", 409)
	dbfx.Exec(t, "UPDATE agent_skill SET enabled=false WHERE skill_id=$1", ids[0])
	check(testHandler.DownloadTaskSkill, tokenA, taskA, hash, "content", 403)
	dbfx.Exec(t, "DELETE FROM agent_skill WHERE skill_id=$1", ids[0])
	check(testHandler.GetSkill, tokenA, taskA, hash, "content", 403)
	check(testHandler.ListSkillFiles, tokenA, taskA, hash, "content", 403)
}
