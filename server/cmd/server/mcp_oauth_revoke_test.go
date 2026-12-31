package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/mcpoauth"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// revokeFixture is one OAuth client with a live grant and token pair.
type revokeFixture struct {
	clientID, secret, access, refresh string
}

func newRevokeFixture(t *testing.T, authMethod string) revokeFixture {
	t.Helper()
	if testPool == nil {
		t.Skip("no database connection")
	}
	id := uuid.NewString()
	fx := revokeFixture{clientID: "moc_" + id, access: "moa_" + id, refresh: "mor_" + id}
	var secretHash *string
	if authMethod != "none" {
		fx.secret = "mocs_" + id
		h := auth.HashToken(fx.secret)
		secretHash = &h
	}
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = testPool.Exec(ctx, `DELETE FROM mcp_oauth_token WHERE grant_id IN (SELECT id FROM mcp_oauth_grant WHERE client_id = $1)`, fx.clientID)
		_, _ = testPool.Exec(ctx, `DELETE FROM mcp_oauth_grant WHERE client_id = $1`, fx.clientID)
		_, _ = testPool.Exec(ctx, `DELETE FROM mcp_oauth_client WHERE client_id = $1`, fx.clientID)
	})
	if _, err := testPool.Exec(t.Context(), `
		INSERT INTO mcp_oauth_client (client_id, client_secret_hash, client_name, token_endpoint_auth_method)
		VALUES ($1, $2, 'Revoke test', $3)`, fx.clientID, secretHash, authMethod); err != nil {
		t.Fatal(err)
	}
	var grantID string
	if err := testPool.QueryRow(t.Context(), `
		INSERT INTO mcp_oauth_grant (user_id, workspace_id, client_id, client_name, scopes)
		VALUES ($1, $2, $3, 'Revoke test', '{mcp:read}') RETURNING id`,
		testUserID, testWorkspaceID, fx.clientID).Scan(&grantID); err != nil {
		t.Fatal(err)
	}
	for tokenType, raw := range map[string]string{"access": fx.access, "refresh": fx.refresh} {
		if _, err := testPool.Exec(t.Context(), `
			INSERT INTO mcp_oauth_token (grant_id, user_id, workspace_id, token_hash, token_type, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6)`,
			grantID, testUserID, testWorkspaceID, auth.HashToken(raw), tokenType, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	return fx
}

// live reports whether the raw token would still be accepted.
func (fx revokeFixture) live(t *testing.T, raw string) bool {
	t.Helper()
	var live bool
	if err := testPool.QueryRow(t.Context(), `
		SELECT t.revoked_at IS NULL AND g.revoked_at IS NULL
		FROM mcp_oauth_token t JOIN mcp_oauth_grant g ON g.id = t.grant_id
		WHERE t.token_hash = $1`, auth.HashToken(raw)).Scan(&live); err != nil {
		t.Fatal(err)
	}
	return live
}

// revokeFailingDB fails the statements whose sqlc name contains failOn.
type revokeFailingDB struct {
	db.DBTX
	failOn string
}

type revokeErrRow struct{ err error }

func (r revokeErrRow) Scan(...any) error { return r.err }

var errRevokeInjected = errors.New("injected database failure")

func (f revokeFailingDB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if f.failOn != "" && strings.Contains(sql, "-- name: "+f.failOn+" ") {
		return revokeErrRow{errRevokeInjected}
	}
	return f.DBTX.QueryRow(ctx, sql, args...)
}

func (f revokeFailingDB) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if f.failOn != "" && strings.Contains(sql, "-- name: "+f.failOn+" ") {
		return pgconn.CommandTag{}, errRevokeInjected
	}
	return f.DBTX.Exec(ctx, sql, args...)
}

