package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func githubBindingWorkspaces(t *testing.T, installationID int64) []string {
	t.Helper()
	rows, err := testHandler.Queries.ListGitHubInstallationsByInstallationID(t.Context(), installationID)
	if err != nil {
		t.Fatal(err)
	}
	workspaces := make([]string, 0, len(rows))
	for _, row := range rows {
		workspaces = append(workspaces, uuidToString(row.WorkspaceID))
	}
	return workspaces
}

func testGitHubGrant(t *testing.T, workspaceID string, expiresAt time.Time, installationIDs ...int64) string {
	t.Helper()
	grant := githubInstallGrant{WorkspaceID: workspaceID, ConnectionID: "1700000000-test", ExpiresAt: expiresAt.Unix()}
	for _, id := range installationIDs {
		grant.Installations = append(grant.Installations, githubGrantInstallation{ID: id, Login: fmt.Sprintf("acct-%d", id), Type: "Organization"})
	}
	token, err := signGitHubInstallGrant(grant)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

// confirmGitHubGrant mounts the endpoint behind the same middleware as
// production and confirms as userID.
func confirmGitHubGrant(t *testing.T, workspaceID, userID, grant string, installationID int64, header ...string) *httptest.ResponseRecorder {
	t.Helper()
	router := chi.NewRouter()
	router.Route("/api/workspaces/{id}", func(r chi.Router) {
		r.Use(middleware.RequireWorkspaceRoleFromURL(testHandler.Queries, "id", "owner", "admin"))
		r.Use(RequireHumanActor)
		r.Post("/github/installations", testHandler.BindGitHubInstallation)
	})
	req := newRequest(http.MethodPost, "/api/workspaces/"+workspaceID+"/github/installations",
		bindGitHubInstallationRequest{Grant: grant, InstallationID: installationID})
	req.Header.Set("X-User-ID", userID)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func githubCallback(t *testing.T, query string) *url.URL {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/github/setup?"+query, nil)
	rec := testutil.Call(t, testHandler.GitHubSetupCallback, req).Want(http.StatusFound)
	location, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return location
}

// The public callback returns a grant and writes nothing; the binding appears
// only once an admin confirms it, and names that admin.
func TestGitHubInstallIsConnectedOnlyByConfirmation(t *testing.T) {
	t.Setenv("GITHUB_WEBHOOK_SECRET", "grant-test-secret")
	t.Setenv("FRONTEND_ORIGIN", "https://app.multica.test")
	t.Setenv("GITHUB_APP_ID", "")
	t.Setenv("GITHUB_APP_PRIVATE_KEY", "")
	for _, desktop := range []bool{false, true} {
		t.Run(fmt.Sprintf("desktop=%v", desktop), func(t *testing.T) {
			installationID := time.Now().UnixNano()
			slug := fmt.Sprintf("grant-%d", installationID)
			workspaceID := dbfx.Workspace(t, "Grant", slug)
			dbfx.Member(t, workspaceID, testUserID, "admin")
			stubGitHubOwnership(t, func(w http.ResponseWriter, r *http.Request) {
				if !serveGitHubOwnership(t, w, r, installationID) {
					writeJSON(w, http.StatusOK, map[string]any{"account": map[string]any{"login": "example-org", "type": "Organization", "avatar_url": "https://example.com/a.png"}})
				}
			})
			state, err := signGitHubState(workspaceID, desktop)
			if err != nil {
				t.Fatal(err)
			}
			location := githubCallback(t, fmt.Sprintf("installation_id=%d&code=valid-code&state=%s", installationID, url.QueryEscape(state)))
			if got := githubBindingWorkspaces(t, installationID); len(got) != 0 {
				t.Fatalf("callback created bindings for %v", got)
			}
			settingsPath := "/" + slug + "/settings"
			if desktop {
				if location.Path != "/apps/return" || location.Query().Get("return_to") != settingsPath+"?tab=code" {
					t.Fatalf("desktop callback = %s", location)
				}
			} else if location.Path != settingsPath || location.Query().Get("tab") != "code" {
				t.Fatalf("web callback = %s", location)
			}

			grant := location.Query().Get("github_grant")
			connectionID := strings.Split(state, ".")[1]
			published := make(chan events.Event, 1)
			testHandler.Bus.Subscribe(protocol.EventGitHubInstallationCreated, func(e events.Event) {
				if e.WorkspaceID == workspaceID {
					published <- e
				}
			})
			rec := confirmGitHubGrant(t, workspaceID, testUserID, grant, installationID)
			if rec.Code != http.StatusCreated {
				t.Fatalf("confirm = %d %s", rec.Code, rec.Body)
			}
			rows, err := testHandler.Queries.ListGitHubInstallationsByInstallationID(t.Context(), installationID)
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) != 1 || uuidToString(rows[0].WorkspaceID) != workspaceID || rows[0].AccountLogin != "example-org" || uuidToString(rows[0].ConnectedByID) != testUserID {
				t.Fatalf("bindings = %+v", rows)
			}
			event := <-published
			payload, err := json.Marshal(event.Payload)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(payload), connectionID) || strings.Contains(string(payload), grant) {
				t.Fatalf("event payload = %s", payload)
			}
		})
	}
}

