package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestProjectResourceSharedCheckout(t *testing.T) {
	raw := json.RawMessage(`{"url":"https://github.com/example/app","ref":"release/v1","sparse_paths":["web"],"worktree_shared":{"paths":["web/node_modules/","web/node_modules"],"ttl":"72h"}}`)
	out, err := validateAndNormalizeResourceRef("github_repo", raw)
	if err != nil {
		t.Fatal(err)
	}
	_, repos := projectResourcesForClaim([]db.ProjectResource{{ResourceType: "github_repo", ResourceRef: out}})
	got, err := json.Marshal(repos)
	if err != nil {
		t.Fatal(err)
	}
	var claim []struct {
		Shared struct {
			Paths []string
			TTL   string
		} `json:"worktree_shared"`
	}
	if json.Unmarshal(got, &claim) != nil || len(claim) != 1 || len(claim[0].Shared.Paths) != 1 || claim[0].Shared.Paths[0] != "web/node_modules" || claim[0].Shared.TTL != "72h" {
		t.Fatalf("sharing policy lost during validation or claim: resource=%s repos=%s", out, got)
	}
}

func TestSharedResourceCreateUpdateClear(t *testing.T) {
	const url = "https://github.com/example/checkout"
	w := httptest.NewRecorder()
	req := newRequest("POST", "/api/projects?workspace_id="+testWorkspaceID, map[string]any{"title": "Checkout fixtures"})
	testHandler.CreateProject(w, req)
	var project ProjectResponse
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &project) != nil {
		t.Fatal(w.Body.String())
	}
	t.Cleanup(func() {
		req := withURLParam(newRequest("DELETE", "/api/projects/"+project.ID, nil), "id", project.ID)
		testHandler.DeleteProject(httptest.NewRecorder(), req)
	})
	var id string
	for _, step := range []struct {
		ref, path, ttl string
		status         int
	}{
		{"main", "node_modules", "48h", 201},
		{"release", "../outside", "72h", 400},
		{"release", "deps", "-1h", 400},
		{"release", "deps", "0", 200},
		{"main", "", "", 200},
	} {
		ref := map[string]any{"url": url, "ref": step.ref}
		if step.path != "" {
			ref["worktree_shared"] = map[string]any{"paths": []string{step.path}, "ttl": step.ttl}
		}
		path := "/api/projects/" + project.ID + "/resources"
		w := httptest.NewRecorder()
		if id == "" {
			req := newRequest("POST", path, map[string]any{"resource_type": "github_repo", "resource_ref": ref})
			testHandler.CreateProjectResource(w, withURLParam(req, "id", project.ID))
		} else {
			req := newRequest("PUT", path+"/"+id, map[string]any{"resource_ref": ref})
			testHandler.UpdateProjectResource(w, withURLParams(req, "id", project.ID, "resourceId", id))
		}
		if w.Code != step.status {
			t.Fatalf("%+v: %d %s", step, w.Code, w.Body.String())
		}
		if w.Code == 400 {
			continue
		}
		var row ProjectResourceResponse
		var got githubRepoRef
		if json.Unmarshal(w.Body.Bytes(), &row) != nil || json.Unmarshal(row.ResourceRef, &got) != nil {
			t.Fatal(w.Body.String())
		}
		id = row.ID
		if got.Ref != step.ref || (step.path == "") != (got.WorktreeShared == nil) || got.WorktreeShared != nil && (got.WorktreeShared.TTL != step.ttl || got.WorktreeShared.Paths[0] != step.path) {
			t.Fatalf("update lost fields: %s", row.ResourceRef)
		}
	}
}
