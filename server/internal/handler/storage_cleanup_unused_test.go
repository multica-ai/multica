package handler

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// unusedCleanupFixture is a workspace of its own whose uploads are named by
// their own ID, as UploadFile names them.
type unusedCleanupFixture struct {
	*testutil.Fixture
	openIssue string
}

func newUnusedCleanupFixture(t *testing.T) unusedCleanupFixture {
	t.Helper()
	workspaceID := memberLimitWorkspace(t, 0)
	for _, table := range []string{"attachment", "comment", "task_comment_delivery", "storage_cleanup_preview", "storage_cleanup_preview_attachment"} {
		dbfx.Cleanup(t, `DELETE FROM `+table+` WHERE workspace_id = $1`, workspaceID)
	}
	dbfx.Cleanup(t, testutil.DeleteIssuesWhere(`workspace_id = $1`), workspaceID)
	fx := testutil.New(testPool, workspaceID, testUserID)
	return unusedCleanupFixture{Fixture: fx, openIssue: fx.Issue(t, "Open", testutil.Cols{"status": "in_progress"})}
}

// upload inserts a 100-byte upload made 60 days ago that nothing uses.
func (f unusedCleanupFixture) upload(t *testing.T, over ...testutil.Cols) string {
	t.Helper()
	id := uuid.Must(uuid.NewV7()).String()
	cols := testutil.Cols{
		"id": id, "workspace_id": f.WorkspaceID, "uploader_type": "member", "uploader_id": f.UserID,
		"filename": "shot.png", "url": f.storageURL(id), "content_type": "image/png", "size_bytes": 100,
		"created_at": time.Now().Add(-60 * 24 * time.Hour),
	}
	for _, o := range over {
		for k, v := range o {
			cols[k] = v
		}
	}
	return f.Insert(t, "attachment", cols)
}

func (f unusedCleanupFixture) storageURL(id string) string {
	return "https://cdn.example.com/workspaces/" + f.WorkspaceID + "/" + id + ".png"
}

// preview previews one age and returns the preview's ID with the whole answer.
func (f unusedCleanupFixture) preview(t *testing.T) (string, StorageCleanupPreviewResponse) {
	t.Helper()
	var preview StorageCleanupPreviewResponse
	previewStorageCleanup(t, f.WorkspaceID, 30).Want(http.StatusOK).JSON(&preview)
	if preview.PreviewID == "" || len(preview.Options) != 1 {
		t.Fatalf("preview = %+v, want an ID and one option", preview)
	}
	return preview.PreviewID, preview
}

func (f unusedCleanupFixture) clean(t *testing.T, previewID string) StorageCleanupResponse {
	t.Helper()
	var result StorageCleanupResponse
	runStorageCleanup(t, f.WorkspaceID, previewID, 30).Want(http.StatusOK).JSON(&result)
	return result
}

func (f unusedCleanupFixture) wantRemaining(t *testing.T, want ...string) {
	t.Helper()
	want = append([]string{}, want...)
	sort.Strings(want)
	if got := remainingAttachmentIDs(t, f.WorkspaceID); !slices.Equal(got, want) {
		t.Fatalf("remaining = %v, want %v", got, want)
	}
}

func downloadPath(id string) string { return "/api/attachments/" + id + "/download" }

// Files nothing uses go with the files of closed issues, in the same preview
// and the same run: an upload no comment ever took, and one edited out of an
// issue that is still open.
func TestStorageCleanupDeletesUnusedAttachments(t *testing.T) {
	f := newUnusedCleanupFixture(t)
	store := &bulkMockStorage{}
	prior := testHandler.Storage
	testHandler.Storage = store
	t.Cleanup(func() { testHandler.Storage = prior })

	done := f.Issue(t, "Done", testutil.Cols{"status": "done"})
	f.upload(t)
	f.upload(t, testutil.Cols{"issue_id": f.openIssue})
	f.upload(t, testutil.Cols{"uploader_type": "agent", "uploader_id": uuid.NewString()})
	// On a closed issue: that issue's file, whether or not anything uses it,
	// and counted once.
	f.upload(t, testutil.Cols{"issue_id": done})
	recent := f.upload(t, testutil.Cols{"created_at": time.Now().Add(-time.Hour)})

	previewID, preview := previewOne(t, f.WorkspaceID, 30)
	want := StorageCleanupPreviewOption{OlderThanDays: 30, AttachmentCount: 4, IssueCount: 1, UnusedCount: 3, TotalBytes: 400}
	if preview != want {
		t.Fatalf("preview = %+v, want %+v", preview, want)
	}
	if got := f.clean(t, previewID); got != (StorageCleanupResponse{DeletedCount: 4, FreedBytes: 400}) {
		t.Fatalf("cleanup = %+v, want all 4 deleted and nothing left", got)
	}
	f.wantRemaining(t, recent)
	if len(store.deleted) != 1 || len(store.deleted[0]) < 4 {
		t.Fatalf("bulk deletes = %v, want one request covering the 4 files", store.deleted)
	}
}