func TestBindGitHubInstallationRequiresHumanAdmin(t *testing.T) {
	t.Setenv("GITHUB_WEBHOOK_SECRET", "grant-test-secret")
	installationID := time.Now().UnixNano()
	workspaceID := dbfx.Workspace(t, "Grant roles", fmt.Sprintf("grant-roles-%d", installationID))
	member := dbfx.User(t, "Member", fmt.Sprintf("grant-member-%d@multica.test", installationID))
	admin := dbfx.User(t, "Admin", fmt.Sprintf("grant-admin-%d@multica.test", installationID))
	outsider := dbfx.User(t, "Outsider", fmt.Sprintf("grant-outsider-%d@multica.test", installationID))
	dbfx.Member(t, workspaceID, member, "member")
	dbfx.Member(t, workspaceID, admin, "admin")
	grant := testGitHubGrant(t, workspaceID, time.Now().Add(time.Minute), installationID)

	for _, tc := range []struct {
		name, userID string
		header       []string
		want         int
	}{
		{"signed out", "", nil, http.StatusUnauthorized},
		{"non-member", outsider, nil, http.StatusNotFound},
		{"member", member, nil, http.StatusForbidden},
		{"agent of an admin", admin, []string{"X-Actor-Source", "task_token"}, http.StatusForbidden},
	} {
		rec := confirmGitHubGrant(t, workspaceID, tc.userID, grant, installationID, tc.header...)
		if rec.Code != tc.want {
			t.Errorf("%s confirm = %d %s, want %d", tc.name, rec.Code, rec.Body, tc.want)
		}
		if got := githubBindingWorkspaces(t, installationID); len(got) != 0 {
			t.Fatalf("%s created bindings for %v", tc.name, got)
		}
	}
}

func TestBindGitHubInstallationRejectsInvalidGrants(t *testing.T) {
	t.Setenv("GITHUB_WEBHOOK_SECRET", "grant-test-secret")
	installationID := time.Now().UnixNano()
	workspaceID := dbfx.Workspace(t, "Grant B", fmt.Sprintf("grant-b-%d", installationID))
	otherID := dbfx.Workspace(t, "Grant A", fmt.Sprintf("grant-a-%d", installationID))
	dbfx.Member(t, workspaceID, testUserID, "owner")
	dbfx.Member(t, otherID, testUserID, "owner")
	later := time.Now().Add(time.Minute)
	valid := testGitHubGrant(t, workspaceID, later, installationID)
	validPayload, validSignature, _ := strings.Cut(valid, ".")
	otherPayload, _, _ := strings.Cut(testGitHubGrant(t, workspaceID, later, installationID+1), ".")
	state, err := signState(workspaceID)
	if err != nil {
		t.Fatal(err)
	}
	unscoped, err := signGitHubStatePayload(validPayload)
	if err != nil {
		t.Fatal(err)
	}

	for name, grant := range map[string]string{
		"other workspace":       testGitHubGrant(t, otherID, later, installationID),
		"expired":               testGitHubGrant(t, workspaceID, time.Now().Add(-time.Second), installationID),
		"another installation":  testGitHubGrant(t, workspaceID, later, installationID+1),
		"replaced payload":      otherPayload + "." + validSignature,
		"truncated signature":   valid[:len(valid)-1],
		"connect state":         state,
		"signed without prefix": unscoped,
		"empty":                 "",
	} {
		rec := confirmGitHubGrant(t, workspaceID, testUserID, grant, installationID)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "github_grant_invalid") {
			t.Errorf("%s = %d %s", name, rec.Code, rec.Body)
		}
	}
	if got := githubBindingWorkspaces(t, installationID); len(got) != 0 {
		t.Fatalf("invalid grants created bindings for %v", got)
	}
}

