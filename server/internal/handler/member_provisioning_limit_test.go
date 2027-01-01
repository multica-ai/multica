package handler

import (
	"fmt"
	"net/http"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/entitlement"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func provisionIntoWorkspace(t *testing.T, workspaceID string, entries ...ProvisionMemberEntry) ProvisionMembersResponse {
	t.Helper()
	req := newRequest(http.MethodPost, "/api/workspaces/"+workspaceID+"/members/provision", ProvisionMembersRequest{Entries: entries})
	req.Header.Set("X-Workspace-ID", workspaceID)
	var resp ProvisionMembersResponse
	testutil.Call(t, testHandler.ProvisionMembers, withURLParam(req, "id", workspaceID)).Want(http.StatusOK).JSON(&resp)
	return resp
}

func provisionLimitEmail(label string) string {
	return fmt.Sprintf("provision-limit-%s-%s@multica.ai", label, uuid.NewString()[:8])
}

func cleanupProvisionLimitUsers(t *testing.T, emails ...string) {
	t.Helper()
	for _, email := range emails {
		dbfx.Cleanup(t, `DELETE FROM "user" WHERE email = $1`, email)
	}
}

func memberCount(t *testing.T, workspaceID string) int {
	t.Helper()
	return dbfx.Count(t, `SELECT count(*) FROM member WHERE workspace_id = $1`, workspaceID)
}

// Provisioning adds members, so it passes the members gate like an
// invitation: a full workspace under enforce refuses the entry without
// writing a user or membership, and records the attempt.
func TestProvisionMembersUnderEachMemberLimitAction(t *testing.T) {
	withFeatureFlag(t, testHandler, featureflags.BulkMemberProvisioning, true)
	for _, tc := range []struct {
		action entitlement.Action
		status string
		record memberLimitOverage
	}{
		{entitlement.ActionOff, ProvisionMemberStatusCreated, memberLimitOverage{}},
		{entitlement.ActionObserve, ProvisionMemberStatusCreated, memberLimitOverage{limit: 5, peak: 6, observed: 1}},
		{entitlement.ActionEnforce, ProvisionMemberStatusFailed, memberLimitOverage{limit: 5, peak: 6, enforced: 1}},
	} {
		t.Run(string(tc.action), func(t *testing.T) {
			workspaceID := memberLimitWorkspace(t, 4)
			useMemberLimit(t, workspaceID, tc.action, 5)
			email := provisionLimitEmail(string(tc.action))
			cleanupProvisionLimitUsers(t, email)

			resp := provisionIntoWorkspace(t, workspaceID, ProvisionMemberEntry{Email: email, Role: "member"})
			if len(resp.Results) != 1 || resp.Results[0].Status != tc.status {
				t.Fatalf("results = %+v, want one %s", resp.Results, tc.status)
			}
			if tc.action == entitlement.ActionEnforce {
				if resp.Results[0].Error != errMemberLimitReached.Error() {
					t.Fatalf("error = %q, want %q", resp.Results[0].Error, errMemberLimitReached.Error())
				}
				if n := memberCount(t, workspaceID); n != 5 {
					t.Fatalf("refused provisioning left %d members, want 5", n)
				}
				if n := dbfx.Count(t, `SELECT count(*) FROM "user" WHERE email = $1`, email); n != 0 {
					t.Fatalf("refused provisioning created %d users", n)
				}
			}
			if got := memberLimitOverageOf(t, workspaceID); got != tc.record {
				t.Fatalf("overage = %+v, want %+v", got, tc.record)
			}
		})
	}
}

// A batch fills the remaining slots in order and refuses the rest, and an
// already-member retry is never refused by a full workspace.
func TestProvisionMembersFillsTheLastSlotsThenRefuses(t *testing.T) {
	withFeatureFlag(t, testHandler, featureflags.BulkMemberProvisioning, true)
	workspaceID := memberLimitWorkspace(t, 2)
	useMemberLimit(t, workspaceID, entitlement.ActionEnforce, 5)
	first, second, third := provisionLimitEmail("first"), provisionLimitEmail("second"), provisionLimitEmail("third")
	cleanupProvisionLimitUsers(t, first, second, third)

	resp := provisionIntoWorkspace(t, workspaceID,
		ProvisionMemberEntry{Email: first, Role: "member"},
		ProvisionMemberEntry{Email: second, Role: "admin"},
		ProvisionMemberEntry{Email: third, Role: "member"},
	)
	if resp.Summary.Created != 2 || resp.Summary.Failed != 1 || resp.Results[2].Status != ProvisionMemberStatusFailed {
		t.Fatalf("summary = %+v results = %+v, want two created and the third refused", resp.Summary, resp.Results)
	}

	retry := provisionIntoWorkspace(t, workspaceID, ProvisionMemberEntry{Email: first, Role: "member"})
	if retry.Results[0].Status != ProvisionMemberStatusAlreadyMember {
		t.Fatalf("retry = %+v, want already_member in a full workspace", retry.Results)
	}
}

