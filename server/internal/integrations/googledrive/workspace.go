package googledrive

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

var (
	ErrInvalidFolderID          = errors.New("enter a Google Drive folder URL or folder ID")
	ErrExpiredConnectionAttempt = errors.New("the Google Drive connection attempt has expired or was replaced")
	ErrAuthorization            = errors.New("Google Drive authorization failed")
	ErrReauthorizationRequired  = errors.New("Google Drive authorization expired or was revoked. Reconnect Google Drive in Workspace Settings")
	ErrFolderAccess             = errors.New("Google Drive could not open the selected folder with write access. Check the folder URL or ID and make sure the connected Google account can edit it")
	folderIDPattern             = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,200}$`)
)

const workspaceScope = "https://www.googleapis.com/auth/drive"

type WorkspaceConnection struct {
	Available      bool   `json:"available"`
	Connected      bool   `json:"connected"`
	RootFolderID   string `json:"root_folder_id,omitempty"`
	RootFolderName string `json:"root_folder_name,omitempty"`
	AccountEmail   string `json:"account_email,omitempty"`
}

type WorkspaceService struct {
	db         db.DBTX
	box        *secretbox.Box
	oauth      OAuth
	httpClient *http.Client
}

func NewWorkspaceService(database db.DBTX, box *secretbox.Box, clientID, clientSecret, redirectURI string, httpClient *http.Client) (*WorkspaceService, error) {
	parsed, err := url.Parse(redirectURI)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" || parsed.RawQuery != "" ||
		(parsed.Scheme != "https" && !(parsed.Scheme == "http" && (parsed.Hostname() == "localhost" || parsed.Hostname() == "127.0.0.1"))) ||
		clientID == "" || clientSecret == "" || box == nil {
		return nil, errors.New("Google Drive requires application credentials, an encryption key and an HTTPS or loopback callback URL")
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 20 * time.Second}
	}
	return &WorkspaceService{
		db:         database,
		box:        box,
		oauth:      OAuth{ClientID: clientID, ClientSecret: clientSecret, RedirectURI: redirectURI, Scope: workspaceScope},
		httpClient: httpClient,
	}, nil
}

func folderID(input string) (string, error) {
	input = strings.TrimSpace(input)
	if folderIDPattern.MatchString(input) && input != "root" {
		return input, nil
	}
	parsed, err := url.Parse(input)
	if err == nil && parsed.Scheme == "https" && parsed.Host == "drive.google.com" && parsed.User == nil {
		segments := strings.Split(strings.Trim(parsed.Path, "/"), "/")
		if len(segments) >= 3 && segments[0] == "drive" && segments[len(segments)-2] == "folders" {
			id := segments[len(segments)-1]
			if id != "root" && folderIDPattern.MatchString(id) {
				return id, nil
			}
		}
	}
	return "", ErrInvalidFolderID
}

func randomOAuthValue() (string, error) {
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf[:]), nil
}

func credentialAAD(workspaceID pgtype.UUID, purpose string) []byte {
	return fmt.Appendf(nil, "google-drive/%s/%x", purpose, workspaceID.Bytes)
}

func (s *WorkspaceService) Status(ctx context.Context, workspaceID pgtype.UUID) (WorkspaceConnection, error) {
	result := WorkspaceConnection{Available: true}
	err := s.db.QueryRow(ctx, `
SELECT COALESCE(root_folder_id, ''), COALESCE(root_folder_name, ''), refresh_token IS NOT NULL, COALESCE(account_email, '')
FROM workspace_google_drive_connection WHERE workspace_id = $1
`, workspaceID).Scan(&result.RootFolderID, &result.RootFolderName, &result.Connected, &result.AccountEmail)
	if errors.Is(err, pgx.ErrNoRows) {
		return result, nil
	}
	return result, err
}

// Begin binds each OAuth attempt to the initiating human and workspace. Starting
// another attempt replaces the pending state while preserving an active grant.
func (s *WorkspaceService) Begin(ctx context.Context, workspaceID, actorID pgtype.UUID, folder string) (string, error) {
	id, err := folderID(folder)
	if err != nil {
		return "", err
	}
	state, err := randomOAuthValue()
	if err != nil {
		return "", err
	}
	verifier, err := randomOAuthValue()
	if err != nil {
		return "", err
	}
	sealed, err := s.box.SealWithAAD([]byte(verifier), credentialAAD(workspaceID, "pkce"))
	if err != nil {
		return "", err
	}
	location, err := s.oauth.AuthorizationURL(state, verifier)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256([]byte(state))
	tag, err := s.db.Exec(ctx, `
