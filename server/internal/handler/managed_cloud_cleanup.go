package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/multica-ai/multica/server/internal/util"
)

// Retired connections keep their encrypted journal until remote cancellation
// succeeds. Cleanup is independent of the former owner's access token.
func (h *Handler) cleanupInactiveManagedCloud(ctx context.Context, provider string) {
	rows, err := h.DB.Query(ctx, `SELECT c.workspace_id::text FROM cloud_agent_connection c WHERE c.provider=$1 AND (c.journal_encrypted<>'' OR c.provider='agents_api') AND (NOT c.enabled OR NOT EXISTS(SELECT 1 FROM member m WHERE m.workspace_id=c.workspace_id AND m.user_id=c.owner_id AND m.role IN ('owner','admin')))`, provider)
	if err != nil {
		return
	}
	var workspaces []string
	for rows.Next() {
		var ws string
		if rows.Scan(&ws) == nil {
			workspaces = append(workspaces, ws)
		}
	}
	rows.Close()
	for _, ws := range workspaces {
		cleanupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		_ = h.cleanupManagedCloudJournal(cleanupCtx, provider, ws)
		cancel()
	}
}

func (h *Handler) cleanupManagedCloudJournal(ctx context.Context, provider string, ws string) error {
	if provider == agentsAPIProviderID {
		if err := h.cleanupPendingAgentsAPIConnection(ctx, ws); err != nil {
			return err
		}
	}
	cfg, _, _, _, err := h.readManagedCloudSettings(ctx, provider, ws)
	if err != nil {
		return err
	}
	var encrypted string
	if err = h.DB.QueryRow(ctx, `SELECT journal_encrypted FROM cloud_agent_connection WHERE provider=$2 AND workspace_id=$1`, ws, provider).Scan(&encrypted); err != nil {
		return err
	}
	if encrypted == "" {
		return nil
	}
	raw, err := h.openVCSSecret(encrypted)
	if err != nil {
		return err
	}
	type journalRun struct {
		TaskID    string `json:"task_id"`
		SessionID string `json:"session_id"`
	}
	var state struct {
		Run     *journalRun  `json:"run"`
		Runs    []journalRun `json:"runs"`
		Cleanup []string     `json:"cleanup"`
	}
	if err = json.Unmarshal([]byte(raw), &state); err != nil {
		return err
	}
	if state.Run != nil {
		state.Runs = append(state.Runs, *state.Run)
	}
	sessions := state.Cleanup
	for _, run := range state.Runs {
		if run.SessionID != "" {
			sessions = append(sessions, run.SessionID)
		}
		id, err := util.ParseUUID(run.TaskID)
		if err != nil {
			return err
		}
		// The task transition is idempotent and does not require the removed owner.
		if _, err = h.TaskService.FailTask(ctx, id, "cloud agent connection stopped", run.SessionID, "", "", provider+"_execution", false, "", ""); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}
	definition, ok := managedCloudProviders[provider]
	if !ok {
		return fmt.Errorf("unsupported managed cloud provider %q", provider)
	}
	for _, id := range sessions {
		if err = definition.cancelSession(ctx, cfg.BaseURL, cfg.Token, id); err != nil {
			return fmt.Errorf("remote cleanup pending: %w", err)
		}
	}
	_, err = h.DB.Exec(ctx, `UPDATE cloud_agent_connection SET journal_encrypted='' WHERE provider=$2 AND workspace_id=$1`, ws, provider)
	return err
}

func (h *Handler) prepareCloudWorkspaceDeletion(ctx context.Context, provider string, ws string) error {
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,19))`, ws); err != nil {
		return err
	}
	var busy bool
	err = tx.QueryRow(ctx, `UPDATE cloud_agent_connection SET enabled=false,status='stopped' WHERE provider=$2 AND workspace_id=$1 RETURNING COALESCE(busy_until>now(),false)`, ws, provider).Scan(&busy)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	if busy {
		return fmt.Errorf("remote step still active")
	}
	return h.cleanupManagedCloudJournal(ctx, provider, ws)
}
