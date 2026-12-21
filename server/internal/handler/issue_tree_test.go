package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func createTreeTestIssue(t *testing.T, title, status, parentID string) IssueResponse {
	t.Helper()
	w := httptest.NewRecorder()
	body := map[string]any{
		"title":  title + " " + time.Now().Format(time.RFC3339Nano),
		"status": status,
	}
	if parentID != "" {
		body["parent_issue_id"] = parentID
	}
	req := newRequest("POST", "/api/issues?workspace_id="+testWorkspaceID, body)
	testHandler.CreateIssue(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("create %q: expected 201, got %d: %s", title, w.Code, w.Body.String())
	}
	var out IssueResponse
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
		t.Fatalf("decode %q: %v", title, err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM issue WHERE id = $1`, out.ID)
	})
	return out
}

func callGetIssueTree(t *testing.T, idParam string) *httptest.ResponseRecorder {
	t.Helper()
	req := withURLParam(newRequest("GET", "/api/issues/"+idParam+"/tree?workspace_id="+testWorkspaceID, nil), "id", idParam)
	w := httptest.NewRecorder()
	testHandler.GetIssueTree(w, req)
	return w
}

func decodeIssueTree(t *testing.T, w *httptest.ResponseRecorder) IssueTreeResponse {
	t.Helper()
	var out IssueTreeResponse
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
		t.Fatalf("decode IssueTreeResponse: %v (body=%s)", err, w.Body.String())
	}
	return out
}

func TestGetIssueTree_FullTreeFromRootMiddleOrLeaf(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}

	customDone := createTestCustomStatus(t, "tree_shipped_"+uuid.NewString()[:6], issuestatus.Done)

	root := createTreeTestIssue(t, "tree-root", "in_progress", "")
	childA := createTreeTestIssue(t, "tree-child-a", "in_progress", root.ID)
	childB := createTreeTestIssue(t, "tree-child-b", customDone.Key, root.ID)
	grand1 := createTreeTestIssue(t, "tree-grand-1", "todo", childA.ID)
	grand2 := createTreeTestIssue(t, "tree-grand-2", "done", childA.ID)

	wantIDs := []string{root.ID, childA.ID, childB.ID, grand1.ID, grand2.ID}

	for _, tc := range []struct {
		name    string
		idParam string
		wantCur string
	}{
		{name: "from root uuid", idParam: root.ID, wantCur: root.ID},
		{name: "from middle uuid", idParam: childA.ID, wantCur: childA.ID},
		{name: "from leaf uuid", idParam: grand2.ID, wantCur: grand2.ID},
		{name: "from leaf identifier", idParam: grand2.Identifier, wantCur: grand2.ID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := callGetIssueTree(t, tc.idParam)
			if w.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
			}
			res := decodeIssueTree(t, w)
			if res.RootID != root.ID {
				t.Fatalf("root_id = %q, want %q", res.RootID, root.ID)
			}
			if res.CurrentID != tc.wantCur {
				t.Fatalf("current_id = %q, want %q", res.CurrentID, tc.wantCur)
			}
			if res.Truncated {
				t.Fatalf("truncated = true, want false")
			}
			if len(res.Nodes) != len(wantIDs) {
				t.Fatalf("len(nodes) = %d, want %d", len(res.Nodes), len(wantIDs))
			}

			gotByID := make(map[string]IssueTreeNodeResponse, len(res.Nodes))
			for _, n := range res.Nodes {
				gotByID[n.ID] = n
			}
			for _, id := range wantIDs {
				if _, ok := gotByID[id]; !ok {
					t.Fatalf("missing node %s in tree response", id)
				}
			}
			if gotByID[root.ID].ParentIssueID != nil {
				t.Fatalf("root parent_issue_id = %v, want nil", *gotByID[root.ID].ParentIssueID)
			}
			if gotByID[childB.ID].StatusCategory != issuestatus.Done || gotByID[childB.ID].StatusName != customDone.Name {
				t.Fatalf("custom status = (%q, %q), want (%q, %q)", gotByID[childB.ID].StatusCategory, gotByID[childB.ID].StatusName, issuestatus.Done, customDone.Name)
			}
			if gotByID[grand2.ID].Identifier != grand2.Identifier {
				t.Fatalf("grand2 identifier = %q, want %q", gotByID[grand2.ID].Identifier, grand2.Identifier)
			}
		})
	}
}

func TestGetIssueTree_IsolatedSingleNode(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	solo := createTreeTestIssue(t, "tree-solo", "todo", "")
	w := callGetIssueTree(t, solo.ID)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	res := decodeIssueTree(t, w)
	if res.RootID != solo.ID || res.CurrentID != solo.ID {
		t.Fatalf("got root=%q current=%q, want %q", res.RootID, res.CurrentID, solo.ID)
	}
	if len(res.Nodes) != 1 || res.Nodes[0].ID != solo.ID || res.Nodes[0].ParentIssueID != nil {
		t.Fatalf("unexpected solo nodes: %+v", res.Nodes)
	}
}

func TestGetIssueTree_PrivateProjectVisibility(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	f := newPrivateProjectFixture(t)

	root := dbfx.Issue(t, f.marker+" tree public root", testutil.Cols{"status": "in_progress"})
	publicChild := dbfx.Issue(t, f.marker+" tree public child", testutil.Cols{
		"parent_issue_id": root,
		"status":          "todo",
	})
	secretChild := dbfx.Issue(t, f.marker+" tree secret child", testutil.Cols{
		"parent_issue_id": root,
		"project_id":      f.projectID,
		"status":          "in_progress",
	})
	publicUnderSecret := dbfx.Issue(t, f.marker+" tree public under secret", testutil.Cols{
		"parent_issue_id": secretChild,
		"status":          "todo",
	})
	secretGrand := dbfx.Issue(t, f.marker+" tree secret grand", testutil.Cols{
		"parent_issue_id": publicChild,
		"project_id":      f.projectID,
		"status":          "todo",
	})

	// Non-member querying root sees only [root, publicChild].
	req := withURLParam(asUser(newRequest("GET", "/api/issues/"+root+"/tree?workspace_id="+testWorkspaceID, nil), f.outsider), "id", root)
	var memberRootTree IssueTreeResponse
	testutil.Call(t, testHandler.GetIssueTree, req).Want(http.StatusOK).JSON(&memberRootTree)
	memberIDs := make([]string, 0, len(memberRootTree.Nodes))
	for _, n := range memberRootTree.Nodes {
		memberIDs = append(memberIDs, n.ID)
	}
	slices.Sort(memberIDs)
	wantMemberIDs := sortedCopy(root, publicChild)
	if !slices.Equal(memberIDs, wantMemberIDs) {
		t.Fatalf("member root tree = %v, want %v", memberIDs, wantMemberIDs)
	}

	// Non-member querying publicUnderSecret stops upward walk at secretChild (visible root is itself).
	req = withURLParam(asUser(newRequest("GET", "/api/issues/"+publicUnderSecret+"/tree?workspace_id="+testWorkspaceID, nil), f.outsider), "id", publicUnderSecret)
	var isolatedTree IssueTreeResponse
	testutil.Call(t, testHandler.GetIssueTree, req).Want(http.StatusOK).JSON(&isolatedTree)
	if isolatedTree.RootID != publicUnderSecret || len(isolatedTree.Nodes) != 1 || isolatedTree.Nodes[0].ParentIssueID != nil {
		t.Fatalf("publicUnderSecret leaked hidden ancestor: %+v", isolatedTree)
	}

	// Non-member querying secretChild gets 404.
	req = withURLParam(asUser(newRequest("GET", "/api/issues/"+secretChild+"/tree?workspace_id="+testWorkspaceID, nil), f.outsider), "id", secretChild)
	testutil.Call(t, testHandler.GetIssueTree, req).Want(http.StatusNotFound)

	// Project member sees all 5 nodes (including secretGrand).
	req = withURLParam(asUser(newRequest("GET", "/api/issues/"+root+"/tree?workspace_id="+testWorkspaceID, nil), f.insider), "id", root)
	var ownerTree IssueTreeResponse
	testutil.Call(t, testHandler.GetIssueTree, req).Want(http.StatusOK).JSON(&ownerTree)
	if len(ownerTree.Nodes) != 5 {
		t.Fatalf("owner tree count = %d, want 5", len(ownerTree.Nodes))
	}
	ownerIDs := make([]string, 0, len(ownerTree.Nodes))
	for _, n := range ownerTree.Nodes {
		ownerIDs = append(ownerIDs, n.ID)
	}
	if !slices.Contains(ownerIDs, secretGrand) {
		t.Fatalf("owner tree missing secretGrand %s", secretGrand)
	}
}

func TestGetIssueTree_TruncationAndCurrentPathPreservation(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}

	root := createTreeTestIssue(t, "trunc-root", "in_progress", "")
	l1a := createTreeTestIssue(t, "trunc-l1a", "todo", root.ID)
	l1b := createTreeTestIssue(t, "trunc-l1b", "todo", root.ID)
	l1c := createTreeTestIssue(t, "trunc-l1c", "in_progress", root.ID)
	l2 := createTreeTestIssue(t, "trunc-l2", "in_progress", l1c.ID)
	l3 := createTreeTestIssue(t, "trunc-l3", "todo", l2.ID)

	ctx := context.Background()

	// Depth truncation from root (maxDepth = 2 => depths 0, 1, 2; l3 at depth 3 is excluded).
	rootDB, err := testHandler.Queries.GetIssue(ctx, parseUUID(root.ID))
	if err != nil {
		t.Fatalf("GetIssue root: %v", err)
	}
	depthRes, err := testHandler.buildIssueTree(ctx, rootDB, projectaccess.Hidden{}, 2, 100)
	if err != nil {
		t.Fatalf("buildIssueTree depth: %v", err)
	}
	if !depthRes.Truncated || depthRes.TruncatedReason != "depth" {
		t.Fatalf("depthRes truncated = (%v, %q), want (true, depth)", depthRes.Truncated, depthRes.TruncatedReason)
	}
	for _, n := range depthRes.Nodes {
		if n.ID == l3.ID {
			t.Fatalf("l3 should be cut off at depth 3 when maxDepth=2")
		}
	}

	// Upward depth truncation from l3 (maxDepth = 2 => upward stops at l1c, l1c.parent_issue_id = nil).
	l3DB, err := testHandler.Queries.GetIssue(ctx, parseUUID(l3.ID))
	if err != nil {
		t.Fatalf("GetIssue l3: %v", err)
	}
	upRes, err := testHandler.buildIssueTree(ctx, l3DB, projectaccess.Hidden{}, 2, 100)
	if err != nil {
		t.Fatalf("buildIssueTree upward: %v", err)
	}
	if !upRes.Truncated || upRes.TruncatedReason != "depth" {
		t.Fatalf("upRes truncated = (%v, %q), want (true, depth)", upRes.Truncated, upRes.TruncatedReason)
	}
	if upRes.RootID != l1c.ID || upRes.CurrentID != l3.ID {
		t.Fatalf("upRes root=%q current=%q, want root=%q current=%q", upRes.RootID, upRes.CurrentID, l1c.ID, l3.ID)
	}

	// Node cap truncation while querying deep target l3:
	// maxNodes = 4 on 6-node tree (l1a, l1b, l1c at depth 1; l2 at depth 2; l3 at depth 3)
	// must keep root + l1c + l2 + l3 so current path stays connected.
	nodeCapRes, err := testHandler.buildIssueTree(ctx, l3DB, projectaccess.Hidden{}, 20, 4)
	if err != nil {
		t.Fatalf("buildIssueTree nodeCap: %v", err)
	}
	if !nodeCapRes.Truncated || nodeCapRes.TruncatedReason != "nodes" {
		t.Fatalf("nodeCapRes truncated = (%v, %q), want (true, nodes)", nodeCapRes.Truncated, nodeCapRes.TruncatedReason)
	}
	if len(nodeCapRes.Nodes) > 4 {
		t.Fatalf("len(nodeCapRes.Nodes) = %d, want <= 4", len(nodeCapRes.Nodes))
	}
	present := map[string]bool{}
	for _, n := range nodeCapRes.Nodes {
		present[n.ID] = true
	}
	for _, mustHave := range []string{root.ID, l1c.ID, l2.ID, l3.ID} {
		if !present[mustHave] {
			t.Fatalf("truncated tree dropped required current-path node %s (got=%v, siblings=%s,%s)", mustHave, present, l1a.ID, l1b.ID)
		}
	}

	// A budget that fits the whole tree exactly is not a truncation; one less is.
	exactRes, err := testHandler.buildIssueTree(ctx, l3DB, projectaccess.Hidden{}, 20, 6)
	if err != nil {
		t.Fatalf("buildIssueTree exact budget: %v", err)
	}
	if exactRes.Truncated || len(exactRes.Nodes) != 6 {
		t.Fatalf("exact budget: truncated=%v nodes=%d, want false and 6", exactRes.Truncated, len(exactRes.Nodes))
	}
	shortRes, err := testHandler.buildIssueTree(ctx, l3DB, projectaccess.Hidden{}, 20, 5)
	if err != nil {
		t.Fatalf("buildIssueTree short budget: %v", err)
	}
	if !shortRes.Truncated || shortRes.TruncatedReason != "nodes" || len(shortRes.Nodes) != 5 {
		t.Fatalf("short budget: truncated=(%v, %q) nodes=%d, want (true, nodes) and 5", shortRes.Truncated, shortRes.TruncatedReason, len(shortRes.Nodes))
	}
}

// A reparent committed between the upward and the downward walk must not
// return a tree without the current issue: both walks read one snapshot.
func TestGetIssueTree_ConcurrentReparentKeepsCurrentIssue(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}

	parent := createTreeTestIssue(t, "reparent-parent", "in_progress", "")
	current := createTreeTestIssue(t, "reparent-current", "todo", parent.ID)
	sibling := createTreeTestIssue(t, "reparent-sibling", "todo", parent.ID)

	issueTreeAfterAncestorsHook = func(ctx context.Context) {
		if _, err := testPool.Exec(ctx, `UPDATE issue SET parent_issue_id = NULL WHERE id = $1`, current.ID); err != nil {
			t.Errorf("detach current issue: %v", err)
		}
	}
	t.Cleanup(func() { issueTreeAfterAncestorsHook = nil })

	w := callGetIssueTree(t, current.ID)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	res := decodeIssueTree(t, w)
	issueTreeAfterAncestorsHook = nil
	if res.RootID != parent.ID {
		t.Fatalf("root = %q, want parent %q", res.RootID, parent.ID)
	}
	parents := map[string]*string{}
	for _, n := range res.Nodes {
		parents[n.ID] = n.ParentIssueID
	}
	for _, id := range []string{current.ID, sibling.ID} {
		if p, ok := parents[id]; !ok || p == nil || *p != parent.ID {
			t.Fatalf("node %s missing or detached from the snapshot's parent: %+v", id, res.Nodes)
		}
	}

	// The next read sees the committed reparent: the current issue is its own tree.
	res = decodeIssueTree(t, callGetIssueTree(t, current.ID))
	if res.RootID != current.ID || len(res.Nodes) != 1 {
		t.Fatalf("after reparent: root=%q nodes=%+v, want only %q", res.RootID, res.Nodes, current.ID)
	}
}

// The upward walk applies visibility to its starting issue too, so an issue
// moved into a private project after the access check is not found.
func TestGetIssueTree_HiddenStartIsNotFound(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	f := newPrivateProjectFixture(t)
	ctx := context.Background()

	member, err := testHandler.Queries.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{
		UserID:      parseUUID(f.outsider),
		WorkspaceID: parseUUID(testWorkspaceID),
	})
	if err != nil {
		t.Fatalf("load outsider member: %v", err)
	}
	hidden, err := projectaccess.ForMember(ctx, testHandler.Queries, member)
	if err != nil {
		t.Fatalf("outsider hidden projects: %v", err)
	}
	secret, err := testHandler.Queries.GetIssue(ctx, parseUUID(f.secretIssue))
	if err != nil {
		t.Fatalf("GetIssue secret: %v", err)
	}
	if _, err := testHandler.buildIssueTree(ctx, secret, hidden, defaultIssueTreeMaxDepth, defaultIssueTreeMaxNodes); !errors.Is(err, errIssueTreeNotFound) {
		t.Fatalf("buildIssueTree on hidden start: err = %v, want errIssueTreeNotFound", err)
	}
}

func TestGetIssueTree_NotFound(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	w := callGetIssueTree(t, uuid.NewString())
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d: %s", w.Code, w.Body.String())
	}
}

func TestGetIssueTree_GuestAccess(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}

	f := newGuestFixture(t)
	sharedUnderOther := dbfx.Issue(t, f.marker+" shared under other", testutil.Cols{
		"project_id":      f.shared,
		"parent_issue_id": f.otherIssue,
	})
	sharedLeaf := dbfx.Issue(t, f.marker+" shared leaf", testutil.Cols{
		"project_id":      f.shared,
		"parent_issue_id": sharedUnderOther,
	})
	_ = dbfx.Issue(t, f.marker+" other child", testutil.Cols{
		"project_id":      f.other,
		"parent_issue_id": sharedUnderOther,
	})
	_ = dbfx.Issue(t, f.marker+" secret child", testutil.Cols{
		"project_id":      f.secret,
		"parent_issue_id": sharedUnderOther,
	})
	_ = dbfx.Issue(t, f.marker+" loose child", testutil.Cols{
		"parent_issue_id": sharedUnderOther,
	})

	var tree IssueTreeResponse
	guestRequest(t, testHandler.GetIssueTree, f.guest, http.MethodGet, "/api/issues/"+sharedUnderOther+"/tree", nil, "id", sharedUnderOther).
		Want(http.StatusOK).JSON(&tree)

	if tree.RootID != sharedUnderOther {
		t.Fatalf("guest tree RootID = %q, want %q (must stop at unshared parent)", tree.RootID, sharedUnderOther)
	}
	gotIDs := make([]string, 0, len(tree.Nodes))
	for _, n := range tree.Nodes {
		gotIDs = append(gotIDs, n.ID)
	}
	slices.Sort(gotIDs)
	wantIDs := sortedCopy(sharedUnderOther, sharedLeaf)
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("guest tree nodes = %v, want %v", gotIDs, wantIDs)
	}

	for _, tc := range []struct {
		name  string
		issue string
	}{
		{"unshared workspace project", f.otherIssue},
		{"private project", f.secretIssue},
		{"issue outside any project", f.looseIssue},
	} {
		rec := guestRequest(t, testHandler.GetIssueTree, f.guest, http.MethodGet, "/api/issues/"+tc.issue+"/tree", nil, "id", tc.issue)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: guest GET tree = %d, want 404", tc.name, rec.Code)
		}
	}
}
