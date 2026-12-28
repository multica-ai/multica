package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/integrations/lark"
)

// Resolve a unique personal binding on this automation's own bot. Never
// fall back to a workspace-wide bot, the last chat, or a client-supplied ID.
const feishuResultRoute = `
 FROM autopilot a
 JOIN member m ON m.workspace_id=a.workspace_id AND m.user_id=a.created_by_id
 JOIN channel_installation i ON i.workspace_id=a.workspace_id AND i.agent_id=a.assignee_id
 JOIN channel_user_binding b ON b.installation_id=i.id AND b.workspace_id=a.workspace_id
   AND b.multica_user_id=m.user_id AND b.channel_type=i.channel_type
 WHERE a.created_by_type='member' AND a.assignee_type='agent' AND a.execution_mode='run_only'
   AND a.status='active' AND m.role IN ('owner','admin','member')
   AND (a.project_id IS NULL OR EXISTS (SELECT 1 FROM project p WHERE p.id=a.project_id
     AND p.workspace_id=a.workspace_id AND p.visibility='workspace' AND p.archived_at IS NULL))
   AND i.channel_type='feishu' AND i.status='active' AND i.config->>'app_id'<>''
   AND b.channel_user_id<>'' AND NOT EXISTS (
     SELECT 1 FROM channel_user_binding other WHERE other.installation_id=i.id
     AND other.multica_user_id=m.user_id AND other.id<>b.id)`

