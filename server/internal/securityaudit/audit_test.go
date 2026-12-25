package securityaudit

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/middleware"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestIPKey(t *testing.T) {
	cases := map[string]string{
		"203.0.113.7":              "203.0.113.7",
		"::ffff:203.0.113.7":       "203.0.113.7",
		"2001:db8:1:2:3:4:5:6":     "2001:db8:1:2::/64",
		"2001:db8:1:2:ffff::1":     "2001:db8:1:2::/64",
		"2001:db8:1:3::1":          "2001:db8:1:3::/64",
		"fe80::1%eth0":             "fe80::/64",
		"2001:db8:aaaa:bbbb:cc::1": "2001:db8:aaaa:bbbb::/64",
	}
	for in, want := range cases {
		if got := IPKey(netip.MustParseAddr(in)); got != want {
			t.Errorf("IPKey(%s) = %q, want %q", in, got, want)
		}
	}
	if got := IPKey(netip.Addr{}); got != "" {
		t.Errorf("IPKey(invalid) = %q, want empty", got)
	}
}

func requestCtx(p *middleware.Principal) context.Context {
	meta := &middleware.RequestMeta{
		ClientIP:  netip.MustParseAddr("198.51.100.4"),
		PeerIP:    netip.MustParseAddr("10.0.0.2"),
		UserAgent: "test-agent/1.0",
	}
	ctx := middleware.WithRequestMeta(context.Background(), meta)
	ctx = middleware.SetClientMetadata(ctx, "desktop", "1.2.3", "darwin")
	if p != nil {
		ctx = middleware.WithPrincipal(ctx, *p)
	}
	return ctx
}

func TestBuildParamsTakesActorAndOriginFromRequest(t *testing.T) {
	const user = "11111111-1111-4111-8111-111111111111"
	const agent = "22222222-2222-4222-8222-222222222222"

	t.Run("session member", func(t *testing.T) {
		ctx := requestCtx(&middleware.Principal{CredentialType: middleware.CredentialSessionCookie, CredentialRef: "sid:abcd", UserID: user})
		p := buildParams(ctx, Event{Action: ActionAgentEnvRevealed, WorkspaceID: user})
		if p.ActorType != ActorMember || uuidString(p.ActorID) != user {
			t.Fatalf("actor = %s/%s", p.ActorType, uuidString(p.ActorID))
		}
		if p.CredentialType.String != "session_cookie" || p.CredentialRef.String != "sid:abcd" {
			t.Fatalf("credential = %v/%v", p.CredentialType, p.CredentialRef)
		}
		if p.ClientIp == nil || p.ClientIp.String() != "198.51.100.4" || p.RemoteAddr.String() != "10.0.0.2" {
			t.Fatalf("addresses = %v / %v", p.ClientIp, p.RemoteAddr)
		}
		if p.UserAgent.String != "test-agent/1.0" || p.ClientPlatform.String != "desktop" || p.ClientVersion.String != "1.2.3" {
			t.Fatalf("client = %v %v %v", p.UserAgent, p.ClientPlatform, p.ClientVersion)
		}
		if p.Severity != SeverityMedium || !p.EscalateOnNewIp || p.IpKey.String != "198.51.100.4" {
			t.Fatalf("severity = %s escalate = %v key = %v", p.Severity, p.EscalateOnNewIp, p.IpKey)
		}
		if p.Outcome != OutcomeSuccess {
			t.Fatalf("outcome = %s", p.Outcome)
		}
	})

	t.Run("task token is the agent acting for a member", func(t *testing.T) {
		ctx := requestCtx(&middleware.Principal{CredentialType: middleware.CredentialTaskToken, CredentialRef: "task", UserID: user, AgentID: agent})
		p := buildParams(ctx, Event{Action: ActionAgentMCPConfigUpdated})
		if p.ActorType != ActorAgent || uuidString(p.ActorID) != agent {
			t.Fatalf("actor = %s/%s", p.ActorType, uuidString(p.ActorID))
		}
		var details map[string]any
		_ = json.Unmarshal(p.Details, &details)
		if details["on_behalf_of_user_id"] != user {
			t.Fatalf("details = %v", details)
		}
		if p.EscalateOnNewIp {
			t.Fatal("agent actions must not use the member new-address rule")
		}
	})

	t.Run("no credential is anonymous", func(t *testing.T) {
		p := buildParams(requestCtx(nil), Event{Action: ActionLoginFailed, Outcome: OutcomeFailure})
		if p.ActorType != ActorAnonymous || p.ActorID.Valid {
			t.Fatalf("actor = %s/%v", p.ActorType, p.ActorID)
		}
		if p.Severity != SeverityMedium || p.Outcome != OutcomeFailure {
			t.Fatalf("severity/outcome = %s/%s", p.Severity, p.Outcome)
		}
	})

	t.Run("explicit actor wins and explicit severity disables escalation", func(t *testing.T) {
		ctx := requestCtx(&middleware.Principal{CredentialType: middleware.CredentialPAT, UserID: user})
		p := buildParams(ctx, Event{Action: ActionPATCreated, ActorType: ActorSystem, Severity: SeverityHigh})
		if p.ActorType != ActorSystem || p.ActorID.Valid {
			t.Fatalf("actor = %s/%v", p.ActorType, p.ActorID)
		}
		if p.Severity != SeverityHigh || p.EscalateOnNewIp {
			t.Fatalf("severity = %s escalate = %v", p.Severity, p.EscalateOnNewIp)
		}
	})

	t.Run("outside a request", func(t *testing.T) {
		p := buildParams(context.Background(), Event{Action: ActionRuntimeDeleted, ActorType: ActorSystem})
		if p.ClientIp != nil || p.IpKey.Valid || p.CredentialType.Valid || p.RequestID.Valid {
			t.Fatalf("unexpected request fields: %+v", p)
		}
	})
}

