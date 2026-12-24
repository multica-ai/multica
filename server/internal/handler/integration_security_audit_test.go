package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/integrations/channelaudit"
	dingtalkintegration "github.com/multica-ai/multica/server/internal/integrations/dingtalk"
	slackintegration "github.com/multica-ai/multica/server/internal/integrations/slack"
	telegramintegration "github.com/multica-ai/multica/server/internal/integrations/telegram"
	"github.com/multica-ai/multica/server/internal/securityaudit"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// TestRedeemBindingToken_RecordsIMAccountBound: a member redeeming an IM
// binding token leaves an integration.im_account.bound row naming that member,
// with the platform and a hash of the external user id, never the token or the
// raw id.
func TestRedeemBindingToken_RecordsIMAccountBound(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	type minted struct{ raw string }
	cases := []struct {
		platform string
		extUser  string
		mint     func(ctx context.Context, installationID string) (minted, error)
		redeem   func(w http.ResponseWriter, r *http.Request)
		body     func(raw string) any
	}{
		{
			platform: "slack",
			extUser:  "U-AUDIT-BIND-1",
			mint: func(ctx context.Context, installationID string) (minted, error) {
				tok, err := slackintegration.NewBindingTokenService(testHandler.Queries, testPool).
					Mint(ctx, parseUUID(testWorkspaceID), parseUUID(installationID), "U-AUDIT-BIND-1")
				return minted{tok.Raw}, err
			},
			redeem: (&Handler{
				Bus:                events.New(),
				Queries:            testHandler.Queries,
				SlackBindingTokens: slackintegration.NewBindingTokenService(testHandler.Queries, testPool),
			}).RedeemSlackBindingToken,
			body: func(raw string) any { return RedeemSlackBindingTokenRequest{Token: raw} },
		},
		{
			platform: "telegram",
			extUser:  "424242001",
			mint: func(ctx context.Context, installationID string) (minted, error) {
				tok, err := telegramintegration.NewBindingTokenService(testHandler.Queries, testPool).
					Mint(ctx, parseUUID(testWorkspaceID), parseUUID(installationID), "424242001")
				return minted{tok.Raw}, err
			},
			redeem: (&Handler{
				Bus:                   events.New(),
				Queries:               testHandler.Queries,
				TelegramBindingTokens: telegramintegration.NewBindingTokenService(testHandler.Queries, testPool),
			}).RedeemTelegramBindingToken,
			body: func(raw string) any { return RedeemTelegramBindingTokenRequest{Token: raw} },
		},
		{
			platform: "dingtalk",
			extUser:  "staff-audit-bind-1",
			mint: func(ctx context.Context, installationID string) (minted, error) {
				tok, err := dingtalkintegration.NewBindingTokenService(testHandler.Queries, testPool).
					Mint(ctx, parseUUID(testWorkspaceID), parseUUID(installationID), "staff-audit-bind-1")
				return minted{tok.Raw}, err
			},
			redeem: (&Handler{
				Bus:                   events.New(),
				Queries:               testHandler.Queries,
				DingTalkBindingTokens: dingtalkintegration.NewBindingTokenService(testHandler.Queries, testPool),
			}).RedeemDingTalkBindingToken,
			body: func(raw string) any { return RedeemDingTalkBindingTokenRequest{Token: raw} },
		},
	}

	for _, tc := range cases {
		t.Run(tc.platform, func(t *testing.T) {
			agentID := createHandlerTestAgent(t, "im-bind-audit-"+tc.platform, nil)
			installationID := dbfx.Insert(t, "channel_installation", testutil.Cols{
				"workspace_id":      testWorkspaceID,
				"agent_id":          agentID,
				"channel_type":      tc.platform,
				"config":            []byte(`{"app_id":"im-bind-audit-` + tc.platform + `"}`),
				"installer_user_id": testUserID,
			})
			dbfx.Cleanup(t, `DELETE FROM channel_user_binding WHERE installation_id = $1`, installationID)
			dbfx.Cleanup(t, `DELETE FROM channel_binding_token WHERE installation_id = $1`, installationID)

			tok, err := tc.mint(context.Background(), installationID)
			if err != nil {
				t.Fatalf("mint: %v", err)
			}
			w := httptest.NewRecorder()
			tc.redeem(w, asAutomationAuditMember(newRequest(http.MethodPost, "/api/"+tc.platform+"/binding/redeem", tc.body(tok.raw))))
			if w.Code != http.StatusOK {
				t.Fatalf("redeem: %d %s", w.Code, w.Body.String())
			}

			row := requireOneAutomationAuditRow(t, securityaudit.ActionIMAccountBound, installationID)
			if row.ActorType != securityaudit.ActorMember || row.ActorID != testUserID {
				t.Fatalf("actor = %s/%s, want member/%s", row.ActorType, row.ActorID, testUserID)
			}
			if row.Details["platform"] != tc.platform ||
				row.Details["installation_id"] != installationID ||
				row.Details["external_user_id_hash"] != channelaudit.ExternalUserIDHash(tc.extUser) {
				t.Fatalf("details = %s", row.RawJSON)
			}
			if strings.Contains(row.RawJSON, tok.raw) || strings.Contains(row.RawJSON, tc.extUser) {
				t.Fatalf("details leak the binding token or raw external id: %s", row.RawJSON)
			}
		})
	}
}

// assertGitHubRepoConnectedAudit checks the integration.repo.connected row the
// GitHub setup callback writes for a newly bound installation. The public
// callback has no member session, so the actor is system.
func assertGitHubRepoConnectedAudit(t *testing.T, installationID int64, wantRow bool) {
	t.Helper()
	var (
		count     int
		actorType string
		details   string
	)
	err := testPool.QueryRow(context.Background(), `
		SELECT count(*) OVER (), actor_type, details::text
		FROM security_audit_event
		WHERE action = $1 AND workspace_id = $2 AND details->>'installation_id' = $3
		LIMIT 1`, securityaudit.ActionRepoConnected, testWorkspaceID, strconv.FormatInt(installationID, 10),
	).Scan(&count, &actorType, &details)
	if !wantRow {
		if err == nil {
			t.Fatalf("refused bind wrote a repo.connected audit row: %s", details)
		}
		return
	}
	if err != nil {
		t.Fatalf("repo.connected audit row: %v", err)
	}
	if count != 1 || actorType != securityaudit.ActorSystem ||
		!strings.Contains(details, `"provider": "github"`) || !strings.Contains(details, `"account_login": "admin-org"`) {
		t.Fatalf("repo.connected audit: count=%d actor=%s details=%s", count, actorType, details)
	}
}
