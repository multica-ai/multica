package composio

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	sdk "github.com/multica-ai/multica/server/pkg/composio"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// fakeTeamStore adds team accounts to fakeStore so the service sees a
// TeamStore. Only what DisconnectTeam reads and writes is modeled.
type fakeTeamStore struct {
	*fakeStore
	team []db.WorkspaceComposioConnection
}

func (s *fakeTeamStore) UpsertWorkspaceComposioConnection(context.Context, db.UpsertWorkspaceComposioConnectionParams) (db.WorkspaceComposioConnection, error) {
	return db.WorkspaceComposioConnection{}, errors.New("not modeled")
}

func (s *fakeTeamStore) RevokeOtherWorkspaceComposioConnections(context.Context, db.RevokeOtherWorkspaceComposioConnectionsParams) ([]db.WorkspaceComposioConnection, error) {
	return nil, errors.New("not modeled")
}

func (s *fakeTeamStore) GetWorkspaceComposioConnection(_ context.Context, arg db.GetWorkspaceComposioConnectionParams) (db.WorkspaceComposioConnection, error) {
	for _, r := range s.team {
		if uuidEqual(r.ID, arg.ID) && uuidEqual(r.WorkspaceID, arg.WorkspaceID) {
			return r, nil
		}
	}
	return db.WorkspaceComposioConnection{}, pgx.ErrNoRows
}

func (s *fakeTeamStore) SetWorkspaceComposioConnectionStatus(_ context.Context, arg db.SetWorkspaceComposioConnectionStatusParams) error {
	for i := range s.team {
		if uuidEqual(s.team[i].ID, arg.ID) && uuidEqual(s.team[i].WorkspaceID, arg.WorkspaceID) {
			s.team[i].Status = arg.Status
		}
	}
	return nil
}

func seedTeamActive(s *fakeTeamStore, workspaceID pgtype.UUID, slug, accountID string) db.WorkspaceComposioConnection {
	row := db.WorkspaceComposioConnection{
		ID:                 mintUUID(100 + byte(len(s.team))),
		WorkspaceID:        workspaceID,
		ToolkitSlug:        slug,
		ConnectedAccountID: accountID,
		ComposioUserID:     TeamComposioUserID(workspaceID),
		Status:             "active",
	}
	s.team = append(s.team, row)
	return row
}

// Composio's revoke endpoint only handles ACTIVE OAuth2 accounts: it answers
// 400 for an API key, bearer token or Basic account and 409 for one that is
// no longer ACTIVE. Neither may keep the account connected in Multica,
// because there is no other way for the user to remove it.
var revokeRefusals = map[string]error{
	"non-oauth 400":  &sdk.APIError{HTTPStatus: http.StatusBadRequest, Message: "non-OAUTH2 auth scheme"},
	"not active 409": &sdk.APIError{HTTPStatus: http.StatusConflict},
}

// upstreamFailures may leave the provider grant or Composio's copy of the
// credential live, so the account must stay connected for a retry.
func upstreamFailures() map[string]*fakeSDK {
	return map[string]*fakeSDK{
		"revoke 500":     {revokeErr: &sdk.APIError{HTTPStatus: http.StatusInternalServerError}},
		"revoke network": {revokeErr: context.DeadlineExceeded},
		"delete 500":     {deleteErr: &sdk.APIError{HTTPStatus: http.StatusInternalServerError}},
	}
}

func TestDisconnectTeam_RevokeRefusedStillDisconnects(t *testing.T) {
	for name, revokeErr := range revokeRefusals {
		t.Run(name, func(t *testing.T) {
			store := &fakeTeamStore{fakeStore: newFakeStore()}
			sdkFake := &fakeSDK{revokeErr: revokeErr}
			svc := newTestService(t, sdkFake, store)
			ws := mintUUID(40)
			row := seedTeamActive(store, ws, "semanticscholar", "ca_key")
			seedTeamActive(store, ws, "openalex", "ca_other")

			got, err := svc.DisconnectTeam(context.Background(), ws, row.ID)
			if err != nil {
				t.Fatalf("DisconnectTeam: %v", err)
			}
			if got.Status != "revoked" || store.team[0].Status != "revoked" {
				t.Errorf("returned status %q, stored %q; want revoked", got.Status, store.team[0].Status)
			}
			if !slices.Equal(sdkFake.deleted, []string{"ca_key"}) {
				t.Errorf("deleted = %v, want only ca_key", sdkFake.deleted)
			}
			if store.team[1].Status != "active" {
				t.Errorf("other team account touched: %q", store.team[1].Status)
			}
		})
	}
}

