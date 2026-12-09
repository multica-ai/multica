package handler

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestPrivateDocIsolationAndFolderInheritance(t *testing.T) {
	ws := dbfx.Workspace(t, "private doc isolation", "priv-doc-"+uuid.NewString())
	alice := dbfx.User(t, "Alice", "alice-priv-"+uuid.NewString()+"@example.test")
	bob := dbfx.User(t, "Bob", "bob-priv-"+uuid.NewString()+"@example.test")
	admin := dbfx.User(t, "Admin", "admin-priv-"+uuid.NewString()+"@example.test")
	dbfx.Member(t, ws, alice, "member")
	dbfx.Member(t, ws, bob, "member")
	dbfx.Member(t, ws, admin, "owner")

	reqAs := func(user, method, path string, body any) *http.Request {
		r := newRequestAs(user, method, path, body)
		r.Header.Set("X-Workspace-ID", ws)
		return r
	}

	// Create a private root folder, nested subfolder, and child doc (inheriting visibility).
	var privFolder DocFolderResponse
	testutil.Call(t, testHandler.CreateDocFolder, reqAs(alice, "POST", "/api/doc-folders", map[string]any{
		"title":      "Personal Notes",
		"visibility": "private",
	})).Want(http.StatusCreated).JSON(&privFolder)
	if privFolder.Visibility != "private" || privFolder.OwnerID == nil || *privFolder.OwnerID != alice {
		t.Fatalf("private folder metadata = %+v", privFolder)
	}

	// Mismatched visibility inside private folder is refused.
	testutil.Call(t, testHandler.CreateDocFolder, reqAs(alice, "POST", "/api/doc-folders", map[string]any{
		"title":      "Bad Child",
		"parent_id":  privFolder.ID,
		"visibility": "workspace",
	})).Want(http.StatusBadRequest)
	testutil.Call(t, testHandler.CreateDoc, reqAs(alice, "POST", "/api/docs", map[string]any{
		"title":      "Bad Doc",
		"folder_id":  privFolder.ID,
		"visibility": "workspace",
	})).Want(http.StatusBadRequest)

	// Child folder and doc omit visibility and inherit private + owner_id.
	var childFolder DocFolderResponse
	testutil.Call(t, testHandler.CreateDocFolder, reqAs(alice, "POST", "/api/doc-folders", map[string]any{
		"title":     "Drafts",
		"parent_id": privFolder.ID,
	})).Want(http.StatusCreated).JSON(&childFolder)
	if childFolder.Visibility != "private" || childFolder.OwnerID == nil || *childFolder.OwnerID != alice {
		t.Fatalf("child folder did not inherit private visibility: %+v", childFolder)
	}

	var privDoc DocResponse
	testutil.Call(t, testHandler.CreateDoc, reqAs(alice, "POST", "/api/docs", map[string]any{
		"title":     "Secret Architecture",
		"content":   "Confidential token: alpha-secret-99",
		"folder_id": childFolder.ID,
	})).Want(http.StatusCreated).JSON(&privDoc)
	if privDoc.Visibility != "private" || privDoc.OwnerID == nil || *privDoc.OwnerID != alice {
		t.Fatalf("child doc did not inherit private visibility: %+v", privDoc)
	}

	// Create a workspace doc for contrast.
	var wsDoc DocResponse
	testutil.Call(t, testHandler.CreateDoc, reqAs(alice, "POST", "/api/docs", map[string]any{
		"title":   "Shared Runbook",
		"content": "Shared token: alpha-secret-99",
	})).Want(http.StatusCreated).JSON(&wsDoc)
	if wsDoc.Visibility != "workspace" || wsDoc.OwnerID != nil {
		t.Fatalf("workspace doc metadata = %+v", wsDoc)
	}

	// Alice sees both workspace and private docs/folders.
	var aliceTree struct {
		Folders []DocFolderResponse  `json:"folders"`
		Docs    []DocSummaryResponse `json:"docs"`
	}
	testutil.Call(t, testHandler.ListDocTree, reqAs(alice, "GET", "/api/docs", nil)).Want(http.StatusOK).JSON(&aliceTree)
	if len(aliceTree.Folders) != 2 || len(aliceTree.Docs) != 2 {
		t.Fatalf("alice tree counts = folders:%d docs:%d, want 2/2", len(aliceTree.Folders), len(aliceTree.Docs))
	}

	// Neither Bob nor Workspace Owner/Admin can see Alice's private docs or folders.
	for _, viewer := range []string{bob, admin} {
		var tree struct {
			Folders []DocFolderResponse  `json:"folders"`
			Docs    []DocSummaryResponse `json:"docs"`
		}
		testutil.Call(t, testHandler.ListDocTree, reqAs(viewer, "GET", "/api/docs", nil)).Want(http.StatusOK).JSON(&tree)
		if len(tree.Folders) != 0 || len(tree.Docs) != 1 || tree.Docs[0].ID != wsDoc.ID {
			t.Fatalf("viewer %s leaked private items: %+v", viewer, tree)
		}

		// Search must not leak Alice's private doc even when content matches.
		var searchRes struct {
			Docs []SearchDocResponse `json:"docs"`
		}
		testutil.Call(t, testHandler.SearchDocs, reqAs(viewer, "GET", "/api/docs/search?q="+url.QueryEscape("alpha-secret-99"), nil)).Want(http.StatusOK).JSON(&searchRes)
		if len(searchRes.Docs) != 1 || searchRes.Docs[0].ID != wsDoc.ID {
			t.Fatalf("viewer %s search leaked private doc: %+v", viewer, searchRes.Docs)
		}

		// Direct doc & folder endpoints return 404 (never 403).
		testutil.Call(t, testHandler.GetDoc, withURLParam(reqAs(viewer, "GET", "/api/docs/"+privDoc.ID, nil), "id", privDoc.ID)).Want(http.StatusNotFound)
		testutil.Call(t, testHandler.UpdateDoc, withURLParam(reqAs(viewer, "PATCH", "/api/docs/"+privDoc.ID, map[string]any{"base_revision": 1, "title": "Hijacked"}), "id", privDoc.ID)).Want(http.StatusNotFound)
		testutil.Call(t, testHandler.EditDoc, withURLParam(reqAs(viewer, "POST", "/api/docs/"+privDoc.ID+"/edits", map[string]any{"edits": []map[string]any{{"old_text": "Confidential", "new_text": "Public"}}}), "id", privDoc.ID)).Want(http.StatusNotFound)
		testutil.Call(t, testHandler.MoveDoc, withURLParam(reqAs(viewer, "POST", "/api/docs/"+privDoc.ID+"/move", map[string]any{"folder_id": nil, "visibility": "workspace"}), "id", privDoc.ID)).Want(http.StatusNotFound)
		testutil.Call(t, testHandler.DeleteDoc, withURLParam(reqAs(viewer, "DELETE", "/api/docs/"+privDoc.ID, nil), "id", privDoc.ID)).Want(http.StatusNotFound)
		testutil.Call(t, testHandler.ListDocVersions, withURLParam(reqAs(viewer, "GET", "/api/docs/"+privDoc.ID+"/versions", nil), "id", privDoc.ID)).Want(http.StatusNotFound)
		testutil.Call(t, testHandler.ListDocComments, withURLParam(reqAs(viewer, "GET", "/api/docs/"+privDoc.ID+"/comments", nil), "id", privDoc.ID)).Want(http.StatusNotFound)
		testutil.Call(t, testHandler.CreateDocComment, withURLParam(reqAs(viewer, "POST", "/api/docs/"+privDoc.ID+"/comments", map[string]any{"content": "peek", "anchor_quote": "Confidential"}), "id", privDoc.ID)).Want(http.StatusNotFound)
		testutil.Call(t, testHandler.CreateDocCollabTicket, withURLParam(reqAs(viewer, "POST", "/api/docs/"+privDoc.ID+"/collab-ticket", nil), "id", privDoc.ID)).Want(http.StatusNotFound)
		testutil.Call(t, testHandler.UpdateDocFolder, withURLParam(reqAs(viewer, "PATCH", "/api/doc-folders/"+privFolder.ID, map[string]any{"title": "Hijacked"}), "id", privFolder.ID)).Want(http.StatusNotFound)
		testutil.Call(t, testHandler.MoveDocFolder, withURLParam(reqAs(viewer, "POST", "/api/doc-folders/"+privFolder.ID+"/move", map[string]any{"parent_id": nil, "visibility": "workspace"}), "id", privFolder.ID)).Want(http.StatusNotFound)
		testutil.Call(t, testHandler.DeleteDocFolder, withURLParam(reqAs(viewer, "DELETE", "/api/doc-folders/"+childFolder.ID, nil), "id", childFolder.ID)).Want(http.StatusNotFound)
	}

	// Mentioning Bob inside Alice's private doc comment must not create an inbox item for Bob.
	testutil.Call(t, testHandler.CreateDocComment, withURLParam(reqAs(alice, "POST", "/api/docs/"+privDoc.ID+"/comments", map[string]any{
		"content":      "Note to [@Bob](mention://member/" + bob + ")",
		"anchor_quote": "Confidential",
	}), "id", privDoc.ID)).Want(http.StatusCreated)
	if count := dbfx.Count(t, "SELECT count(*) FROM inbox_item WHERE workspace_id=$1 AND recipient_id=$2", ws, bob); count != 0 {
		t.Fatalf("private doc comment notified non-owner bob (%d inbox items)", count)
	}
}

