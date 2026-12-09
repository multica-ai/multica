package daemon

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/integrations/googledrive"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/realtime"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/testutil/drivefake"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestGoogleDriveSquadHandoffBetweenWorkdirs(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL pointing to a migrated test database is required")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	base := testutil.New(pool, "", "")
	workspace := base.Workspace(t, "Google Drive SEO", "drive-daemon-"+uuid.NewString())
	user := base.User(t, "SEO teammate", uuid.NewString()+"@example.test")
	reviewer := base.User(t, "Audit reviewer", uuid.NewString()+"@example.test")
	base.Member(t, workspace, user, "owner")
	base.Member(t, workspace, reviewer, "member")
	fixture := testutil.New(pool, workspace, user)
	workspaceID, userID := util.MustParseUUID(workspace), util.MustParseUUID(user)

	box, err := secretbox.New(bytes.Repeat([]byte{42}, 32))
	if err != nil {
		t.Fatal(err)
	}
	objects := map[string]drivefake.Object{"team": drivefake.Folder("team", "Shared SEO", "")}
	google := &http.Client{Transport: drivefake.Transport(objects)}
	drive, err := googledrive.NewWorkspaceService(pool, box, "local-app", "local-secret", "http://localhost/google-drive/callback", google)
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"workspace_google_drive_connection", "google_drive_project_request", "google_drive_run_publication", "google_drive_object"} {
		fixture.Cleanup(t, "DELETE FROM "+table+" WHERE workspace_id = $1", workspaceID)
	}
	authorize, err := drive.Begin(ctx, workspaceID, userID, "https://drive.google.com/drive/folders/team")
	if err != nil {
		t.Fatal(err)
	}
	location, err := url.Parse(authorize)
	if err != nil {
		t.Fatal(err)
	}
	connection, err := drive.Complete(ctx, workspaceID, userID, location.Query().Get("state"), "local-auth-code")
	if err != nil || !connection.Connected || connection.RootFolderID != "team" {
		t.Fatalf("connect shared root = %+v, %v", connection, err)
	}
	if connection.AccountEmail != drivefake.AccountEmail {
		t.Fatalf("connected Google account = %q, want %q", connection.AccountEmail, drivefake.AccountEmail)
	}
	queries := db.New(pool)
	h := handler.New(queries, pool, realtime.NewHub(), events.New(), nil, nil, nil, nil, handler.Config{})
	h.GoogleDrive = drive
	createBody, err := json.Marshal(handler.CreateProjectRequest{
		Title: "Site audits", GoogleDriveRequestID: uuid.NewString(),
	})
	if err != nil {
		t.Fatal(err)
	}
	createProject := func() (string, googledrive.ProjectFolderRef) {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/projects", bytes.NewReader(createBody))
		// The API auth middleware stamps X-User-ID after authenticating the
		// caller. The second teammate creates the project using the owner's
		// Workspace Drive connection.
		req.Header.Set("X-User-ID", reviewer)
		req.Header.Set("X-Workspace-ID", workspace)
		w := httptest.NewRecorder()
		h.CreateProject(w, req)
		if w.Code != http.StatusCreated {
			t.Fatalf("member project creation returned %d: %s", w.Code, w.Body.String())
		}
		var created struct {
			ID        string                            `json:"id"`
			Resources []handler.ProjectResourceResponse `json:"resources"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
			t.Fatal(err)
		}
		if created.ID == "" || len(created.Resources) != 1 || created.Resources[0].ResourceType != googledrive.ProjectResourceType {
			t.Fatalf("project creation did not attach its Drive folder: %+v", created)
		}
		var folder googledrive.ProjectFolderRef
		if err := json.Unmarshal(created.Resources[0].ResourceRef, &folder); err != nil {
			t.Fatal(err)
		}
		if folder.RootFolderID != "team" || folder.FolderID == "" {
			t.Fatalf("project was created outside the authorized folder: %+v", folder)
		}
		return created.ID, folder
	}
	project, folder := createProject()
	fixture.Cleanup(t, "DELETE FROM project WHERE id = $1", project)
	fixture.Cleanup(t, "DELETE FROM project_resource WHERE project_id = $1", project)
	if retryID, retryFolder := createProject(); retryID != project || retryFolder != folder {
		t.Fatalf("retry returned a different project or Drive folder: %s, %+v", retryID, retryFolder)
	}
	const brief = "Include crawl metrics in the report."
	objects["inputs"] = drivefake.Folder("inputs", "inputs", folder.FolderID)
	objects["brief"] = drivefake.Blob("brief", "brief.txt", "inputs", []byte(brief))
	issue := fixture.Issue(t, "Audit the store", testutil.Cols{"project_id": project})
	runtimeA := fixture.Runtime(t, "Runtime A", testutil.Cols{"daemon_id": "runtime-a", "runtime_mode": "local"})
	runtimeB := fixture.Runtime(t, "Runtime B", testutil.Cols{"daemon_id": "runtime-b", "runtime_mode": "local", "owner_id": reviewer})
	agentA := fixture.Agent(t, "Crawl analyst", runtimeA)
	agentB := fixture.Agent(t, "Audit reviewer", runtimeB, testutil.Cols{"owner_id": reviewer})
	squad := fixture.Squad(t, "SEO", agentA)
	runA := fixture.Task(t, agentA, testutil.Cols{
		"issue_id": issue, "runtime_id": runtimeA, "squad_id": squad, "status": "running",
	})
	handoff := fixture.Comment(t, issue, "Add a review to the audit", testutil.Cols{
		"author_type": "agent", "author_id": agentA, "source_task_id": runA,
	})
	runB := fixture.Task(t, agentB, testutil.Cols{
		"issue_id": issue, "runtime_id": runtimeB, "squad_id": squad, "status": "dispatched", "trigger_comment_id": handoff,
	})

	router := chi.NewRouter()
	router.Use(middleware.DaemonAuth(queries, nil, nil))
	router.Get("/api/daemon/tasks/{taskId}/google-drive/inputs", h.DownloadGoogleDriveRunInputs)
	router.Post("/api/daemon/tasks/{taskId}/google-drive/publication", h.PublishGoogleDriveRun)
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)
	clientA, clientB := NewClient(server.URL), NewClient(server.URL)
	issueToken := func(daemonID, ownerID string) string {
		t.Helper()
		token, err := auth.GenerateDaemonToken()
		if err != nil {
			t.Fatal(err)
		}
		fixture.Insert(t, "daemon_token", testutil.Cols{
			"token_hash": auth.HashToken(token), "workspace_id": workspace, "daemon_id": daemonID,
			"expires_at": testutil.Raw("now() + interval '5 minutes'"), "owner_id": ownerID,
		})
		return token
	}
	clientA.SetToken(issueToken("runtime-a", user))
	clientB.SetToken(issueToken("runtime-b", reviewer))
	workdirA, workdirB := t.TempDir(), t.TempDir()
	taskA := Task{ID: runA, IssueID: issue, ProjectResources: []ProjectResourceData{{ResourceType: googledrive.ProjectResourceType}}}
	taskB := taskA
	taskB.ID = runB
	directoryA, directoryB := driveRunDirectory(taskA), driveRunDirectory(taskB)
	if directoryA == "" || directoryB == directoryA {
		t.Fatalf("expected separate run directories, A = %q, B = %q", directoryA, directoryB)
	}

	requireStatus := func(client *Client, id string, want int) {
		t.Helper()
		response, err := client.driveRequest(ctx, http.MethodGet, id, "inputs", nil, 0)
		if response != nil {
			response.Body.Close()
		}
		var requestErr *requestError
		if !errors.As(err, &requestErr) || requestErr.StatusCode != want {
			t.Fatalf("request for %s returned %v, expected %d", id, err, want)
		}
	}
	requireStatus(clientB, runA, http.StatusNotFound)
	requireStatus(clientB, runB, http.StatusTooEarly)
	if err := clientA.prepareDriveRun(ctx, runA, workdirA, directoryA); err != nil {
		t.Fatal(err)
	}
	assertDriveFile(t, filepath.Join(workdirA, directoryA, "inputs", "brief.txt"), []byte(brief))
	reportA := driveAuditWorkbook(t, "200 OK")
	reportPath := filepath.Join(workdirA, directoryA, "output", "report.xlsx")
	if err := os.WriteFile(reportPath, reportA, 0600); err != nil {
		t.Fatal(err)
	}
	if err := clientA.publishDriveRun(ctx, runA, workdirA, directoryA); err != nil {
		t.Fatal(err)
	}
	// Publish a later, file-free run. The reviewer still needs the workbook
	// named by the Squad handoff, even though A is no longer the newest run.
	emptyRun := fixture.Task(t, agentA, testutil.Cols{
		"issue_id": issue, "runtime_id": runtimeA, "squad_id": squad, "status": "running",
	})
	emptyTask := taskA
	emptyTask.ID = emptyRun
	emptyDirectory := driveRunDirectory(emptyTask)
	if err := clientA.prepareDriveRun(ctx, emptyRun, workdirA, emptyDirectory); err != nil {
		t.Fatal(err)
	}
	if err := clientA.publishDriveRun(ctx, emptyRun, workdirA, emptyDirectory); err != nil {
		t.Fatal(err)
	}
	latest, err := drive.LatestPublishedID(ctx, googledrive.RunScope{
		WorkspaceID: workspaceID, ProjectID: util.MustParseUUID(project), IssueID: util.MustParseUUID(issue),
		RunID: util.MustParseUUID(runB),
	})
	if err != nil || latest != util.MustParseUUID(emptyRun) {
		t.Fatalf("the latest publication should be the empty run: %v, %v", latest, err)
	}
	clientA.CloseIdleConnections()
	if err := os.Remove(reportPath); err != nil {
		t.Fatal(err)
	}
	fixture.Exec(t, "UPDATE agent_runtime SET status = 'offline' WHERE id = $1", runtimeA)
	if err := clientB.prepareDriveRun(ctx, runB, workdirB, directoryB); err != nil {
		t.Fatal(err)
	}
	assertDriveFile(t, filepath.Join(workdirB, directoryB, "inputs", "brief.txt"), []byte(brief))
	assertDriveFile(t, filepath.Join(workdirB, directoryB, "upstream", runA, "report.xlsx"), reportA)
	reportB := driveAuditWorkbook(t, "200 OK, reviewed")
	if err := os.WriteFile(filepath.Join(workdirB, directoryB, "output", "report.xlsx"), reportB, 0600); err != nil {
		t.Fatal(err)
	}
	fixture.Exec(t, "UPDATE agent_task_queue SET status = 'running' WHERE id = $1", runB)
	if err := clientB.publishDriveRun(ctx, runB, workdirB, directoryB); err != nil {
		t.Fatal(err)
	}
	rows, err := drive.IssuePublications(ctx, googledrive.RunScope{
		WorkspaceID: workspaceID, ProjectID: util.MustParseUUID(project), IssueID: util.MustParseUUID(issue),
	})
	if err != nil || len(rows) != 3 {
		t.Fatalf("expected two workbooks and an empty publication, got %+v, %v", rows, err)
	}
	if rows[0].IssueFolderID != rows[1].IssueFolderID || rows[0].RunFolderID == rows[1].RunFolderID {
		t.Fatalf("expected two run folders inside the same issue, got %+v", rows)
	}
	for _, row := range rows {
		if row.RunID == util.MustParseUUID(emptyRun) {
			if row.State != "published" || len(row.Files) != 0 {
				t.Fatalf("empty publication did not complete: %+v", row)
			}
			continue
		}
		if row.State != "published" || len(row.Files) != 1 || row.Files[0].Path != "report.xlsx" {
			t.Fatalf("incomplete publication: %+v", row)
		}
	}
}

func assertDriveFile(t *testing.T, name string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("file %s differs from its source (%d bytes, expected %d)", name, len(got), len(want))
	}
}

func driveAuditWorkbook(t *testing.T, result string) []byte {
	t.Helper()
	var escaped bytes.Buffer
	if err := xml.EscapeText(&escaped, []byte(result)); err != nil {
		t.Fatal(err)
	}
	files := []struct{ name, contents string }{
		{"[Content_Types].xml", `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>
<Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>
</Types>`},
		{"_rels/.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>
</Relationships>`},
		{"xl/workbook.xml", `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
<sheets><sheet name="Audit" sheetId="1" r:id="rId1"/></sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>
</Relationships>`},
		{"xl/worksheets/sheet1.xml", `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>
<row r="1"><c r="A1" t="inlineStr"><is><t>URL</t></is></c><c r="B1" t="inlineStr"><is><t>Status</t></is></c></row>
<row r="2"><c r="A2" t="inlineStr"><is><t>https://example.test/</t></is></c><c r="B2" t="inlineStr"><is><t>` +
			escaped.String() + `</t></is></c></row></sheetData></worksheet>`},
	}
	var data bytes.Buffer
	workbook := zip.NewWriter(&data)
	for _, file := range files {
		part, err := workbook.Create(file.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(part, file.contents); err != nil {
			t.Fatal(err)
		}
	}
	if err := workbook.Close(); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}
