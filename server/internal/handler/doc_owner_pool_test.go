package handler

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/realtime"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestDocOwnerChecksWithOneConnection(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	ws := dbfx.Workspace(t, "Doc ownership", "doc-owner-"+uuid.NewString())
	otherUser := dbfx.User(t, "Other", "doc-owner-"+uuid.NewString()+"@example.test")
	dbfx.Member(t, ws, testUserID, "member")
	dbfx.Member(t, ws, otherUser, "member")
	own := dbfx.Agent(t, "Own agent", "", testutil.Cols{"workspace_id": ws, "owner_id": testUserID})
	other := dbfx.Agent(t, "Other agent", "", testutil.Cols{"workspace_id": ws, "owner_id": otherUser})

	// When both creators are set, the doc is inside the folder being reclaimed.
	for _, tc := range []struct {
		name                  string
		folderAgent, docAgent string
		reclaim               bool
		want                  int
	}{
		{"delete doc/own", "", own, false, http.StatusNoContent},
		{"delete doc/other", "", other, false, http.StatusForbidden},
		{"delete folder/own", own, "", false, http.StatusNoContent},
		{"delete folder/other", other, "", false, http.StatusForbidden},
		{"reclaim doc/own", "", own, true, http.StatusOK},
		{"reclaim doc/other", "", other, true, http.StatusForbidden},
		{"reclaim folder/own", own, own, true, http.StatusOK},
		{"reclaim folder/other child", own, other, true, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var folderID, docID pgtype.UUID
			if tc.folderAgent != "" {
				folderID = parseUUID(dbfx.Insert(t, "doc_folder", testutil.Cols{
					"workspace_id": ws, "title": "Folder", "visibility": docVisibilityWorkspace,
					"created_by_type": "agent", "created_by_id": tc.folderAgent,
				}))
			}
			if tc.docAgent != "" {
				docID = parseUUID(dbfx.Insert(t, "doc", testutil.Cols{
					"workspace_id": ws, "folder_id": folderID, "title": "Doc", "visibility": docVisibilityWorkspace,
					"created_by_type": "agent", "created_by_id": tc.docAgent,
					"updated_by_type": "agent", "updated_by_id": tc.docAgent,
				}))
			}

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			cfg := testPool.Config()
			cfg.MaxConns = 1
			cfg.ConnConfig.Tracer = triggerPoolTracer{cancel: cancel}
			pool, err := pgxpool.NewWithConfig(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			h := New(db.New(pool), pool, realtime.NewHub(), events.New(), nil, nil, nil, analytics.NoopClient{}, Config{})

			path, id, del, move := "/api/docs/", uuidToString(docID), h.DeleteDoc, h.MoveDoc
			if folderID.Valid {
				path, id, del, move = "/api/doc-folders/", uuidToString(folderID), h.DeleteDocFolder, h.MoveDocFolder
			}
			method, url, handle := http.MethodDelete, path+id, del
			var body any
			if tc.reclaim {
				method, url, handle = http.MethodPost, url+"/move", move
				body = map[string]string{"visibility": docVisibilityPrivate}
			}
			req := newRequest(method, url, body)
			req.Header.Set("X-Workspace-ID", ws)
			req = withURLParam(req.WithContext(ctx), "id", id)
			serve := middleware.RequireWorkspaceMember(h.Queries)(http.HandlerFunc(handle))
			resp := testutil.Call(t, serve.ServeHTTP, req)
			// A cancelled agent lookup also returns 403, masking a nested acquire.
			if ctx.Err() != nil {
				t.Fatal("ownership check requested a second connection while holding the transaction")
			}
			resp.Want(tc.want)

			check := func(kind, visibility string, owner pgtype.UUID, err error) {
				t.Helper()
				if tc.want == http.StatusNoContent {
					if !isNotFound(err) {
						t.Errorf("read %s after deletion: got %v, want no rows", kind, err)
					}
					return
				}
				if err != nil {
					t.Fatalf("read %s: %v", kind, err)
				}
				wantVisibility, wantOwner := docVisibilityWorkspace, ""
				if tc.want == http.StatusOK {
					wantVisibility, wantOwner = docVisibilityPrivate, testUserID
				}
				if visibility != wantVisibility || uuidToString(owner) != wantOwner {
					t.Errorf("%s visibility = %q, owner = %q, want %q and %q", kind, visibility, uuidToString(owner), wantVisibility, wantOwner)
				}
			}
			q := db.New(testPool)
			if folderID.Valid {
				folder, err := q.GetDocFolder(t.Context(), db.GetDocFolderParams{ID: folderID, WorkspaceID: parseUUID(ws)})
				check("folder", folder.Visibility, folder.OwnerID, err)
			}
			if docID.Valid {
				doc, err := q.GetDoc(t.Context(), db.GetDocParams{ID: docID, WorkspaceID: parseUUID(ws)})
				check("doc", doc.Visibility, doc.OwnerID, err)
				if err == nil && doc.FolderID != folderID {
					t.Errorf("doc folder = %v, want %v", doc.FolderID, folderID)
				}
			}
		})
	}
}
