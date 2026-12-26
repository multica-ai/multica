package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/multica-ai/multica/server/internal/agentsapiruntime"
)

// Keep the old credentials encrypted and out of responses, logs and prompts.
type agentsAPICleanupSession struct {
	BaseURL   string `json:"base_url"`
	Token     string `json:"token"`
	SessionID string `json:"session_id"`
}

func (h *Handler) cleanupPendingAgentsAPIConnection(ctx context.Context, ws string) error {
	// Share the BeforeStep lock so a resumed run cannot take over before cancellation commits.
	// Reserve a short commit window even if the remote call times out.
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	tx, err := h.TxStarter.Begin(saveCtx)
	if err != nil {
		return err
	}
	defer tx.Rollback(saveCtx)
	var locked bool
	if err := tx.QueryRow(saveCtx, `SELECT pg_try_advisory_xact_lock(hashtextextended($1,19))`, ws).Scan(&locked); err != nil {
		return err
	}
	if !locked {
		return fmt.Errorf("ContextDB Agents API connection is synchronizing")
	}
	var encrypted string
	var busy bool
	if err := tx.QueryRow(saveCtx, `SELECT config_encrypted,COALESCE(busy_until>now(),false) FROM cloud_agent_connection WHERE provider='agents_api' AND workspace_id=$1`, ws).Scan(&encrypted, &busy); err != nil {
		return err
	}
	if busy {
		return fmt.Errorf("ContextDB Agents API connection is synchronizing")
	}
	raw, err := h.openVCSSecret(encrypted)
	if err != nil {
		return err
	}
	var cfg managedCloudSettings
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return err
	}
	if len(cfg.AgentsAPICleanup) == 0 {
		return nil
	}
	pending := cfg.AgentsAPICleanup[0]
	cancelErr := agentsapiruntime.CancelRemoteSession(ctx, pending.BaseURL, pending.Token, pending.SessionID)
	// Rotate one unfinished session to the back so it cannot starve other connections.
	cfg.AgentsAPICleanup = cfg.AgentsAPICleanup[1:]
	if cancelErr != nil {
		cfg.AgentsAPICleanup = append(cfg.AgentsAPICleanup, pending)
	}
	if cancelErr == nil || len(cfg.AgentsAPICleanup) > 1 {
		next, err := json.Marshal(cfg)
		if err != nil {
			return err
		}
		sealed, err := h.sealVCSSecret(string(next))
		if err != nil {
			return err
		}
		// Apply only to the original snapshot. Edits may have added cleanup work during the request.
		// Persist rotation even on timeout so other sessions can make progress.
		tag, err := tx.Exec(saveCtx, `UPDATE cloud_agent_connection SET config_encrypted=$2 WHERE provider='agents_api' AND workspace_id=$1 AND config_encrypted=$3`, ws, sealed, encrypted)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return fmt.Errorf("ContextDB Agents API cleanup configuration changed")
		}
	}
	if err := tx.Commit(saveCtx); err != nil {
		return err
	}
	if cancelErr != nil {
		return cancelErr
	}
	if len(cfg.AgentsAPICleanup) > 0 {
		return fmt.Errorf("ContextDB Agents API remote cleanup pending")
	}
	return nil
}

// The caller holds the execution lease and verified ownership. Retire the previous cancellation.
func (h *Handler) reclaimAgentsAPISessionCleanup(ctx context.Context, ws string, rev int64, sessionID string) error {
	var encrypted string
	if err := h.DB.QueryRow(ctx, `SELECT config_encrypted FROM cloud_agent_connection WHERE provider='agents_api' AND workspace_id=$1 AND revision=$2 AND enabled`, ws, rev).Scan(&encrypted); err != nil {
		return err
	}
	raw, err := h.openVCSSecret(encrypted)
	if err != nil {
		return err
	}
	var cfg managedCloudSettings
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return err
	}
	kept := cfg.AgentsAPICleanup[:0]
	for _, pending := range cfg.AgentsAPICleanup {
		if pending.BaseURL != cfg.BaseURL || pending.SessionID != sessionID {
			kept = append(kept, pending)
		}
	}
	if len(kept) == len(cfg.AgentsAPICleanup) {
		return nil
	}
	cfg.AgentsAPICleanup = kept
	next, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	sealed, err := h.sealVCSSecret(string(next))
	if err != nil {
		return err
	}
	tag, err := h.DB.Exec(ctx, `UPDATE cloud_agent_connection SET config_encrypted=$2 WHERE provider='agents_api' AND workspace_id=$1 AND config_encrypted=$3 AND revision=$4`, ws, sealed, encrypted, rev)
	if err == nil && tag.RowsAffected() != 1 {
		return context.Canceled
	}
	return err
}