// Anything that still mentions a file keeps it, however it is written.
func TestStorageCleanupKeepsAttachmentsInUse(t *testing.T) {
	f := newUnusedCleanupFixture(t)
	useMockStorage(t)

	runtimeID := f.Runtime(t, "unused-runtime")
	agentID := f.Agent(t, "unused-agent", runtimeID)
	chat := f.ChatSession(t, agentID)
	link := func(id string) string { return "![shot](" + downloadPath(id) + ")" }

	kept := map[string]string{}
	keep := func(name string, use func(id string)) {
		id := f.upload(t)
		use(id)
		kept[name] = id
	}
	keep("issue description", func(id string) { f.Issue(t, "Other", testutil.Cols{"description": link(id)}) })
	keep("description, old storage address", func(id string) {
		f.Issue(t, "Old", testutil.Cols{"description": "![shot](" + f.storageURL(id) + ")"})
	})
	keep("description, upper case", func(id string) { f.Issue(t, "Upper", testutil.Cols{"description": link(strings.ToUpper(id))}) })
	// The download route takes the ID without hyphens as well.
	keep("description, ID without hyphens", func(id string) {
		f.Issue(t, "Compact", testutil.Cols{"description": link(strings.ReplaceAll(id, "-", ""))})
	})
	keep("issue property", func(id string) {
		f.Issue(t, "Property", testutil.Cols{"properties": testutil.Raw(`'{"spec":"` + downloadPath(id) + `"}'::jsonb`)})
	})
	keep("comment", func(id string) { f.Comment(t, f.openIssue, "See "+downloadPath(id)) })
	keep("unposted task reply", func(id string) {
		run := f.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "issue_id": f.openIssue, "status": "completed"})
		f.Exec(t, `INSERT INTO task_comment_delivery (comment_id, workspace_id, issue_id, task_id, draft, confirmed)
			VALUES (gen_random_uuid(), $1, $2, $3, $4, TRUE)`, f.WorkspaceID, f.openIssue, run, link(id))
	})
	keep("chat message", func(id string) {
		f.Insert(t, "chat_message", testutil.Cols{"chat_session_id": chat, "role": "user", "content": link(id)})
	})
	keep("doc", func(id string) {
		f.Insert(t, "doc", testutil.Cols{"workspace_id": f.WorkspaceID, "title": "Guide", "content": link(id), "created_by_type": "member", "created_by_id": f.UserID, "updated_by_type": "member", "updated_by_id": f.UserID})
	})
	keep("project", func(id string) { f.Project(t, "Launch", testutil.Cols{"description": link(id)}) })
	keep("agent avatar", func(id string) { f.Agent(t, "with-avatar", runtimeID, testutil.Cols{"avatar_url": f.storageURL(id)}) })
	keep("workspace avatar", func(id string) {
		f.Exec(t, `UPDATE workspace SET avatar_url = $2 WHERE id = $1`, f.WorkspaceID, f.storageURL(id))
	})
	// A run reads what it was handed when it is claimed, and until it ends.
	run := func(cols testutil.Cols) {
		cols["runtime_id"] = runtimeID
		f.Task(t, agentID, cols)
	}
	for _, status := range []string{"queued", "deferred", "dispatched", "running", "waiting_local_directory"} {
		keep("handoff note of a "+status+" run", func(id string) { run(testutil.Cols{"status": status, "handoff_note": link(id)}) })
	}
	keep("request of a queued quick create", func(id string) {
		run(testutil.Cols{"status": "queued", "context": testutil.Raw(`'{"type":"quick_create","prompt":"` + link(id) + `"}'::jsonb`)})
	})
	keep("trigger payload of a queued autopilot run", func(id string) {
		autopilot := f.Insert(t, "autopilot", testutil.Cols{"workspace_id": f.WorkspaceID, "title": "Triage", "assignee_id": agentID, "execution_mode": "run_only", "created_by_type": "member", "created_by_id": f.UserID})
		run(testutil.Cols{"status": "queued", "autopilot_run_id": f.Insert(t, "autopilot_run", testutil.Cols{
			"autopilot_id": autopilot, "source": "webhook", "status": "running", "trigger_payload": testutil.Raw(`'{"file":"` + downloadPath(id) + `"}'::jsonb`),
		})})
	})
	// A failed quick create can be submitted again from the inbox.
	for _, kind := range []string{"quick_create_failed", "quick_create_unconfirmed"} {
		keep("request of a "+kind+" notification", func(id string) {
			f.Insert(t, "inbox_item", testutil.Cols{"workspace_id": f.WorkspaceID, "recipient_type": "member", "recipient_id": f.UserID, "type": kind, "title": "Quick create", "details": testutil.Raw(`'{"attachment_ids":["` + id + `"]}'::jsonb`)})
		})
	}
	// Someone who has left still shows their avatar on what they wrote.
	formerMember := f.User(t, "Former", uuid.NewString()+"@example.test")
	keep("former member's avatar", func(id string) {
		f.Exec(t, `UPDATE attachment SET uploader_id = $2 WHERE id = $1`, id, formerMember)
		f.Exec(t, `UPDATE "user" SET avatar_url = $2 WHERE id = $1`, formerMember, f.storageURL(id))
	})
	// Held by an owner rather than a mention.
	kept["chat file"] = f.upload(t, testutil.Cols{"chat_session_id": chat})
	kept["file of an open issue's comment"] = f.upload(t, testutil.Cols{"issue_id": f.openIssue, "comment_id": f.Comment(t, f.openIssue, "Shot")})
	kept["file of a run"] = f.upload(t, testutil.Cols{"task_id": f.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID})})
	// A mention of its address would not identify it.
	kept["address without the ID"] = f.upload(t, testutil.Cols{"url": "https://cdn.example.com/legacy/shot.png"})

	// The one nothing uses shows the cleanup ran. A run that ended no longer
	// needs what it was handed.
	run(testutil.Cols{"status": "completed", "completed_at": time.Now(), "handoff_note": link(f.upload(t))})
	// Another workspace's unused file is not this one's to delete.
	other := newUnusedCleanupFixture(t)
	otherFile := other.upload(t)

	previewID, preview := previewOne(t, f.WorkspaceID, 30)
	if preview.AttachmentCount != 1 || preview.UnusedCount != 1 || preview.IssueCount != 0 {
		t.Errorf("preview = %+v, want only the unused file", preview)
	}
	if got := f.clean(t, previewID); got.DeletedCount != 1 || got.HasMore || got.RemainingCount != 0 {
		t.Errorf("cleanup = %+v, want only the unused file deleted", got)
	}
	left := remainingAttachmentIDs(t, f.WorkspaceID)
	for name, id := range kept {
		if !slices.Contains(left, id) {
			t.Errorf("deleted the file in use by: %s", name)
		}
	}
	if len(left) != len(kept) {
		t.Errorf("remaining = %d files, want the %d in use", len(left), len(kept))
	}
	other.wantRemaining(t, otherFile)
}

