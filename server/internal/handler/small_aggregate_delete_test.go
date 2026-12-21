package handler

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/plugincontract"
)

// The 16 relationships whose delete paths clean up in code (MUL-11572), before
// their foreign keys are dropped. The tests below run every path on a database
// of their own with these keys dropped, so no cascade can do the work.
var (
	chatMessageSessionRef = testutil.Reference{Table: "chat_message", Column: "chat_session_id", Parent: "chat_session"}
	attachmentSessionRef  = testutil.Reference{Table: "attachment", Column: "chat_session_id", Parent: "chat_session"}
	taskSessionRef        = testutil.Reference{Table: "agent_task_queue", Column: "chat_session_id", Parent: "chat_session"}
	larkBindingSessionRef = testutil.Reference{Table: "lark_chat_session_binding", Column: "chat_session_id", Parent: "chat_session"}
	larkCardSessionRef    = testutil.Reference{Table: "lark_outbound_card_message", Column: "chat_session_id", Parent: "chat_session"}
	attachmentMessageRef  = testutil.Reference{Table: "attachment", Column: "chat_message_id", Parent: "chat_message"}
	attachmentCommentRef  = testutil.Reference{Table: "attachment", Column: "comment_id", Parent: "comment"}
	reactionCommentRef    = testutil.Reference{Table: "comment_reaction", Column: "comment_id", Parent: "comment"}
	taskTriggerCommentRef = testutil.Reference{Table: "agent_task_queue", Column: "trigger_comment_id", Parent: "comment"}
	commentParentRef      = testutil.Reference{Table: "comment", Column: "parent_id", Parent: "comment"}
	issueProjectRef       = testutil.Reference{Table: "issue", Column: "project_id", Parent: "project"}
	autopilotProjectRef   = testutil.Reference{Table: "autopilot", Column: "project_id", Parent: "project"}
	projectResourceRef    = testutil.Reference{Table: "project_resource", Column: "project_id", Parent: "project"}
	agentSkillRef         = testutil.Reference{Table: "agent_skill", Column: "skill_id", Parent: "skill"}
	skillFileRef          = testutil.Reference{Table: "skill_file", Column: "skill_id", Parent: "skill"}
	// A composite key: (workspace_id, multica_user_id) -> member.
	larkUserMemberRef = testutil.Reference{Table: "lark_user_binding", Column: "multica_user_id", Parent: "member"}

	chatSessionRefs = []testutil.Reference{chatMessageSessionRef, attachmentSessionRef, taskSessionRef, larkBindingSessionRef, larkCardSessionRef}
	commentRefs     = []testutil.Reference{attachmentCommentRef, reactionCommentRef, taskTriggerCommentRef, commentParentRef}
	projectRefs     = []testutil.Reference{issueProjectRef, autopilotProjectRef, projectResourceRef}
	skillRefs       = []testutil.Reference{agentSkillRef, skillFileRef}
)

func smallAggregateRefs() []testutil.Reference {
	refs := slices.Concat(chatSessionRefs, commentRefs, projectRefs, skillRefs)
	return append(refs, attachmentMessageRef, larkUserMemberRef)
}

// fkFreeEnv is a handler on a migrated database of the test's own, with the
// small-aggregate foreign keys dropped (unless kept on purpose) and one
// workspace in it.
type fkFreeEnv struct {
	h         *Handler
	pool      *pgxpool.Pool
	fx        *testutil.Fixture
	userID    string
	wsID      string
	runtimeID string
	agentID   string
	larkAppID string
	member    db.Member
}

func newFKFreeEnv(t *testing.T) *fkFreeEnv {
	t.Helper()
	return newSmallAggregateEnv(t, true)
}