// postRevoke calls the revocation endpoint. failOn names a query to fail.
func postRevoke(form url.Values, basicUser, basicPass, failOn string) *httptest.ResponseRecorder {
	svc := mcpoauth.New(mcpoauth.Config{Queries: db.New(revokeFailingDB{DBTX: testPool, failOn: failOn})})
	req := httptest.NewRequest(http.MethodPost, "/oauth/revoke", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if basicUser != "" {
		req.SetBasicAuth(basicUser, basicPass)
	}
	rec := httptest.NewRecorder()
	svc.HandleRevoke(rec, req)
	return rec
}

func TestMCPOAuthRevokeClientAuthentication(t *testing.T) {
	const unknown = "moa_unknown"

	t.Run("confidential client must authenticate", func(t *testing.T) {
		fx := newRevokeFixture(t, "client_secret_post")
		for name, form := range map[string]url.Values{
			"access, no client_id":        {"token": {fx.access}},
			"refresh, no client_id":       {"token": {fx.refresh}},
			"no client_id, wrong secret":  {"token": {fx.refresh}, "client_secret": {"wrong"}},
			"client_id without secret":    {"token": {fx.access}, "client_id": {fx.clientID}},
			"wrong secret":                {"token": {fx.access}, "client_id": {fx.clientID}, "client_secret": {"wrong"}},
			"wrong secret, unknown token": {"token": {unknown}, "client_id": {fx.clientID}, "client_secret": {"wrong"}},
			"unknown client":              {"token": {unknown}, "client_id": {"moc_unknown"}},
		} {
			rec := postRevoke(form, "", "", "")
			if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "invalid_client") {
				t.Errorf("%s: got %d %s, want 401 invalid_client", name, rec.Code, rec.Body.String())
			}
		}
		if !fx.live(t, fx.access) || !fx.live(t, fx.refresh) {
			t.Fatal("an unauthenticated request revoked a token")
		}
	})

	t.Run("confidential client revokes its own tokens", func(t *testing.T) {
		fx := newRevokeFixture(t, "client_secret_basic")
		for range 2 { // The second call finds the token already revoked.
			if rec := postRevoke(url.Values{"token": {fx.access}}, fx.clientID, fx.secret, ""); rec.Code != http.StatusOK {
				t.Fatalf("revoke access token = %d %s, want 200", rec.Code, rec.Body.String())
			}
		}
		if fx.live(t, fx.access) || !fx.live(t, fx.refresh) {
			t.Fatal("revoking an access token must revoke only that token")
		}
		// The secret alone identifies the token's owner, as on the refresh path.
		if rec := postRevoke(url.Values{"token": {fx.refresh}, "client_secret": {fx.secret}}, "", "", ""); rec.Code != http.StatusOK {
			t.Fatalf("revoke refresh token = %d %s, want 200", rec.Code, rec.Body.String())
		}
		if fx.live(t, fx.refresh) {
			t.Fatal("refresh token is still live")
		}
	})

	t.Run("public client needs no credentials", func(t *testing.T) {
		fx := newRevokeFixture(t, "none")
		if rec := postRevoke(url.Values{"token": {fx.access}, "client_id": {fx.clientID}}, "", "", ""); rec.Code != http.StatusOK || fx.live(t, fx.access) {
			t.Fatalf("revoke with client_id = %d %s, want 200 and revoked", rec.Code, rec.Body.String())
		}
		if rec := postRevoke(url.Values{"token": {fx.refresh}}, "", "", ""); rec.Code != http.StatusOK || fx.live(t, fx.refresh) {
			t.Fatalf("revoke without client_id = %d %s, want 200 and revoked", rec.Code, rec.Body.String())
		}
	})

	t.Run("another client's token looks like an unknown token", func(t *testing.T) {
		owner := newRevokeFixture(t, "client_secret_post")
		other := newRevokeFixture(t, "client_secret_post")
		want := postRevoke(url.Values{"token": {unknown}}, other.clientID, other.secret, "")
		for _, token := range []string{owner.access, owner.refresh} {
			got := postRevoke(url.Values{"token": {token}}, other.clientID, other.secret, "")
			if got.Code != http.StatusOK || got.Code != want.Code || got.Body.String() != want.Body.String() {
				t.Errorf("got %d %q, want the unknown-token answer %d %q", got.Code, got.Body.String(), want.Code, want.Body.String())
			}
			if !owner.live(t, token) {
				t.Error("a client revoked another client's token")
			}
		}
	})
}

func TestMCPOAuthRevokeReportsDatabaseFailure(t *testing.T) {
	fx := newRevokeFixture(t, "none")
	for _, tc := range []struct{ failOn, token string }{
		{"GetMCPOAuthTokenByHash", fx.access},
		{"RevokeMCPOAuthTokenByHash", fx.access},
		{"RevokeMCPOAuthGrantByID", fx.refresh},
		{"RevokeMCPOAuthTokensByGrant", fx.refresh},
	} {
		rec := postRevoke(url.Values{"token": {tc.token}}, "", "", tc.failOn)
		if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "server_error") {
			t.Errorf("%s failed: got %d %s, want 500 server_error", tc.failOn, rec.Code, rec.Body.String())
		}
	}
	// A retry after the failure clears completes the revocation.
	if rec := postRevoke(url.Values{"token": {fx.refresh}}, "", "", ""); rec.Code != http.StatusOK || fx.live(t, fx.refresh) {
		t.Fatalf("retry = %d %s, want 200 and revoked", rec.Code, rec.Body.String())
	}
}
