package handler

import (
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func cleanupTestDoc(t *testing.T, ws, user, visibility string) string {
	t.Helper()
	cols := testutil.Cols{
		"workspace_id": ws, "visibility": visibility,
		"created_by_type": "member", "created_by_id": user,
		"updated_by_type": "member", "updated_by_id": user,
	}
	if visibility == docVisibilityPrivate {
		cols["owner_id"] = user
	}
	return dbfx.Insert(t, "doc", cols)
}

func cleanupTestFile(t *testing.T, ws, user, doc string) (string, string) {
	t.Helper()
	id := uuid.Must(uuid.NewV7()).String()
	key := "workspaces/" + ws + "/" + id + ".png"
	cols := testutil.Cols{
		"id": id, "workspace_id": ws, "uploader_type": "member", "uploader_id": user,
		"filename": "notes.png", "url": "https://cdn.example.com/" + key, "content_type": "image/png", "size_bytes": 10,
	}
	if doc != "" {
		cols["doc_id"] = doc
	}
	dbfx.Insert(t, "attachment", cols)
	return id, key
}

func TestPrivateDocAttachmentsOnMemberRemoval(t *testing.T) {
	ctx := t.Context()
	store := &recordingStorage{}
	h := *testHandler
	h.Storage = store
	user, _ := newDeletionTestUser(t, "")
	ws := dbfx.Workspace(t, "Docs", "member-docs-"+uuid.NewString())
	dbfx.Member(t, ws, testUserID, "owner")
	member := dbfx.Member(t, ws, user, "member")
	doc := cleanupTestDoc(t, ws, user, docVisibilityPrivate)
	shared, _ := cleanupTestFile(t, ws, user, cleanupTestDoc(t, ws, user, docVisibilityWorkspace))
	other, _ := cleanupTestFile(t, ws, testUserID, cleanupTestDoc(t, ws, testUserID, docVisibilityPrivate))

	// Let an upload commit while the membership removal waits on the doc.
	upload := beginHeldTx(t)
	id := uuid.Must(uuid.NewV7()).String()
	key := "workspaces/" + ws + "/" + id + ".png"
	dbfx.Cleanup(t, "DELETE FROM attachment WHERE id = $1", id)
	if _, err := upload.queries().CreateAttachment(ctx, db.CreateAttachmentParams{
		ID: parseUUID(id), WorkspaceID: parseUUID(ws), DocID: parseUUID(doc), DocViewerID: parseUUID(user),
		UploaderType: "member", UploaderID: parseUUID(user), Filename: "late.png",
		Url: "https://cdn.example.com/" + key, ContentType: "image/png", SizeBytes: 10,
	}); err != nil {
		t.Fatal(err)
	}
	if err := runBehind(t, upload, func() error {
		_, err := h.revokeAndRemoveMember(ctx, parseUUID(ws), parseUUID(user), parseUUID(member), parseUUID(testUserID))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if dbfx.Count(t, "SELECT count(*) FROM attachment WHERE id = $1", id) != 0 ||
		dbfx.Count(t, "SELECT count(*) FROM attachment WHERE id IN ($1, $2)", shared, other) != 2 {
		t.Fatal("removal should delete only the departing member's private doc file")
	}
	if !slices.Equal(store.deleted, []string{key, key + ".thumb"}) {
		t.Fatalf("deleted objects = %v, want the late upload and its thumbnail", store.deleted)
	}
}

func TestPrivateDocAttachmentsOnAccountDeletion(t *testing.T) {
	ctx := t.Context()
	store := &flakyObjectStorage{failures: 1}
	h := *testHandler
	h.Storage = store
	user, _ := newDeletionTestUser(t, "")
	var want []string
	for _, name := range []string{"current", "former"} {
		ws := dbfx.Workspace(t, name, "account-docs-"+uuid.NewString())
		dbfx.Member(t, ws, testUserID, "owner")
		if name == "current" {
			dbfx.Member(t, ws, user, "member")
		}
		_, key := cleanupTestFile(t, ws, user, cleanupTestDoc(t, ws, user, docVisibilityPrivate))
		want = append(want, key, key+".thumb")
	}
	slices.Sort(want)
	deletion := commitTestDeletion(t, user, accountDeletionReport{})
	h.RunAccountDeletionCleanup(ctx, deletion.ID)
	pending, err := h.Queries.GetAccountDeletionPendingObjects(ctx, deletion.ID)
	if err != nil || !slices.Equal(slices.Sorted(slices.Values(pending)), want) {
		t.Fatalf("pending after storage failure = %v, %v, want %v", pending, err, want)
	}
	if dbfx.Count(t, "SELECT count(*) FROM attachment WHERE uploader_id = $1", user) != 0 {
		t.Fatal("private doc attachment rows outlived account cleanup")
	}
	dbfx.Exec(t, "UPDATE account_deletion SET next_attempt_at = now() WHERE id = $1", deletion.ID)
	h.RunAccountDeletionCleanup(ctx, deletion.ID)
	row, err := h.Queries.GetAccountDeletionByUser(ctx, parseUUID(user))
	if err != nil || row.Status != "completed" || !slices.Equal(slices.Sorted(slices.Values(store.deleted)), want) {
		t.Fatalf("retry = %q, %v, deleted %v, want completed with %v", row.Status, err, store.deleted, want)
	}
}

func TestDocAttachmentAdoptedWhileAccountAvatarIsRemoved(t *testing.T) {
	ctx := t.Context()
	store := &recordingStorage{}
	h := *testHandler
	h.Storage = store
	user, _ := newDeletionTestUser(t, "")
	ws := dbfx.Workspace(t, "Docs", "avatar-docs-"+uuid.NewString())
	doc := cleanupTestDoc(t, ws, user, docVisibilityWorkspace)
	id, key := cleanupTestFile(t, ws, user, "")
	held := beginHeldTx(t)
	linked, err := held.queries().BindUploaderDraftAttachmentsToDoc(ctx, db.BindUploaderDraftAttachmentsToDocParams{
		DocID: parseUUID(doc), WorkspaceID: parseUUID(ws), AttachmentIds: []pgtype.UUID{parseUUID(id)},
		UploaderType: "member", UploaderID: parseUUID(user),
	})
	if err != nil || len(linked) != 1 {
		t.Fatalf("bind doc file = %v, %v", linked, err)
	}
	report := accountDeletionReport{PendingAvatarURL: store.ObjectURL(key)}
	deletion := commitTestDeletion(t, user, report)
	if err := runBehind(t, held, func() error {
		return h.accountDeletionObjects(ctx, deletion.ID, parseUUID(user), &report)
	}); err != nil {
		t.Fatal(err)
	}
	if len(store.deleted) != 0 || dbfx.Count(t, "SELECT count(*) FROM attachment WHERE id = $1 AND doc_id = $2", id, doc) != 1 {
		t.Fatal("avatar cleanup removed a file adopted by a workspace doc")
	}
}