func newSmallAggregateEnv(t *testing.T, dropForeignKeys bool) *fkFreeEnv {
	t.Helper()
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	pool := testutil.IsolatedDB(t, testPool.Config().ConnString())
	seed := testutil.New(pool, "", "")
	e := &fkFreeEnv{pool: pool}
	e.userID = seed.User(t, "FK Free Owner", "fk-free-owner@multica.ai")
	e.wsID = seed.Workspace(t, "FK Free", "fk-free", testutil.Cols{"issue_prefix": "FKF"})
	e.fx = testutil.New(pool, e.wsID, e.userID)
	e.fx.Member(t, e.wsID, e.userID, "owner")
	e.runtimeID = e.fx.Runtime(t, "FK Free Runtime")
	e.agentID = e.fx.Agent(t, "FK Free Agent", e.runtimeID, testutil.Cols{"visibility": "workspace", "permission_mode": "public_to"})
	e.larkAppID = e.fx.Insert(t, "lark_installation", testutil.Cols{
		"workspace_id":         e.wsID,
		"agent_id":             e.agentID,
		"app_id":               "cli_" + uuid.NewString(),
		"app_secret_encrypted": []byte("secret"),
		"bot_open_id":          "ou_bot",
		"installer_user_id":    e.userID,
	})

	if dropForeignKeys {
		e.fx.DropForeignKeys(t, smallAggregateRefs()...)
	}
	for _, ref := range smallAggregateRefs() {
		if fk := e.fx.ForeignKey(t, ref); (fk != "") == dropForeignKeys {
			t.Fatalf("%s: foreign key %q, want dropped=%v", ref, fk, dropForeignKeys)
		}
	}

	e.h = New(db.New(pool), pool, testHandler.Hub, events.New(), service.NewEmailService(), nil, nil, analytics.NoopClient{}, Config{})
	member, err := e.h.Queries.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{
		UserID: parseUUID(e.userID), WorkspaceID: parseUUID(e.wsID),
	})
	if err != nil {
		t.Fatal(err)
	}
	e.member = member
	return e
}

func (e *fkFreeEnv) request(method, path string, params ...string) *http.Request {
	return e.requestWithBody(method, path, nil, params...)
}

func (e *fkFreeEnv) requestWithBody(method, path string, body io.Reader, params ...string) *http.Request {
	req := httptest.NewRequest(method, path, body)
	req.Header.Set("X-User-ID", e.userID)
	req.Header.Set("X-Workspace-ID", e.wsID)
	req = withURLParams(req, params...)
	return req.WithContext(middleware.SetMemberContext(req.Context(), e.wsID, e.member))
}

func (e *fkFreeEnv) attachment(t *testing.T, cols testutil.Cols) (id, url string) {
	t.Helper()
	url = "https://files.example.test/" + uuid.NewString() + ".txt"
	row := testutil.Cols{
		"workspace_id":  e.wsID,
		"uploader_type": "member",
		"uploader_id":   e.userID,
		"filename":      "note.txt",
		"url":           url,
		"content_type":  "text/plain",
		"size_bytes":    1,
	}
	for k, v := range cols {
		row[k] = v
	}
	return e.fx.Insert(t, "attachment", row), url
}

// task writes a finished task, so no delete path cancels it and the test sees
// what the cleanup does to a row that stays as history.
func (e *fkFreeEnv) task(t *testing.T, cols testutil.Cols) string {
	t.Helper()
	row := testutil.Cols{"runtime_id": e.runtimeID, "status": "completed", "completed_at": testutil.Raw("now()")}
	for k, v := range cols {
		row[k] = v
	}
	return e.fx.Task(t, e.agentID, row)
}

func (e *fkFreeEnv) requireNoReferences(t *testing.T, refs []testutil.Reference, ids ...string) {
	t.Helper()
	for _, ref := range refs {
		if n := e.fx.References(t, ref, ids...); n != 0 {
			t.Errorf("%d rows of %s still point at a deleted row", n, ref)
		}
	}
}

func (e *fkFreeEnv) requireReferences(t *testing.T, ref testutil.Reference, want int, ids ...string) {
	t.Helper()
	if n := e.fx.References(t, ref, ids...); n != want {
		t.Errorf("%s: %d rows point at a row that was not deleted, want %d", ref, n, want)
	}
}

