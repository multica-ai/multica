package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-redis/redismock/v9"

	"github.com/multica-ai/multica/server/internal/auth"
)

func TestAuth_RejectsMCPScopedPATOnRESTAPI(t *testing.T) {
	rawToken := "mul_mcp_only_token_123456"
	hash := auth.HashToken(rawToken)

	rdb, mock := redismock.NewClientMock()
	cache := auth.NewPATCache(rdb)
	mock.ExpectGet("mul:auth:pat:v4:" + hash).SetVal(`{"u":"user-1","p":"mul_mcp_only","s":["mcp:read"]}`)

	called := false
	h := Auth(nil, cache, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/issues", nil)
	req.Header.Set("Authorization", "Bearer "+rawToken)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 (body: %s)", rec.Code, rec.Body.String())
	}
	if called {
		t.Fatal("next handler should not be called for MCP-scoped PAT on REST API")
	}
}

func TestDaemonAuth_RejectsMCPScopedPAT(t *testing.T) {
	rawToken := "mul_mcp_only_daemon_123456"
	hash := auth.HashToken(rawToken)

	rdb, mock := redismock.NewClientMock()
	cache := auth.NewPATCache(rdb)
	mock.ExpectGet("mul:auth:pat:v4:" + hash).SetVal(`{"u":"user-1","p":"mul_mcp_only","s":["mcp:read","mcp:write"]}`)

	called := false
	h := DaemonAuth(nil, cache, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodPost, "/api/daemon/register", nil)
	req.Header.Set("Authorization", "Bearer "+rawToken)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 (body: %s)", rec.Code, rec.Body.String())
	}
	if called {
		t.Fatal("daemon handler should not be called for MCP-scoped PAT")
	}
}

func TestDaemonAuth_AttachesWorkspaceBoundPATContext(t *testing.T) {
	rawToken := "mul_full_ws_bound_daemon_123456"
	hash := auth.HashToken(rawToken)

	rdb, mock := redismock.NewClientMock()
	cache := auth.NewPATCache(rdb)
	mock.ExpectGet("mul:auth:pat:v4:" + hash).SetVal(`{"u":"user-1","p":"mul_full_ws_","s":["full"],"w":"ws-locked"}`)

	var gotPAT PATAuth
	var hasPAT bool
	h := DaemonAuth(nil, cache, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPAT, hasPAT = PersonalAccessTokenFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/daemon/workspaces", nil)
	req.Header.Set("Authorization", "Bearer "+rawToken)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !hasPAT || gotPAT.WorkspaceID != "ws-locked" {
		t.Fatalf("expected PATAuth with WorkspaceID=ws-locked in context, got (%+v, %v)", gotPAT, hasPAT)
	}
}

func TestMCPAuth_EnforcesPATOnlyAndStampsMCPActorSource(t *testing.T) {
	t.Run("rejects missing bearer", func(t *testing.T) {
		h := MCPAuth(nil, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Fatal("should not reach handler")
		}))
		req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})

	t.Run("rejects mat_ task token and cookie", func(t *testing.T) {
		h := MCPAuth(nil, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Fatal("should not reach handler")
		}))
		req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		req.Header.Set("Authorization", "Bearer mat_task_secret")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("mat_ status = %d, want 401", rec.Code)
		}

		req2 := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		req2.AddCookie(&http.Cookie{Name: auth.AuthCookieName, Value: "jwt-cookie"})
		rec2 := httptest.NewRecorder()
		h.ServeHTTP(rec2, req2)
		if rec2.Code != http.StatusUnauthorized {
			t.Fatalf("cookie status = %d, want 401", rec2.Code)
		}
	})

	t.Run("accepts mul_ PAT and strips forged headers", func(t *testing.T) {
		rawToken := "mul_valid_mcp_token_987654"
		hash := auth.HashToken(rawToken)
		rdb, mock := redismock.NewClientMock()
		cache := auth.NewPATCache(rdb)
		mock.ExpectGet("mul:auth:pat:v4:" + hash).SetVal(`{"u":"user-42","p":"mul_valid_mc","s":["mcp:read"],"w":"ws-9"}`)

		var gotActorSource, gotUserID, gotAgentID string
		var gotPAT PATAuth
		h := MCPAuth(nil, cache)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotActorSource = r.Header.Get("X-Actor-Source")
			gotUserID = r.Header.Get("X-User-ID")
			gotAgentID = r.Header.Get("X-Agent-ID")
			gotPAT, _ = PersonalAccessTokenFromContext(r.Context())
			w.WriteHeader(http.StatusOK)
		}))

		req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		req.Header.Set("Authorization", "Bearer "+rawToken)
		req.Header.Set("X-Actor-Source", "member")
		req.Header.Set("X-Agent-ID", "forged-agent")
		req.Header.Set("X-User-ID", "forged-user")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
		}
		if gotActorSource != "mcp" {
			t.Fatalf("X-Actor-Source = %q, want mcp", gotActorSource)
		}
		if gotUserID != "user-42" {
			t.Fatalf("X-User-ID = %q, want user-42", gotUserID)
		}
		if gotAgentID != "" {
			t.Fatalf("X-Agent-ID was not stripped: %q", gotAgentID)
		}
		if gotPAT.WorkspaceID != "ws-9" || len(gotPAT.Scopes) != 1 || gotPAT.Scopes[0] != "mcp:read" {
			t.Fatalf("unexpected PATAuth in context: %+v", gotPAT)
		}
	})
}

func TestWorkspaceMiddleware_EnforcesPATWorkspaceBinding(t *testing.T) {
	h := buildMiddleware(nil, func(r *http.Request) (string, error) {
		return "ws-other", nil
	}, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("should not reach handler for mismatched workspace")
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/issues", nil)
	req.Header.Set("X-User-ID", "user-1")
	req = req.WithContext(WithPersonalAccessToken(context.Background(), PATAuth{
		UserID:      "user-1",
		WorkspaceID: "ws-bound",
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 (body: %s)", rec.Code, rec.Body.String())
	}
}

func TestAuthAndDaemonAuth_RejectMCPOAuthAccessToken(t *testing.T) {
	rawOAuth := "moa_0123456789abcdef0123456789abcdef"

	t.Run("REST Auth rejects moa_ token", func(t *testing.T) {
		h := Auth(nil, nil, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Fatal("REST handler must not accept moa_ OAuth access token")
		}))
		req := httptest.NewRequest(http.MethodGet, "/api/issues", nil)
		req.Header.Set("Authorization", "Bearer "+rawOAuth)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})

	t.Run("DaemonAuth rejects moa_ token", func(t *testing.T) {
		h := DaemonAuth(nil, nil, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Fatal("DaemonAuth must not accept moa_ OAuth access token")
		}))
		req := httptest.NewRequest(http.MethodPost, "/api/daemon/register", nil)
		req.Header.Set("Authorization", "Bearer "+rawOAuth)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})

	t.Run("MCPAuth 401 advertises RFC 9728 resource_metadata", func(t *testing.T) {
		h := MCPAuthWithPublicURL(nil, nil, "https://api.multica.ai")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		req := httptest.NewRequest(http.MethodPost, "/w/acme/mcp", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
		got := rec.Header().Get("WWW-Authenticate")
		want := `Bearer realm="multica-mcp", resource_metadata="https://api.multica.ai/.well-known/oauth-protected-resource/w/acme/mcp"`
		if got != want {
			t.Fatalf("WWW-Authenticate = %q, want %q", got, want)
		}
	})
}