func TestDisconnectTeam_UpstreamFailureKeepsConnected(t *testing.T) {
	for name, sdkFake := range upstreamFailures() {
		t.Run(name, func(t *testing.T) {
			store := &fakeTeamStore{fakeStore: newFakeStore()}
			svc := newTestService(t, sdkFake, store)
			ws := mintUUID(41)
			row := seedTeamActive(store, ws, "notion", "ca_oauth")

			if _, err := svc.DisconnectTeam(context.Background(), ws, row.ID); err == nil {
				t.Fatal("DisconnectTeam succeeded although the upstream call failed")
			}
			if store.team[0].Status != "active" {
				t.Errorf("status = %q; want active so a retry reaches the account", store.team[0].Status)
			}
			if sdkFake.revokeErr != nil && len(sdkFake.deleted) != 0 {
				t.Errorf("deleted %v after a failed revoke; the grant could no longer be revoked", sdkFake.deleted)
			}

			// Once Composio recovers, the retry revokes and disconnects.
			sdkFake.revokeErr, sdkFake.deleteErr = nil, nil
			if _, err := svc.DisconnectTeam(context.Background(), ws, row.ID); err != nil {
				t.Fatalf("retry: %v", err)
			}
			if store.team[0].Status != "revoked" || len(sdkFake.revoked) != 2 {
				t.Errorf("after retry: status = %q, revoke calls = %d", store.team[0].Status, len(sdkFake.revoked))
			}
		})
	}
}

func TestDisconnectTeam_OtherWorkspaceNotFound(t *testing.T) {
	store := &fakeTeamStore{fakeStore: newFakeStore()}
	sdkFake := &fakeSDK{}
	svc := newTestService(t, sdkFake, store)
	row := seedTeamActive(store, mintUUID(42), "semanticscholar", "ca_key")

	if _, err := svc.DisconnectTeam(context.Background(), mintUUID(43), row.ID); !errors.Is(err, ErrConnectionNotFound) {
		t.Fatalf("err = %v, want ErrConnectionNotFound", err)
	}
	if len(sdkFake.revoked)+len(sdkFake.deleted) != 0 || store.team[0].Status != "active" {
		t.Error("another workspace's account was touched")
	}
}

func TestDisconnect_RevokeRefusedStillDisconnects(t *testing.T) {
	for name, revokeErr := range revokeRefusals {
		t.Run(name, func(t *testing.T) {
			store := newFakeStore()
			sdkFake := &fakeSDK{revokeErr: revokeErr}
			svc := newTestService(t, sdkFake, store)
			userID := mintUUID(44)
			row := seedActive(store, userID, "semanticscholar", "ca_key")

			if err := svc.Disconnect(context.Background(), userID, row.ID); err != nil {
				t.Fatalf("Disconnect: %v", err)
			}
			if store.rows[0].Status != "revoked" || !slices.Equal(sdkFake.deleted, []string{"ca_key"}) {
				t.Errorf("status = %q, deleted = %v", store.rows[0].Status, sdkFake.deleted)
			}
		})
	}
}

func TestDisconnect_UpstreamFailureKeepsConnected(t *testing.T) {
	for name, sdkFake := range upstreamFailures() {
		t.Run(name, func(t *testing.T) {
			store := newFakeStore()
			svc := newTestService(t, sdkFake, store)
			userID := mintUUID(45)
			row := seedActive(store, userID, "notion", "ca_oauth")

			if err := svc.Disconnect(context.Background(), userID, row.ID); err == nil {
				t.Fatal("Disconnect succeeded although the upstream call failed")
			}
			if store.rows[0].Status != "active" {
				t.Errorf("status = %q, want active", store.rows[0].Status)
			}
			if sdkFake.revokeErr != nil && len(sdkFake.deleted) != 0 {
				t.Errorf("deleted %v after a failed revoke", sdkFake.deleted)
			}
		})
	}
}

// A replaced team account is dropped locally before revokeUpstream runs, so a
// refused revoke must not also leave its credential stored at Composio.
func TestRevokeUpstream_RevokeRefusedStillDeletes(t *testing.T) {
	sdkFake := &fakeSDK{revokeErr: &sdk.APIError{HTTPStatus: http.StatusBadRequest}}
	svc := newTestService(t, sdkFake, newFakeStore())
	svc.revokeUpstream(context.Background(), "ca_replaced")
	if !slices.Equal(sdkFake.deleted, []string{"ca_replaced"}) {
		t.Errorf("deleted = %v, want ca_replaced", sdkFake.deleted)
	}
}