WITH active_workspace AS (
	SELECT id FROM workspace WHERE id = $1 AND deletion_pending_at IS NULL FOR KEY SHARE
)
INSERT INTO workspace_google_drive_connection
	(workspace_id, pending_state, pending_actor_id, pending_verifier, pending_folder_id, pending_expires_at)
SELECT id, $2, $3, $4, $5, now() + interval '10 minutes' FROM active_workspace
ON CONFLICT (workspace_id) DO UPDATE SET
	pending_state = EXCLUDED.pending_state, pending_actor_id = EXCLUDED.pending_actor_id,
	pending_verifier = EXCLUDED.pending_verifier, pending_folder_id = EXCLUDED.pending_folder_id,
	pending_expires_at = EXCLUDED.pending_expires_at, pending_claimed = false
`, workspaceID, digest[:], actorID, sealed, id)
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() != 1 {
		return "", ErrExpiredConnectionAttempt
	}
	return location, nil
}

func (s *WorkspaceService) Complete(ctx context.Context, workspaceID, actorID pgtype.UUID, state, code string) (WorkspaceConnection, error) {
	if len(state) != 43 || code == "" || len(code) > 4096 {
		return WorkspaceConnection{}, ErrExpiredConnectionAttempt
	}
	digest := sha256.Sum256([]byte(state))
	var verifier []byte
	var rootID string
	err := s.db.QueryRow(ctx, `
UPDATE workspace_google_drive_connection SET pending_claimed = true
WHERE workspace_id = $1 AND pending_actor_id = $2 AND pending_state = $3
	AND pending_expires_at > now() AND NOT pending_claimed
RETURNING pending_verifier, pending_folder_id
`, workspaceID, actorID, digest[:]).Scan(&verifier, &rootID)
	if errors.Is(err, pgx.ErrNoRows) {
		return WorkspaceConnection{}, ErrExpiredConnectionAttempt
	}
	if err != nil {
		return WorkspaceConnection{}, err
	}
	plaintext, err := s.box.OpenWithAAD(verifier, credentialAAD(workspaceID, "pkce"))
	if err != nil {
		return WorkspaceConnection{}, err
	}
	token, err := s.oauth.Exchange(ctx, s.httpClient, code, string(plaintext))
	if err != nil {
		return WorkspaceConnection{}, fmt.Errorf("%w: %w", ErrAuthorization, err)
	}
	client := &Client{httpClient: s.httpClient, accessToken: token.AccessToken}
	folder, err := client.WritableFolder(ctx, rootID)
	if err != nil {
		return WorkspaceConnection{}, fmt.Errorf("%w: %w", ErrFolderAccess, err)
	}
	accountEmail, err := client.AccountEmail(ctx)
	if err != nil {
		return WorkspaceConnection{}, fmt.Errorf("%w: %w", ErrAuthorization, err)
	}
	sealedToken, err := s.box.SealWithAAD([]byte(token.RefreshToken), credentialAAD(workspaceID, "refresh"))
	if err != nil {
		return WorkspaceConnection{}, err
	}
	tag, err := s.db.Exec(ctx, `
UPDATE workspace_google_drive_connection SET
	root_folder_id = $4, root_folder_name = $5, shared_drive_id = $6, refresh_token = $7, account_email = $8,
	pending_state = NULL, pending_actor_id = NULL, pending_verifier = NULL,
	pending_folder_id = NULL, pending_expires_at = NULL, pending_claimed = false
WHERE workspace_id = $1 AND pending_actor_id = $2 AND pending_state = $3 AND pending_claimed
	AND EXISTS (SELECT 1 FROM member WHERE workspace_id = $1 AND user_id = $2 AND role IN ('owner', 'admin'))
`, workspaceID, actorID, digest[:], folder.ID, folder.Name, folder.DriveID, sealedToken, accountEmail)
	if err != nil {
		return WorkspaceConnection{}, err
	}
	if tag.RowsAffected() != 1 {
		return WorkspaceConnection{}, ErrExpiredConnectionAttempt
	}
	return WorkspaceConnection{Available: true, Connected: true, RootFolderID: folder.ID, RootFolderName: folder.Name, AccountEmail: accountEmail}, nil
}

func (s *WorkspaceService) Disconnect(ctx context.Context, workspaceID pgtype.UUID) error {
	_, err := s.db.Exec(ctx, "DELETE FROM workspace_google_drive_connection WHERE workspace_id = $1", workspaceID)
	return err
}
