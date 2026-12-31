package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/qoderruntime"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// withQoderGitHubApp wires the App identity and a stubbed GitHub API for
// repository-token issuance tests. It returns the installation ID bound to
// the test workspace.
func withQoderGitHubApp(t *testing.T, handler http.HandlerFunc) int64 {
	t.Helper()
	pemBytes, _ := generateTestRSAKeyPEM(t)
	t.Setenv("GITHUB_APP_ID", "11111")
	t.Setenv("GITHUB_APP_PRIVATE_KEY", string(pemBytes))
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	oldBase := githubAPIBase
	githubAPIBase = srv.URL
	t.Cleanup(func() { githubAPIBase = oldBase })

	const installationID int64 = 909090
	_, err := testHandler.Queries.CreateGitHubInstallation(context.Background(), db.CreateGitHubInstallationParams{
		WorkspaceID:    parseUUID(testWorkspaceID),
		InstallationID: installationID,
		AccountLogin:   "acme",
		AccountType:    "Organization",
	})
	if err != nil {
		t.Fatalf("CreateGitHubInstallation: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM github_installation WHERE installation_id = $1`, installationID)
	})
	return installationID
}

// installationPermissionsStub answers GET /app/installations/909090 with the
// given permissions; a nil map answers 500 so the installation is unreadable.
func installationPermissionsStub(t *testing.T, w http.ResponseWriter, r *http.Request, granted map[string]string) bool {
	t.Helper()
	if r.Method != http.MethodGet || r.URL.Path != "/app/installations/909090" {
		return false
	}
	if auth := r.Header.Get("Authorization"); !strings.HasPrefix(auth, "Bearer ") {
		t.Errorf("installation read without App JWT: %q", auth)
	}
	if granted == nil {
		w.WriteHeader(http.StatusInternalServerError)
		return true
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": 909090, "permissions": granted})
	return true
}

// fullyGrantedInstallation grants every permission agents could use plus some
// they never need.
var fullyGrantedInstallation = map[string]string{
	"contents": "write", "pull_requests": "write", "issues": "write", "metadata": "read",
	"actions": "write", "checks": "read", "statuses": "read", "administration": "write", "workflows": "write",
}

// The issued installation token request must name exactly one repository and
// the permission set the Qoder bridge needs, and the response must confirm
// that repository; the returned token never reaches anything wider. The
// bridge does not receive the CI reads even when the installation grants them.
func TestIssueQoderRepositoryTokenSingleRepositoryScope(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	var requestBodies []map[string]any
	installationID := withQoderGitHubApp(t, func(w http.ResponseWriter, r *http.Request) {
		if installationPermissionsStub(t, w, r, fullyGrantedInstallation) {
			return
		}
		if r.URL.Path != "/app/installations/909090/access_tokens" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		requestBodies = append(requestBodies, body)
		if auth := r.Header.Get("Authorization"); !strings.HasPrefix(auth, "Bearer ") {
			t.Errorf("missing App JWT: %q", auth)
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"token":        "ghs_one_repo",
			"expires_at":   "2026-11-09T12:00:00Z",
			"repositories": []map[string]any{{"name": "app", "owner": map[string]any{"login": "acme"}}},
		})
	})

	token, gotInstallation, err := testHandler.issueQoderRepositoryToken(context.Background(), testWorkspaceID, "acme", "app")
	if err != nil {
		t.Fatalf("issueQoderRepositoryToken: %v", err)
	}
	if token != "ghs_one_repo" || gotInstallation != installationID {
		t.Fatalf("token=%q installation=%d", token, gotInstallation)
	}
	if len(requestBodies) != 1 {
		t.Fatalf("expected one token request, got %d", len(requestBodies))
	}
	want := map[string]any{"repositories": []any{"app"}, "permissions": map[string]any{"contents": "write", "pull_requests": "write", "issues": "write", "metadata": "read"}}
	raw, _ := json.Marshal(requestBodies[0])
	rawWant, _ := json.Marshal(want)
	if string(raw) != string(rawWant) {
		t.Fatalf("token request scope: got %s want %s", raw, rawWant)
	}
}

