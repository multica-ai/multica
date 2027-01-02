package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/auth"
)

func TestRequestMetadata_ResolvesClientAndGeneratesRequestID(t *testing.T) {
	var gotMeta *RequestMeta
	var gotID string
	h := RequestMetadata(prefixes("10.0.0.0/8"))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMeta = RequestMetaFromContext(r.Context())
		gotID = chimw.GetReqID(r.Context())
	}))

	req := httptest.NewRequest("GET", "/api/me", nil)
	req.RemoteAddr = "10.0.0.1:9000"
	req.Header.Set("X-Forwarded-For", "1.1.1.1, 198.51.100.42")
	req.Header.Set("X-Request-Id", "client-chosen-id")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	if gotMeta == nil {
		t.Fatal("request metadata missing from context")
	}
	if gotMeta.ClientIP.String() != "198.51.100.42" || gotMeta.PeerIP.String() != "10.0.0.1" {
		t.Fatalf("meta = client %s peer %s, want 198.51.100.42 / 10.0.0.1", gotMeta.ClientIP, gotMeta.PeerIP)
	}
	if gotID == "" || gotID == "client-chosen-id" {
		t.Fatalf("request id = %q, want a server-generated id", gotID)
	}
	if id, err := uuid.Parse(gotID); err != nil || id.Version() != 4 || id.Variant() != uuid.RFC4122 || id.String() != gotID {
		t.Fatalf("request id = %q, want a canonical UUIDv4", gotID)
	}
	if values := w.Header().Values("X-Request-ID"); len(values) != 1 || values[0] != gotID {
		t.Fatalf("response request IDs = %v, want only %q", values, gotID)
	}
}

func TestAuth_RecordsSessionPrincipal(t *testing.T) {
	claims := validClaims()
	claims["sid"] = "session-123"
	claims[auth.SessionClientClaim] = auth.SessionClientHandoff
	token := generateToken(claims, auth.JWTSecret())

	cases := []struct {
		name   string
		attach func(*http.Request)
		want   CredentialType
	}{
		{"bearer", func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }, CredentialSessionBearer},
		{"cookie", func(r *http.Request) { r.AddCookie(&http.Cookie{Name: auth.AuthCookieName, Value: token}) }, CredentialSessionCookie},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got Principal
			var ok bool
			h := Auth(nil, nil, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got, ok = PrincipalFromContext(r.Context())
			}))
			req := httptest.NewRequest("GET", "/api/me", nil)
			tc.attach(req)
			h.ServeHTTP(httptest.NewRecorder(), req)

			if !ok {
				t.Fatal("no principal recorded")
			}
			if got.CredentialType != tc.want || got.UserID != "test-user-id" || got.Client != auth.SessionClientHandoff {
				t.Fatalf("principal = %+v", got)
			}
			if !strings.HasPrefix(got.CredentialRef, "sid:") || strings.Contains(got.CredentialRef, "session-123") {
				t.Fatalf("credential ref %q must be a digest of the session id", got.CredentialRef)
			}
		})
	}
}

func TestAuth_RecordsPATPrincipal(t *testing.T) {
	rdb := newRedisTestClient(t)
	cache := auth.NewPATCache(rdb)
	const rawToken = "mul_principal_test_token"
	cache.SetEntry(t.Context(), auth.HashToken(rawToken), auth.CachedPAT{
		UserID:      "pat-user",
		TokenID:     "token-id",
		TokenPrefix: "mul_prin",
	}, auth.AuthCacheTTL)

	var got Principal
	h := Auth(nil, cache, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, _ = PrincipalFromContext(r.Context())
	}))
	req := httptest.NewRequest("GET", "/api/me", nil)
	req.Header.Set("Authorization", "Bearer "+rawToken)
	h.ServeHTTP(httptest.NewRecorder(), req)

	want := Principal{CredentialType: CredentialPAT, CredentialRef: "mul_prin", UserID: "pat-user"}
	if got != want {
		t.Fatalf("principal = %+v, want %+v", got, want)
	}
}

func TestRequestLogger_LogsClientIPAndCredentialType(t *testing.T) {
	buf := withCapturedLogs(t)

	token := generateToken(validClaims(), auth.JWTSecret())
	h := RequestMetadata(nil)(RequestLogger(Auth(nil, nil, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))))
	req := httptest.NewRequest("GET", "/api/me", nil)
	req.RemoteAddr = "203.0.113.9:1234"
	req.Header.Set("Authorization", "Bearer "+token)
	h.ServeHTTP(httptest.NewRecorder(), req)

	out := buf.String()
	for _, want := range []string{"client_ip=203.0.113.9", "credential_type=session_bearer"} {
		if !strings.Contains(out, want) {
			t.Fatalf("log line missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, token) {
		t.Fatal("log line contains the raw token")
	}
}
