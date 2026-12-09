package googledrive

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type workspaceTestDB struct {
	db.DBTX
	exec     func(string, ...any) (pgconn.CommandTag, error)
	queryRow func(string, ...any) pgx.Row
}

func (d workspaceTestDB) Exec(_ context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	return d.exec(query, args...)
}

func (d workspaceTestDB) QueryRow(_ context.Context, query string, args ...any) pgx.Row {
	return d.queryRow(query, args...)
}

type testRow func(...any) error

func (r testRow) Scan(dest ...any) error { return r(dest...) }

func TestGoogleDriveWorkspaceAuthorization(t *testing.T) {
	ctx := context.Background()
	workspaceID := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	adminID := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	otherAdmin := pgtype.UUID{Bytes: [16]byte{3}, Valid: true}
	box, err := secretbox.New(bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	var pendingState, sealedVerifier, sealedRefresh []byte
	var claimed bool
	writable := true
	store := workspaceTestDB{
		exec: func(query string, args ...any) (pgconn.CommandTag, error) {
			if args[0] != workspaceID {
				t.Fatalf("unexpected workspace scope: %v", args[0])
			}
			switch {
			case strings.Contains(query, "INSERT INTO"):
				pendingState, sealedVerifier = args[1].([]byte), args[3].([]byte)
				claimed = false
				if args[2] != adminID || args[4] != "team-folder" {
					t.Fatalf("connection attempt stored wrong actor or folder")
				}
				return pgconn.NewCommandTag("INSERT 0 1"), nil
			case strings.Contains(query, "refresh_token ="):
				if args[1] != adminID || args[3] != "team-folder" || args[5] != "shared-drive" || args[7] != "drive-owner@example.test" {
					t.Fatalf("connection persisted wrong actor or folder")
				}
				sealedRefresh = args[6].([]byte)
				return pgconn.NewCommandTag("UPDATE 1"), nil
			default:
				return pgconn.CommandTag{}, fmt.Errorf("unexpected statement: %s", query)
			}
		},
		queryRow: func(query string, args ...any) pgx.Row {
			return testRow(func(dest ...any) error {
				if args[0] != workspaceID || args[1] != adminID || !bytes.Equal(pendingState, args[2].([]byte)) || claimed {
					return pgx.ErrNoRows
				}
				if !strings.Contains(query, "NOT pending_claimed") {
					t.Error("OAuth state claim must reject replay")
				}
				claimed = true
				*dest[0].(*[]byte) = sealedVerifier
				*dest[1].(*string) = "team-folder"
				return nil
			})
		},
	}
	service, err := NewWorkspaceService(store, box, "app", "secret", "https://multica.test/google-drive/callback", nil)
	if err != nil {
		t.Fatal(err)
	}
	service.httpClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Host {
		case "oauth2.googleapis.com":
			return response(200, `{"access_token":"access","refresh_token":"offline-token","expires_in":3600}`)
		case "www.googleapis.com":
			if req.Header.Get("Authorization") != "Bearer access" {
				t.Fatal("Drive metadata used the wrong authorization")
			}
			if req.URL.Path == "/drive/v3/about" && req.URL.Query().Get("fields") == "user(emailAddress)" {
				return response(200, `{"user":{"emailAddress":"drive-owner@example.test"}}`)
			}
			if req.URL.Path != "/drive/v3/files/team-folder" {
				t.Errorf("unexpected Drive path: %s", req.URL.Path)
			}
			return response(200, fmt.Sprintf(`{"id":"team-folder","name":"Team","driveId":"shared-drive","mimeType":"application/vnd.google-apps.folder","capabilities":{"canAddChildren":%t}}`, writable))
		default:
			return nil, fmt.Errorf("unexpected URL: %s", req.URL)
		}
	})}
	location, err := service.Begin(ctx, workspaceID, adminID, "https://drive.google.com/drive/u/0/folders/team-folder")
	if err != nil {
		t.Fatal(err)
	}
	authURL, err := url.Parse(location)
	if err != nil {
		t.Fatal(err)
	}
	state := authURL.Query().Get("state")
	if bytes.Contains(pendingState, []byte(state)) || len(pendingState) != 32 {
		t.Fatal("OAuth state should be stored as a digest")
	}
	if _, err := service.Complete(ctx, workspaceID, otherAdmin, state, "code"); !errors.Is(err, ErrExpiredConnectionAttempt) {
		t.Fatalf("cross-admin OAuth completion error = %v", err)
	}
	got, err := service.Complete(ctx, workspaceID, adminID, state, "code")
	if err != nil || !got.Connected || got.RootFolderID != "team-folder" || got.AccountEmail != "drive-owner@example.test" {
		t.Fatalf("OAuth completion = %+v, %v", got, err)
	}
	plaintext, err := box.OpenWithAAD(sealedRefresh, credentialAAD(workspaceID, "refresh"))
	if err != nil || string(plaintext) != "offline-token" {
		t.Fatal("refresh token should be sealed with its workspace context")
	}
	if _, err := box.OpenWithAAD(sealedRefresh, credentialAAD(otherAdmin, "refresh")); err == nil {
		t.Fatal("another workspace must not be able to open the token")
	}
	if _, err := service.Complete(ctx, workspaceID, adminID, state, "code"); !errors.Is(err, ErrExpiredConnectionAttempt) {
		t.Fatalf("OAuth state replay error = %v", err)
	}

	writable = false
	savedToken := bytes.Clone(sealedRefresh)
	location, err = service.Begin(ctx, workspaceID, adminID, "team-folder")
	if err != nil {
		t.Fatal(err)
	}
	authURL, err = url.Parse(location)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Complete(ctx, workspaceID, adminID, authURL.Query().Get("state"), "code"); !errors.Is(err, ErrFolderAccess) {
		t.Fatalf("authorization for a read-only folder = %v", err)
	}
	if !bytes.Equal(sealedRefresh, savedToken) {
		t.Fatal("a read-only folder replaced the stored Drive credentials")
	}
}