func TestMarshalDetailsIsBounded(t *testing.T) {
	if got := string(marshalDetails(nil)); got != "{}" {
		t.Fatalf("empty details = %s", got)
	}
	big := map[string]any{"keys": strings.Repeat("k", maxDetailsBytes)}
	if got := string(marshalDetails(big)); got != `{"details_truncated":true}` {
		t.Fatalf("oversized details = %s", got)
	}
}

func TestDeniedRecorderAllowsOncePerMinutePerCaller(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	d := NewDeniedRecorder(nil)
	d.now = func() time.Time { return now }
	if !d.allow("user-a") {
		t.Fatal("first refusal must be recorded")
	}
	if d.allow("user-a") {
		t.Fatal("second refusal within a minute must be dropped")
	}
	if !d.allow("user-b") {
		t.Fatal("another caller is limited separately")
	}
	now = now.Add(deniedInterval)
	if !d.allow("user-a") {
		t.Fatal("refusal after a minute must be recorded")
	}
}

func TestDeniedEventUsesOnlyTheVerifiedWorkspace(t *testing.T) {
	const user = "11111111-1111-4111-8111-111111111111"
	const claimed = "33333333-3333-4333-8333-333333333333"
	const verified = "44444444-4444-4444-8444-444444444444"
	newReq := func(p *middleware.Principal) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/api/workspaces/"+claimed+"/agents", nil)
		r.Header.Set("X-Workspace-ID", claimed)
		return r.WithContext(requestCtx(p))
	}
	member := &middleware.Principal{CredentialType: middleware.CredentialSessionCookie, UserID: user}

	t.Run("membership never verified", func(t *testing.T) {
		_, ev, key := deniedEvent(newReq(member), http.StatusForbidden)
		if ev.WorkspaceID != "" {
			t.Fatalf("workspace = %q, want account-level", ev.WorkspaceID)
		}
		if key != user {
			t.Fatalf("key = %q", key)
		}
	})

	t.Run("membership verified, then refused", func(t *testing.T) {
		r := newReq(member)
		middleware.SetMemberContext(r.Context(), verified, db.Member{})
		_, ev, _ := deniedEvent(r, http.StatusForbidden)
		if ev.WorkspaceID != verified {
			t.Fatalf("workspace = %q, want the verified %q", ev.WorkspaceID, verified)
		}
	})

	t.Run("anonymous caller", func(t *testing.T) {
		r := newReq(nil)
		middleware.MarkWorkspaceVerified(r.Context(), verified)
		_, ev, key := deniedEvent(r, http.StatusUnauthorized)
		if ev.WorkspaceID != "" || key != "ip:198.51.100.4" {
			t.Fatalf("workspace = %q key = %q", ev.WorkspaceID, key)
		}
	})
}