// Managed Bot agent tokens pass on each optional permission the installation
// grants, at the granted level capped at its ceiling, independently of the
// others, in a single mint, and never request permissions agents do not need.
func TestManagedAgentRepositoryTokenRequestsOnlyGrantedOptionalPermissions(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	core := map[string]string{"contents": "write", "pull_requests": "write", "metadata": "read"}
	cases := []struct {
		name    string
		granted map[string]string
		want    map[string]string
	}{
		{
			name:    "everything granted",
			granted: fullyGrantedInstallation,
			want:    map[string]string{"issues": "write", "actions": "write", "checks": "read", "statuses": "read", "workflows": "write"},
		},
		{
			name:    "everything but workflows",
			granted: map[string]string{"issues": "write", "actions": "write", "checks": "read", "statuses": "read"},
			want:    map[string]string{"issues": "write", "actions": "write", "checks": "read", "statuses": "read"},
		},
		{
			name:    "CI reads without issues",
			granted: map[string]string{"actions": "read", "checks": "read", "statuses": "read"},
			want:    map[string]string{"actions": "read", "checks": "read", "statuses": "read"},
		},
		{
			name:    "everything but actions",
			granted: map[string]string{"issues": "write", "checks": "read", "statuses": "read"},
			want:    map[string]string{"issues": "write", "checks": "read", "statuses": "read"},
		},
		{
			name:    "levels below and above the ceiling",
			granted: map[string]string{"issues": "read", "checks": "write"},
			want:    map[string]string{"issues": "read", "checks": "read"},
		},
		{
			name:    "core only",
			granted: map[string]string{},
			want:    map[string]string{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			granted := map[string]string{}
			for k, v := range core {
				granted[k] = v
			}
			for k, v := range tc.granted {
				granted[k] = v
			}
			var requested []map[string]string
			withQoderGitHubApp(t, func(w http.ResponseWriter, r *http.Request) {
				if installationPermissionsStub(t, w, r, granted) {
					return
				}
				var body struct {
					Permissions map[string]string `json:"permissions"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("decode request: %v", err)
				}
				requested = append(requested, body.Permissions)
				writeJSON(w, http.StatusCreated, map[string]any{
					"token":        "ghs_granted",
					"repositories": []map[string]any{{"name": "app", "owner": map[string]any{"login": "acme"}}},
				})
			})
			token, err := testHandler.issueWorkspaceRepositoriesToken(context.Background(), testWorkspaceID, "acme", []string{"app"})
			if err != nil || token != "ghs_granted" {
				t.Fatalf("issueWorkspaceRepositoriesToken = (%q, %v)", token, err)
			}
			want := map[string]string{}
			for k, v := range core {
				want[k] = v
			}
			for k, v := range tc.want {
				want[k] = v
			}
			if len(requested) != 1 || !reflect.DeepEqual(requested[0], want) {
				t.Fatalf("expected one mint with %v, got %v", want, requested)
			}
		})
	}
}

// When the installation cannot be read, the mint asks for the core set plus
// issues write, as before installations were read: issues write survives a
// failed read, and a refusal still yields a core token.
func TestManagedAgentRepositoryTokenUnreadableInstallation(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	for _, tc := range []struct {
		name          string
		issuesGranted bool
		wantToken     string
		wantRequests  int
	}{
		{name: "issues granted", issuesGranted: true, wantToken: "ghs_with_issues", wantRequests: 1},
		{name: "issues refused", issuesGranted: false, wantToken: "ghs_core_only", wantRequests: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requested []map[string]string
			withQoderGitHubApp(t, func(w http.ResponseWriter, r *http.Request) {
				if installationPermissionsStub(t, w, r, nil) {
					return
				}
				var body struct {
					Permissions map[string]string `json:"permissions"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("decode request: %v", err)
				}
				requested = append(requested, body.Permissions)
				token := "ghs_core_only"
				if _, ok := body.Permissions["issues"]; ok {
					if !tc.issuesGranted {
						writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"message": "The permissions requested are not granted to this installation."})
						return
					}
					token = "ghs_with_issues"
				}
				writeJSON(w, http.StatusCreated, map[string]any{
					"token":        token,
					"repositories": []map[string]any{{"name": "app", "owner": map[string]any{"login": "acme"}}},
				})
			})

			token, err := testHandler.issueWorkspaceRepositoriesToken(context.Background(), testWorkspaceID, "acme", []string{"app"})
			if err != nil || token != tc.wantToken {
				t.Fatalf("issueWorkspaceRepositoriesToken = (%q, %v)", token, err)
			}
			if len(requested) != tc.wantRequests {
				t.Fatalf("expected %d token requests, got %v", tc.wantRequests, requested)
			}
			wantFirst := map[string]string{"contents": "write", "pull_requests": "write", "metadata": "read", "issues": "write"}
			if !reflect.DeepEqual(requested[0], wantFirst) {
				t.Fatalf("first attempt: got %v want %v", requested[0], wantFirst)
			}
			if tc.wantRequests == 2 && len(requested[1]) != 3 {
				t.Fatalf("retry is not the core set: %v", requested[1])
			}
		})
	}
}