func TestDocVisibilityTransitionsAndEvents(t *testing.T) {
	ws := dbfx.Workspace(t, "doc transitions", "doc-trans-"+uuid.NewString())
	alice := dbfx.User(t, "Alice", "alice-tr-"+uuid.NewString()+"@example.test")
	bob := dbfx.User(t, "Bob", "bob-tr-"+uuid.NewString()+"@example.test")
	admin := dbfx.User(t, "Admin", "admin-tr-"+uuid.NewString()+"@example.test")
	dbfx.Member(t, ws, alice, "member")
	dbfx.Member(t, ws, bob, "member")
	dbfx.Member(t, ws, admin, "admin")

	reqAs := func(user, method, path string, body any) *http.Request {
		r := newRequestAs(user, method, path, body)
		r.Header.Set("X-Workspace-ID", ws)
		return r
	}

	var wsFolder DocFolderResponse
	testutil.Call(t, testHandler.CreateDocFolder, reqAs(alice, "POST", "/api/doc-folders", map[string]any{
		"title": "Team Guides",
	})).Want(http.StatusCreated).JSON(&wsFolder)

	var privDoc DocResponse
	testutil.Call(t, testHandler.CreateDoc, reqAs(alice, "POST", "/api/docs", map[string]any{
		"title":      "Draft RFC",
		"content":    "Initial draft",
		"visibility": "private",
	})).Want(http.StatusCreated).JSON(&privDoc)

	// Moving private doc into workspace folder without explicit visibility fails.
	var errBody map[string]any
	testutil.Call(t, testHandler.MoveDoc, withURLParam(reqAs(alice, "POST", "/api/docs/"+privDoc.ID+"/move", map[string]any{
		"folder_id": wsFolder.ID,
	}), "id", privDoc.ID)).Want(http.StatusBadRequest).JSON(&errBody)
	if errBody["code"] != "visibility_change_required" {
		t.Fatalf("expected visibility_change_required, got %v", errBody)
	}

	// Explicit publish moves doc into workspace folder and makes it visible to Bob.
	var published DocSummaryResponse
	testutil.Call(t, testHandler.MoveDoc, withURLParam(reqAs(alice, "POST", "/api/docs/"+privDoc.ID+"/move", map[string]any{
		"folder_id":  wsFolder.ID,
		"visibility": "workspace",
	}), "id", privDoc.ID)).Want(http.StatusOK).JSON(&published)
	if published.Visibility != "workspace" || published.OwnerID != nil || published.FolderID == nil || *published.FolderID != wsFolder.ID {
		t.Fatalf("published doc = %+v", published)
	}
	testutil.Call(t, testHandler.GetDoc, withURLParam(reqAs(bob, "GET", "/api/docs/"+privDoc.ID, nil), "id", privDoc.ID)).Want(http.StatusOK)

	// Bob (non-creator, non-admin) cannot reclaim Alice's workspace doc to private.
	testutil.Call(t, testHandler.MoveDoc, withURLParam(reqAs(bob, "POST", "/api/docs/"+privDoc.ID+"/move", map[string]any{
		"folder_id":  nil,
		"visibility": "private",
	}), "id", privDoc.ID)).Want(http.StatusForbidden)

	// Record events while Alice reclaims her workspace doc back to private.
	var captured []events.Event
	testHandler.Bus.Subscribe(protocol.EventDocUpdated, func(e events.Event) {
		if e.WorkspaceID == ws {
			captured = append(captured, e)
		}
	})

	var reclaimed DocSummaryResponse
	testutil.Call(t, testHandler.MoveDoc, withURLParam(reqAs(alice, "POST", "/api/docs/"+privDoc.ID+"/move", map[string]any{
		"folder_id":  nil,
		"visibility": "private",
	}), "id", privDoc.ID)).Want(http.StatusOK).JSON(&reclaimed)
	if reclaimed.Visibility != "private" || reclaimed.OwnerID == nil || *reclaimed.OwnerID != alice || reclaimed.FolderID != nil {
		t.Fatalf("reclaimed doc = %+v", reclaimed)
	}

	// Bob immediately gets 404 again.
	testutil.Call(t, testHandler.GetDoc, withURLParam(reqAs(bob, "GET", "/api/docs/"+privDoc.ID, nil), "id", privDoc.ID)).Want(http.StatusNotFound)

	// Workspace broadcast on reclaim must NOT leak doc title/summary; private broadcast carries full summary to Alice.
	sawRedactedWorkspace := false
	sawPrivateOwner := false
	for _, e := range captured {
		p, _ := e.Payload.(map[string]any)
		if e.MemberPrivateUserID == "" {
			if _, hasDoc := p["doc"]; hasDoc {
				t.Fatalf("workspace event on reclaim leaked doc summary: %+v", p)
			}
			if p["doc_id"] == privDoc.ID && p["visibility_changed"] == true {
				sawRedactedWorkspace = true
			}
		} else if e.MemberPrivateUserID == alice {
			if _, hasDoc := p["doc"]; hasDoc {
				sawPrivateOwner = true
			}
		}
	}
	if !sawRedactedWorkspace || !sawPrivateOwner {
		t.Fatalf("expected both redacted workspace event and owner private event, got %+v", captured)
	}

	// Folder subtree transition: publish private folder with child doc, then test reclaim guard.
	var privFolder DocFolderResponse
	testutil.Call(t, testHandler.CreateDocFolder, reqAs(alice, "POST", "/api/doc-folders", map[string]any{
		"title":      "Private Tree",
		"visibility": "private",
	})).Want(http.StatusCreated).JSON(&privFolder)
	var childDoc DocResponse
	testutil.Call(t, testHandler.CreateDoc, reqAs(alice, "POST", "/api/docs", map[string]any{
		"title":     "Child Note",
		"folder_id": privFolder.ID,
	})).Want(http.StatusCreated).JSON(&childDoc)

	testutil.Call(t, testHandler.MoveDocFolder, withURLParam(reqAs(alice, "POST", "/api/doc-folders/"+privFolder.ID+"/move", map[string]any{
		"parent_id":  nil,
		"visibility": "workspace",
	}), "id", privFolder.ID)).Want(http.StatusOK)

	// Child doc is now workspace-visible to Bob.
	var fetchedChild DocResponse
	testutil.Call(t, testHandler.GetDoc, withURLParam(reqAs(bob, "GET", "/api/docs/"+childDoc.ID, nil), "id", childDoc.ID)).Want(http.StatusOK).JSON(&fetchedChild)
	if fetchedChild.Visibility != "workspace" {
		t.Fatalf("child doc was not published with folder: %+v", fetchedChild)
	}

	// Bob adds a doc inside the now-shared folder; Alice (regular member) must not be able to kidnap Bob's doc by reclaiming the folder.
	testutil.Call(t, testHandler.CreateDoc, reqAs(bob, "POST", "/api/docs", map[string]any{
		"title":     "Bob Team Doc",
		"folder_id": privFolder.ID,
	})).Want(http.StatusCreated)
	testutil.Call(t, testHandler.MoveDocFolder, withURLParam(reqAs(alice, "POST", "/api/doc-folders/"+privFolder.ID+"/move", map[string]any{
		"parent_id":  nil,
		"visibility": "private",
	}), "id", privFolder.ID)).Want(http.StatusForbidden)

	// Workspace admin CAN reclaim the folder subtree.
	testutil.Call(t, testHandler.MoveDocFolder, withURLParam(reqAs(admin, "POST", "/api/doc-folders/"+privFolder.ID+"/move", map[string]any{
		"parent_id":  nil,
		"visibility": "private",
	}), "id", privFolder.ID)).Want(http.StatusOK)
	testutil.Call(t, testHandler.GetDoc, withURLParam(reqAs(bob, "GET", "/api/docs/"+childDoc.ID, nil), "id", childDoc.ID)).Want(http.StatusNotFound)
}

