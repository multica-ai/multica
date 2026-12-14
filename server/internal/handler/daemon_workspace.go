package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/dbreader"
	"github.com/multica-ai/multica/server/internal/middleware"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type DaemonWorkspaceResponse struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// ConfigVersion changes whenever GET /api/daemon/workspaces/{id}/repos
	// may answer differently: the workspace's repos or settings, or the
	// server's extra git CA certificates. RuntimeProfilesVersion changes
	// whenever any runtime profile in the workspace is created, edited, or
	// deleted. A reconnecting daemon compares them with the versions it last
	// synced and skips the re-reads that would return what it already has.
	// Both are opaque; older daemons ignore them.
	ConfigVersion          string `json:"config_version"`
	RuntimeProfilesVersion string `json:"runtime_profiles_version"`
}

// ListDaemonWorkspaces returns the minimal workspace membership projection
// needed by local daemons. User-scoped PAT/JWT callers receive every workspace
// they belong to; workspace-scoped daemon tokens receive only their bound
// workspace. This reconciliation read is eventual-consistency safe: daemons
// repeat it on hints and timers, and downstream daemon APIs authorize their own
// requests instead of treating this response as an admission decision.
func (h *Handler) ListDaemonWorkspaces(w http.ResponseWriter, r *http.Request) {
	var resp []DaemonWorkspaceResponse
	if userID := requestUserID(r); userID != "" {
		rows, err := dbreader.Read(
			r.Context(),
			h.ReadSelector,
			dbreader.BusinessDaemonWorkspaces,
			dbreader.EventualConsistency,
			func(ctx context.Context, q *db.Queries) ([]db.ListDaemonWorkspacesRow, error) {
				return q.ListDaemonWorkspaces(ctx, parseUUID(userID))
			},
		)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to list daemon workspaces")
			return
		}
		boundWorkspaceID := ""
		if pat, ok := middleware.PersonalAccessTokenFromContext(r.Context()); ok && pat.WorkspaceID != "" {
			boundWorkspaceID = pat.WorkspaceID
		}
		resp = make([]DaemonWorkspaceResponse, 0, len(rows))
		for _, row := range rows {
			if boundWorkspaceID != "" && uuidToString(row.ID) != boundWorkspaceID {
				continue
			}
			resp = append(resp, h.daemonWorkspaceToResponse(row.ID, row.Name, row.UpdatedAt, row.RuntimeProfilesVersion))
		}
	} else {
		workspaceID := middleware.DaemonWorkspaceIDFromContext(r.Context())
		if workspaceID == "" {
			writeError(w, http.StatusUnauthorized, "daemon workspace identity required")
			return
		}
		row, err := dbreader.Read(
			r.Context(),
			h.ReadSelector,
			dbreader.BusinessDaemonWorkspaces,
			dbreader.EventualConsistency,
			func(ctx context.Context, q *db.Queries) (db.GetDaemonWorkspaceRow, error) {
				return q.GetDaemonWorkspace(ctx, parseUUID(workspaceID))
			},
		)
		if err != nil {
			writeError(w, http.StatusNotFound, "workspace not found")
			return
		}
		resp = []DaemonWorkspaceResponse{h.daemonWorkspaceToResponse(row.ID, row.Name, row.UpdatedAt, row.RuntimeProfilesVersion)}
	}

	etag := daemonWorkspacesETag(resp)
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("ETag", etag)
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) daemonWorkspaceToResponse(id pgtype.UUID, name string, updatedAt pgtype.Timestamptz, runtimeProfilesVersion string) DaemonWorkspaceResponse {
	return DaemonWorkspaceResponse{
		ID:                     uuidToString(id),
		Name:                   name,
		ConfigVersion:          daemonWorkspaceConfigVersion(updatedAt, h.cfg.GitExtraCACerts),
		RuntimeProfilesVersion: runtimeProfilesVersion,
	}
}

// daemonWorkspaceConfigVersion covers everything the daemon repos endpoint
// returns. Every write to a workspace's repos or settings bumps updated_at, so
// it stands in for both columns without reading them.
func daemonWorkspaceConfigVersion(updatedAt pgtype.Timestamptz, caCerts []byte) string {
	sum := sha256.New()
	sum.Write([]byte(strconv.FormatInt(updatedAt.Time.UnixMicro(), 10)))
	sum.Write([]byte{0})
	sum.Write(caCerts)
	return hex.EncodeToString(sum.Sum(nil)[:8])
}

func daemonWorkspacesETag(workspaces []DaemonWorkspaceResponse) string {
	data, _ := json.Marshal(workspaces)
	sum := sha256.Sum256(data)
	return fmt.Sprintf(`W/"%x"`, sum)
}
