package googledrive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"reflect"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
)

func TestGoogleDriveSharesWithMembersWithoutRepeatingExistingGrants(t *testing.T) {
	var requested []string
	client := NewClient(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Query().Get("supportsAllDrives") != "true" {
			t.Fatal("missing Shared Drive support")
		}
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/drive/v3/files/team":
			return response(200, `{"id":"team","mimeType":"application/vnd.google-apps.folder","capabilities":{"canShare":true}}`)
		case req.Method == http.MethodGet && req.URL.Query().Get("pageToken") == "":
			return response(200, `{"nextPageToken":"p2","permissions":[{"id":"viewer","type":"user","role":"reader","emailAddress":"viewer@example.test"}]}`)
		case req.Method == http.MethodGet:
			return response(200, `{"permissions":[{"id":"editor","type":"user","role":"writer","emailAddress":"EDITOR@example.test"}]}`)
		default:
			var grant drivePermission
			if err := json.NewDecoder(req.Body).Decode(&grant); err != nil || grant.Role != "writer" {
				t.Fatalf("invalid write: %+v, %v", grant, err)
			}
			if req.Method == http.MethodPatch && req.URL.Path == "/drive/v3/files/team/permissions/viewer" {
				requested = append(requested, "viewer@example.test")
				return response(200, `{"id":"viewer"}`)
			}
			if req.Method != http.MethodPost || req.URL.Path != "/drive/v3/files/team/permissions" ||
				grant.Type != "user" || req.URL.Query().Get("sendNotificationEmail") != "true" {
				t.Fatalf("unexpected grant request: %s %s, %+v", req.Method, req.URL, grant)
			}
			requested = append(requested, grant.Email)
			if grant.Email == "blocked@example.test" {
				return response(403, `{}`)
			}
			return response(200, `{"id":"created"}`)
		}
	})})
	result, err := client.shareFolder(context.Background(), "team", ShareWithMembers,
		[]string{"editor@example.test", "viewer@example.test", "blocked@example.test", "new@example.test"})
	if err != nil || result.Granted != 2 || result.Unchanged != 1 || !reflect.DeepEqual(result.Failed, []string{"blocked@example.test"}) {
		t.Fatalf("unexpected sharing result: %+v, %v", result, err)
	}
	if !reflect.DeepEqual(requested, []string{"viewer@example.test", "blocked@example.test", "new@example.test"}) {
		t.Fatalf("unexpected sharing mutations: %v", requested)
	}
}

func TestGoogleDriveLinkSharingDoesNotPublishToSearch(t *testing.T) {
	client := NewClient(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/drive/v3/files/team":
			return response(200, `{"id":"team","mimeType":"application/vnd.google-apps.folder","capabilities":{"canShare":true}}`)
		case "/drive/v3/files/team/permissions":
			if req.Method == http.MethodGet {
				return response(200, `{"permissions":[]}`)
			}
			var grant map[string]any
			if err := json.NewDecoder(req.Body).Decode(&grant); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(grant, map[string]any{"type": "anyone", "role": "writer", "allowFileDiscovery": false}) ||
				req.URL.Query().Has("sendNotificationEmail") {
				t.Fatalf("unexpected anyone permission: %+v, %s", grant, req.URL)
			}
			return response(200, `{"id":"anyoneWithLink"}`)
		default:
			t.Fatalf("unexpected request: %s", req.URL)
			return nil, nil
		}
	})})
	result, err := client.shareFolder(context.Background(), "team", ShareWithLink, []string{"ignored@example.test"})
	if err != nil || result.Granted != 1 || len(result.Failed) != 0 {
		t.Fatalf("unexpected link result: %+v, %v", result, err)
	}
}

func TestGoogleDriveSharingLimitsRecipientsToWorkspaceMembers(t *testing.T) {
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
	suffix := uuid.NewString()
	workspace := fixture.Workspace(t, "Drive team", "drive-team-"+suffix)
	workspaceID := util.MustParseUUID(workspace)
	adminEmail, memberEmail := "admin-"+suffix+"@example.test", "member-"+suffix+"@example.test"
	admin := fixture.User(t, "Admin", adminEmail)
	member := fixture.User(t, "Member", memberEmail)
	guest := fixture.User(t, "Guest", "guest-"+suffix+"@example.test")
	fixture.Member(t, workspace, admin, "admin")
	fixture.Member(t, workspace, member, "member")
	fixture.Member(t, workspace, guest, "guest")
	box, err := secretbox.New(bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := box.SealWithAAD([]byte("refresh"), credentialAAD(workspaceID, "refresh"))
	if err != nil {
		t.Fatal(err)
	}
	fixture.InsertNoID(t, "workspace_google_drive_connection", testutil.Cols{
		"workspace_id": workspace, "root_folder_id": "team", "root_folder_name": "Team", "refresh_token": sealed,
	}, "workspace_id = $1", workspace)
	var recipients []string
	service, err := NewWorkspaceService(pool, box, "app", "secret", "http://localhost/callback", &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.Method + " " + req.URL.Path {
			case "POST /token":
				return response(200, `{"access_token":"access","expires_in":3600}`)
			case "GET /drive/v3/files/team":
				return response(200, `{"id":"team","mimeType":"application/vnd.google-apps.folder","capabilities":{"canShare":true}}`)
			case "GET /drive/v3/files/team/permissions":
				return response(200, `{"permissions":[]}`)
			case "POST /drive/v3/files/team/permissions":
				var grant drivePermission
				if err := json.NewDecoder(req.Body).Decode(&grant); err != nil {
					t.Fatal(err)
				}
				recipients = append(recipients, grant.Email)
				return response(200, `{"id":"permission"}`)
			default:
				t.Fatalf("unexpected request: %s %s", req.Method, req.URL)
				return nil, nil
			}
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.ApplySharing(ctx, workspaceID, util.MustParseUUID(member), "team", ShareWithMembers); !errors.Is(err, ErrShareConnection) {
		t.Fatalf("member sharing error = %v", err)
	}
	if _, err := service.ApplySharing(ctx, workspaceID, util.MustParseUUID(admin), "other-root", ShareWithLink); !errors.Is(err, ErrShareConnection) {
		t.Fatalf("stale connection sharing error = %v", err)
	}
	result, err := service.ApplySharing(ctx, workspaceID, util.MustParseUUID(admin), "team", ShareWithMembers)
	if err != nil || result.Granted != 2 || !reflect.DeepEqual(recipients, []string{adminEmail, memberEmail}) {
		t.Fatalf("recipient scope = %v, result = %+v, error = %v", recipients, result, err)
	}
}