// A file put to use between the preview and the run stays, by a mention or by
// an owner, and is not reported as left over. One dropped after the preview
// was never shown, so it stays too.
func TestStorageCleanupRechecksUnusedAttachments(t *testing.T) {
	f := newUnusedCleanupFixture(t)
	useMockStorage(t)

	mentioned, posted, moved := f.upload(t), f.upload(t), f.upload(t)
	dropped := f.upload(t)
	f.upload(t)
	f.Exec(t, `UPDATE issue SET description = $2 WHERE id = $1`, f.openIssue, downloadPath(dropped))

	previewID, preview := previewOne(t, f.WorkspaceID, 30)
	if preview.UnusedCount != 4 {
		t.Fatalf("preview = %+v, want 4 unused files", preview)
	}
	comment := f.Comment(t, f.openIssue, "Finally posted")
	f.Exec(t, `UPDATE issue SET description = $2 WHERE id = $1`, f.openIssue, downloadPath(mentioned))
	f.Exec(t, `UPDATE attachment SET issue_id = $2, comment_id = $3 WHERE id = $1`, posted, f.openIssue, comment)
	f.Exec(t, `UPDATE attachment SET issue_id = $2 WHERE id = $1`, moved, f.openIssue)

	if got := f.clean(t, previewID); got != (StorageCleanupResponse{DeletedCount: 1, FreedBytes: 100}) {
		t.Fatalf("cleanup = %+v, want only the file still unused deleted", got)
	}
	f.wantRemaining(t, mentioned, posted, moved, dropped)
}