// Scenario of #12695 and #6280: GitHub sends no code for an App that is already
// installed, so the callback asks for it once and then offers the installation.
func TestGitHubSetupWithoutCodeConnectsSecondWorkspace(t *testing.T) {
	t.Setenv("GITHUB_WEBHOOK_SECRET", "grant-test-secret")
	t.Setenv("GITHUB_APP_ID", "")
	t.Setenv("GITHUB_APP_PRIVATE_KEY", "")
	installationID := time.Now().UnixNano()
	firstID := dbfx.Workspace(t, "First", fmt.Sprintf("grant-first-%d", installationID))
	secondID := dbfx.Workspace(t, "Second", fmt.Sprintf("grant-second-%d", installationID))
	dbfx.Member(t, secondID, testUserID, "owner")
	firstRow := dbfx.Insert(t, "github_installation", testutil.Cols{
		"workspace_id": firstID, "installation_id": installationID,
		"account_login": "shared-org", "account_type": "Organization",
	})
	stubGitHubOwnership(t, func(w http.ResponseWriter, r *http.Request) {
		if !serveGitHubOwnership(t, w, r, installationID) {
			http.NotFound(w, r)
		}
	})
	state, err := signState(secondID)
	if err != nil {
		t.Fatal(err)
	}
	authorize := githubCallback(t, fmt.Sprintf("installation_id=%d&setup_action=update&state=%s", installationID, url.QueryEscape(state)))
	if authorize.Path != "/login/oauth/authorize" || authorize.Query().Get("client_id") != "test-client" {
		t.Fatalf("callback without a code = %s, want GitHub authorization", authorize)
	}
	resumed := url.QueryEscape(authorize.Query().Get("state"))
	if again := githubCallback(t, "state="+resumed); again.Query().Get("github_error") != "missing_authorization" {
		t.Fatalf("second return without a code = %s", again)
	}
	settings := githubCallback(t, "code=valid-code&state="+resumed)
	if got := githubBindingWorkspaces(t, installationID); len(got) != 1 {
		t.Fatalf("callback changed bindings: %v", got)
	}
	rec := confirmGitHubGrant(t, secondID, testUserID, settings.Query().Get("github_grant"), installationID)
	if rec.Code != http.StatusCreated {
		t.Fatalf("confirm = %d %s", rec.Code, rec.Body)
	}
	if got := githubBindingWorkspaces(t, installationID); len(got) != 2 {
		t.Fatalf("bindings = %v, want both workspaces", got)
	}
	first, err := testHandler.Queries.GetGitHubInstallationByID(t.Context(), parseUUID(firstRow))
	if err != nil || uuidToString(first.WorkspaceID) != firstID || first.AccountLogin != "shared-org" {
		t.Fatalf("first workspace changed: %+v, %v", first, err)
	}
}