// FeishuResults manages the calling creator's subscription and exposes only
// delivery state, never message content, bot credentials or recipient IDs.
func (h *Handler) FeishuResults(w http.ResponseWriter, r *http.Request) {
	ws := h.resolveWorkspaceID(r)
	ap, ok := h.loadAutopilotInWorkspace(w, r, chi.URLParam(r, "id"), ws)
	if !ok {
		return
	}
	member, ok := h.workspaceMember(w, r, ws)
	if !ok {
		return
	}
	actor, _ := h.resolveActor(r, requestUserID(r), ws)
	if actor != "member" || ap.CreatedByType != "member" || member.UserID != ap.CreatedByID {
		writeError(w, http.StatusForbidden, "only the automation creator can change personal delivery")
		return
	}
	if r.Method == http.MethodGet {
		var last string
		err := h.DB.QueryRow(r.Context(), `SELECT coalesce((
 SELECT d.state FROM feishu_result_delivery d JOIN autopilot_run ar ON ar.id=d.run_id
 WHERE ar.autopilot_id=s.autopilot_id AND d.subscription_id=s.id
 ORDER BY ar.triggered_at DESC LIMIT 1),'none')
 FROM feishu_result_subscription s WHERE s.autopilot_id=$1 AND s.workspace_id=$2 AND s.user_id=$3`, ap.ID, ap.WorkspaceID, member.UserID).Scan(&last)
		if errors.Is(err, pgx.ErrNoRows) {
			last = "none"
		} else if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to read delivery status")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"enabled": err == nil, "last_delivery": last})
		return
	}
	if r.Method == http.MethodDelete {
		_, err := h.DB.Exec(r.Context(), `DELETE FROM feishu_result_subscription WHERE autopilot_id=$1 AND workspace_id=$2 AND user_id=$3`, ap.ID, ap.WorkspaceID, member.UserID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to disable delivery")
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if h.LarkInstallations == nil || h.LarkAPIClient == nil || !h.LarkAPIClient.IsConfigured() {
		writeError(w, http.StatusServiceUnavailable, "Feishu delivery unavailable")
		return
	}
	tag, err := h.DB.Exec(r.Context(), `INSERT INTO feishu_result_subscription AS sub
 (autopilot_id,workspace_id,user_id,installation_id,binding_id,binding_generation,app_id)
 SELECT a.id,a.workspace_id,m.user_id,i.id,b.id,coalesce(i.config->>'binding_generation',''),i.config->>'app_id'`+feishuResultRoute+`
 AND a.id=$1 AND a.workspace_id=$2 AND m.user_id=$3
 ON CONFLICT (autopilot_id) DO UPDATE SET
 id=excluded.id,user_id=excluded.user_id,installation_id=excluded.installation_id,
 binding_id=excluded.binding_id,binding_generation=excluded.binding_generation,
 app_id=excluded.app_id,enabled_at=excluded.enabled_at
 WHERE (sub.user_id,sub.installation_id,sub.binding_id,sub.binding_generation,sub.app_id)
 IS DISTINCT FROM (excluded.user_id,excluded.installation_id,excluded.binding_id,excluded.binding_generation,excluded.app_id)`, ap.ID, ap.WorkspaceID, member.UserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to enable delivery")
		return
	}
	if tag.RowsAffected() == 0 {
		var active bool
		err = h.DB.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1`+feishuResultRoute+`
   AND a.id=$1 AND a.workspace_id=$2 AND m.user_id=$3)`, ap.ID, ap.WorkspaceID, member.UserID).Scan(&active)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to verify delivery")
			return
		}
		if !active {
			writeError(w, http.StatusConflict, "requires an active run-only automation and a unique personal Feishu binding")
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// The attempt number fences stale workers. Commit the lease before network
// I/O so a process exit leaves a recoverable row and no open transaction.
type feishuClaim struct {
	run     pgtype.UUID
	attempt int
	expired bool
}

func (h *Handler) claimFeishuResult(ctx context.Context) (feishuClaim, error) {
	var c feishuClaim
	err := h.DB.QueryRow(ctx, `WITH due AS (
 SELECT run_id FROM feishu_result_delivery WHERE state IN ('pending','sending') AND next_attempt_at<=now()
 ORDER BY next_attempt_at,run_id LIMIT 1 FOR UPDATE SKIP LOCKED)
 UPDATE feishu_result_delivery d SET state='sending',attempts=attempts+1,
 first_attempt_at=coalesce(first_attempt_at,now()),next_attempt_at=now()+interval '60 seconds',updated_at=now()
 FROM due WHERE d.run_id=due.run_id
 RETURNING d.run_id,d.attempts,now()-d.first_attempt_at>=interval '45 minutes'`).Scan(&c.run, &c.attempt, &c.expired)
	return c, err
}

func (h *Handler) finishFeishuResult(ctx context.Context, c feishuClaim, state, reason, messageID string) error {
	if state == "pending" && c.attempt >= 10 {
		state = "uncertain"
	}
	_, err := h.DB.Exec(ctx, `UPDATE feishu_result_delivery SET state=$3,last_error=nullif($4,''),
 message_id=nullif($5,''),updated_at=now(),next_attempt_at=now()+make_interval(secs=>$6)
 WHERE run_id=$1 AND state='sending' AND attempts=$2`, c.run, c.attempt, state, reason, messageID, float64(min(300, 5<<min(6, c.attempt-1))))
	return err
}

func (h *Handler) deliverFeishuResult(ctx context.Context, c feishuClaim) error {
	if c.expired || c.attempt > 10 {
		return h.finishFeishuResult(ctx, c, "uncertain", "retry_limit", "")
	}
	var ws, installation pgtype.UUID
	var recipient, app, generation, output string
	err := h.DB.QueryRow(ctx, `SELECT a.workspace_id,i.id,b.channel_user_id,i.config->>'app_id',
 coalesce(i.config->>'binding_generation',''),
 (SELECT left(r.result->>'output',2501) FROM autopilot_run r WHERE r.id=$1)`+feishuResultRoute+`
 AND a.id=(SELECT autopilot_id FROM autopilot_run WHERE id=$1)
 AND EXISTS (SELECT 1 FROM feishu_result_delivery d
 JOIN autopilot_run ar ON ar.id=d.run_id
 JOIN feishu_result_subscription s ON s.autopilot_id=ar.autopilot_id AND s.id=d.subscription_id
 JOIN agent_task_queue task ON task.id=ar.task_id AND task.agent_id=a.assignee_id
 WHERE d.run_id=$1 AND d.state='sending' AND d.attempts=$2 AND d.next_attempt_at>now()
 AND d.workspace_id=a.workspace_id AND s.workspace_id=a.workspace_id AND ar.autopilot_id=a.id AND ar.status='completed'
 AND ar.source='schedule' AND task.status='completed'
 AND d.output_hash=sha256(convert_to(ar.result->>'output','UTF8'))
 AND s.user_id=m.user_id AND s.binding_id=b.id AND s.installation_id=i.id
 AND s.app_id=i.config->>'app_id' AND s.binding_generation=coalesce(i.config->>'binding_generation',''))`, c.run, c.attempt).Scan(&ws, &installation, &recipient, &app, &generation, &output)
	if errors.Is(err, pgx.ErrNoRows) {
		return h.finishFeishuResult(ctx, c, "cancelled", "route_or_result_changed", "")
	}
	if err != nil {
		return err
	}
	inst, err := h.LarkInstallations.GetInWorkspace(ctx, installation, ws)
	if err != nil {
		return h.finishFeishuResult(ctx, c, "pending", "installation_unavailable", "")
	}
	if inst.AppID != app || inst.BindingGeneration != generation || inst.Status != "active" {
		return h.finishFeishuResult(ctx, c, "cancelled", "binding_changed", "")
	}
	secret, err := h.LarkInstallations.DecryptAppSecret(inst)
	if err != nil {
		return h.finishFeishuResult(ctx, c, "pending", "credentials_unavailable", "")
	}
	if strings.TrimSpace(output) == "" {
		return h.finishFeishuResult(ctx, c, "cancelled", "empty_result", "")
	}
	if runes := []rune(output); len(runes) > 2500 {
		output = string(runes[:2500]) + "…"
	}
	sendCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	id, err := h.LarkAPIClient.SendTextMessage(sendCtx, lark.SendTextParams{
		InstallationID: lark.InstallationCredentials{AppID: app, AppSecret: secret, Region: lark.RegionOrDefault(inst.Region), TenantKey: inst.TenantKey.String},
		OpenID:         recipient,
		DeliveryUUID:   uuidToString(c.run),
		Text:           output,
	})
	if err != nil || strings.TrimSpace(id) == "" {
		if lark.PermanentResultFailure(err) {
			return h.finishFeishuResult(ctx, c, "failed", "provider_rejected", "")
		}
		return h.finishFeishuResult(ctx, c, "pending", "no_confirmation", "")
	}
	return h.finishFeishuResult(ctx, c, "sent", "", id)
}

func (h *Handler) RunFeishuResults(ctx context.Context) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		delay := 5 * time.Second
		c, err := h.claimFeishuResult(ctx)
		if err == nil {
			err = h.deliverFeishuResult(ctx, c)
			delay = time.Second
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
			slog.Warn("Feishu result delivery storage unavailable")
			delay = 5 * time.Second
		}
		timer.Reset(delay)
	}
}
