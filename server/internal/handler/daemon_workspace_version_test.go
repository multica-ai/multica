package handler

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// The versions on GET /api/daemon/workspaces are what lets a reconnecting
// daemon skip re-reading repos/settings and runtime profiles (MUL-11124), so
// every write that changes what those endpoints return must move its version —
// and with it the ETag, or a 304 would hide the change.
func TestListDaemonWorkspaces_VersionsTrackConfigAndProfileWrites(t *testing.T) {
	ctx := context.Background()
	suffix := uuid.NewString()[:8]
	userID := dbfx.User(t, "daemon versions "+suffix, "daemon-versions-"+suffix+"@example.com")
	workspaceID := dbfx.Workspace(t, "daemon versions "+suffix, "daemon-versions-"+suffix)
	dbfx.Member(t, workspaceID, userID, "member")
	dbfx.Cleanup(t, `DELETE FROM runtime_profile WHERE workspace_id = $1`, workspaceID)

	type snapshot struct {
		ws   DaemonWorkspaceResponse
		etag string
	}
	list := func(step string) snapshot {
		t.Helper()
		req := newRequest(http.MethodGet, "/api/daemon/workspaces", nil)
		req.Header.Set("X-User-ID", userID)
		w := testutil.Call(t, testHandler.ListDaemonWorkspaces, req).Want(http.StatusOK)
		var got []DaemonWorkspaceResponse
		w.JSON(&got)
		for _, ws := range got {
			if ws.ID == workspaceID {
				if ws.ConfigVersion == "" || ws.RuntimeProfilesVersion == "" {
					t.Fatalf("%s: versions missing: %+v", step, ws)
				}
				return snapshot{ws: ws, etag: w.Header().Get("ETag")}
			}
		}
		t.Fatalf("%s: workspace %s not listed: %+v", step, workspaceID, got)
		return snapshot{}
	}
	expect := func(step string, before, after snapshot, configMoved, profilesMoved bool) {
		t.Helper()
		if moved := before.ws.ConfigVersion != after.ws.ConfigVersion; moved != configMoved {
			t.Errorf("%s: config_version moved = %v, want %v", step, moved, configMoved)
		}
		if moved := before.ws.RuntimeProfilesVersion != after.ws.RuntimeProfilesVersion; moved != profilesMoved {
			t.Errorf("%s: runtime_profiles_version moved = %v, want %v", step, moved, profilesMoved)
		}
		if (configMoved || profilesMoved) && before.etag == after.etag {
			t.Errorf("%s: ETag unchanged although a version moved", step)
		}
	}
	// updated_at has microsecond precision; keep consecutive writes apart.
	tick := func() { time.Sleep(2 * time.Millisecond) }

	initial := list("initial")
	if again := list("repeat"); again != initial {
		t.Fatalf("versions not stable without writes: %+v vs %+v", initial, again)
	}

	tick()
	if _, err := testHandler.Queries.UpdateWorkspace(ctx, db.UpdateWorkspaceParams{
		ID:       parseUUID(workspaceID),
		Settings: []byte(`{"co_authored_by_enabled":false}`),
	}); err != nil {
		t.Fatalf("update settings: %v", err)
	}
	afterSettings := list("settings")
	expect("settings write", initial, afterSettings, true, false)

	tick()
	if _, err := testHandler.Queries.UpdateWorkspace(ctx, db.UpdateWorkspaceParams{
		ID:    parseUUID(workspaceID),
		Repos: []byte(`[{"url":"https://example.com/a.git"}]`),
	}); err != nil {
		t.Fatalf("update repos: %v", err)
	}
	afterRepos := list("repos")
	expect("repos write", afterSettings, afterRepos, true, false)

	var profileID string
	dbfx.QueryRow(t, `
		INSERT INTO runtime_profile (workspace_id, display_name, protocol_family, command_name, created_by)
		VALUES ($1, 'Versioned', 'codex', 'versioned-codex', $2)
		RETURNING id
	`, workspaceID, userID).Scan(&profileID)
	afterCreate := list("profile create")
	expect("profile create", afterRepos, afterCreate, false, true)

	tick()
	if _, err := testHandler.Queries.UpdateRuntimeProfile(ctx, db.UpdateRuntimeProfileParams{
		ID:          parseUUID(profileID),
		WorkspaceID: parseUUID(workspaceID),
		Enabled:     pgtype.Bool{Bool: false, Valid: true},
	}); err != nil {
		t.Fatalf("disable profile: %v", err)
	}
	afterDisable := list("profile disable")
	expect("profile disable", afterCreate, afterDisable, false, true)

	if err := testHandler.Queries.DeleteRuntimeProfile(ctx, db.DeleteRuntimeProfileParams{
		ID:          parseUUID(profileID),
		WorkspaceID: parseUUID(workspaceID),
	}); err != nil {
		t.Fatalf("delete profile: %v", err)
	}
	afterDelete := list("profile delete")
	expect("profile delete", afterDisable, afterDelete, false, true)

	// Workspace-scoped daemon tokens read the same versions.
	w := testutil.Call(t, testHandler.ListDaemonWorkspaces,
		newDaemonTokenRequest(http.MethodGet, "/api/daemon/workspaces", nil, workspaceID, "daemon-versions-"+suffix)).Want(http.StatusOK)
	var scoped []DaemonWorkspaceResponse
	w.JSON(&scoped)
	if len(scoped) != 1 || scoped[0] != afterDelete.ws {
		t.Fatalf("daemon-token listing = %+v, want %+v", scoped, afterDelete.ws)
	}
}

// The repos endpoint also returns the server's extra git CA certificates, so
// they are part of the config version.
func TestDaemonWorkspaceConfigVersionCoversCACerts(t *testing.T) {
	updatedAt := pgtype.Timestamptz{Time: time.Unix(1700000000, 123456000), Valid: true}
	base := daemonWorkspaceConfigVersion(updatedAt, nil)
	if base != daemonWorkspaceConfigVersion(updatedAt, nil) {
		t.Fatal("config version is not deterministic")
	}
	if base == daemonWorkspaceConfigVersion(updatedAt, []byte("-----BEGIN CERTIFICATE-----")) {
		t.Error("config version ignores CA certificates")
	}
	later := pgtype.Timestamptz{Time: updatedAt.Time.Add(time.Microsecond), Valid: true}
	if base == daemonWorkspaceConfigVersion(later, nil) {
		t.Error("config version ignores a one-microsecond updated_at change")
	}
}