// A pending member invitation already holds a slot, so provisioning its
// invitee takes that slot instead of a new one.
func TestProvisionMembersTakesThePendingInvitationSlot(t *testing.T) {
	withFeatureFlag(t, testHandler, featureflags.BulkMemberProvisioning, true)
	workspaceID := memberLimitWorkspace(t, 3)
	email := provisionLimitEmail("invited")
	cleanupProvisionLimitUsers(t, email)
	invitationID := pendingInvitation(t, workspaceID, email, "")
	useMemberLimit(t, workspaceID, entitlement.ActionEnforce, 5)

	resp := provisionIntoWorkspace(t, workspaceID, ProvisionMemberEntry{Email: email, Role: "member"})
	if resp.Results[0].Status != ProvisionMemberStatusCreated {
		t.Fatalf("results = %+v, want created through the invitation's slot", resp.Results)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM workspace_invitation WHERE id = $1 AND status = 'revoked'`, invitationID); n != 1 {
		t.Fatalf("revoked invitation rows = %d, want 1", n)
	}

	// The workspace is now full: a new address is refused.
	other := provisionLimitEmail("other")
	cleanupProvisionLimitUsers(t, other)
	refused := provisionIntoWorkspace(t, workspaceID, ProvisionMemberEntry{Email: other, Role: "member"})
	if refused.Results[0].Status != ProvisionMemberStatusFailed {
		t.Fatalf("results = %+v, want the sixth member refused", refused.Results)
	}
}

// Two provisioning requests racing for the last slot both pass the early
// count; the recount under the admission lock lets exactly one through.
func TestConcurrentProvisioningTakesTheLastSlotOnce(t *testing.T) {
	withFeatureFlag(t, testHandler, featureflags.BulkMemberProvisioning, true)
	workspaceID := memberLimitWorkspace(t, 3)
	useMemberLimit(t, workspaceID, entitlement.ActionEnforce, 5)
	emails := []string{provisionLimitEmail("race-a"), provisionLimitEmail("race-b")}
	cleanupProvisionLimitUsers(t, emails...)

	statuses := make([]string, len(emails))
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i, email := range emails {
		wg.Add(1)
		go func(i int, email string) {
			defer wg.Done()
			<-start
			resp := provisionIntoWorkspace(t, workspaceID, ProvisionMemberEntry{Email: email, Role: "member"})
			statuses[i] = resp.Results[0].Status
		}(i, email)
	}
	close(start)
	wg.Wait()

	created, failed := 0, 0
	for _, status := range statuses {
		switch status {
		case ProvisionMemberStatusCreated:
			created++
		case ProvisionMemberStatusFailed:
			failed++
		}
	}
	if created != 1 || failed != 1 {
		t.Fatalf("statuses = %v, want one created and one failed", statuses)
	}
	if n := memberCount(t, workspaceID); n != 5 {
		t.Fatalf("members = %d, want 5", n)
	}
}

// A deleted account keeps its tombstone row; provisioning must not attach it
// to a workspace.
func TestProvisionMembersRefusesDeletedAccount(t *testing.T) {
	withFeatureFlag(t, testHandler, featureflags.BulkMemberProvisioning, true)
	workspaceID := memberLimitWorkspace(t, 0)
	email := provisionLimitEmail("deleted")
	dbfx.User(t, "", email, testutil.Cols{"deleted_at": testutil.Raw("now()")})

	resp := provisionIntoWorkspace(t, workspaceID, ProvisionMemberEntry{Email: email, Role: "member"})
	if resp.Results[0].Status != ProvisionMemberStatusFailed || resp.Results[0].Error != auth.AccountDeletedError {
		t.Fatalf("results = %+v, want failed with %q", resp.Results, auth.AccountDeletedError)
	}
	if n := memberCount(t, workspaceID); n != 1 {
		t.Fatalf("members = %d, want only the owner", n)
	}
}

// A workspace an account deletion is deleting takes no new members.
func TestProvisionMembersRefusesWorkspaceBeingDeleted(t *testing.T) {
	withFeatureFlag(t, testHandler, featureflags.BulkMemberProvisioning, true)
	workspaceID := memberLimitWorkspace(t, 0)
	email := provisionLimitEmail("pending-ws")
	cleanupProvisionLimitUsers(t, email)
	dbfx.Exec(t, `UPDATE workspace SET deletion_pending_at = now() WHERE id = $1`, workspaceID)

	resp := provisionIntoWorkspace(t, workspaceID, ProvisionMemberEntry{Email: email, Role: "member"})
	if resp.Results[0].Status != ProvisionMemberStatusFailed || resp.Results[0].Error != workspaceDeletionPendingMessage {
		t.Fatalf("results = %+v, want failed with %q", resp.Results, workspaceDeletionPendingMessage)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM "user" WHERE email = $1`, email); n != 0 {
		t.Fatalf("refused provisioning created %d users", n)
	}
}
