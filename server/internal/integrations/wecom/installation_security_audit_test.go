package wecom

// Every WeCom bot connection — the manual form and the scan worker both go
// through Upsert — writes an integration.im_bot.installed row in the install
// transaction, attributed to the installer and free of the bot secret.

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/securityaudit"
	"github.com/multica-ai/multica/server/internal/util"
)

const (
	wcAuditWS      = "5c09e201-0000-4000-8000-0000000000a1"
	wcAuditRuntime = "5c09e201-0000-4000-8000-0000000000a3"
	wcAuditAgent   = "5c09e201-0000-4000-8000-0000000000aa"
	wcAuditUser    = "5c09e201-0000-4000-8000-0000000000a5"
	wcAuditBot     = "bot_security_audit"
	wcAuditSecret  = "wecom-audit-secret-value"
)

func TestUpsertRecordsIMBotInstalledAudit(t *testing.T) {
	pool := reclaimTestDB(t)
	ctx := context.Background()
	clean := func() {
		_, _ = pool.Exec(ctx, `DELETE FROM channel_installation WHERE config->>'app_id' = $1`, wcAuditBot)
		_, _ = pool.Exec(ctx, `DELETE FROM agent WHERE id = $1`, wcAuditAgent)
		_, _ = pool.Exec(ctx, `DELETE FROM agent_runtime WHERE id = $1`, wcAuditRuntime)
		_, _ = pool.Exec(ctx, `DELETE FROM workspace WHERE id = $1`, wcAuditWS)
	}
	clean()
	t.Cleanup(clean)
	for _, q := range []string{
		`INSERT INTO workspace (id, name, slug, description) VALUES ('` + wcAuditWS + `', 'wecom audit', 'wecom-audit', '') ON CONFLICT (id) DO NOTHING`,
		`INSERT INTO agent_runtime (id, workspace_id, name, runtime_mode, provider)
VALUES ('` + wcAuditRuntime + `', '` + wcAuditWS + `', 'wecom audit runtime', 'local', 'multica_daemon') ON CONFLICT (id) DO NOTHING`,
		`INSERT INTO agent (id, workspace_id, name, runtime_mode, runtime_id)
VALUES ('` + wcAuditAgent + `', '` + wcAuditWS + `', 'wecom audit agent', 'local', '` + wcAuditRuntime + `') ON CONFLICT (id) DO NOTHING`,
	} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("seed fixture: %v", err)
		}
	}
	svc, _ := newReclaimSvc(t, pool)
	params := InstallationParams{
		WorkspaceID:     mustUUID(wcAuditWS),
		AgentID:         mustUUID(wcAuditAgent),
		InstallerUserID: mustUUID(wcAuditUser),
		BotID:           wcAuditBot,
		Secret:          wcAuditSecret,
		BotDisplayName:  "Audit Bot",
	}

	inst, err := svc.Upsert(ctx, params)
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	// Re-pasting the secret is recorded too, marked as a reinstall.
	params.Secret = wcAuditSecret + "-rotated"
	if _, err := svc.Upsert(ctx, params); err != nil {
		t.Fatalf("reinstall: %v", err)
	}

	rows, err := pool.Query(ctx, `
		SELECT actor_type, actor_id::text, details::text
		FROM security_audit_event
		WHERE action = $1 AND target_id = $2
		ORDER BY occurred_at, id`, securityaudit.ActionIMBotInstalled, util.UUIDToString(inst.ID))
	if err != nil {
		t.Fatalf("query audit: %v", err)
	}
	defer rows.Close()
	var reinstall []any
	for rows.Next() {
		var actorType, actorID, raw string
		if err := rows.Scan(&actorType, &actorID, &raw); err != nil {
			t.Fatalf("scan audit: %v", err)
		}
		if actorType != securityaudit.ActorMember || actorID != wcAuditUser {
			t.Fatalf("actor = %s/%s, want member/%s", actorType, actorID, wcAuditUser)
		}
		if strings.Contains(raw, wcAuditSecret) {
			t.Fatalf("audit details leak the bot secret: %s", raw)
		}
		var details map[string]any
		if err := json.Unmarshal([]byte(raw), &details); err != nil {
			t.Fatalf("decode details: %v", err)
		}
		if details["platform"] != "wecom" || details["bot_id"] != wcAuditBot || details["bot_name"] != "Audit Bot" ||
			details["agent_id"] != wcAuditAgent {
			t.Fatalf("details = %s", raw)
		}
		reinstall = append(reinstall, details["reinstall"])
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("audit rows: %v", err)
	}
	if len(reinstall) != 2 || reinstall[0] != false || reinstall[1] != true {
		t.Fatalf("reinstall flags = %v, want [false true]", reinstall)
	}
}