// A file is deleted only for the reason the preview gave. One shown as unused
// is not deleted because its issue closed later, when something else uses it by
// then, and one shown for its closed issue is not deleted as unused once that
// issue is reopened. Neither is reported as left over.
func TestStorageCleanupKeepsFilesWhoseReasonNoLongerHolds(t *testing.T) {
	f := newUnusedCleanupFixture(t)
	useMockStorage(t)

	closing := f.Issue(t, "Closing", testutil.Cols{"status": "in_progress"})
	reopening := f.Issue(t, "Reopening", testutil.Cols{"status": "done"})
	nowUsed := f.upload(t, testutil.Cols{"issue_id": closing})
	stillUnused := f.upload(t, testutil.Cols{"issue_id": closing})
	reopened := f.upload(t, testutil.Cols{"issue_id": reopening})

	previewID, preview := previewOne(t, f.WorkspaceID, 30)
	want := StorageCleanupPreviewOption{OlderThanDays: 30, AttachmentCount: 3, IssueCount: 1, UnusedCount: 2, TotalBytes: 300}
	if preview != want {
		t.Fatalf("preview = %+v, want %+v", preview, want)
	}
	f.Exec(t, `UPDATE issue SET status = 'done' WHERE id = $1`, closing)
	f.Exec(t, `UPDATE issue SET status = 'in_progress' WHERE id = $1`, reopening)
	f.Exec(t, `UPDATE issue SET description = $2 WHERE id = $1`, f.openIssue, downloadPath(nowUsed))

	if got := f.clean(t, previewID); got != (StorageCleanupResponse{DeletedCount: 1, FreedBytes: 100}) {
		t.Fatalf("cleanup = %+v, want only the file still unused deleted and nothing left over", got)
	}
	f.wantRemaining(t, nowUsed, reopened)
	if slices.Contains(remainingAttachmentIDs(t, f.WorkspaceID), stillUnused) {
		t.Fatal("the file nothing uses was kept")
	}
}

// While a new version rolls out, a preview may be run by a server that does not
// know why a file was listed, and would delete one shown as unused because its
// issue has closed since. That server takes only a bare UUID, so it must refuse
// a preview that lists unused files. It can still run any other.
func TestStorageCleanupUnusedPreviewIsRefusedByOlderServers(t *testing.T) {
	f := newUnusedCleanupFixture(t)
	useMockStorage(t)
	f.upload(t, testutil.Cols{"issue_id": f.Issue(t, "Done", testutil.Cols{"status": "done"})})

	closedOnly, _ := previewOne(t, f.WorkspaceID, 30)
	if _, err := util.ParseUUID(closedOnly); err != nil {
		t.Errorf("preview %q lists only a closed issue's file, but an older server refuses it", closedOnly)
	}
	f.upload(t)
	withUnused, _ := previewOne(t, f.WorkspaceID, 30)
	if _, err := util.ParseUUID(withUnused); err == nil {
		t.Errorf("preview %q lists an unused file, but an older server runs it", withUnused)
	}
	if got := f.clean(t, withUnused); got != (StorageCleanupResponse{DeletedCount: 2, FreedBytes: 200}) {
		t.Errorf("cleanup = %+v, want both files deleted", got)
	}
}

// failStorageCleanupScan makes the read of the workspace's text fail, as it
// does when it runs out of time, and returns what makes it work again.
func failStorageCleanupScan(t *testing.T) (restore func()) {
	t.Helper()
	prior := testHandler.Queries
	restore = func() { testHandler.Queries = prior }
	t.Cleanup(restore)
	testHandler.Queries = db.New(failQueryDBTX{
		DBTX: testPool, failOn: "-- name: ListReferencedAttachments", err: context.DeadlineExceeded,
	})
	return restore
}

