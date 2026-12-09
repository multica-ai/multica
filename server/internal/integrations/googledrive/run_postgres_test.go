package googledrive

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/testutil/drivefake"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestGoogleDrivePublicationHandoffPostgres(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL pointing to a migrated test database is required")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	fixture := testutil.New(pool, "", "")
	workspace := fixture.Workspace(t, "Drive handoff", "drive-handoff-"+uuid.NewString())
	user := fixture.User(t, "SEO teammate", uuid.NewString()+"@example.test")
	tasks := testutil.New(pool, workspace, user)
	project := tasks.Project(t, "SEO")
	issue := tasks.Issue(t, "Publish the site audit", testutil.Cols{"project_id": project})
	runtimeA := tasks.Runtime(t, "Runtime A")
	runtimeB := tasks.Runtime(t, "Runtime B")
	agent := tasks.Agent(t, "Researcher", runtimeA)
	const workDir = "/workspace/seo"
	run := tasks.Task(t, agent, testutil.Cols{
		"status": "completed", "issue_id": issue, "runtime_id": runtimeA, "work_dir": workDir,
	})
	wsID := util.MustParseUUID(workspace)
	t.Cleanup(func() {
		for _, table := range []string{"google_drive_run_publication", "google_drive_object"} {
			if _, err := pool.Exec(ctx, "DELETE FROM "+table+" WHERE workspace_id = $1", wsID); err != nil {
				t.Error(err)
			}
		}
	})
	box, err := secretbox.New(bytes.Repeat([]byte{17}, 32))
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := box.SealWithAAD([]byte("refresh"), credentialAAD(wsID, "refresh"))
	if err != nil {
		t.Fatal(err)
	}
	fixture.InsertNoID(t, "workspace_google_drive_connection", testutil.Cols{
		"workspace_id": workspace, "root_folder_id": "team", "root_folder_name": "Team",
		"refresh_token": sealed,
	}, "workspace_id = $1", workspace)

	files := map[string]drivefake.Object{"project": drivefake.Folder("project", "SEO", "team")}
	service, err := NewWorkspaceService(pool, box, "app", "secret", "http://localhost/callback", &http.Client{Transport: drivefake.Transport(files)})
	if err != nil {
		t.Fatal(err)
	}

	scope := RunScope{
		WorkspaceID: wsID, ProjectID: util.MustParseUUID(project), IssueID: util.MustParseUUID(issue),
		RunID: util.MustParseUUID(run), IssueKey: "SEO-1",
		Project: ProjectFolderRef{FolderID: "project", RootFolderID: "team"},
	}
	downstream := scope
	downstream.RunID = util.MustParseUUID(uuid.NewString())
	downstream.UpstreamID = scope.RunID
	if _, err := service.Publish(ctx, scope, driveTestArchive(t, "first report", false)); !errors.Is(err, ErrInvalidArchive) {
		t.Fatalf("interrupted upload returned %v", err)
	}
	if _, _, err := service.RunInputs(ctx, downstream); !errors.Is(err, ErrUpstreamPending) {
		t.Fatalf("downstream accepted an unpublished result: %v", err)
	}
	// Start tracking a later run before the producer retries, so the retry
	// changes the display order without changing either run's number.
	if err := service.RecordPublicationFailure(ctx, downstream); err != nil {
		t.Fatal(err)
	}
	foreignRetry := scope
	foreignRetry.WorkspaceID = pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if err := service.RequestPublicationRetry(ctx, foreignRetry); !errors.Is(err, ErrRetryUnavailable) {
		t.Fatalf("another workspace could request this retry: %v", err)
	}
	if err := service.RequestPublicationRetry(ctx, scope); err != nil {
		t.Fatalf("could not queue the failed publication: %v", err)
	}
	if retry, err := service.NextPublicationRetry(ctx, wsID, util.MustParseUUID(runtimeB)); err != nil || retry != nil {
		t.Fatalf("another runtime received the retry: %+v, %v", retry, err)
	}
	if retry, err := service.NextPublicationRetry(ctx, wsID, util.MustParseUUID(runtimeA)); err != nil ||
		retry == nil || retry.RunID != run || retry.WorkDir != workDir {
		t.Fatalf("producer retry = %+v, %v", retry, err)
	}
	pub, err := service.Publish(ctx, scope, driveTestArchive(t, "first report", true))
	if err != nil || pub.State != "published" || len(pub.Files) != 1 {
		t.Fatalf("upstream publication = %+v, %v", pub, err)
	}
	if len(files) != 5 {
		t.Fatalf("retry should reuse the same Drive objects, found %d", len(files))
	}
	if folder := files[pub.RunFolderID].Metadata; folder.Name != "Run - 1" || folder.Description != "Multica run ID: "+run {
		t.Fatalf("producer folder = %+v", folder)
	}
	if retry, err := service.NextPublicationRetry(ctx, wsID, util.MustParseUUID(runtimeA)); err != nil || retry != nil {
		t.Fatalf("published run remained queued for retry: %+v, %v", retry, err)
	}
	publications, err := service.IssuePublications(ctx, scope)
	if err != nil || len(publications) != 2 ||
		publications[0].RunID != scope.RunID || publications[0].RunNumber != 1 ||
		publications[1].RunID != downstream.RunID || publications[1].RunNumber != 2 {
		t.Fatalf("publications after producer retry = %+v, %v", publications, err)
	}
	client, inputs, err := service.RunInputs(ctx, downstream)
	if err != nil || len(inputs) != 1 {
		t.Fatalf("downstream input manifest = %+v, %v", inputs, err)
	}
	var archive bytes.Buffer
	if err := WriteRunInputs(ctx, &archive, client, inputs); err != nil {
		t.Fatal(err)
	}
	reader := tar.NewReader(&archive)
	header, err := reader.Next()
	if err != nil || header.Name != "upstream/"+uuid.UUID(scope.RunID.Bytes).String()+"/reports/report.csv" {
		t.Fatalf("downstream archive header = %+v, %v", header, err)
	}
	got, err := io.ReadAll(reader)
	if err != nil || string(got) != "first report" {
		t.Fatalf("downstream received %q, %v", got, err)
	}
	header, err = reader.Next()
	if err != nil || header.Name != protocol.GoogleDriveArchiveEnd {
		t.Fatalf("downstream did not receive archive completion, got %+v, %v", header, err)
	}
	second, err := service.Publish(ctx, downstream, driveTestArchive(t, "second report", true))
	if err != nil || second.IssueFolderID != pub.IssueFolderID || second.RunFolderID == pub.RunFolderID ||
		len(second.Files) != 1 || second.Files[0].DriveID == pub.Files[0].DriveID {
		t.Fatalf("downstream publication = %+v, %v", second, err)
	}
	if folder := files[second.RunFolderID].Metadata; folder.Name != "Run - 2" ||
		folder.Description != "Multica run ID: "+uuid.UUID(second.RunID.Bytes).String() {
		t.Fatalf("reader folder = %+v", folder)
	}
	foreign := downstream
	foreign.IssueID = util.MustParseUUID(uuid.NewString())
	if _, _, err := service.RunInputs(ctx, foreign); !errors.Is(err, ErrUpstreamPending) {
		t.Fatalf("another issue could read the publication, got %v", err)
	}

	t.Run("parallel first publications share one issue folder", func(t *testing.T) {
		issueID := util.MustParseUUID(tasks.Issue(t, "Concurrent site audits", testutil.Cols{"project_id": project}))
		type outcome struct {
			publication RunPublication
			err         error
		}
		results := make(chan outcome, 2)
		start := make(chan struct{})
		for _, contents := range []string{"one crawl", "another crawl"} {
			run := RunScope{
				WorkspaceID: wsID, ProjectID: scope.ProjectID, Project: scope.Project,
				IssueID: issueID, IssueKey: "SEO-2", RunID: util.MustParseUUID(uuid.NewString()),
			}
			input := driveTestArchive(t, contents, true)
			go func() {
				<-start
				publication, err := service.Publish(t.Context(), run, input)
				results <- outcome{publication, err}
			}()
		}
		close(start)
		first, second := <-results, <-results
		if first.err != nil || second.err != nil {
			t.Fatalf("parallel publications failed: %v / %v", first.err, second.err)
		}
		a, b := first.publication, second.publication
		if a.State != "published" || b.State != "published" || a.IssueFolderID == "" ||
			a.IssueFolderID != b.IssueFolderID || a.RunFolderID == b.RunFolderID {
			t.Fatalf("parallel publications did not share a single issue folder: %+v / %+v", a, b)
		}
		if len(a.Files) != 1 || len(b.Files) != 1 || a.Files[0].DriveID == b.Files[0].DriveID {
			t.Fatalf("parallel runs lost one of the two identically named reports: %+v / %+v", a.Files, b.Files)
		}
		if a.RunNumber+b.RunNumber != 3 || a.RunNumber == b.RunNumber ||
			files[a.RunFolderID].Metadata.Name != fmt.Sprintf("Run - %d", a.RunNumber) ||
			files[b.RunFolderID].Metadata.Name != fmt.Sprintf("Run - %d", b.RunNumber) {
			t.Fatalf("parallel run numbers = %d / %d", a.RunNumber, b.RunNumber)
		}
	})
}

func driveTestArchive(t *testing.T, contents string, complete bool) io.Reader {
	t.Helper()
	var archive bytes.Buffer
	writer := tar.NewWriter(&archive)
	if err := writer.WriteHeader(&tar.Header{
		Name: "reports/report.csv", Typeflag: tar.TypeReg, Size: int64(len(contents)),
		PAXRecords: map[string]string{protocol.GoogleDriveSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(contents)))},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(writer, contents); err != nil {
		t.Fatal(err)
	}
	if complete {
		if err := writer.WriteHeader(&tar.Header{Name: protocol.GoogleDriveArchiveEnd, Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return &archive
}
