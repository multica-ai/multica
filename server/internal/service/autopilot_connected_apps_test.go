package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/agentsecret"
	"github.com/multica-ai/multica/server/internal/datakey"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/runtimeapps"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type recordingOverlayBuilder struct {
	gotOriginators []pgtype.UUID
	result         runtimeapps.MCPOverlayResult
	err            error
}

func (b *recordingOverlayBuilder) BuildTaskOverlay(_ context.Context, originatorUserID pgtype.UUID, _ db.Agent) (runtimeapps.MCPOverlayResult, error) {
	b.gotOriginators = append(b.gotOriginators, originatorUserID)
	if b.err != nil {
		return runtimeapps.MCPOverlayResult{}, b.err
	}
	return b.result, nil
}

func TestDispatchRunOnlyPersistsRuntimeOverlayAcrossAttributionModes(t *testing.T) {
	pool := newResolveOriginatorPool(t)
	ctx := context.Background()
	q := db.New(pool)
	workspaceID, ownerID, agentID, _ := seedAttributionFixture(t, pool)

	var triggerCreatorID string
	if err := pool.QueryRow(ctx, `INSERT INTO "user" (name, email) VALUES ('TriggerOwner', $1) RETURNING id`,
		fmt.Sprintf("overlay-trig-%d@multica.test", time.Now().UnixNano())).Scan(&triggerCreatorID); err != nil {
		t.Fatalf("seed trigger creator: %v", err)
	}
	t.Cleanup(func() { pool.Exec(context.Background(), testutil.DeleteUserByID, triggerCreatorID) })
	if _, err := pool.Exec(ctx, `INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, 'member')`,
		workspaceID, triggerCreatorID); err != nil {
		t.Fatalf("seed trigger creator member: %v", err)
	}

	var manualActorID string
	if err := pool.QueryRow(ctx, `INSERT INTO "user" (name, email) VALUES ('ManualActor', $1) RETURNING id`,
		fmt.Sprintf("overlay-actor-%d@multica.test", time.Now().UnixNano())).Scan(&manualActorID); err != nil {
		t.Fatalf("seed manual actor: %v", err)
	}
	t.Cleanup(func() { pool.Exec(context.Background(), testutil.DeleteUserByID, manualActorID) })
	if _, err := pool.Exec(ctx, `INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, 'member')`,
		workspaceID, manualActorID); err != nil {
		t.Fatalf("seed manual actor member: %v", err)
	}

	rawOverlay := json.RawMessage(`{"mcpServers":{"multica_apps":{"type":"http","url":"https://api.multica.test/api/apps/mcp"}}}`)
	wantApps := []runtimeapps.ConnectedApp{
		{Provider: "multica", ServerName: "multica_apps", ToolkitSlug: "gmail", ToolkitName: "Gmail", AccountScope: "personal", Level: "write", AccountStatus: "connected"},
		{Provider: "multica_cli", ServerName: "lark-cli", ToolkitSlug: "feishu", ToolkitName: "Feishu / Lark", AccountScope: "personal", Level: "write", AccountStatus: "connected"},
	}

	newSvc := func(builder ComposioOverlayBuilder, secrets *agentsecret.Codec) *AutopilotService {
		return &AutopilotService{
			Queries: q, TxStarter: pool, Bus: events.New(),
			TaskSvc: &TaskService{
				Queries:      q,
				TxStarter:    pool,
				Bus:          events.New(),
				Composio:     builder,
				FeatureFlags: composioMCPAppsTestFlags(true),
				AgentSecrets: secrets,
			},
		}
	}

	t.Run("manual direct_human passes triggering member to overlay builder", func(t *testing.T) {
		apID, runID := seedRunOnlyAutopilot(t, pool, workspaceID, agentID, ownerID)
		builder := &recordingOverlayBuilder{result: runtimeapps.MCPOverlayResult{MCPOverlay: rawOverlay, ConnectedApps: wantApps}}
		svc := newSvc(builder, nil)

		ap, err := q.GetAutopilot(ctx, util.MustParseUUID(apID))
		if err != nil {
			t.Fatalf("get autopilot: %v", err)
		}
		run, err := q.GetAutopilotRun(ctx, util.MustParseUUID(runID))
		if err != nil {
			t.Fatalf("get run: %v", err)
		}
		if err := svc.dispatchRunOnly(ctx, ap, &run, util.MustParseUUID(manualActorID)); err != nil {
			t.Fatalf("dispatchRunOnly: %v", err)
		}
		if len(builder.gotOriginators) != 1 || util.UUIDToString(builder.gotOriginators[0]) != manualActorID {
			t.Fatalf("overlay originator = %v, want [%s]", builder.gotOriginators, manualActorID)
		}

		task, err := q.GetAutopilotTaskByRun(ctx, run.ID)
		if err != nil {
			t.Fatalf("GetAutopilotTaskByRun: %v", err)
		}
		if len(task.RuntimeMcpOverlay) == 0 {
			t.Fatal("RuntimeMcpOverlay was not persisted on run_only task")
		}
		var gotApps []runtimeapps.ConnectedApp
		if err := json.Unmarshal(task.RuntimeConnectedApps, &gotApps); err != nil {
			t.Fatalf("unmarshal RuntimeConnectedApps: %v", err)
		}
		if len(gotApps) != len(wantApps) || gotApps[0].ToolkitSlug != "gmail" || gotApps[1].ToolkitSlug != "feishu" {
			t.Fatalf("RuntimeConnectedApps = %+v, want %+v", gotApps, wantApps)
		}
	})

	t.Run("schedule trigger_owner passes trigger creator to overlay builder", func(t *testing.T) {
		apID, runID := seedRunOnlyAutopilot(t, pool, workspaceID, agentID, ownerID)
		var triggerID string
		if err := pool.QueryRow(ctx, `
			INSERT INTO autopilot_trigger (autopilot_id, kind, enabled, cron_expression, created_by_type, created_by_id, published_by_type, published_by_id)
			VALUES ($1, 'schedule', TRUE, '0 * * * *', 'member', $2, 'member', $3) RETURNING id`,
			apID, triggerCreatorID, ownerID).Scan(&triggerID); err != nil {
			t.Fatalf("seed trigger: %v", err)
		}
		if _, err := pool.Exec(ctx, `UPDATE autopilot_run SET trigger_id = $1 WHERE id = $2`, triggerID, runID); err != nil {
			t.Fatalf("link trigger: %v", err)
		}

		builder := &recordingOverlayBuilder{result: runtimeapps.MCPOverlayResult{MCPOverlay: rawOverlay, ConnectedApps: wantApps}}
		svc := newSvc(builder, nil)

		ap, err := q.GetAutopilot(ctx, util.MustParseUUID(apID))
		if err != nil {
			t.Fatalf("get autopilot: %v", err)
		}
		run, err := q.GetAutopilotRun(ctx, util.MustParseUUID(runID))
		if err != nil {
			t.Fatalf("get run: %v", err)
		}
		if err := svc.dispatchRunOnly(ctx, ap, &run, pgtype.UUID{}); err != nil {
			t.Fatalf("dispatchRunOnly: %v", err)
		}
		if len(builder.gotOriginators) != 1 || util.UUIDToString(builder.gotOriginators[0]) != triggerCreatorID {
			t.Fatalf("overlay originator = %v, want trigger creator [%s]", builder.gotOriginators, triggerCreatorID)
		}
	})

	t.Run("rule_owner degradation passes invalid originator so personal apps are never borrowed", func(t *testing.T) {
		apID, runID := seedRunOnlyAutopilot(t, pool, workspaceID, agentID, ownerID)
		if _, err := pool.Exec(ctx, `
			INSERT INTO autopilot_rule_version (autopilot_id, workspace_id, published_by_type, published_by_id)
			VALUES ($1, $2, 'member', $3)`, apID, workspaceID, ownerID); err != nil {
			t.Fatalf("seed rule version: %v", err)
		}
		teamOnly := []runtimeapps.ConnectedApp{
			{Provider: "multica", ServerName: "multica_apps", ToolkitSlug: "slack", ToolkitName: "Slack", AccountScope: "team", Level: "write", AccountStatus: "connected"},
		}
		builder := &recordingOverlayBuilder{result: runtimeapps.MCPOverlayResult{MCPOverlay: rawOverlay, ConnectedApps: teamOnly}}
		svc := newSvc(builder, nil)

		ap, err := q.GetAutopilot(ctx, util.MustParseUUID(apID))
		if err != nil {
			t.Fatalf("get autopilot: %v", err)
		}
		run, err := q.GetAutopilotRun(ctx, util.MustParseUUID(runID))
		if err != nil {
			t.Fatalf("get run: %v", err)
		}
		if err := svc.dispatchRunOnly(ctx, ap, &run, pgtype.UUID{}); err != nil {
			t.Fatalf("dispatchRunOnly: %v", err)
		}
		if len(builder.gotOriginators) != 1 || builder.gotOriginators[0].Valid {
			t.Fatalf("rule_owner degradation passed valid originator %v, want invalid UUID", builder.gotOriginators)
		}
		task, err := q.GetAutopilotTaskByRun(ctx, run.ID)
		if err != nil {
			t.Fatalf("GetAutopilotTaskByRun: %v", err)
		}
		if task.OriginatorUserID.Valid {
			t.Fatalf("task.OriginatorUserID = %s, want NULL", util.UUIDToString(task.OriginatorUserID))
		}
		if len(task.RuntimeMcpOverlay) == 0 || len(task.RuntimeConnectedApps) == 0 {
			t.Fatal("team-only overlay should still be persisted for rule_owner run_only task")
		}
	})

	t.Run("seal failure fails closed without inserting task", func(t *testing.T) {
		store := &overlayKeyStore{}
		codec, err := agentsecret.Load(ctx, datakey.Options{
			Getenv: func(k string) string {
				if k == datakey.EnvKMSKeyID {
					return "arn:aws:kms:us-east-1:111122223333:key/test"
				}
				return ""
			},
			Store:  store,
			NewKMS: func(context.Context) (datakey.KMSDecrypter, error) { return overlayRefusingKMS{}, nil },
		})
		if err != nil {
			t.Fatalf("agentsecret.Load: %v", err)
		}
		store.rows = []db.ListDataEncryptionKeysRow{{ID: 1, WrappedKey: []byte("wrapped")}}
		if err := codec.Reload(ctx); err != nil {
			t.Fatalf("codec.Reload: %v", err)
		}

		apID, runID := seedRunOnlyAutopilot(t, pool, workspaceID, agentID, ownerID)
		builder := &recordingOverlayBuilder{result: runtimeapps.MCPOverlayResult{MCPOverlay: rawOverlay, ConnectedApps: wantApps}}
		svc := newSvc(builder, codec)

		ap, err := q.GetAutopilot(ctx, util.MustParseUUID(apID))
		if err != nil {
			t.Fatalf("get autopilot: %v", err)
		}
		run, err := q.GetAutopilotRun(ctx, util.MustParseUUID(runID))
		if err != nil {
			t.Fatalf("get run: %v", err)
		}
		err = svc.dispatchRunOnly(ctx, ap, &run, util.MustParseUUID(manualActorID))
		if !errors.Is(err, agentsecret.ErrKeyUnavailable) || !agentsecret.Retryable(err) {
			t.Fatalf("dispatchRunOnly err = %v, want retryable agentsecret.ErrKeyUnavailable", err)
		}
		var taskCount int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE autopilot_run_id = $1`, run.ID).Scan(&taskCount); err != nil {
			t.Fatalf("count tasks: %v", err)
		}
		if taskCount != 0 {
			t.Fatalf("seal failure enqueued %d tasks, want 0", taskCount)
		}
	})
}
