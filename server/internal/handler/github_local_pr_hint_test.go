package handler

import (
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemonws"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type recordingLocalPRsNotifier struct {
	hints []string
}

func (n *recordingLocalPRsNotifier) NotifyLocalPRsChanged(userID, workspaceID string) {
	n.hints = append(n.hints, userID+"@"+workspaceID)
}

// Daemons back off for hours on an empty local-prs list, so the server must
// hint whenever the list may have gained a PR, and only then: a hint on a
// routine re-sync would make every machine of the user poll again.
func TestLocalPRHints_OnlyWhenListMayGainPR(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized (no DB?)")
	}
	notifier := &recordingLocalPRsNotifier{}
	previous := testHandler.DaemonLocalPRs
	testHandler.DaemonLocalPRs = notifier
	t.Cleanup(func() { testHandler.DaemonLocalPRs = previous })
	expect := func(step string, userIDs ...string) {
		t.Helper()
		var want []string
		for _, userID := range userIDs {
			want = append(want, userID+"@"+testWorkspaceID)
		}
		slices.Sort(want)
		slices.Sort(notifier.hints)
		if !slices.Equal(notifier.hints, want) {
			t.Fatalf("%s: hints = %v, want %v", step, notifier.hints, want)
		}
		notifier.hints = nil
	}

	issue := prAutoCompleteTestIssue(t, "local pr hints", 0)
	second := prAutoCompleteTestIssue(t, "local pr hints, second linker", 0)
	minute := 0
	sync := func(number int, title, state string) {
		t.Helper()
		minute++
		req := withURLParam(newLocalPRDaemonRequest("POST", "/api/daemon/workspaces/"+testWorkspaceID+"/github/sync-prs", map[string]any{
			"pull_requests": []map[string]any{{
				"repo_owner": "hint-org",
				"repo_name":  "sample",
				"number":     number,
				"title":      title,
				"state":      state,
				"created_at": "2026-12-20T10:00:00Z",
				"updated_at": fmt.Sprintf("2026-12-20T10:%02d:00Z", minute),
			}},
		}, testWorkspaceID, "daemon-hints", testUserID), "workspaceId", testWorkspaceID)
		testutil.Call(t, testHandler.SyncDaemonGitHubPRs, req).Want(http.StatusOK)
	}
	link := func(issueID string, number int) {
		t.Helper()
		req := withURLParam(newRequest("POST", "/api/issues/"+issueID+"/pull-requests", map[string]any{
			"url": fmt.Sprintf("https://github.com/hint-org/sample/pull/%d", number),
		}), "id", issueID)
		testutil.Call(t, testHandler.LinkIssuePullRequest, req).Want(http.StatusOK)
	}

	title := issue.Identifier + ": hinted"
	sync(1, title, "open")
	expect("first sync links the PR", testUserID)
	sync(1, title+" (edited)", "open")
	sync(1, title, "draft")
	expect("routine re-sync")
	sync(1, title, "closed")
	expect("close")

	// Another member linked the same PR, so a reopen reaches both.
	teammate := dbfx.User(t, "Local PR Teammate", fmt.Sprintf("local-pr-teammate-%d@example.test", time.Now().UnixNano()))
	dbfx.Exec(t, `INSERT INTO issue_pull_request (issue_id, pull_request_id, linked_by_type, linked_by_id)
SELECT $1, id, 'member', $2 FROM github_pull_request WHERE workspace_id = $3 AND repo_owner = 'hint-org' AND pr_number = 1`,
		second.ID, teammate, testWorkspaceID)
	sync(1, title, "open")
	expect("reopen", testUserID, teammate)

	sync(2, "Claims no issue", "open")
	expect("sync without a link")
	link(issue.ID, 2)
	expect("manual link", testUserID)
	link(issue.ID, 2)
	expect("repeated manual link")

	sync(3, "Claims no issue either", "closed")
	link(issue.ID, 3)
	expect("manual link of a closed PR")
}

// The capability promises delivery, so it is withheld from the one connection
// the hub cannot address by user: an owner-bound daemon token.
func TestHandleDaemonWSHeartbeat_AdvertisesLocalPRHints(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized (no DB?)")
	}
	runtimeID := dbfx.Runtime(t, "local-pr-hint-heartbeat", nil)
	for name, tc := range map[string]struct {
		identity daemonws.ClientIdentity
		want     bool
	}{
		"user credential":   {daemonws.ClientIdentity{UserID: testUserID}, true},
		"ownerless token":   {daemonws.ClientIdentity{}, true},
		"owner-bound token": {daemonws.ClientIdentity{DaemonTokenOwnerID: testUserID}, false},
	} {
		t.Run(name, func(t *testing.T) {
			tc.identity.WorkspaceIDs = []string{testWorkspaceID}
			tc.identity.RuntimeLeases = map[string]*daemonws.RuntimeLease{
				runtimeID: daemonws.NewRuntimeLease(testWorkspaceID, "online", time.Now(), true),
			}
			ack, err := testHandler.HandleDaemonWSHeartbeat(t.Context(), tc.identity, runtimeID, protocol.DaemonHeartbeatRequestPayload{})
			if err != nil {
				t.Fatalf("HandleDaemonWSHeartbeat: %v", err)
			}
			if got := slices.Contains(ack.ServerCapabilities, protocol.DaemonCapabilityLocalPRHintV1); got != tc.want {
				t.Fatalf("capabilities = %v, local PR hints advertised = %v, want %v", ack.ServerCapabilities, got, tc.want)
			}
		})
	}
}
