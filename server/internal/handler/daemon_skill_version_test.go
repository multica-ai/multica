package handler

import (
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestClaimAndResolveWorkspaceSkillVersion(t *testing.T) {
	skill := createVersionTestSkill(t, "claim-version", []CreateSkillFileRequest{{Path: "rules.md", Content: "first"}})
	runtimeID := createClaimReclaimRuntime(t, t.Context(), "version runtime")
	agentID, issueID := createClaimReclaimAgentAndIssue(t, t.Context(), runtimeID, "version agent")
	dbfx.InsertNoID(t, "agent_skill", testutil.Cols{"agent_id": agentID, "skill_id": skill.ID}, "skill_id = $1", skill.ID)
	taskID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "issue_id": issueID})

	var claim struct {
		Task *AgentTaskResponse `json:"task"`
	}
	req := newOwnerDaemonRequest(http.MethodPost, "/api/daemon/runtimes/"+runtimeID+"/tasks/claim", nil)
	req.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilitySkillBundlesV1)
	testutil.Call(t, testHandler.ClaimTaskByRuntime, withURLParam(req, "runtimeId", runtimeID)).Want(http.StatusOK).JSON(&claim)
	if claim.Task == nil || claim.Task.ID != taskID || claim.Task.Agent == nil {
		t.Fatal("missing claimed task or agent")
	}
	var ref service.AgentSkillRefData
	for _, item := range claim.Task.Agent.SkillRefs {
		if item.ID == skill.ID {
			ref = item
		} else if item.RevisionID != "" || item.SkillVersion != 0 {
			t.Fatalf("unexpected version on builtin: %+v", item)
		}
	}
	v1 := listVersions(t, skill.ID)[0]
	if ref.Hash == "" || ref.RevisionID != v1.ID || ref.SkillVersion != 1 {
		t.Fatalf("claim = %+v, want v1 %s", ref, v1.ID)
	}

	// A file-only edit can happen while a cold daemon prepares the task.
	updateSkillForVersionTest(t, skill.ID, UpdateSkillRequest{Files: []CreateSkillFileRequest{{Path: "rules.md", Content: "second"}}})
	v2 := listVersions(t, skill.ID)[0]
	var resolved struct {
		Bundles []service.AgentSkillData `json:"bundles"`
	}
	resolveBundles(t, testHandler, runtimeID, taskID, resolveSkillBundleRef{ID: skill.ID, Source: "workspace", Hash: ref.Hash}).
		Want(http.StatusOK).JSON(&resolved)
	if len(resolved.Bundles) != 1 || resolved.Bundles[0].Hash == ref.Hash ||
		resolved.Bundles[0].RevisionID != v2.ID || resolved.Bundles[0].SkillVersion != 2 {
		t.Fatalf("resolve = %+v, want v2 %s", resolved.Bundles, v2.ID)
	}
}

// Ephemeral skills are authorized before their files are loaded. Reproduce an
// edit between those two reads with an already authorized skill row.
func TestWorkspaceSkillVersionAcrossReads(t *testing.T) {
	skill := createVersionTestSkill(t, "version-across-reads", nil)
	updateSkillForVersionTest(t, skill.ID, UpdateSkillRequest{Content: strPtr("v1 body")})
	saved, err := testHandler.Queries.GetSkill(t.Context(), parseUUID(skill.ID))
	if err != nil {
		t.Fatal(err)
	}
	load := func() ([]service.AgentSkillData, []service.AgentSkillRefData, error) {
		return testHandler.TaskService.BuildWorkspaceSkillBundles(t.Context(), []db.Skill{saved})
	}
	bundles, refs, err := load()
	if err != nil || len(bundles) != 1 || len(refs) != 1 || refs[0].SkillVersion != 1 || refs[0].RevisionID != listVersions(t, skill.ID)[0].ID || bundles[0].Files != nil {
		t.Fatalf("fileless skill after an unchanged save: %+v, err=%v", refs, err)
	}
	updateSkillForVersionTest(t, skill.ID, UpdateSkillRequest{
		Content: strPtr("v2 body"), Files: []CreateSkillFileRequest{{Path: "new.md", Content: "v2"}},
	})
	bundles, refs, err = load()
	if err != nil || len(bundles) != 1 || len(refs) != 1 || refs[0].RevisionID != "" || refs[0].SkillVersion != 0 || bundles[0].RevisionID != "" {
		t.Fatalf("split read attributed to a snapshot: %+v, err=%v", refs, err)
	}
	req := withURLParam(newRequest(http.MethodDelete, "/api/skills/"+skill.ID, nil), "id", skill.ID)
	testutil.Call(t, testHandler.DeleteSkill, req).Want(http.StatusNoContent)
	if _, _, err = load(); err == nil {
		t.Fatal("missing live skill silently served as a fileless bundle")
	}
}
