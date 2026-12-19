package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestAgentWorkspaceCopy(t *testing.T) {
	source := createOtherTestWorkspace(t)
	id := dbfx.Agent(t, "workspace-copy-source", "", testutil.Cols{
		"workspace_id": source, "instructions": "Check changes", "model": "source-model",
		"custom_args":    testutil.Raw(`'["hidden-arg"]'::jsonb`),
		"custom_env":     testutil.Raw(`'{"TOKEN":"hidden-token"}'::jsonb`),
		"runtime_config": testutil.Raw(`'{"path":"hidden-path"}'::jsonb`),
		"avatar_url":     "emoji:🐙", "max_concurrent_tasks": 3,
		"conversation_starters": testutil.Raw(`'[{"label":"Review","prompt":"Review this"}]'::jsonb`),
	})
	skill := func(ws string) string {
		return dbfx.Insert(t, "skill", testutil.Cols{"workspace_id": ws, "name": "workspace-copy-skill", "description": "", "content": "review"})
	}
	sourceSkill, targetSkill := skill(source), skill(testWorkspaceID)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := testPool.Exec(t.Context(), q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO agent_skill (agent_id,skill_id) VALUES ($1,$2)", id, sourceSkill)
	t.Cleanup(func() { testPool.Exec(context.Background(), "DELETE FROM agent_skill WHERE agent_id=$1", id) })
	request := func(preview bool, body any, target string, actor string, want int) string {
		t.Helper()
		path, handler := "copy-to-workspace", testHandler.CopyAgentToWorkspace
		if preview {
			path, handler = "copy-preview", testHandler.PreviewAgentCopy
		}
		r := withURLParam(newRequest(http.MethodPost, "/api/agents/"+id+"/"+path+"?source_workspace_id="+source, body), "id", id)
		r.Header.Set("X-Workspace-ID", target)
		if actor != "" {
			r.Header.Set("X-Actor-Source", actor)
		}
		w := httptest.NewRecorder()
		handler(w, r)
		if w.Code != want {
			t.Fatalf("expected %d, got %d: %s", want, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	preview := request(true, nil, testWorkspaceID, "", 200)
	for _, s := range []string{"hidden-", sourceSkill, "custom_env", "custom_args", "mcp_config", "runtime_config", "owner_id", "invocation_targets"} {
		if strings.Contains(preview, s) {
			t.Fatalf("unexpected field %s in preview", s)
		}
	}
	var p agentCopyPreview
	if err := json.Unmarshal([]byte(preview), &p); err != nil || len(p.SkillNames) != 1 || p.SkillNames[0] != "workspace-copy-skill" || p.Avatar != "emoji:🐙" || len(p.Starters) != 1 || p.Instructions != "Check changes" {
		t.Fatal(preview)
	}
	request(true, nil, source, "", 400)
	request(true, nil, seedForeignWorkspace(t), "", 404)
	request(true, nil, testWorkspaceID, "task_token", 403)
	request(false, nil, testWorkspaceID, "mcp", 403)
	body := map[string]any{"name": "workspace-copy-result", "runtime_id": testRuntimeID, "instructions": "Edited", "conversation_starters": p.Starters}
	request(false, body, testWorkspaceID, "", 400)
	body["source_version"] = p.Version
	exec("UPDATE agent SET max_concurrent_tasks=4 WHERE id=$1", id)
	request(false, body, testWorkspaceID, "", 412)
	if err := json.Unmarshal([]byte(request(true, nil, testWorkspaceID, "", 200)), &p); err != nil || p.MaxConcurrentTasks != 4 {
		t.Fatal("expected refreshed concurrency")
	}
	body["source_version"] = p.Version
	exec("UPDATE agent SET tool_details_visibility='restricted' WHERE id=$1", id)
	request(false, body, testWorkspaceID, "", 412)
	if err := json.Unmarshal([]byte(request(true, nil, testWorkspaceID, "", 200)), &p); err != nil || p.ToolDetailsVisibility != "restricted" {
		t.Fatal("expected restricted visibility")
	}
	body["source_version"] = p.Version
	exec("UPDATE agent_skill SET enabled=false WHERE agent_id=$1", id)
	request(false, body, testWorkspaceID, "", 412)
	exec("UPDATE agent_skill SET enabled=true WHERE agent_id=$1", id)
	exec("UPDATE agent SET updated_at=now() WHERE id=$1", id)
	for _, key := range []string{"tool_details_visibility", "max_concurrent_tasks", "custom_args", "custom_env", "mcp_config", "runtime_config", "owner_id", "workspace_id"} {
		body[key] = nil
		request(false, body, testWorkspaceID, "", 400)
		delete(body, key)
	}
	body["runtime_id"] = dbfx.Runtime(t, "workspace-copy-offline", testutil.Cols{"status": "offline"})
	request(false, body, testWorkspaceID, "", 400)
	body["runtime_id"] = testRuntimeID
	body["skill_ids"] = []string{sourceSkill}
	request(false, body, testWorkspaceID, "", 400)
	body["skill_ids"] = []string{targetSkill}
	created := request(false, body, testWorkspaceID, "", 201)
	var a AgentResponse
	if err := json.Unmarshal([]byte(created), &a); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), "DELETE FROM agent_skill WHERE agent_id=$1", a.ID)
		testPool.Exec(context.Background(), "DELETE FROM agent WHERE id=$1", a.ID)
	})
	if a.ID == id || a.WorkspaceID != testWorkspaceID || a.RuntimeID != testRuntimeID || a.PermissionMode != "private" || a.MaxConcurrentTasks != 4 || a.ToolDetailsVisibility != "restricted" || a.Instructions != "Edited" || len(a.Skills) != 1 || a.Skills[0].ID != targetSkill || strings.Contains(created, "hidden-") {
		t.Fatal(created)
	}
	request(false, body, testWorkspaceID, "", 409)
	exec("UPDATE member SET role='member' WHERE workspace_id=$1 AND user_id=$2", source, testUserID)
	exec("UPDATE agent SET owner_id=NULL WHERE id=$1", id)
	request(false, body, testWorkspaceID, "", 403)
	exec("UPDATE agent SET archived_at=now() WHERE id=$1", id)
	request(true, nil, testWorkspaceID, "", 404)
}
