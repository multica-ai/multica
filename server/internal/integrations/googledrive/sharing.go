package googledrive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

const (
	ShareWithMembers = "members"
	ShareWithLink    = "link"
)

var (
	ErrShareMode       = errors.New("choose Workspace members or anyone with the link")
	ErrShareConnection = errors.New("the Google Drive connection changed; reload settings and try again")
	ErrShareBusy       = errors.New("another sharing request is in progress for this folder")
	ErrSharePolicy     = errors.New("Google Drive could not change sharing for this folder. Check the connected account and Drive sharing policy")
)

type SharingResult struct {
	Granted   int      `json:"granted"`
	Unchanged int      `json:"unchanged"`
	Failed    []string `json:"failed"`
}

type drivePermission struct {
	ID                 string `json:"id"`
	Type               string `json:"type"`
	Role               string `json:"role"`
	Email              string `json:"emailAddress"`
	Deleted            bool   `json:"deleted"`
	View               string `json:"view"`
	AllowFileDiscovery bool   `json:"allowFileDiscovery"`
	PermissionDetails  []struct {
		Inherited bool `json:"inherited"`
	} `json:"permissionDetails"`
}

func (s *WorkspaceService) ApplySharing(ctx context.Context, workspaceID, actorID pgtype.UUID, expectedRoot, mode string) (SharingResult, error) {
	if mode != ShareWithMembers && mode != ShareWithLink {
		return SharingResult{}, ErrShareMode
	}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	client, rootID, err := s.WorkspaceClient(ctx, workspaceID)
	if err != nil {
		return SharingResult{}, err
	}
	if expectedRoot == "" || rootID != expectedRoot {
		return SharingResult{}, ErrShareConnection
	}
	// Google applies permission mutations one at a time per folder, including
	// across Workspaces that point to the same Drive folder.
	beginner, ok := s.db.(interface {
		Begin(context.Context) (pgx.Tx, error)
	})
	if !ok {
		return SharingResult{}, errors.New("Google Drive sharing requires transaction support")
	}
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return SharingResult{}, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	var locked bool
	if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended($1, 0))`, "google-drive-sharing:"+rootID).Scan(&locked); err != nil {
		return SharingResult{}, err
	}
	if !locked {
		return SharingResult{}, ErrShareBusy
	}
	var authorizedRoot string
	err = tx.QueryRow(ctx, `
SELECT c.root_folder_id
FROM workspace_google_drive_connection c
JOIN workspace w ON w.id = c.workspace_id AND w.deletion_pending_at IS NULL
JOIN member m ON m.workspace_id = c.workspace_id AND m.user_id = $2 AND m.role IN ('owner', 'admin')
WHERE c.workspace_id = $1 AND c.root_folder_id = $3 AND c.refresh_token IS NOT NULL
FOR UPDATE OF c
`, workspaceID, actorID, rootID).Scan(&authorizedRoot)
	if errors.Is(err, pgx.ErrNoRows) {
		return SharingResult{}, ErrShareConnection
	}
	if err != nil {
		return SharingResult{}, err
	}
	var emails []string
	if mode == ShareWithMembers {
		rows, err := tx.Query(ctx, `
SELECT DISTINCT lower(btrim(u.email)) AS email
FROM member m JOIN "user" u ON u.id = m.user_id
WHERE m.workspace_id = $1 AND m.role IN ('owner', 'admin', 'member')
	AND u.deleted_at IS NULL AND btrim(u.email) <> ''
ORDER BY email
`, workspaceID)
		if err != nil {
			return SharingResult{}, err
		}
		emails, err = pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return SharingResult{}, err
		}
	}
	// The read lock and advisory lock only protect this operation. All sharing
	// changes are in Drive and survive a partial result or a cancelled request.
	return client.shareFolder(ctx, authorizedRoot, mode, emails)
}

func (c *Client) shareFolder(ctx context.Context, rootID, mode string, emails []string) (SharingResult, error) {
	result := SharingResult{Failed: []string{}}
	folder, err := c.GetFile(ctx, rootID)
	if err != nil || folder.ID != rootID || folder.MIMEType != folderMIME || folder.Trashed || !folder.Capabilities.CanShare {
		return result, ErrSharePolicy
	}
	endpoint := "/drive/v3/files/" + url.PathEscape(rootID) + "/permissions"
	permissions, err := c.listPermissions(ctx, endpoint)
	if err != nil {
		return result, ErrSharePolicy
	}
	if mode == ShareWithLink {
		changed, err := c.ensureWriter(ctx, endpoint, permissions, "anyone", "")
		if err != nil {
			return result, ErrSharePolicy
		}
		if changed {
			result.Granted++
		} else {
			result.Unchanged++
		}
		return result, nil
	}
	for i, email := range emails {
		if ctx.Err() != nil {
			result.Failed = append(result.Failed, emails[i:]...)
			break
		}
		changed, err := c.ensureWriter(ctx, endpoint, permissions, "user", email)
		switch {
		case err != nil:
			result.Failed = append(result.Failed, email)
		case changed:
			result.Granted++
		default:
			result.Unchanged++
		}
	}
	return result, nil
}

func (c *Client) listPermissions(ctx context.Context, endpoint string) ([]drivePermission, error) {
	query := url.Values{
		"supportsAllDrives": {"true"}, "pageSize": {"100"},
		"fields": {"nextPageToken,permissions(id,type,role,emailAddress,deleted,view,allowFileDiscovery,permissionDetails(inherited))"},
	}
	var permissions []drivePermission
	for {
		var page struct {
			Next        string            `json:"nextPageToken"`
			Permissions []drivePermission `json:"permissions"`
		}
		if err := c.json(ctx, http.MethodGet, endpoint, query, "", nil, 0, &page); err != nil {
			return nil, err
		}
		permissions = append(permissions, page.Permissions...)
		if page.Next == "" {
			return permissions, nil
		}
		query.Set("pageToken", page.Next)
	}
}

func (c *Client) ensureWriter(ctx context.Context, endpoint string, existing []drivePermission, kind, email string) (bool, error) {
	var editableID string
	for _, permission := range existing {
		if permission.Deleted || permission.View != "" || permission.Type != kind ||
			(kind == "user" && !strings.EqualFold(permission.Email, email)) {
			continue
		}
		switch permission.Role {
		case "owner", "organizer", "fileOrganizer", "writer":
			return false, nil
		}
		if len(permission.PermissionDetails) == 0 {
			editableID = permission.ID
		}
		for _, detail := range permission.PermissionDetails {
			if !detail.Inherited {
				editableID = permission.ID
			}
		}
	}
	query := url.Values{"supportsAllDrives": {"true"}, "fields": {"id"}}
	metadata := map[string]any{"role": "writer"}
	if kind == "anyone" {
		metadata["allowFileDiscovery"] = false
	}
	method := http.MethodPatch
	if editableID != "" {
		endpoint += "/" + url.PathEscape(editableID)
	} else {
		method = http.MethodPost
		metadata["type"] = kind
		if kind == "user" {
			metadata["emailAddress"] = email
			query.Set("sendNotificationEmail", "true")
		}
	}
	body, err := json.Marshal(metadata)
	if err != nil {
		return false, err
	}
	var updated struct {
		ID string `json:"id"`
	}
	err = c.json(ctx, method, endpoint, query, "application/json", bytes.NewReader(body), int64(len(body)), &updated)
	return err == nil, err
}
