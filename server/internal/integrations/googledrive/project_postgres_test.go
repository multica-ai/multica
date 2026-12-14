package googledrive

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
)

func TestGoogleDriveProjectReservationPostgres(t *testing.T) {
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
	workspace := fixture.Workspace(t, "Drive test", "drive-project-"+uuid.NewString())
	workspaceID := util.MustParseUUID(workspace)
	request := uuid.NewString()
	requestID := util.MustParseUUID(request)
	actorID := util.MustParseUUID(uuid.NewString())
	projectID := util.MustParseUUID(uuid.NewString())

	box, err := secretbox.New(bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := box.SealWithAAD([]byte("refresh"), credentialAAD(workspaceID, "refresh"))
	if err != nil {
		t.Fatal(err)
	}
	fixture.InsertNoID(t, "workspace_google_drive_connection", testutil.Cols{
		"workspace_id": workspace, "root_folder_id": "team", "root_folder_name": "Team",
		"refresh_token": sealed,
	}, "workspace_id = $1", workspace)
	t.Cleanup(func() {
		if _, err := pool.Exec(ctx, "DELETE FROM google_drive_project_request WHERE workspace_id = $1", workspaceID); err != nil {
			t.Error(err)
		}
	})

	service, err := NewWorkspaceService(pool, box, "app", "secret", "http://localhost/callback", nil)
	if err != nil {
		t.Fatal(err)
	}
	var reserveCalls int
	service.httpClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.Method + " " + req.URL.Path {
		case "POST /token":
			defer req.Body.Close()
			return response(http.StatusOK, `{"access_token":"access","expires_in":3600}`)
		case "GET /drive/v3/files/generateIds":
			reserveCalls++
			return response(http.StatusOK, `{"ids":["reserved"]}`)
		case "POST /drive/v3/files":
			defer req.Body.Close()
			return response(http.StatusOK, `{"id":"reserved","name":"SEO","mimeType":"application/vnd.google-apps.folder","parents":["team"]}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL)
		}
	})}
	ref, err := service.PrepareProjectFolder(ctx, workspaceID, requestID, actorID, "SEO")
	if err != nil || ref.FolderID != "reserved" {
		t.Fatalf("prepare project folder = %+v, %v", ref, err)
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	priorID, err := LockProjectRequest(ctx, tx, workspaceID, requestID, actorID)
	if err != nil || priorID.Valid {
		t.Fatalf("first lock returned %+v, %v", priorID, err)
	}
	if err := AttachProjectRequest(ctx, tx, workspaceID, requestID, projectID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	_, saved, err := service.ReserveExistingProjectFolder(ctx, workspaceID, projectID, actorID, "Already created")
	if err != nil || saved != ref || reserveCalls != 1 {
		t.Fatalf("reuse folder from project creation = %+v, %v; total reservations = %d", saved, err, reserveCalls)
	}
	existingProjectID := util.MustParseUUID(uuid.NewString())
	_, attached, err := service.ReserveExistingProjectFolder(ctx, workspaceID, existingProjectID, actorID, "Existing project")
	if err != nil || attached.FolderID != "reserved" || attached.FolderName != "Existing project" {
		t.Fatalf("reserve existing project folder = %+v, %v", attached, err)
	}
	_, attachedAgain, err := service.ReserveExistingProjectFolder(ctx, workspaceID, existingProjectID, util.MustParseUUID(uuid.NewString()), "Renamed")
	if err != nil || attached != attachedAgain || reserveCalls != 2 {
		t.Fatalf("reserve retry = %+v, %v; total reservations = %d", attachedAgain, err, reserveCalls)
	}

	service.httpClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return nil, fmt.Errorf("completed request unexpectedly called Google: %s", req.URL)
	})}
	retry, err := service.PrepareProjectFolder(ctx, workspaceID, requestID, actorID, "SEO")
	if err != nil || retry != ref {
		t.Fatalf("retry folder = %+v, %v, want %+v", retry, err, ref)
	}
}

func TestGoogleDriveReauthorizationPreservesFolder(t *testing.T) {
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
	fixture := testutil.New(pool, "", "")
	workspace := fixture.Workspace(t, "Drive reconnect", "drive-reconnect-"+uuid.NewString())
	workspaceID := util.MustParseUUID(workspace)
	box, err := secretbox.New(bytes.Repeat([]byte{17}, 32))
	if err != nil {
		t.Fatal(err)
	}
	first, err := box.SealWithAAD([]byte("original"), credentialAAD(workspaceID, "refresh"))
	if err != nil {
		t.Fatal(err)
	}
	replacement, err := box.SealWithAAD([]byte("replacement"), credentialAAD(workspaceID, "refresh"))
	if err != nil {
		t.Fatal(err)
	}
	fixture.InsertNoID(t, "workspace_google_drive_connection", testutil.Cols{
		"workspace_id": workspace, "root_folder_id": "team", "root_folder_name": "Team",
		"refresh_token": first,
	}, "workspace_id = $1", workspace)

	var calls int
	var installReplacement bool
	statusCode := http.StatusServiceUnavailable
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		defer req.Body.Close()
		calls++
		if installReplacement {
			_, err := pool.Exec(ctx, "UPDATE workspace_google_drive_connection SET refresh_token = $2 WHERE workspace_id = $1",
				workspaceID, replacement)
			if err != nil {
				return nil, err
			}
		}
		return response(statusCode, `{"error":"invalid_grant"}`)
	})}
	service, err := NewWorkspaceService(pool, box, "app", "secret", "http://localhost/callback", client)
	if err != nil {
		t.Fatal(err)
	}
	check := func(wantConnected bool) {
		t.Helper()
		status, err := service.Status(ctx, workspaceID)
		if err != nil || !status.Available || status.Connected != wantConnected ||
			status.RootFolderID != "team" || status.RootFolderName != "Team" {
			t.Fatalf("connection status = %+v, want connected %v and the retained folder, error = %v", status, wantConnected, err)
		}
	}
	if _, _, err := service.WorkspaceClient(ctx, workspaceID); !errors.Is(err, ErrAuthorization) {
		t.Fatalf("temporary failure = %v", err)
	}
	check(true)
	statusCode = http.StatusBadRequest
	installReplacement = true
	if _, _, err := service.WorkspaceClient(ctx, workspaceID); !errors.Is(err, ErrReauthorizationRequired) {
		t.Fatalf("stale authorization failure = %v", err)
	}
	check(true)
	installReplacement = false
	if _, _, err := service.WorkspaceClient(ctx, workspaceID); !errors.Is(err, ErrReauthorizationRequired) {
		t.Fatalf("revoked authorization failure = %v", err)
	}
	check(false)
	if _, _, err := service.WorkspaceClient(ctx, workspaceID); !errors.Is(err, ErrReauthorizationRequired) || calls != 3 {
		t.Fatalf("the cleared grant was used again: calls = %d, error = %v", calls, err)
	}
}
