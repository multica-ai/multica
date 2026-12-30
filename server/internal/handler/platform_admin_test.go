package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/featureflag"
)

func TestPlatformSettingsOverrideAndReset(t *testing.T) {
	ctx := t.Context()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := testHandler.Queries.WithTx(tx)
	h := &Handler{
		Queries: q,
		cfg: Config{
			DisableWorkspaceCreation:       true,
			WorkspaceCreationAllowedEmails: []string{"approved@example.test"},
		},
		FeatureFlags: WithPlatformFeatureFlags(q, nil),
	}
	router := chi.NewRouter()
	router.Patch("/{key}", h.UpdatePlatformSetting)
	update := func(key, value string, expected int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPatch, "/"+key, strings.NewReader(value))
		testutil.Call(t, router.ServeHTTP, req).Want(expected)
	}
	update(settingAllowWorkspaceCreation, `{"value":true}`, http.StatusNoContent)
	update(settingWorkspaceCreatorEmails, `{"value":[]}`, http.StatusNoContent)
	update(featureflags.PluginsV1, `{"value":true}`, http.StatusNoContent)
	if !h.FeatureFlags.IsEnabled(ctx, featureflags.PluginsV1, false) {
		t.Fatal("platform feature override was not applied to the runtime snapshot")
	}
	update(settingAllowWorkspaceCreation, `{"value":"true"}`, http.StatusBadRequest)
	update("jwt_secret", `{"value":true}`, http.StatusNotFound)
	update("docs_v1", `{"value":false}`, http.StatusNotFound)

	req := httptest.NewRequest(http.MethodGet, "/api/config", nil)
	var public AppConfig
	testutil.Call(t, h.GetConfig, req).Want(http.StatusOK).JSON(&public)
	if public.WorkspaceCreationDisabled || !public.FeatureFlags[featureflags.PluginsV1] {
		t.Fatalf("public config did not reflect overrides: %+v", public)
	}
	settings, err := h.loadPlatformSettings(ctx)
	if err != nil || !h.canCreateWorkspace(settings, "another@example.test") {
		t.Fatalf("explicit empty allowlist did not override deployment: %v", err)
	}

	update(settingAllowWorkspaceCreation, `{"value":null}`, http.StatusNoContent)
	update(settingWorkspaceCreatorEmails, `{"value":null}`, http.StatusNoContent)
	update(featureflags.PluginsV1, `{"value":null}`, http.StatusNoContent)
	if h.FeatureFlags.IsEnabled(ctx, featureflags.PluginsV1, false) {
		t.Fatal("reset platform feature override remained active in the runtime snapshot")
	}
	testutil.Call(t, h.GetConfig, req).Want(http.StatusOK).JSON(&public)
	if !public.WorkspaceCreationDisabled || public.FeatureFlags[featureflags.PluginsV1] {
		t.Fatalf("public config did not revert to deployment settings: %+v", public)
	}
	for _, key := range []string{settingAllowWorkspaceCreation, settingWorkspaceCreatorEmails, featureflags.PluginsV1} {
		raw, err := q.GetPlatformSetting(ctx, key)
		if err != nil || string(raw) != "null" {
			t.Fatalf("reset left an override for %s: %s, %v", key, raw, err)
		}
	}
}

func TestPlatformAdminGuardRequiresAllowlistedSession(t *testing.T) {
	t.Setenv("MULTICA_APP_URL", "http://localhost:3000")
	h := &Handler{Queries: testHandler.Queries}
	endpoint := h.RequirePlatformAdmin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	req := httptest.NewRequest(http.MethodGet, "/api/admin/settings", nil)
	req.Header.Set("X-User-ID", testUserID)
	// The fixture already owns a workspace. That membership grants no
	// deployment-level administration privileges.
	testutil.Call(t, endpoint.ServeHTTP, req).Want(http.StatusForbidden)
	h.cfg.PlatformAdminEmails = []string{strings.ToUpper(handlerTestEmail)}
	testutil.Call(t, endpoint.ServeHTTP, req).Want(http.StatusNoContent)
	req.Header.Set("X-Actor-Source", "task_token")
	testutil.Call(t, endpoint.ServeHTTP, req).Want(http.StatusForbidden)
}

