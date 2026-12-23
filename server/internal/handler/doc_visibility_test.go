package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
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

func TestPrivateDocTaskIsolation(t *testing.T) {
	ws := dbfx.Workspace(t, "private doc tasks", "priv-doc-tasks-"+uuid.NewString())
	alice := dbfx.User(t, "Alice", "alice-doctask-"+uuid.NewString()+"@example.test")
	bob := dbfx.User(t, "Bob", "bob-doctask-"+uuid.NewString()+"@example.test")
	dbfx.Member(t, ws, alice, "member")
	dbfx.Member(t, ws, bob, "member")

	rt := dbfx.Runtime(t, "rt-priv-doc", testutil.Cols{"workspace_id": ws, "owner_id": alice, "status": "online"})
	// Unowned workspace-visible agent so Bob genuinely passes agent access checks
	// and is blocked solely by our private-doc task isolation.
	agentID := dbfx.Agent(t, "Shared Unowned Bot", rt, testutil.Cols{
		"workspace_id":    ws,
		"visibility":      "workspace",
		"permission_mode": "public_to",
	})
	dbfx.Exec(t, `INSERT INTO agent_invocation_target (agent_id, target_type, target_id, created_by) VALUES ($1, 'workspace', $2, NULL)`, agentID, ws)

	reqAs := func(user, method, path string, body any) *http.Request {
		r := newRequestAs(user, method, path, body)
		r.Header.Set("X-Workspace-ID", ws)
		r = r.WithContext(middleware.SetMemberContext(r.Context(), ws, db.Member{Role: "member"}))
		return r
	}

	var privDoc DocResponse
	testutil.Call(t, testHandler.CreateDoc, reqAs(alice, "POST", "/api/docs", map[string]any{
		"title":      "Alice Private Strategy",
		"content":    "Top secret private doc body",
		"visibility": "private",
	})).Want(http.StatusCreated).JSON(&privDoc)

	commentID := dbfx.Insert(t, "doc_comment", testutil.Cols{
		"doc_id":       privDoc.ID,
		"workspace_id": ws,
		"author_type":  "member",
		"author_id":    alice,
		"content":      "Please summarize this private draft",
	})
	ctxJSON, _ := json.Marshal(map[string]string{
		"type":         "doc_comment",
		"workspace_id": ws,
	})
	taskID := dbfx.Insert(t, "agent_task_queue", testutil.Cols{
		"agent_id":            agentID,
		"runtime_id":          rt,
		"doc_id":              privDoc.ID,
		"doc_thread_id":       commentID,
		"doc_comment_id":      commentID,
		"status":              "running",
		"priority":            1,
		"originator_user_id":  alice,
		"accountable_user_id": alice,
		"originator_source":   "human",
		"context":             string(ctxJSON),
		"result":              `{"output":"Secret summary of Alice's private strategy"}`,
	})
	dbfx.Insert(t, "task_message", testutil.Cols{
		"task_id": taskID,
		"seq":     1,
		"type":    "text",
		"content": "Private transcript line",
	})

	// 1. ResolveTaskScopeChecked marks private doc tasks as DocPrivate owned by Alice.
	taskRow, err := testHandler.Queries.GetAgentTask(context.Background(), parseUUID(taskID))
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	scope, err := testHandler.TaskService.ResolveTaskScopeChecked(context.Background(), taskRow)
	if err != nil {
		t.Fatalf("ResolveTaskScopeChecked: %v", err)
	}
	if !scope.DocPrivate || scope.DocOwnerID != alice {
		t.Fatalf("scope = %+v, want DocPrivate=true DocOwnerID=%s", scope, alice)
	}

	// 2. Transcript read: Alice gets 200, Bob gets 404.
	testutil.Call(t, testHandler.ListTaskMessagesByUser, withURLParam(reqAs(alice, "GET", "/api/tasks/"+taskID+"/messages", nil), "taskId", taskID)).Want(http.StatusOK)
	testutil.Call(t, testHandler.ListTaskMessagesByUser, withURLParam(reqAs(bob, "GET", "/api/tasks/"+taskID+"/messages", nil), "taskId", taskID)).Want(http.StatusNotFound)

	// 3. ListAgentTasks & ListWorkspaceAgentTaskSnapshot: Alice sees doc_id + result; Bob sees restricted task without doc_id/result.
	var aliceTasks, bobTasks []AgentTaskResponse
	testutil.Call(t, testHandler.ListAgentTasks, withURLParam(reqAs(alice, "GET", "/api/agents/"+agentID+"/tasks", nil), "id", agentID)).Want(http.StatusOK).JSON(&aliceTasks)
	testutil.Call(t, testHandler.ListAgentTasks, withURLParam(reqAs(bob, "GET", "/api/agents/"+agentID+"/tasks", nil), "id", agentID)).Want(http.StatusOK).JSON(&bobTasks)
	if len(aliceTasks) != 1 || aliceTasks[0].Restricted || aliceTasks[0].DocID != privDoc.ID || aliceTasks[0].Result == nil {
		t.Fatalf("alice ListAgentTasks = %+v", aliceTasks)
	}
	if len(bobTasks) != 1 || !bobTasks[0].Restricted || bobTasks[0].DocID != "" || bobTasks[0].Result != nil || bobTasks[0].Error != nil {
		t.Fatalf("bob ListAgentTasks leaked private doc task: %+v", bobTasks)
	}
	var bobFields []AgentTaskResponse
	testutil.Call(t, testHandler.ListAgentTasks, withURLParam(reqAs(bob, "GET", "/api/agents/"+agentID+"/tasks?fields=id,doc_id,result,restricted", nil), "id", agentID)).Want(http.StatusOK).JSON(&bobFields)
	if len(bobFields) != 1 || bobFields[0].ID != taskID || !bobFields[0].Restricted || bobFields[0].DocID != "" || bobFields[0].Result != nil {
		t.Fatalf("bob ListAgentTasks with fields leaked private doc task: %+v", bobFields)
	}

	var bobSnap []AgentTaskResponse
	testutil.Call(t, testHandler.ListWorkspaceAgentTaskSnapshot, reqAs(bob, "GET", "/api/agents/task-snapshot", nil)).Want(http.StatusOK).JSON(&bobSnap)
	for _, st := range bobSnap {
		if st.ID == taskID && (!st.Restricted || st.DocID != "" || st.Result != nil) {
			t.Fatalf("bob snapshot leaked private doc task: %+v", st)
		}
	}

	// 4. CancelTaskByUser: Bob gets 404 and cannot cancel Alice's private doc task.
	testutil.Call(t, testHandler.CancelTaskByUser, withURLParam(reqAs(bob, "POST", "/api/tasks/"+taskID+"/cancel", nil), "taskId", taskID)).Want(http.StatusNotFound)

	// 5. After Alice deletes her private doc, Bob STILL gets 404 on transcript and restricted in ListAgentTasks.
	testutil.Call(t, testHandler.DeleteDoc, withURLParam(reqAs(alice, "DELETE", "/api/docs/"+privDoc.ID, nil), "id", privDoc.ID)).Want(http.StatusNoContent)
	testutil.Call(t, testHandler.ListTaskMessagesByUser, withURLParam(reqAs(bob, "GET", "/api/tasks/"+taskID+"/messages", nil), "taskId", taskID)).Want(http.StatusNotFound)
	testutil.Call(t, testHandler.ListTaskMessagesByUser, withURLParam(reqAs(alice, "GET", "/api/tasks/"+taskID+"/messages", nil), "taskId", taskID)).Want(http.StatusOK)

	var bobTasksAfterDelete []AgentTaskResponse
	testutil.Call(t, testHandler.ListAgentTasks, withURLParam(reqAs(bob, "GET", "/api/agents/"+agentID+"/tasks", nil), "id", agentID)).Want(http.StatusOK).JSON(&bobTasksAfterDelete)
	if len(bobTasksAfterDelete) != 1 || !bobTasksAfterDelete[0].Restricted || bobTasksAfterDelete[0].Result != nil {
		t.Fatalf("bob ListAgentTasks after delete leaked task: %+v", bobTasksAfterDelete)
	}
}

