package mcpoauth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/auth"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type fakeRow struct {
	scan func(dest ...any) error
}

func (r fakeRow) Scan(dest ...any) error { return r.scan(dest...) }

type revokeFakeDB struct {
	clients       map[string]db.McpOauthClient
	tokens        map[string]db.GetMCPOAuthTokenByHashRow
	lookupErr     error
	revokeTokErr  error
	revokedTokens []string
	revokedGrants []pgtype.UUID
	revokedByG    []pgtype.UUID
	tokenLookups  int
}

func (f *revokeFakeDB) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	switch {
	case strings.Contains(sql, "UPDATE mcp_oauth_grant"):
		f.revokedGrants = append(f.revokedGrants, args[0].(pgtype.UUID))
		return pgconn.NewCommandTag("UPDATE 1"), nil
	case strings.Contains(sql, "UPDATE mcp_oauth_token") && strings.Contains(sql, "WHERE grant_id"):
		f.revokedByG = append(f.revokedByG, args[0].(pgtype.UUID))
		return pgconn.NewCommandTag("UPDATE 1"), nil
	default:
		return pgconn.CommandTag{}, errors.New("unexpected Exec: " + sql)
	}
}

func (f *revokeFakeDB) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	return nil, errors.New("unexpected Query: " + sql)
}

func (f *revokeFakeDB) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	switch {
	case strings.Contains(sql, "FROM mcp_oauth_client"):
		clientID := args[0].(string)
		c, ok := f.clients[clientID]
		if !ok {
			return fakeRow{scan: func(...any) error { return pgx.ErrNoRows }}
		}
		return fakeRow{scan: func(dest ...any) error {
			*(dest[0].(*string)) = c.ClientID
			*(dest[1].(*pgtype.Text)) = c.ClientSecretHash
			*(dest[2].(*string)) = c.ClientName
			*(dest[3].(*[]byte)) = c.RedirectUris
			*(dest[4].(*string)) = c.TokenEndpointAuthMethod
			*(dest[5].(*string)) = c.ClientUri
			*(dest[6].(*pgtype.Timestamptz)) = c.CreatedAt
			*(dest[7].(*pgtype.Timestamptz)) = c.LastUsedAt
			return nil
		}}

	case strings.Contains(sql, "FROM mcp_oauth_token t"):
		f.tokenLookups++
		if f.lookupErr != nil {
			return fakeRow{scan: func(...any) error { return f.lookupErr }}
		}
		hash := args[0].(string)
		row, ok := f.tokens[hash]
		if !ok {
			return fakeRow{scan: func(...any) error { return pgx.ErrNoRows }}
		}
		return fakeRow{scan: func(dest ...any) error {
			*(dest[0].(*pgtype.UUID)) = row.ID
			*(dest[1].(*pgtype.UUID)) = row.GrantID
			*(dest[2].(*pgtype.UUID)) = row.UserID
			*(dest[3].(*pgtype.UUID)) = row.WorkspaceID
			*(dest[4].(*string)) = row.TokenHash
			*(dest[5].(*string)) = row.TokenPrefix
			*(dest[6].(*string)) = row.TokenType
			*(dest[7].(*pgtype.Timestamptz)) = row.ExpiresAt
			*(dest[8].(*pgtype.Timestamptz)) = row.RotatedAt
			*(dest[9].(*pgtype.Timestamptz)) = row.RevokedAt
			*(dest[10].(*pgtype.Timestamptz)) = row.CreatedAt
			*(dest[11].(*string)) = row.ClientID
			*(dest[12].(*string)) = row.ClientName
			*(dest[13].(*[]string)) = row.Scopes
			*(dest[14].(*string)) = row.Resource
			*(dest[15].(*pgtype.Timestamptz)) = row.GrantRevokedAt
			return nil
		}}

	case strings.Contains(sql, "UPDATE mcp_oauth_token") && strings.Contains(sql, "WHERE token_hash"):
		hash := args[0].(string)
		if f.revokeTokErr != nil {
			return fakeRow{scan: func(...any) error { return f.revokeTokErr }}
		}
		f.revokedTokens = append(f.revokedTokens, hash)
		row := f.tokens[hash]
		return fakeRow{scan: func(dest ...any) error {
			*(dest[0].(*pgtype.UUID)) = row.GrantID
			*(dest[1].(*string)) = row.TokenType
			return nil
		}}

	default:
		return fakeRow{scan: func(...any) error { return errors.New("unexpected QueryRow: " + sql) }}
	}
}

