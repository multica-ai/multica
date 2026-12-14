package googledrive

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
)

func TestGoogleDriveProjectFolderSurvivesLostCreateResponse(t *testing.T) {
	ctx := context.Background()
	workspaceID := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	requestID := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	actorID := pgtype.UUID{Bytes: [16]byte{3}, Valid: true}
	box, err := secretbox.New(bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	refreshToken, err := box.SealWithAAD([]byte("refresh"), credentialAAD(workspaceID, "refresh"))
	if err != nil {
		t.Fatal(err)
	}
	var reserved projectFolderRequest
	store := workspaceTestDB{
		exec: func(query string, args ...any) (pgconn.CommandTag, error) {
			if !strings.Contains(query, "INSERT INTO google_drive_project_request") ||
				args[0] != workspaceID || args[1] != requestID || args[2] != actorID {
				t.Fatalf("unexpected project reservation: %v", args)
			}
			reserved = projectFolderRequest{
				actorID: actorID,
				ProjectFolderRef: ProjectFolderRef{
					RootFolderID: args[3].(string), FolderID: args[4].(string), FolderName: args[5].(string),
				},
			}
			return pgconn.NewCommandTag("INSERT 0 1"), nil
		},
		queryRow: func(query string, args ...any) pgx.Row {
			return testRow(func(dest ...any) error {
				if args[0] != workspaceID {
					t.Fatalf("unexpected workspace ID: %v", args[0])
				}
				if strings.Contains(query, "FROM workspace_google_drive_connection") {
					*dest[0].(*string) = "team-root"
					*dest[1].(*[]byte) = refreshToken
					return nil
				}
				if args[1] != requestID || reserved.FolderID == "" {
					return pgx.ErrNoRows
				}
				*dest[0].(*pgtype.UUID) = reserved.actorID
				*dest[1].(*string) = reserved.RootFolderID
				*dest[2].(*string) = reserved.FolderID
				*dest[3].(*string) = reserved.FolderName
				*dest[4].(*pgtype.UUID) = reserved.projectID
				return nil
			})
		},
	}
	service, err := NewWorkspaceService(store, box, "app", "secret", "http://localhost/callback", nil)
	if err != nil {
		t.Fatal(err)
	}
	var generated, creates int
	service.httpClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.Method + " " + req.URL.Path {
		case "POST /token":
			defer req.Body.Close()
			return response(http.StatusOK, `{"access_token":"access","expires_in":3600}`)
		case "GET /drive/v3/files/generateIds":
			generated++
			return response(http.StatusOK, `{"ids":["project-folder"]}`)
		case "POST /drive/v3/files":
			defer req.Body.Close()
			creates++
			if reserved.FolderID == "" {
				t.Error("Drive ID was not reserved before create")
			}
			if creates == 1 {
				return nil, errors.New("response was lost after Drive committed the folder")
			}
			return response(http.StatusConflict, "")
		case "GET /drive/v3/files/project-folder":
			return response(http.StatusOK, `{"id":"project-folder","name":"SEO","mimeType":"application/vnd.google-apps.folder","parents":["team-root"]}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL)
		}
	})}
	if _, err := service.PrepareProjectFolder(ctx, workspaceID, requestID, actorID, "SEO"); !errors.Is(err, ErrProvisionProjectFolder) {
		t.Fatalf("the first create should be retryable, got %v", err)
	}
	folder, err := service.PrepareProjectFolder(ctx, workspaceID, requestID, actorID, "SEO")
	if err != nil || folder.FolderID != "project-folder" || generated != 1 || creates != 2 {
		t.Fatalf("retry = %+v, err %v, reserved %d, created %d", folder, err, generated, creates)
	}
	otherActor := pgtype.UUID{Bytes: [16]byte{4}, Valid: true}
	if _, err := service.PrepareProjectFolder(ctx, workspaceID, requestID, otherActor, "SEO"); !errors.Is(err, ErrProjectRequestConflict) {
		t.Fatalf("other actor accessed request: %v", err)
	}
}