func TestReclaimCancelsAndBlocksForeignOwnedAgentRun(t *testing.T) {
	ws := dbfx.Workspace(t, "reclaim foreign agent", "reclaim-agent-"+uuid.NewString())
	alice := dbfx.User(t, "Alice", "alice-reclaim-"+uuid.NewString()+"@example.test")
	bob := dbfx.User(t, "Bob", "bob-reclaim-"+uuid.NewString()+"@example.test")
	dbfx.Member(t, ws, alice, "member")
	dbfx.Member(t, ws, bob, "member")

	aliceRT := dbfx.Runtime(t, "alice-rt", testutil.Cols{"workspace_id": ws, "owner_id": alice, "status": "online"})
	bobRT := dbfx.Runtime(t, "bob-rt", testutil.Cols{"workspace_id": ws, "owner_id": bob, "status": "online"})
	aliceAgent := dbfx.Agent(t, "Alice Bot", aliceRT, testutil.Cols{"workspace_id": ws, "owner_id": alice})
	bobAgent := dbfx.Agent(t, "Bob Shared Bot", bobRT, testutil.Cols{"workspace_id": ws, "owner_id": bob})

	reqAs := func(user, method, path string, body any) *http.Request {
		r := newRequestAs(user, method, path, body)
		r.Header.Set("X-Workspace-ID", ws)
		r = r.WithContext(middleware.SetMemberContext(r.Context(), ws, db.Member{Role: "member"}))
		return r
	}

	var doc DocResponse
	testutil.Call(t, testHandler.CreateDoc, reqAs(alice, "POST", "/api/docs", map[string]any{
		"title":   "Shared Draft",
		"content": "Initial team draft",
	})).Want(http.StatusCreated).JSON(&doc)

	commentID := dbfx.Insert(t, "doc_comment", testutil.Cols{
		"doc_id":       doc.ID,
		"workspace_id": ws,
		"author_type":  "member",
		"author_id":    alice,
		"content":      "Help edit this doc",
	})
	ctxJSON, _ := json.Marshal(map[string]string{
		"type":         "doc_comment",
		"workspace_id": ws,
	})

	// Alice originates two queued tasks on the workspace doc: one on Bob's agent, one on Alice's own agent.
	bobAgentTaskID := dbfx.Insert(t, "agent_task_queue", testutil.Cols{
		"agent_id":            bobAgent,
		"runtime_id":          bobRT,
		"doc_id":              doc.ID,
		"doc_thread_id":       commentID,
		"doc_comment_id":      commentID,
		"status":              "queued",
		"priority":            1,
		"originator_user_id":  alice,
		"accountable_user_id": alice,
		"originator_source":   "human",
		"context":             string(ctxJSON),
	})
	aliceAgentTaskID := dbfx.Insert(t, "agent_task_queue", testutil.Cols{
		"agent_id":            aliceAgent,
		"runtime_id":          aliceRT,
		"doc_id":              doc.ID,
		"doc_thread_id":       commentID,
		"doc_comment_id":      commentID,
		"status":              "queued",
		"priority":            1,
		"originator_user_id":  alice,
		"accountable_user_id": alice,
		"originator_source":   "human",
		"context":             string(ctxJSON),
	})

	// Alice reclaims the doc to private.
	testutil.Call(t, testHandler.MoveDoc, withURLParam(reqAs(alice, "POST", "/api/docs/"+doc.ID+"/move", map[string]any{
		"folder_id":  nil,
		"visibility": "private",
	}), "id", doc.ID)).Want(http.StatusOK)

	// Task on Bob's agent MUST be cancelled; task on Alice's own agent stays queued.
	bobTask, err := testHandler.Queries.GetAgentTask(context.Background(), parseUUID(bobAgentTaskID))
	if err != nil {
		t.Fatalf("get bob task: %v", err)
	}
	if bobTask.Status != "cancelled" {
		t.Fatalf("bob-owned agent task status = %q, want cancelled", bobTask.Status)
	}
	aliceTask, err := testHandler.Queries.GetAgentTask(context.Background(), parseUUID(aliceAgentTaskID))
	if err != nil {
		t.Fatalf("get alice task: %v", err)
	}
	if aliceTask.Status != "queued" {
		t.Fatalf("alice-owned agent task status = %q, want queued", aliceTask.Status)
	}

	// Defense-in-depth: applyDocCommentClaim also blocks a claim if a task targeting Bob's agent reaches claim on Alice's private doc.
	lateTaskID := dbfx.Insert(t, "agent_task_queue", testutil.Cols{
		"agent_id":            bobAgent,
		"runtime_id":          bobRT,
		"doc_id":              doc.ID,
		"doc_thread_id":       commentID,
		"doc_comment_id":      commentID,
		"status":              "dispatched",
		"dispatched_at":       time.Now().UTC(),
		"priority":            1,
		"originator_user_id":  alice,
		"accountable_user_id": alice,
		"originator_source":   "human",
		"context":             string(ctxJSON),
	})
	lateTask, err := testHandler.Queries.GetAgentTask(context.Background(), parseUUID(lateTaskID))
	if err != nil {
		t.Fatalf("get late task: %v", err)
	}
	claimReq := newRequestAs(bob, "POST", "/api/daemon/tasks/claim", nil)
	claimReq.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityDocCommentV1)
	var resp AgentTaskResponse
	failure := testHandler.applyDocCommentClaim(claimReq, &lateTask, &resp, bobRT, ws)
	if failure == nil || failure.outcome != "error_doc_private" {
		t.Fatalf("expected error_doc_private rejecting Bob-owned agent claiming Alice's private doc; got failure=%+v resp=%+v", failure, resp)
	}
	if resp.DocTitle != "" || resp.DocCommentContent != "" {
		t.Fatalf("failed claim must not populate private doc content: %+v", resp)
	}
}