func postRevoke(svc *Service, form url.Values, basicUser, basicPass string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/oauth/revoke", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if basicUser != "" {
		req.SetBasicAuth(basicUser, basicPass)
	}
	rec := httptest.NewRecorder()
	svc.HandleRevoke(rec, req)
	return rec
}

func decodeOAuthErr(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error body %q: %v", rec.Body.String(), err)
	}
	return body.Error
}

func TestHandleRevoke_ClientAuthenticationAndOraclePrevention(t *testing.T) {
	const (
		confID     = "moc_confidential"
		confSecret = "mocs_super_secret"
		pubID      = "moc_public"
		otherID    = "moc_other"
		otherSec   = "mocs_other_secret"

		confAccessRaw  = "moa_conf_access_token"
		confRefreshRaw = "mor_conf_refresh_token"
		pubAccessRaw   = "moa_pub_access_token"
	)

	confGrantID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	pubGrantID := pgtype.UUID{Bytes: uuid.New(), Valid: true}

	newFixture := func() (*Service, *revokeFakeDB) {
		fake := &revokeFakeDB{
			clients: map[string]db.McpOauthClient{
				confID: {
					ClientID:                confID,
					ClientSecretHash:        pgtype.Text{String: auth.HashToken(confSecret), Valid: true},
					TokenEndpointAuthMethod: "client_secret_basic",
				},
				otherID: {
					ClientID:                otherID,
					ClientSecretHash:        pgtype.Text{String: auth.HashToken(otherSec), Valid: true},
					TokenEndpointAuthMethod: "client_secret_post",
				},
				pubID: {
					ClientID:                pubID,
					TokenEndpointAuthMethod: "none",
				},
			},
			tokens: map[string]db.GetMCPOAuthTokenByHashRow{
				auth.HashToken(confAccessRaw): {
					GrantID:   confGrantID,
					TokenHash: auth.HashToken(confAccessRaw),
					TokenType: "access",
					ClientID:  confID,
				},
				auth.HashToken(confRefreshRaw): {
					GrantID:   confGrantID,
					TokenHash: auth.HashToken(confRefreshRaw),
					TokenType: "refresh",
					ClientID:  confID,
				},
				auth.HashToken(pubAccessRaw): {
					GrantID:   pubGrantID,
					TokenHash: auth.HashToken(pubAccessRaw),
					TokenType: "access",
					ClientID:  pubID,
				},
			},
		}
		return New(Config{Queries: db.New(fake)}), fake
	}

	t.Run("confidential client token cannot be revoked without client_id", func(t *testing.T) {
		svc, fake := newFixture()
		rec := postRevoke(svc, url.Values{"token": {confAccessRaw}}, "", "")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401 (%s)", rec.Code, rec.Body.String())
		}
		if got := decodeOAuthErr(t, rec); got != "invalid_client" {
			t.Errorf("error = %q, want invalid_client", got)
		}
		if len(fake.revokedTokens) != 0 || len(fake.revokedGrants) != 0 {
			t.Errorf("token must not be revoked without confidential client auth")
		}
	})

	t.Run("confidential client refresh token cannot be revoked without client_id even if client_secret is passed alone", func(t *testing.T) {
		svc, fake := newFixture()
		rec := postRevoke(svc, url.Values{"token": {confRefreshRaw}, "client_secret": {confSecret}}, "", "")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401 (%s)", rec.Code, rec.Body.String())
		}
		if len(fake.revokedGrants) != 0 || len(fake.revokedByG) != 0 {
			t.Errorf("grant family must not be revoked without client_id")
		}
	})

	t.Run("confidential client revokes own access token with Basic auth", func(t *testing.T) {
		svc, fake := newFixture()
		rec := postRevoke(svc, url.Values{"token": {confAccessRaw}}, confID, confSecret)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body.String())
		}
		if len(fake.revokedTokens) != 1 || fake.revokedTokens[0] != auth.HashToken(confAccessRaw) {
			t.Errorf("revokedTokens = %v, want [%s]", fake.revokedTokens, auth.HashToken(confAccessRaw))
		}
	})

	t.Run("confidential client revokes own refresh token grant family with form auth", func(t *testing.T) {
		svc, fake := newFixture()
		rec := postRevoke(svc, url.Values{
			"token":         {confRefreshRaw},
			"client_id":     {confID},
			"client_secret": {confSecret},
		}, "", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body.String())
		}
		if len(fake.revokedGrants) != 1 || fake.revokedGrants[0] != confGrantID {
			t.Errorf("revokedGrants = %v, want [%v]", fake.revokedGrants, confGrantID)
		}
		if len(fake.revokedByG) != 1 || fake.revokedByG[0] != confGrantID {
			t.Errorf("revokedByG = %v, want [%v]", fake.revokedByG, confGrantID)
		}
	})

	t.Run("invalid client credentials fail with 401 before token lookup even for unknown token", func(t *testing.T) {
		svc, fake := newFixture()
		rec := postRevoke(svc, url.Values{"token": {"moa_does_not_exist"}}, confID, "wrong_secret")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401 (%s)", rec.Code, rec.Body.String())
		}
		if got := decodeOAuthErr(t, rec); got != "invalid_client" {
			t.Errorf("error = %q, want invalid_client", got)
		}
		if fake.tokenLookups != 0 {
			t.Errorf("tokenLookups = %d, want 0 (client auth must run first)", fake.tokenLookups)
		}
	})

	t.Run("authenticated client submitting another client's token gets 200 without revoking (no existence oracle)", func(t *testing.T) {
		svc, fake := newFixture()
		rec := postRevoke(svc, url.Values{"token": {confAccessRaw}}, otherID, otherSec)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body.String())
		}
		if len(fake.revokedTokens) != 0 || len(fake.revokedGrants) != 0 {
			t.Errorf("other client's token must not be revoked")
		}
	})

	t.Run("public client can revoke own token with or without client_id", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			form url.Values
		}{
			{"without_client_id", url.Values{"token": {pubAccessRaw}}},
			{"with_client_id", url.Values{"token": {pubAccessRaw}, "client_id": {pubID}}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				svc, fake := newFixture()
				rec := postRevoke(svc, tc.form, "", "")
				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body.String())
				}
				if len(fake.revokedTokens) != 1 || fake.revokedTokens[0] != auth.HashToken(pubAccessRaw) {
					t.Errorf("revokedTokens = %v, want [%s]", fake.revokedTokens, auth.HashToken(pubAccessRaw))
				}
			})
		}
	})

	t.Run("unknown token returns 200 OK", func(t *testing.T) {
		svc, _ := newFixture()
		rec := postRevoke(svc, url.Values{"token": {"moa_unknown"}}, "", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body.String())
		}
	})

	t.Run("already-revoked access token returns 200 OK idempotently", func(t *testing.T) {
		svc, fake := newFixture()
		fake.revokeTokErr = pgx.ErrNoRows
		rec := postRevoke(svc, url.Values{"token": {pubAccessRaw}}, "", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body.String())
		}
	})

	t.Run("database error during token lookup returns 500 server_error", func(t *testing.T) {
		svc, fake := newFixture()
		fake.lookupErr = errors.New("connection refused")
		rec := postRevoke(svc, url.Values{"token": {pubAccessRaw}}, "", "")
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500 (%s)", rec.Code, rec.Body.String())
		}
		if got := decodeOAuthErr(t, rec); got != "server_error" {
			t.Errorf("error = %q, want server_error", got)
		}
	})
}