func TestSmallAggregateDeletes_CleanUpWithoutForeignKeys(t *testing.T) {
	e := newFKFreeEnv(t)
	ctx := context.Background()

	t.Run("chat session", func(t *testing.T) {
		type chat struct{ session, message, task string }
		seed := func() chat {
			session := e.fx.ChatSession(t, e.agentID)
			task := e.task(t, testutil.Cols{"chat_session_id": session})
			message := e.fx.Insert(t, "chat_message", testutil.Cols{
				"chat_session_id": session, "role": "user", "content": "hello", "task_id": task,
			})
			e.attachment(t, testutil.Cols{"chat_session_id": session})
			e.attachment(t, testutil.Cols{"chat_session_id": session, "chat_message_id": message})
			// An agent's file is bound to its message only.
			e.attachment(t, testutil.Cols{"chat_message_id": message, "task_id": task})
			e.fx.Insert(t, "lark_chat_session_binding", testutil.Cols{
				"chat_session_id": session, "installation_id": e.larkAppID, "lark_chat_id": "oc_" + session, "lark_chat_type": "p2p",
			})
			e.fx.Insert(t, "lark_outbound_card_message", testutil.Cols{
				"chat_session_id": session, "lark_chat_id": "oc_" + session, "lark_card_message_id": "om_" + session,
			})
			return chat{session, message, task}
		}
		victim, kept := seed(), seed()

		w := httptest.NewRecorder()
		e.h.DeleteChatSession(w, e.request(http.MethodDelete, "/api/chat/sessions/"+victim.session, "sessionId", victim.session))
		if w.Code != http.StatusNoContent {
			t.Fatalf("DeleteChatSession: %d %s", w.Code, w.Body.String())
		}

		e.requireNoReferences(t, chatSessionRefs, victim.session)
		e.requireNoReferences(t, []testutil.Reference{attachmentMessageRef}, victim.message)
		if n := e.fx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE id = $1 AND chat_session_id IS NULL`, victim.task); n != 1 {
			t.Error("the deleted chat's task should stay as history with no session")
		}
		for ref, want := range map[testutil.Reference]int{
			chatMessageSessionRef: 1, attachmentSessionRef: 2, taskSessionRef: 1, larkBindingSessionRef: 1, larkCardSessionRef: 1,
		} {
			e.requireReferences(t, ref, want, kept.session)
		}
		e.requireReferences(t, attachmentMessageRef, 2, kept.message)
	})

	t.Run("chat message", func(t *testing.T) {
		session := e.fx.ChatSession(t, e.agentID)
		// The positional head stays; only the follow-up behind it is cleared.
		head := e.task(t, testutil.Cols{"chat_session_id": session, "status": "queued", "completed_at": nil,
			"created_at": testutil.Raw("now() - interval '1 minute'")})
		followUp := e.task(t, testutil.Cols{"chat_session_id": session, "status": "queued", "completed_at": nil})
		message := func(task string) string {
			return e.fx.Insert(t, "chat_message", testutil.Cols{
				"chat_session_id": session, "role": "user", "content": "queued", "task_id": task,
			})
		}
		headInput, removedInput := message(head), message(followUp)
		e.attachment(t, testutil.Cols{"chat_session_id": session, "chat_message_id": headInput})
		_, removedURL := e.attachment(t, testutil.Cols{"chat_session_id": session, "chat_message_id": removedInput})

		urls, err := e.h.TaskService.CancelQueuedChatTasks(ctx, parseUUID(session), parseUUID(e.agentID))
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(urls, []string{removedURL}) {
			t.Errorf("stored objects to delete = %v, want the removed input's file %s", urls, removedURL)
		}
		if n := e.fx.Count(t, `SELECT count(*) FROM chat_message WHERE id = $1`, removedInput); n != 0 {
			t.Fatal("the cleared follow-up's input was not deleted; the test did not exercise the delete")
		}
		e.requireNoReferences(t, []testutil.Reference{attachmentMessageRef}, removedInput)
		e.requireReferences(t, attachmentMessageRef, 1, headInput)
	})

	t.Run("comment", func(t *testing.T) {
		issue := e.fx.Issue(t, "Comment cleanup")
		root := e.fx.Comment(t, issue, "root")
		reply := e.fx.Comment(t, issue, "reply", testutil.Cols{"parent_id": root})
		other := e.fx.Comment(t, issue, "other")
		otherReply := e.fx.Comment(t, issue, "other reply", testutil.Cols{"parent_id": other})
		tasks := map[string]string{}
		for _, comment := range []string{root, reply, other} {
			e.attachment(t, testutil.Cols{"issue_id": issue, "comment_id": comment})
			e.fx.Insert(t, "comment_reaction", testutil.Cols{
				"comment_id": comment, "workspace_id": e.wsID, "actor_type": "member", "actor_id": e.userID, "emoji": "+1",
			})
			tasks[comment] = e.task(t, testutil.Cols{"issue_id": issue, "trigger_comment_id": comment})
		}

		// The root has a reply, so it becomes a tombstone: its files and
		// reactions go, the row stays for the thread.
		out, err := e.h.deleteComment(ctx, parseUUID(root), parseUUID(e.wsID))
		if err != nil {
			t.Fatal(err)
		}
		if out.Tombstone == nil {
			t.Fatal("deleting a comment with a reply should tombstone it")
		}
		e.requireNoReferences(t, []testutil.Reference{attachmentCommentRef, reactionCommentRef}, root)

		// Deleting the reply removes it and prunes the replyless tombstone.
		out, err = e.h.deleteComment(ctx, parseUUID(reply), parseUUID(e.wsID))
		if err != nil {
			t.Fatal(err)
		}
		removed := make([]string, 0, len(out.RemovedIDs))
		for _, id := range out.RemovedIDs {
			removed = append(removed, uuidToString(id))
		}
		if !slices.Equal(removed, []string{reply, root}) {
			t.Fatalf("removed = %v, want the reply and its parent's tombstone", removed)
		}
		e.requireNoReferences(t, commentRefs, root, reply)
		if n := e.fx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE id = ANY($1::uuid[]) AND trigger_comment_id IS NULL`,
			[]string{tasks[root], tasks[reply]}); n != 2 {
			t.Errorf("tasks triggered by the removed comments should stay as history with no trigger, found %d", n)
		}
		for _, ref := range []testutil.Reference{attachmentCommentRef, reactionCommentRef, taskTriggerCommentRef} {
			e.requireReferences(t, ref, 1, other)
		}
		e.requireReferences(t, commentParentRef, 1, other)
		if n := e.fx.Count(t, `SELECT count(*) FROM comment WHERE id = $1`, otherReply); n != 1 {
			t.Error("another thread's reply was deleted")
		}
	})

	t.Run("project", func(t *testing.T) {
		type project struct{ id, issue, autopilot string }
		seed := func(title string) project {
			id := e.fx.Project(t, title)
			issue := e.fx.Issue(t, title+" issue", testutil.Cols{"project_id": id})
			autopilot := e.fx.Insert(t, "autopilot", testutil.Cols{
				"workspace_id": e.wsID, "title": title + " autopilot", "assignee_id": e.agentID,
				"created_by_type": "member", "created_by_id": e.userID, "project_id": id,
			})
			e.fx.Insert(t, "project_resource", testutil.Cols{
				"project_id": id, "workspace_id": e.wsID, "resource_type": "github_repo",
				"resource_ref": testutil.Raw(`'{"url":"https://github.com/example/repo"}'::jsonb`),
			})
			return project{id, issue, autopilot}
		}
		victim, kept := seed("Doomed"), seed("Kept")

		w := httptest.NewRecorder()
		e.h.DeleteProject(w, e.request(http.MethodDelete, "/api/projects/"+victim.id, "id", victim.id))
		if w.Code != http.StatusNoContent {
			t.Fatalf("DeleteProject: %d %s", w.Code, w.Body.String())
		}

		e.requireNoReferences(t, projectRefs, victim.id)
		if n := e.fx.Count(t, `SELECT count(*) FROM issue WHERE id = $1`, victim.issue); n != 1 {
			t.Error("the deleted project's issue should stay, with no project")
		}
		if n := e.fx.Count(t, `SELECT count(*) FROM autopilot WHERE id = $1`, victim.autopilot); n != 1 {
			t.Error("the deleted project's autopilot should stay, with no project")
		}
		for _, ref := range projectRefs {
			e.requireReferences(t, ref, 1, kept.id)
		}
	})

	t.Run("skill", func(t *testing.T) {
		skill := func(name string, cols testutil.Cols) string {
			row := testutil.Cols{"workspace_id": e.wsID, "name": name}
			for k, v := range cols {
				row[k] = v
			}
			id := e.fx.Insert(t, "skill", row)
			e.fx.Insert(t, "skill_file", testutil.Cols{"skill_id": id, "path": "notes.md", "content": "notes"})
			e.fx.InsertNoID(t, "agent_skill", testutil.Cols{"agent_id": e.agentID, "skill_id": id},
				"agent_id = $1 AND skill_id = $2", e.agentID, id)
			return id
		}
		installation := func(key string) db.PluginInstallation {
			id := e.fx.Insert(t, "plugin_installation", testutil.Cols{
				"workspace_id": e.wsID, "plugin_key": key, "version": "1.0.0",
				"manifest": testutil.Raw("'{}'::jsonb"), "package_version_id": uuid.NewString(),
			})
			return db.PluginInstallation{ID: parseUUID(id), WorkspaceID: parseUUID(e.wsID)}
		}
		deleted := skill("deleted-by-hand", nil)
		rolledBack := skill("rolled-back-import", nil)
		pruneFrom, uninstall := installation("com.example.prune"), installation("com.example.uninstall")
		pruned := skill("pruned-by-upgrade", testutil.Cols{"plugin_installation_id": uuidToString(pruneFrom.ID)})
		uninstalled := skill("removed-by-uninstall", testutil.Cols{"plugin_installation_id": uuidToString(uninstall.ID)})
		kept := skill("kept", nil)

		w := httptest.NewRecorder()
		e.h.DeleteSkill(w, e.request(http.MethodDelete, "/api/skills/"+deleted, "id", deleted))
		if w.Code != http.StatusNoContent {
			t.Fatalf("DeleteSkill: %d %s", w.Code, w.Body.String())
		}
		if err := e.h.rollbackImportedSkill(ctx, parseUUID(rolledBack), parseUUID(e.wsID)); err != nil {
			t.Fatalf("roll back imported skill: %v", err)
		}
		plugins := service.NewPluginService(e.h.Queries, e.pool)
		// An upgrade whose manifest no longer declares the skill prunes it.
		if err := plugins.InstallSkillResources(ctx, e.h.Queries, pruneFrom, plugincontract.Manifest{}, parseUUID(e.userID)); err != nil {
			t.Fatalf("prune plugin skills: %v", err)
		}
		if err := plugins.Uninstall(ctx, uninstall); err != nil {
			t.Fatalf("uninstall plugin: %v", err)
		}

		gone := []string{deleted, rolledBack, pruned, uninstalled}
		if n := e.fx.Count(t, `SELECT count(*) FROM skill WHERE id = ANY($1::uuid[])`, gone); n != 0 {
			t.Fatalf("%d of the skills were not deleted; the test did not exercise every path", n)
		}
		e.requireNoReferences(t, skillRefs, gone...)
		for _, ref := range skillRefs {
			e.requireReferences(t, ref, 1, kept)
		}
	})

	t.Run("member", func(t *testing.T) {
		leaver := e.fx.User(t, "FK Free Leaver", "fk-free-leaver@multica.ai")
		memberID := e.fx.Member(t, e.wsID, leaver, "member")
		binding := func(userID, openID string) {
			e.fx.Insert(t, "lark_user_binding", testutil.Cols{
				"workspace_id": e.wsID, "multica_user_id": userID, "installation_id": e.larkAppID, "lark_open_id": openID,
			})
		}
		binding(leaver, "ou_leaver")
		binding(e.userID, "ou_owner")

		if _, err := e.h.revokeAndRemoveMember(ctx, parseUUID(e.wsID), parseUUID(leaver), parseUUID(memberID), parseUUID(e.userID)); err != nil {
			t.Fatal(err)
		}
		if n := e.fx.Count(t, `SELECT count(*) FROM member WHERE id = $1`, memberID); n != 0 {
			t.Fatal("the member was not removed")
		}
		count := func(userID string) int {
			return e.fx.Count(t, `SELECT count(*) FROM lark_user_binding WHERE workspace_id = $1 AND multica_user_id = $2`, e.wsID, userID)
		}
		if n := count(leaver); n != 0 {
			t.Errorf("%d Lark bindings still name the removed member", n)
		}
		if n := count(e.userID); n != 1 {
			t.Errorf("the remaining member's Lark binding: %d rows, want 1", n)
		}
	})
}

