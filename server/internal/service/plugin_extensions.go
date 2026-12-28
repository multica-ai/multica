package service

import (
	"context"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/plugincontract"
)

// ReconcilePluginCapabilities and CleanupPluginCapabilities are the two
// transaction-scoped entry points wired into PluginService.InstallPlugin and
// PluginService.Uninstall. Keeping them here confines the extension lifecycle
// to new files; the existing install/uninstall flow only calls one line each.

func (s *PluginService) ReconcilePluginCapabilities(ctx context.Context, dbtx db.DBTX, installation db.PluginInstallation, manifest plugincontract.Manifest) error {
	if err := s.ReconcilePluginEntitySchemas(ctx, dbtx, installation, manifest); err != nil {
		return err
	}
	return s.ReconcilePluginAgents(ctx, dbtx, installation, manifest)
}

func (s *PluginService) CleanupPluginCapabilities(ctx context.Context, dbtx db.DBTX, installation db.PluginInstallation) error {
	if err := s.ArchivePluginAgents(ctx, dbtx, installation, installation.PluginKey); err != nil {
		return err
	}
	return s.DropPluginEntitySchemas(ctx, dbtx, installation)
}