func TestPlatformFlagOverridePrecedesEnvironment(t *testing.T) {
	t.Setenv("FF_PLUGINS_V1", "true")
	provider := featureflag.NewChainProvider(platformFlagProvider{}, featureflag.NewEnvProvider("FF_"))
	flags := featureflag.NewService(provider)
	ctx := t.Context()
	if !flags.IsEnabled(context.WithValue(ctx, platformSettingsContextKey{}, platformSettings{}), featureflags.PluginsV1, false) {
		t.Fatal("environment default was lost")
	}
	override := platformSettings{featureflags.PluginsV1: json.RawMessage("false")}
	decision := flags.Decision(context.WithValue(ctx, platformSettingsContextKey{}, override), featureflags.PluginsV1, true)
	if decision.Enabled || decision.Source != "platform" {
		t.Fatalf("explicit false did not override the environment: %+v", decision)
	}
}

func TestPlatformDeletedAccountsAreNotListedOrAssignmentTargets(t *testing.T) {
	suffix := uuid.NewString()
	liveID := dbfx.User(t, "Live account", "platform-live-"+suffix+"@example.test")
	deletedEmail := "platform-deleted-" + suffix + "@example.test"
	deletedID := dbfx.User(t, "Deleted account", deletedEmail, testutil.Cols{"deleted_at": testutil.Raw("now()")})
	h := &Handler{Queries: testHandler.Queries}
	var directory struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	req := httptest.NewRequest(http.MethodGet, "/api/admin/users?q="+suffix, nil)
	testutil.Call(t, h.ListPlatformUsers, req).Want(http.StatusOK).JSON(&directory)
	liveFound := false
	for _, user := range directory.Items {
		if user.ID == deletedID {
			t.Fatal("a deleted account was listed in the platform directory")
		}
		liveFound = liveFound || user.ID == liveID
	}
	if !liveFound {
		t.Fatal("the live account was missing from the platform directory")
	}
	testutil.Call(t, func(w http.ResponseWriter, r *http.Request) {
		if _, ok := h.platformAssignmentUser(w, r, deletedEmail); ok {
			w.WriteHeader(http.StatusNoContent)
		}
	}, httptest.NewRequest(http.MethodPost, "/api/admin/workspaces", nil)).Want(http.StatusNotFound)
}

func TestPlatformAssignmentRefusesWorkspacePendingDeletion(t *testing.T) {
	suffix := uuid.NewString()
	workspaceID := dbfx.Workspace(t, "Pending deletion", "platform-pending-"+suffix,
		testutil.Cols{"deletion_pending_at": testutil.Raw("now()")})
	email := "platform-joiner-" + suffix + "@example.test"
	userID := dbfx.User(t, "Joiner", email)
	h := &Handler{Queries: testHandler.Queries, TxStarter: testHandler.TxStarter}
	router := chi.NewRouter()
	router.Post("/{id}/members", h.AssignPlatformWorkspaceMember)
	req := testutil.WithHeaders(testutil.JSONRequest(http.MethodPost, "/"+workspaceID+"/members",
		map[string]string{"email": email}), "X-User-ID", testUserID)
	response := testutil.Call(t, router.ServeHTTP, req).Want(http.StatusConflict).Map()
	if response["code"] != workspaceDeletionPendingCode {
		t.Fatalf("assignment = %v, want %s", response, workspaceDeletionPendingCode)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM member WHERE workspace_id = $1 AND user_id = $2`, workspaceID, userID); n != 0 {
		t.Fatal("the user was assigned to a workspace pending deletion")
	}
}