// When the text of the workspace cannot be read, nothing counts as unused:
// the preview leaves those files out and says so, and a run deletes only the
// files of closed issues and says it is not finished.
func TestStorageCleanupKeepsUnusedAttachmentsItCannotCheck(t *testing.T) {
	f := newUnusedCleanupFixture(t)
	useMockStorage(t)
	done := f.Issue(t, "Done", testutil.Cols{"status": "done"})
	unused := f.upload(t)
	f.upload(t, testutil.Cols{"issue_id": done})
	pinned, checked := f.preview(t)
	if checked.UnusedCheckFailed {
		t.Error("a preview that checked says it could not")
	}

	failStorageCleanupScan(t)
	_, preview := f.preview(t)
	if option := preview.Options[0]; option.AttachmentCount != 1 || option.UnusedCount != 0 || !preview.UnusedCheckFailed {
		t.Errorf("preview = %+v, want only the closed issue's file and the failed check", preview)
	}
	if got := f.clean(t, pinned); got.DeletedCount != 1 || !got.HasMore {
		t.Errorf("cleanup = %+v, want the closed issue's file deleted and more to do", got)
	}
	f.wantRemaining(t, unused)
}

// A preview that could not check for unused files, even one with nothing else
// to show, is told apart from one that found none. Its run has no unused file
// to check, so it finishes whether or not the check works again.
func TestStorageCleanupPreviewSaysItCouldNotCheck(t *testing.T) {
	f := newUnusedCleanupFixture(t)
	useMockStorage(t)
	if _, empty := f.preview(t); empty.Options[0].AttachmentCount != 0 || empty.UnusedCheckFailed {
		t.Errorf("preview = %+v, want nothing to delete and no failed check", empty)
	}

	unused := f.upload(t)
	restore := failStorageCleanupScan(t)
	previewID, preview := f.preview(t)
	if preview.Options[0].AttachmentCount != 0 || !preview.UnusedCheckFailed {
		t.Errorf("preview = %+v, want nothing to delete and the failed check", preview)
	}
	if got := f.clean(t, previewID); got != (StorageCleanupResponse{}) {
		t.Errorf("cleanup while the check fails = %+v, want nothing deleted and nothing left over", got)
	}
	restore()
	if got := f.clean(t, previewID); got != (StorageCleanupResponse{}) {
		t.Errorf("cleanup = %+v, want nothing deleted", got)
	}
	f.wantRemaining(t, unused)
	if _, preview := f.preview(t); preview.Options[0].UnusedCount != 1 || preview.UnusedCheckFailed {
		t.Errorf("next preview = %+v, want the unused file", preview)
	}
}

// storageCleanupIgnoredColumns are the columns TestStorageCleanupCoversEveryContentColumn
// would otherwise ask ListReferencedAttachments to read, with why it does not.
var storageCleanupIgnoredColumns = map[string]string{
	"autopilot_rule_version.config_summary":          "generated summary, not content",
	"channel_typing_reaction.installation_snapshot":  "connection settings",
	"chat_session.rolling_summary":                   "summary of chat_message, which is read",
	"client_usage_daily.provider_summary":            "usage figures",
	"comment_delivery_obligation.comment_content":    "copy of comment.content, which is read",
	"doc_revision.content":                           "merge base of a live edit, not shown",
	"github_installation.account_avatar_url":         "GitHub address",
	"github_pending_installation.account_avatar_url": "GitHub address",
	"github_pull_request.author_avatar_url":          "GitHub address",
	"inbox_item.body":                                "copy of what it notifies about",
	"issue_description_revision.content":             "merge base of a live edit, not shown",
	"issue_label.description":                        "plain text",
	"issue_property.description":                     "plain text",
	"issue_source_context.snapshot":                  "keeps its own copies of the files",
	"issue_status.description":                       "plain text",
	"mcp_call_log.error_message":                     "log",
	"mcp_call_log.summary":                           "log",
	"runtime_profile.description":                    "plain text",
	"runtime_rate_limit.snapshot":                    "usage figures",
	"task_message.content":                           "log of a run",
	"user_acquisition.utm_content":                   "UTM marketing parameter, not uploaded content",
	"vcs_commit_status.context":                      "CI check name",
	"vcs_commit_status.description":                  "CI check text",
	"vcs_pull_request.author_avatar_url":             "code host address",
	"webhook_delivery.response_body":                 "log",
	"wecom_install_session.error_message":            "log",
}