// Every delete path that removes files reads their URLs before their rows go,
// both while the foreign keys still cascade (until MUL-11576 drops them) and
// once they no longer do. A URL missed here is a stored object nobody deletes.
func TestSmallAggregateDeletes_ReturnEveryFileURL(t *testing.T) {
	for _, keys := range []struct {
		name string
		drop bool
	}{{"with foreign keys", false}, {"without foreign keys", true}} {
		t.Run(keys.name, func(t *testing.T) {
			e := newSmallAggregateEnv(t, keys.drop)
			ctx := context.Background()

			t.Run("chat session", func(t *testing.T) {
				session := e.fx.ChatSession(t, e.agentID)
				task := e.task(t, testutil.Cols{"chat_session_id": session})
				message := func(role string) string {
					return e.fx.Insert(t, "chat_message", testutil.Cols{
						"chat_session_id": session, "role": role, "content": role, "task_id": task,
					})
				}
				input, reply := message("user"), message("assistant")
				_, draft := e.attachment(t, testutil.Cols{"chat_session_id": session})
				_, sent := e.attachment(t, testutil.Cols{"chat_session_id": session, "chat_message_id": input})
				_, replied := e.attachment(t, testutil.Cols{"chat_message_id": reply, "task_id": task})

				var urls []string
				if err := e.inTx(t, ctx, func(q *db.Queries) error {
					s, err := q.GetChatSession(ctx, parseUUID(session))
					if err != nil {
						return err
					}
					out, err := service.DeleteChatSessionRows(ctx, q, s)
					urls = out.AttachmentURLs
					return err
				}); err != nil {
					t.Fatal(err)
				}
				requireSameURLs(t, urls, draft, sent, replied)
			})

			t.Run("chat input", func(t *testing.T) {
				session := e.fx.ChatSession(t, e.agentID)
				head := e.task(t, testutil.Cols{"chat_session_id": session, "status": "queued", "completed_at": nil,
					"created_at": testutil.Raw("now() - interval '1 minute'")})
				followUp := e.task(t, testutil.Cols{"chat_session_id": session, "status": "queued", "completed_at": nil})
				for _, task := range []string{head, followUp} {
					e.fx.Insert(t, "chat_message", testutil.Cols{
						"chat_session_id": session, "role": "user", "content": "queued", "task_id": task,
					})
				}
				removed := e.fx.Insert(t, "chat_message", testutil.Cols{
					"chat_session_id": session, "role": "user", "content": "queued too", "task_id": followUp,
				})
				_, first := e.attachment(t, testutil.Cols{"chat_session_id": session, "chat_message_id": removed})
				_, second := e.attachment(t, testutil.Cols{"chat_session_id": session, "chat_message_id": removed})

				urls, err := e.h.TaskService.CancelQueuedChatTasks(ctx, parseUUID(session), parseUUID(e.agentID))
				if err != nil {
					t.Fatal(err)
				}
				requireSameURLs(t, urls, first, second)
			})

			t.Run("comment", func(t *testing.T) {
				issue := e.fx.Issue(t, "Comment files")
				parent := e.fx.Comment(t, issue, "parent")
				leaf := e.fx.Comment(t, issue, "leaf", testutil.Cols{"parent_id": parent})
				_, parentURL := e.attachment(t, testutil.Cols{"issue_id": issue, "comment_id": parent})
				_, leafURL := e.attachment(t, testutil.Cols{"issue_id": issue, "comment_id": leaf})

				// With a reply, the parent becomes a tombstone.
				out, err := e.h.deleteComment(ctx, parseUUID(parent), parseUUID(e.wsID))
				if err != nil {
					t.Fatal(err)
				}
				requireSameURLs(t, out.AttachmentURLs, parentURL)
				// The leaf is removed, and its parent's tombstone with it.
				out, err = e.h.deleteComment(ctx, parseUUID(leaf), parseUUID(e.wsID))
				if err != nil {
					t.Fatal(err)
				}
				if len(out.RemovedIDs) != 2 {
					t.Fatalf("removed %d comments, want the leaf and its parent's tombstone", len(out.RemovedIDs))
				}
				requireSameURLs(t, out.AttachmentURLs, leafURL)
			})
		})
	}
}

func requireSameURLs(t *testing.T, got []string, want ...string) {
	t.Helper()
	got, want = slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want))
	if !slices.Equal(got, want) {
		t.Errorf("file URLs = %v, want %v", got, want)
	}
}