// Connecting an existing installation offers every account the person controls
// that this workspace does not have yet, and moves on to GitHub's install page
// when there is none.
func TestGitHubConnectExistingOffersControlledInstallations(t *testing.T) {
	t.Setenv("GITHUB_WEBHOOK_SECRET", "grant-test-secret")
	t.Setenv("GITHUB_APP_SLUG", "multica-test")
	pemBytes, _ := generateTestRSAKeyPEM(t)
	t.Setenv("GITHUB_APP_ID", "11111")
	t.Setenv("GITHUB_APP_PRIVATE_KEY", string(pemBytes))
	const bound, personal, readOnly, unverifiable, managed = 11, 22, 33, 44, 55
	workspaceID := dbfx.Workspace(t, "Existing", fmt.Sprintf("grant-existing-%d", time.Now().UnixNano()))
	dbfx.Insert(t, "github_installation", testutil.Cols{
		"workspace_id": workspaceID, "installation_id": int64(bound),
		"account_login": "bound", "account_type": "User",
	})
	onlyBound := false
	stubGitHubOwnership(t, func(w http.ResponseWriter, r *http.Request) {
		repo := func(admin bool) {
			writeJSON(w, http.StatusOK, map[string]any{"total_count": 1, "repositories": []any{
				map[string]any{"id": 1, "permissions": map[string]bool{"admin": admin}},
			}})
		}
		account := func(id, accountID int64, login, accountType string) map[string]any {
			return map[string]any{"id": id, "account": map[string]any{"id": accountID, "login": login, "type": accountType}}
		}
		switch r.URL.Path {
		case "/app":
			writeJSON(w, http.StatusOK, map[string]any{"slug": "multica-test"})
		case "/user/installations":
			list := []any{account(bound, 123, "bound", "User")}
			if !onlyBound {
				list = append(list,
					account(personal, 123, "me", "User"),
					account(readOnly, 1, "read-only-org", "Organization"),
					account(unverifiable, 2, "unverifiable-org", "Organization"),
					account(managed, 3, "managed-org", "Organization"),
				)
			}
			writeJSON(w, http.StatusOK, map[string]any{"installations": list})
		case fmt.Sprintf("/user/installations/%d/repositories", readOnly):
			repo(false)
		case fmt.Sprintf("/user/installations/%d/repositories", unverifiable):
			http.Error(w, "forbidden", http.StatusForbidden)
		case fmt.Sprintf("/user/installations/%d/repositories", managed), "/installation/repositories":
			repo(true)
		case fmt.Sprintf("/app/installations/%d/access_tokens", managed):
			writeJSON(w, http.StatusCreated, map[string]any{"token": "app-proof-token"})
		case "/installation/token":
			w.WriteHeader(http.StatusNoContent)
		default:
			if !serveGitHubOwnership(t, w, r, bound) {
				t.Errorf("unexpected request: %s", r.URL.Path)
				http.NotFound(w, r)
			}
		}
	})
	connect := func(query string) *url.URL {
		t.Helper()
		req := withURLParam(newRequest(http.MethodGet, "/api/workspaces/"+workspaceID+"/github/connect"+query, nil), "id", workspaceID)
		rec := testutil.Call(t, testHandler.GitHubConnect, req).Want(http.StatusOK)
		var body GitHubConnectResponse
		if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		target, err := url.Parse(body.URL)
		if err != nil {
			t.Fatal(err)
		}
		return target
	}

	state := url.QueryEscape(connect("?mode=existing").Query().Get("state"))
	grant, ok := verifyGitHubInstallGrant(githubCallback(t, "code=valid-code&state="+state).Query().Get("github_grant"), time.Now())
	if !ok || grant.WorkspaceID != workspaceID {
		t.Fatalf("grant = %+v, %v", grant, ok)
	}
	var offered []string
	for _, installation := range grant.Installations {
		offered = append(offered, fmt.Sprintf("%d:%s:%s", installation.ID, installation.Login, installation.Type))
	}
	if got := strings.Join(offered, ","); got != "22:me:User,55:managed-org:Organization" {
		t.Fatalf("offered installations = %s", got)
	}

	onlyBound = true
	install := githubCallback(t, "code=valid-code&state="+state)
	installWorkspace, _, ok := verifyGitHubState(install.Query().Get("state"))
	if install.Path != "/apps/multica-test/installations/new" || !ok || installWorkspace != workspaceID {
		t.Fatalf("callback with nothing to offer = %s, want the install page", install)
	}
}
