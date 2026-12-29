package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/plugincontract"
)

// Plugin-owned agent entities.
//
// A declared agent is a normal `kind='user'` agent with a reserved
// `system_key = 'plugin:<plugin_key>:<agent_key>'`. That matches the existing
// product-defined agent pattern (CreateSystemUserAgent): members can see,
// chat with, and assign issues to it, while no user can create an agent with
// that reserved key. Uninstall archives it in place so historical tasks keep
// a valid agent reference.

const pluginAgentSystemKeyPrefix = "plugin:"

// ReconcilePluginAgents creates or updates the agents declared by a manifest.
// It is a no-op when the workspace has no visible agent runtime yet, so
// installing a plugin never fails just because no daemon is online.
func (s *PluginService) ReconcilePluginAgents(ctx context.Context, dbtx db.DBTX, installation db.PluginInstallation, manifest plugincontract.Manifest) error {
	if len(manifest.Contributes.Agents) == 0 {
		return nil
	}
	queries := db.New(dbtx)
	runtimes, err := queries.ListAgentRuntimes(ctx, installation.WorkspaceID)
	if err != nil {
		return &PluginError{Kind: PluginErrorUnavailable, Message: "load agent runtimes for plugin agents", Err: err}
	}
	if len(runtimes) == 0 {
		return nil
	}
	runtime := runtimes[0]
	for _, candidate := range runtimes {
		if candidate.Status == "online" {
			runtime = candidate
			break
		}
	}

	for _, contribution := range manifest.Contributes.Agents {
		systemKey := plugincontract.PluginAgentSystemKey(manifest.Key, contribution.Key)
		instructions := pluginAgentInstructions(contribution)
		model := pgtype.Text{String: strings.TrimSpace(contribution.Model), Valid: strings.TrimSpace(contribution.Model) != ""}
		existing, err := queries.GetAgentBySystemKey(ctx, db.GetAgentBySystemKeyParams{
			WorkspaceID: installation.WorkspaceID,
			SystemKey:   pgtype.Text{String: systemKey, Valid: true},
		})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return &PluginError{Kind: PluginErrorUnavailable, Message: "load plugin agent", Err: err}
		}
		if errors.Is(err, pgx.ErrNoRows) {
			created, createErr := queries.CreateSystemUserAgent(ctx, db.CreateSystemUserAgentParams{
				WorkspaceID:        installation.WorkspaceID,
				Name:               contribution.Name,
				Description:        contribution.Description,
				RuntimeMode:        runtime.RuntimeMode,
				RuntimeID:          runtime.ID,
				Model:              model,
				Visibility:         "workspace",
				PermissionMode:     "public_to",
				MaxConcurrentTasks: 2,
				OwnerID:            installation.InstalledBy,
				SystemKey:          pgtype.Text{String: systemKey, Valid: true},
			})
			if createErr != nil {
				return &PluginError{Kind: PluginErrorUnavailable, Message: "create plugin agent", Err: createErr}
			}
			if _, updateErr := queries.UpdateAgent(ctx, db.UpdateAgentParams{
				ID:           created.ID,
				Instructions: pgtype.Text{String: instructions, Valid: true},
			}); updateErr != nil {
				return &PluginError{Kind: PluginErrorUnavailable, Message: "configure plugin agent instructions", Err: updateErr}
			}
			continue
		}
		if _, updateErr := queries.UpdateAgent(ctx, db.UpdateAgentParams{
			ID:             existing.ID,
			Name:           pgtype.Text{String: contribution.Name, Valid: true},
			Description:    pgtype.Text{String: contribution.Description, Valid: true},
			Instructions:   pgtype.Text{String: instructions, Valid: true},
			Model:          model,
			PermissionMode: pgtype.Text{String: "public_to", Valid: true},
			Visibility:     pgtype.Text{String: "workspace", Valid: true},
			RuntimeID:      runtime.ID,
			RuntimeMode:    pgtype.Text{String: runtime.RuntimeMode, Valid: true},
		}); updateErr != nil {
			return &PluginError{Kind: PluginErrorUnavailable, Message: "update plugin agent", Err: updateErr}
		}
		if existing.ArchivedAt.Valid {
			if _, err := dbtx.Exec(ctx, `UPDATE agent SET archived_at = NULL, archived_by = NULL, updated_at = now()
				WHERE id = $1 AND system_key = $2`, existing.ID, systemKey); err != nil {
				return &PluginError{Kind: PluginErrorUnavailable, Message: "restore plugin agent", Err: err}
			}
		}
	}
	return nil
}

// pluginAgentInstructions appends the minimal tool contract to the authored
// instructions so the agent only reaches this plugin's declared hooks.
func pluginAgentInstructions(contribution plugincontract.AgentContribution) string {
	base := strings.TrimSpace(contribution.Instructions)
	if len(contribution.Tools) == 0 {
		return base
	}
	return fmt.Sprintf("%s\n\nAllowed plugin tools: %s. Do not call any other plugin hook.", base, strings.Join(contribution.Tools, ", "))
}

// ArchivePluginAgents soft-archives all agent entities owned by an installation
// so historical tasks keep a valid agent_id. Nothing a member authored is
// touched: the WHERE clause is scoped by the reserved system_key prefix.
func (s *PluginService) ArchivePluginAgents(ctx context.Context, dbtx db.DBTX, installation db.PluginInstallation, pluginKey string) error {
	prefix := pluginAgentSystemKeyPrefix + pluginKey + ":%"
	if _, err := dbtx.Exec(ctx, `UPDATE agent SET archived_at = now(), updated_at = now()
		WHERE workspace_id = $1 AND system_key LIKE $2 AND archived_at IS NULL`,
		installation.WorkspaceID, prefix); err != nil {
		return &PluginError{Kind: PluginErrorUnavailable, Message: "archive plugin agents", Err: err}
	}
	return nil
}

// SetPluginAgentsEnabled archives or restores the plugin's agents in step with
// the installation, so disabling a plugin stops its agents from being invoked.
func (s *PluginService) SetPluginAgentsEnabled(ctx context.Context, dbtx db.DBTX, installation db.PluginInstallation, enabled bool) error {
	prefix := pluginAgentSystemKeyPrefix + installation.PluginKey + ":%"
	query := `UPDATE agent SET archived_at = now(), updated_at = now()
		WHERE workspace_id = $1 AND system_key LIKE $2 AND archived_at IS NULL`
	if enabled {
		query = `UPDATE agent SET archived_at = NULL, archived_by = NULL, updated_at = now()
			WHERE workspace_id = $1 AND system_key LIKE $2 AND archived_at IS NOT NULL`
	}
	if _, err := dbtx.Exec(ctx, query, installation.WorkspaceID, prefix); err != nil {
		return &PluginError{Kind: PluginErrorUnavailable, Message: "update plugin agents", Err: err}
	}
	return nil
}

// PluginAgentKeys returns the system keys declared by a manifest, useful for
// management UI and tests.
func PluginAgentKeys(manifest plugincontract.Manifest) []string {
	keys := make([]string, 0, len(manifest.Contributes.Agents))
	for _, agent := range manifest.Contributes.Agents {
		keys = append(keys, plugincontract.PluginAgentSystemKey(manifest.Key, agent.Key))
	}
	return keys
}