func TestDocCreateDefaultVisibilityByTaskContext(t *testing.T) {
	ws := dbfx.Workspace(t, "doc create default vis", "doc-defvis-"+uuid.NewString())
	alice := dbfx.User(t, "Alice", "alice-defvis-"+uuid.NewString()+"@example.test")
	bob := dbfx.User(t, "Bob", "bob-defvis-"+uuid.NewString()+"@example.test")
	dbfx.Member(t, ws, alice, "member")
	dbfx.Member(t, ws, bob, "member")

	rt := dbfx.Runtime(t, "shared-defvis-rt", testutil.Cols{"workspace_id": ws, "owner_id": bob, "status": "online"})
	aliceAgent := dbfx.Agent(t, "Alice DefVis Agent", rt, testutil.Cols{"workspace_id": ws, "owner_id": alice})
	bobAgent := dbfx.Agent(t, "Bob DefVis Agent", rt, testutil.Cols{"workspace_id": ws, "owner_id": bob})

	reqAs := func(user, method, path string, body any) *http.Request {
		r := newRequestAs(user, method, path, body)
		r.Header.Set("X-Workspace-ID", ws)
		return r
	}
	agentReq := func(taskID, agentID, method, path string, body any) *http.Request {
		r := newRequestAs(bob, method, path, body)
		r.Header.Set("X-Workspace-ID", ws)
		r.Header.Set("X-Actor-Source", "task_token")
		r.Header.Set("X-Agent-ID", agentID)
		r.Header.Set("X-Task-ID", taskID)
		return r
	}
	withPreferTrigger := func(h http.HandlerFunc) http.HandlerFunc {
		mw := testHandler.PreferTrigger(h)
		return func(w http.ResponseWriter, r *http.Request) {
			if run, ok := testHandler.taskRun(r); ok {
				r = r.WithContext(middleware.WithTaskRun(r.Context(), run))
			}
			mw.ServeHTTP(w, r)
		}
	}

	// Seed a workspace folder, a workspace doc, a private doc, an issue, and a 1-on-1 chat session.
	var wsFolder DocFolderResponse
	testutil.Call(t, testHandler.CreateDocFolder, reqAs(alice, "POST", "/api/doc-folders", map[string]any{
		"title": "Team Specs",
	})).Want(http.StatusCreated).JSON(&wsFolder)

	var wsDoc, privDoc DocResponse
	testutil.Call(t, testHandler.CreateDoc, reqAs(alice, "POST", "/api/docs", map[string]any{
		"title": "Team Doc",
	})).Want(http.StatusCreated).JSON(&wsDoc)
	testutil.Call(t, testHandler.CreateDoc, reqAs(alice, "POST", "/api/docs", map[string]any{
		"title":      "Alice Private Doc",
		"visibility": "private",
	})).Want(http.StatusCreated).JSON(&privDoc)

	issueID := dbfx.Insert(t, "issue", testutil.Cols{
		"workspace_id": ws,
		"number":       1,
		"title":        "Public Issue",
		"status":       "todo",
		"creator_type": "member",
		"creator_id":   alice,
	})
	chatSessionID := dbfx.Insert(t, "chat_session", testutil.Cols{
		"workspace_id": ws,
		"agent_id":     aliceAgent,
		"creator_id":   alice,
		"title":        "1-on-1 Chat",
	})

	chatTaskID := dbfx.Insert(t, "agent_task_queue", testutil.Cols{
		"agent_id":            aliceAgent,
		"runtime_id":          rt,
		"chat_session_id":     chatSessionID,
		"status":              "running",
		"priority":            1,
		"originator_user_id":  alice,
		"accountable_user_id": alice,
		"originator_source":   "human",
	})
	privDocTaskID := dbfx.Insert(t, "agent_task_queue", testutil.Cols{
		"agent_id":            aliceAgent,
		"runtime_id":          rt,
		"doc_id":              privDoc.ID,
		"status":              "running",
		"priority":            1,
		"originator_user_id":  alice,
		"accountable_user_id": alice,
		"originator_source":   "human",
	})
	wsDocTaskID := dbfx.Insert(t, "agent_task_queue", testutil.Cols{
		"agent_id":            aliceAgent,
		"runtime_id":          rt,
		"doc_id":              wsDoc.ID,
		"status":              "running",
		"priority":            1,
		"originator_user_id":  alice,
		"accountable_user_id": alice,
		"originator_source":   "human",
	})
	issueTaskID := dbfx.Insert(t, "agent_task_queue", testutil.Cols{
		"agent_id":            aliceAgent,
		"runtime_id":          rt,
		"issue_id":            issueID,
		"status":              "running",
		"priority":            1,
		"originator_user_id":  alice,
		"accountable_user_id": alice,
		"originator_source":   "human",
	})
	foreignChatTaskID := dbfx.Insert(t, "agent_task_queue", testutil.Cols{
		"agent_id":            bobAgent,
		"runtime_id":          rt,
		"chat_session_id":     chatSessionID,
		"status":              "running",
		"priority":            1,
		"originator_user_id":  alice,
		"accountable_user_id": alice,
		"originator_source":   "human",
	})

	// 1. 1-on-1 Chat: omitted folder & visibility defaults to private for Alice (both doc and folder).
	var chatDoc DocResponse
	testutil.Call(t, withPreferTrigger(testHandler.CreateDoc), agentReq(chatTaskID, aliceAgent, "POST", "/api/docs", map[string]any{
		"title": "Chat Note",
	})).Want(http.StatusCreated).JSON(&chatDoc)
	if chatDoc.Visibility != "private" || chatDoc.OwnerID == nil || *chatDoc.OwnerID != alice {
		t.Fatalf("chat default doc = %+v, want private owned by alice", chatDoc)
	}
	var chatFolder DocFolderResponse
	testutil.Call(t, withPreferTrigger(testHandler.CreateDocFolder), agentReq(chatTaskID, aliceAgent, "POST", "/api/doc-folders", map[string]any{
		"title": "Chat Folder",
	})).Want(http.StatusCreated).JSON(&chatFolder)
	if chatFolder.Visibility != "private" || chatFolder.OwnerID == nil || *chatFolder.OwnerID != alice {
		t.Fatalf("chat default folder = %+v, want private owned by alice", chatFolder)
	}

	// 1b. 1-on-1 Chat: explicit visibility="workspace" or workspace folder_id overrides the private default.
	var chatExplicitWS DocResponse
	testutil.Call(t, withPreferTrigger(testHandler.CreateDoc), agentReq(chatTaskID, aliceAgent, "POST", "/api/docs", map[string]any{
		"title":      "Explicit Team Doc from Chat",
		"visibility": "workspace",
	})).Want(http.StatusCreated).JSON(&chatExplicitWS)
	if chatExplicitWS.Visibility != "workspace" || chatExplicitWS.OwnerID != nil {
		t.Fatalf("chat explicit workspace doc = %+v", chatExplicitWS)
	}
	var chatInWSFolder DocResponse
	testutil.Call(t, withPreferTrigger(testHandler.CreateDoc), agentReq(chatTaskID, aliceAgent, "POST", "/api/docs", map[string]any{
		"title":     "Folder Inherited Doc from Chat",
		"folder_id": wsFolder.ID,
	})).Want(http.StatusCreated).JSON(&chatInWSFolder)
	if chatInWSFolder.Visibility != "workspace" || chatInWSFolder.OwnerID != nil {
		t.Fatalf("chat doc inside workspace folder = %+v", chatInWSFolder)
	}

	// 2. Private doc discussion: defaults to private owned by Alice.
	var fromPrivDoc DocResponse
	testutil.Call(t, withPreferTrigger(testHandler.CreateDoc), agentReq(privDocTaskID, aliceAgent, "POST", "/api/docs", map[string]any{
		"title": "Split Draft",
	})).Want(http.StatusCreated).JSON(&fromPrivDoc)
	if fromPrivDoc.Visibility != "private" || fromPrivDoc.OwnerID == nil || *fromPrivDoc.OwnerID != alice {
		t.Fatalf("private-doc task default = %+v, want private owned by alice", fromPrivDoc)
	}

	// 3. Public issue & workspace doc discussion: default to workspace, explicit private overrides.
	var fromIssueDefault, fromIssuePrivate, fromWSDoc DocResponse
	testutil.Call(t, withPreferTrigger(testHandler.CreateDoc), agentReq(issueTaskID, aliceAgent, "POST", "/api/docs", map[string]any{
		"title": "Issue Shared Doc",
	})).Want(http.StatusCreated).JSON(&fromIssueDefault)
	if fromIssueDefault.Visibility != "workspace" || fromIssueDefault.OwnerID != nil {
		t.Fatalf("issue default doc = %+v, want workspace", fromIssueDefault)
	}
	testutil.Call(t, withPreferTrigger(testHandler.CreateDoc), agentReq(issueTaskID, aliceAgent, "POST", "/api/docs", map[string]any{
		"title":      "Issue Explicit Private Doc",
		"visibility": "private",
	})).Want(http.StatusCreated).JSON(&fromIssuePrivate)
	if fromIssuePrivate.Visibility != "private" || fromIssuePrivate.OwnerID == nil || *fromIssuePrivate.OwnerID != alice {
		t.Fatalf("issue explicit private doc = %+v, want private owned by alice", fromIssuePrivate)
	}
	testutil.Call(t, withPreferTrigger(testHandler.CreateDoc), agentReq(wsDocTaskID, aliceAgent, "POST", "/api/docs", map[string]any{
		"title": "Workspace Doc Followup",
	})).Want(http.StatusCreated).JSON(&fromWSDoc)
	if fromWSDoc.Visibility != "workspace" || fromWSDoc.OwnerID != nil {
		t.Fatalf("workspace-doc task default = %+v, want workspace", fromWSDoc)
	}

	// 4. Foreign-owned agent in Alice's chat cannot create private docs for Alice (explicit private -> 403, default -> workspace).
	testutil.Call(t, withPreferTrigger(testHandler.CreateDoc), agentReq(foreignChatTaskID, bobAgent, "POST", "/api/docs", map[string]any{
		"title":      "Forbidden Private",
		"visibility": "private",
	})).Want(http.StatusForbidden)
	var foreignDefault DocResponse
	testutil.Call(t, withPreferTrigger(testHandler.CreateDoc), agentReq(foreignChatTaskID, bobAgent, "POST", "/api/docs", map[string]any{
		"title": "Foreign Agent Default",
	})).Want(http.StatusCreated).JSON(&foreignDefault)
	if foreignDefault.Visibility != "workspace" || foreignDefault.OwnerID != nil {
		t.Fatalf("foreign agent chat default = %+v, want workspace", foreignDefault)
	}
}
