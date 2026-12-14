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

// The issued installation token request must name exactly one repository and
// the permission set agents need, and the response must confirm that
// repository; the returned token never reaches anything wider.
func TestIssueQoderRepositoryTokenSingleRepositoryScope(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	granted := map[string]string{
		"contents": "write", "pull_requests": "write", "issues": "write", "metadata": "read",
		"actions": "read", "checks": "read", "statuses": "read", "administration": "write", "workflows": "write",
	}
	var requestBodies []map[string]any
	installationID := withQoderGitHubApp(t, func(w http.ResponseWriter, r *http.Request) {
		if installationPermissionsStub(t, w, r, granted) {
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
	// Permissions the installation grants but agents do not need
	// (administration, workflows) are never requested.
	want := map[string]any{"repositories": []any{"app"}, "permissions": map[string]any{
		"actions": "read", "checks": "read", "contents": "write", "issues": "write",
		"metadata": "read", "pull_requests": "write", "statuses": "read",
	}}
	raw, _ := json.Marshal(requestBodies[0])
	rawWant, _ := json.Marshal(want)
	if string(raw) != string(rawWant) {
		t.Fatalf("token request scope: got %s want %s", raw, rawWant)
	}
}

// Each optional permission is passed on exactly when the installation grants
// it at the needed level, independently of the others, in a single mint.
func TestIssueQoderRepositoryTokenRequestsOnlyGrantedOptionalPermissions(t *testing.T) {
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
			name:    "CI reads without issues",
			granted: map[string]string{"actions": "read", "checks": "read", "statuses": "read"},
			want:    map[string]string{"actions": "read", "checks": "read", "statuses": "read"},
		},
		{
			name:    "issues write without CI reads",
			granted: map[string]string{"issues": "write"},
			want:    map[string]string{"issues": "write"},
		},
		{
			name:    "issues read only and checks write",
			granted: map[string]string{"issues": "read", "checks": "write"},
			want:    map[string]string{"checks": "read"},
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
			token, _, err := testHandler.issueQoderRepositoryToken(context.Background(), testWorkspaceID, "acme", "app")
			if err != nil || token != "ghs_granted" {
				t.Fatalf("issueQoderRepositoryToken = (%q, %v)", token, err)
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

// When the installation cannot be read, the mint asks for every optional
// permission; if GitHub refuses that as ungranted, the core set still yields
// a token rather than losing managed credentials.
func TestIssueQoderRepositoryTokenFallsBackToCoreWhenOptionalRefused(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	var requested []map[string]any
	withQoderGitHubApp(t, func(w http.ResponseWriter, r *http.Request) {
		if installationPermissionsStub(t, w, r, nil) {
			return
		}
		var body struct {
			Permissions map[string]any `json:"permissions"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		requested = append(requested, body.Permissions)
		if _, ok := body.Permissions["issues"]; ok {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"message": "The permissions requested are not granted to this installation."})
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"token":        "ghs_core_only",
			"repositories": []map[string]any{{"name": "app", "owner": map[string]any{"login": "acme"}}},
		})
	})

	token, _, err := testHandler.issueQoderRepositoryToken(context.Background(), testWorkspaceID, "acme", "app")
	if err != nil || token != "ghs_core_only" {
		t.Fatalf("issueQoderRepositoryToken = (%q, %v)", token, err)
	}
	if len(requested) != 2 {
		t.Fatalf("expected all-optional attempt then core retry, got %v", requested)
	}
	for _, name := range []string{"issues", "actions", "checks", "statuses"} {
		if _, ok := requested[0][name]; !ok {
			t.Fatalf("first attempt missing %s: %v", name, requested[0])
		}
	}
	if len(requested[1]) != 3 {
		t.Fatalf("retry is not the core set: %v", requested[1])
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