var (
	storageCleanupContentName     = regexp.MustCompile(`(^|_)(content|description|body|instructions?|message|text|prompt|markdown|html|draft|notes?|question|answer|summary|context|files|steps|snapshot|avatar_url)$`)
	storageCleanupSourceLine      = regexp.MustCompile(`SELECT concat_ws\(' ', (.+?)\)`)
	storageCleanupWorkspaceFilter = regexp.MustCompile(`WHERE (\w+)\.workspace_id = sqlc\.arg`)
	// The aliases the query gives the tables it finds a row's workspace by.
	storageCleanupAliases    = map[string]string{"cs": "chat_session", "m": "member", "sk": "skill", "ar": "agent_runtime"}
	storageCleanupColumnName = regexp.MustCompile(`"?(\w+)"?\.(\w+)`)
)

// storageCleanupScanQuery is the text of ListReferencedAttachments.
func storageCleanupScanQuery(t *testing.T) string {
	t.Helper()
	source, err := os.ReadFile(filepath.Join("..", "..", "pkg", "db", "queries", "storage_cleanup.sql"))
	if err != nil {
		t.Fatal(err)
	}
	_, query, _ := strings.Cut(string(source), "-- name: ListReferencedAttachments :many")
	query, _, _ = strings.Cut(query, "-- name: ")
	return query
}

// Each source is read by its workspace, so a table without an index that leads
// with workspace_id has every workspace's rows read for each preview and run.
func TestStorageCleanupReadsEachSourceByWorkspace(t *testing.T) {
	filters := storageCleanupWorkspaceFilter.FindAllStringSubmatch(storageCleanupScanQuery(t), -1)
	if len(filters) < 20 {
		t.Fatalf("read %d workspace filters from the query, not the ones expected", len(filters))
	}
	for _, filter := range filters {
		table := filter[1]
		if aliased, ok := storageCleanupAliases[table]; ok {
			table = aliased
		}
		if indexed := dbfx.Count(t, `
			SELECT count(*)
			FROM pg_index i
			JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = i.indkey[0]
			WHERE i.indrelid = $1::regclass AND a.attname = 'workspace_id' AND i.indisvalid
			  AND (i.indpred IS NULL OR pg_get_expr(i.indpred, i.indrelid) = '(workspace_id IS NOT NULL)')`, table); indexed == 0 {
			t.Errorf("no index on %s leads with workspace_id", table)
		}
	}
}

// A column the scan does not know about would have its files deleted while in
// use, so a new one that looks like content fails here until it is read by
// ListReferencedAttachments or listed above.
func TestStorageCleanupCoversEveryContentColumn(t *testing.T) {
	scanned := map[string]bool{}
	for _, line := range storageCleanupSourceLine.FindAllStringSubmatch(storageCleanupScanQuery(t), -1) {
		for _, column := range storageCleanupColumnName.FindAllStringSubmatch(line[1], -1) {
			scanned[column[1]+"."+column[2]] = true
		}
	}
	if !scanned["comment.content"] || !scanned["user.avatar_url"] {
		t.Fatalf("read %d scanned columns from the query, not the ones expected", len(scanned))
	}

	rows, err := testPool.Query(t.Context(), `
		SELECT c.table_name || '.' || c.column_name, c.column_name
		FROM information_schema.columns c
		JOIN information_schema.tables t USING (table_schema, table_name)
		WHERE c.table_schema = 'public' AND t.table_type = 'BASE TABLE'
		  AND c.data_type IN ('text', 'character varying', 'json', 'jsonb')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	exists := map[string]bool{}
	for rows.Next() {
		var column, name string
		if err := rows.Scan(&column, &name); err != nil {
			t.Fatal(err)
		}
		exists[column] = true
		if storageCleanupContentName.MatchString(name) && !scanned[column] && storageCleanupIgnoredColumns[column] == "" {
			t.Errorf("%s looks like content: read it in ListReferencedAttachments, or a file only it mentions gets deleted", column)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for column := range storageCleanupIgnoredColumns {
		if !exists[column] || scanned[column] {
			t.Errorf("%s is ignored but gone or read: drop it from the list", column)
		}
	}
}