func TestPrivateDocAgentPreferTriggerAndDefaultScope(t *testing.T) {
	ws := dbfx.Workspace(t, "doc agent scope", "doc-agent-"+uuid.NewString())
	alice := dbfx.User(t, "Alice", "alice-ag-"+uuid.NewString()+"@example.test")
	bob := dbfx.User(t, "Bob", "bob-ag-"+uuid.NewString()+"@example.test")
	runtimeOwner := dbfx.User(t, "SharedRT", "rt-ag-"+uuid.NewString()+"@example.test")
	dbfx.Member(t, ws, alice, "member")
	dbfx.Member(t, ws, bob, "member")
	dbfx.Member(t, ws, runtimeOwner, "member")

	rt := dbfx.Runtime(t, "shared-rt", testutil.Cols{"workspace_id": ws, "owner_id": runtimeOwner, "status": "online"})
	aliceAgent := dbfx.Agent(t, "Alice Agent", rt, testutil.Cols{"workspace_id": ws, "owner_id": alice})
	bobAgent := dbfx.Agent(t, "Bob Agent", rt, testutil.Cols{"workspace_id": ws, "owner_id": bob})

	reqAs := func(user, method, path string, body any) *http.Request {
		r := newRequestAs(user, method, path, body)
		r.Header.Set("X-Workspace-ID", ws)
		return r
	}

	var privDoc DocResponse
	testutil.Call(t, testHandler.CreateDoc, reqAs(alice, "POST", "/api/docs", map[string]any{
		"title":      "Alice Private Memo",
		"content":    "SharedKeyword inside private",
		"visibility": "private",
	})).Want(http.StatusCreated).JSON(&privDoc)
	var wsDoc DocResponse
	testutil.Call(t, testHandler.CreateDoc, reqAs(alice, "POST", "/api/docs", map[string]any{
		"title":   "Workspace Guide",
		"content": "SharedKeyword inside workspace",
	})).Want(http.StatusCreated).JSON(&wsDoc)

	// Task triggered by Alice on Alice's agent running on someone else's shared runtime.
	aliceTaskID := dbfx.Insert(t, "agent_task_queue", testutil.Cols{
		"agent_id":            aliceAgent,
		"runtime_id":          rt,
		"status":              "running",
		"priority":            1,
		"originator_user_id":  alice,
		"accountable_user_id": alice,
		"originator_source":   "human",
	})
	bobTaskID := dbfx.Insert(t, "agent_task_queue", testutil.Cols{
		"agent_id":            bobAgent,
		"runtime_id":          rt,
		"status":              "running",
		"priority":            1,
		"originator_user_id":  bob,
		"accountable_user_id": bob,
		"originator_source":   "human",
	})

	agentReq := func(taskID, agentID, method, path string, body any) *http.Request {
		r := newRequestAs(runtimeOwner, method, path, body)
		r.Header.Set("X-Workspace-ID", ws)
		r.Header.Set("X-Actor-Source", "task_token")
		r.Header.Set("X-Agent-ID", agentID)
		r.Header.Set("X-Task-ID", taskID)
		return r
	}

	withPreferTrigger := func(h http.HandlerFunc) http.HandlerFunc {
		mw := testHandler.PreferTrigger(h)
		return func(w http.ResponseWriter, r *http.Request) {
			// Seed middleware.TaskRun as Auth does in production.
			run, ok := testHandler.taskRun(r)
			if ok {
				r = r.WithContext(middleware.WithTaskRun(r.Context(), run))
			}
			mw.ServeHTTP(w, r)
		}
	}

	// Default ListDocTree for Alice's agent returns workspace docs ONLY (anti-leakage!).
	var defaultTree struct {
		Docs []DocSummaryResponse `json:"docs"`
	}
	testutil.Call(t, withPreferTrigger(testHandler.ListDocTree), agentReq(aliceTaskID, aliceAgent, "GET", "/api/docs", nil)).Want(http.StatusOK).JSON(&defaultTree)
	if len(defaultTree.Docs) != 1 || defaultTree.Docs[0].ID != wsDoc.ID {
		t.Fatalf("agent default doc list leaked private doc: %+v", defaultTree.Docs)
	}

	// Explicit ?scope=private for Alice's agent returns Alice's private doc (even on shared runtime!).
	var privTree struct {
		Docs []DocSummaryResponse `json:"docs"`
	}
	testutil.Call(t, withPreferTrigger(testHandler.ListDocTree), agentReq(aliceTaskID, aliceAgent, "GET", "/api/docs?scope=private", nil)).Want(http.StatusOK).JSON(&privTree)
	if len(privTree.Docs) != 1 || privTree.Docs[0].ID != privDoc.ID {
		t.Fatalf("alice agent ?scope=private = %+v, want [%s]", privTree.Docs, privDoc.ID)
	}

	// Default SearchDocs for Alice's agent searches workspace only; ?scope=private finds Alice's private doc.
	var searchDefault, searchPrivate struct {
		Docs []SearchDocResponse `json:"docs"`
	}
	testutil.Call(t, withPreferTrigger(testHandler.SearchDocs), agentReq(aliceTaskID, aliceAgent, "GET", "/api/docs/search?q=SharedKeyword", nil)).Want(http.StatusOK).JSON(&searchDefault)
	if len(searchDefault.Docs) != 1 || searchDefault.Docs[0].ID != wsDoc.ID {
		t.Fatalf("agent default search = %+v", searchDefault.Docs)
	}
	testutil.Call(t, withPreferTrigger(testHandler.SearchDocs), agentReq(aliceTaskID, aliceAgent, "GET", "/api/docs/search?q=SharedKeyword&scope=private", nil)).Want(http.StatusOK).JSON(&searchPrivate)
	if len(searchPrivate.Docs) != 1 || searchPrivate.Docs[0].ID != privDoc.ID {
		t.Fatalf("agent private search = %+v", searchPrivate.Docs)
	}

	// Alice's agent can read & create private docs for Alice, but CANNOT flip visibility to workspace!
	testutil.Call(t, withPreferTrigger(testHandler.GetDoc), withURLParam(agentReq(aliceTaskID, aliceAgent, "GET", "/api/docs/"+privDoc.ID, nil), "id", privDoc.ID)).Want(http.StatusOK)
	var agentCreated DocResponse
	testutil.Call(t, withPreferTrigger(testHandler.CreateDoc), agentReq(aliceTaskID, aliceAgent, "POST", "/api/docs", map[string]any{
		"title":      "Agent Private Draft",
		"visibility": "private",
	})).Want(http.StatusCreated).JSON(&agentCreated)
	if agentCreated.Visibility != "private" || agentCreated.OwnerID == nil || *agentCreated.OwnerID != alice || agentCreated.CreatedByType != "agent" {
		t.Fatalf("agent created private doc = %+v", agentCreated)
	}
	testutil.Call(t, withPreferTrigger(testHandler.MoveDoc), withURLParam(agentReq(aliceTaskID, aliceAgent, "POST", "/api/docs/"+privDoc.ID+"/move", map[string]any{
		"folder_id":  nil,
		"visibility": "workspace",
	}), "id", privDoc.ID)).Want(http.StatusForbidden)

	// Bob's agent gets 404 on Alice's private doc and empty ?scope=private.
	testutil.Call(t, withPreferTrigger(testHandler.GetDoc), withURLParam(agentReq(bobTaskID, bobAgent, "GET", "/api/docs/"+privDoc.ID, nil), "id", privDoc.ID)).Want(http.StatusNotFound)
	var bobPrivTree struct {
		Docs []DocSummaryResponse `json:"docs"`
	}
	testutil.Call(t, withPreferTrigger(testHandler.ListDocTree), agentReq(bobTaskID, bobAgent, "GET", "/api/docs?scope=private", nil)).Want(http.StatusOK).JSON(&bobPrivTree)
	if len(bobPrivTree.Docs) != 0 {
		t.Fatalf("bob agent saw private docs: %+v", bobPrivTree.Docs)
	}
}