// A stalled installation read gives up on its own deadline, well inside the
// daemon's 5s budget, and the token is still minted on the caller's context.
// No database is involved, so only the GitHub calls count against the budget.
func TestCreateRepositoryInstallationToken_StalledInstallationRead(t *testing.T) {
	if installationPermissionsTimeout > 2*time.Second {
		t.Fatalf("installation read limit %s leaves too little of the daemon's 5s budget", installationPermissionsTimeout)
	}
	release := make(chan struct{})
	var requested []map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			select {
			case <-r.Context().Done():
			case <-release:
			}
			return
		}
		var body struct {
			Permissions map[string]string `json:"permissions"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		requested = append(requested, body.Permissions)
		writeJSON(w, http.StatusCreated, map[string]any{
			"token":        "ghs_after_stall",
			"repositories": []map[string]any{{"name": "app", "owner": map[string]any{"login": "acme"}}},
		})
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	prevBase := githubAPIBase
	githubAPIBase = srv.URL
	t.Cleanup(func() { githubAPIBase = prevBase })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	token, err := createRepositoryInstallationToken(ctx, "jwt", 909090, "acme", "app", managedAgentTokenOptionalPermissions)
	if err != nil || token != "ghs_after_stall" {
		t.Fatalf("createRepositoryInstallationToken = (%q, %v)", token, err)
	}
	want := map[string]string{"contents": "write", "pull_requests": "write", "metadata": "read", "issues": "write"}
	if len(requested) != 1 || !reflect.DeepEqual(requested[0], want) {
		t.Fatalf("expected one mint with %v, got %v", want, requested)
	}
}

// A workspace installation that does not cover the repository — wrong owner,
// or GitHub refusing the single-repository grant — must surface
// ErrGitHubAppNotCovered so the bridge falls back to a clear rejection.
func TestIssueQoderRepositoryTokenNotCovered(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	withQoderGitHubApp(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	if _, _, err := testHandler.issueQoderRepositoryToken(context.Background(), testWorkspaceID, "someone-else", "app"); !errors.Is(err, qoderruntime.ErrGitHubAppNotCovered) {
		t.Fatalf("wrong owner: err=%v", err)
	}
	if _, _, err := testHandler.issueQoderRepositoryToken(context.Background(), testWorkspaceID, "acme", "not-granted"); !errors.Is(err, qoderruntime.ErrGitHubAppNotCovered) {
		t.Fatalf("revoked repository: err=%v", err)
	}
}

// GitHub's two 422 refusals mean different things: ungranted permissions are
// an operator-actionable configuration gap, while a repository the
// installation cannot see is plain "not covered". Conflating them sends the
// admin hunting for a missing repository when the App needs permissions.
func TestIssueQoderRepositoryTokenPermissionRefusal(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	message := "The repository acme/app was not found in the installation."
	withQoderGitHubApp(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"message": message})
	})
	_, _, err := testHandler.issueQoderRepositoryToken(context.Background(), testWorkspaceID, "acme", "app")
	if !errors.Is(err, qoderruntime.ErrGitHubAppNotCovered) {
		t.Fatalf("repository refusal: err=%v", err)
	}
	message = "The permissions requested are not granted to this installation."
	_, _, err = testHandler.issueQoderRepositoryToken(context.Background(), testWorkspaceID, "acme", "app")
	if !errors.Is(err, qoderruntime.ErrGitHubAppPermissions) {
		t.Fatalf("permission refusal: err=%v", err)
	}
	if !strings.Contains(err.Error(), "approve Contents and Pull requests write access") {
		t.Fatalf("permission refusal is not actionable: %v", err)
	}
}

// A GitHub response whose repositories do not confirm the requested single
// repository is a boundary violation; no token is handed out.
func TestIssueQoderRepositoryTokenRejectsWiderScope(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	withQoderGitHubApp(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusCreated, map[string]any{
			"token":        "ghs_wide",
			"repositories": []map[string]any{},
		})
	})
	if token, _, err := testHandler.issueQoderRepositoryToken(context.Background(), testWorkspaceID, "acme", "app"); err == nil || token != "" {
		t.Fatalf("wide-scope token accepted: token=%q err=%v", token, err)
	}
}
