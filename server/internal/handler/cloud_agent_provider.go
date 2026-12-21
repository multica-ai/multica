package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// Named HTTP entry points and bridge supervisors select their provider explicitly.
type managedCloudProvider struct {
	name, daemonPrefix      string
	catalogPath             func(kind, cursor string) string
	decodeCatalog           func(kind string, raw []byte) (managedCatalogPage, error)
	responseError           func(operation string, status int) error
	supportsWorkspaceSkills bool
	publicOptions           func(managedCloudSettings, *managedCloudSettingsView)
	maxConcurrency          int
	maxRunTimeout           int
	baseURL                 func(string) (string, bool)
	client                  func(context.Context, string) (*http.Client, error)
	decodeConnection        func(*json.Decoder) (managedCloudRequest, error)
	decodeEnvironment       func(*json.Decoder) (baseURL, token string, err error)
	decodeSettings          func([]byte, *managedCloudSettings) error
	applyOptions            func(*managedCloudSettings, managedCloudRequest) error
	encodeSettings          func(managedCloudSettings) ([]byte, error)
	validateAgent           func([]byte) error
	cancelSession           func(context.Context, string, string, string) error
}

var managedCloudProviders = map[string]managedCloudProvider{
	qoderProviderID:     qoderProvider,
	agentsAPIProviderID: agentsAPIProvider,
}

func managedCloudDisplayName(id string) string {
	if provider, ok := managedCloudProviders[id]; ok {
		return provider.name
	}
	return id
}

func isManagedCloudProvider(id string) bool {
	_, ok := managedCloudProviders[id]
	return ok
}

func managedDaemonID(id, workspaceID string) string {
	if provider, ok := managedCloudProviders[id]; ok {
		return provider.daemonPrefix + workspaceID
	}
	return ""
}

func managedDaemonProvider(daemonID string) string {
	for id, provider := range managedCloudProviders {
		if strings.HasPrefix(daemonID, provider.daemonPrefix) {
			return id
		}
	}
	return ""
}

func validateManagedCloudAgentConfig(id string, raw []byte) error {
	provider, ok := managedCloudProviders[id]
	if !ok {
		return fmt.Errorf("unsupported managed cloud provider %q", id)
	}
	return provider.validateAgent(raw)
}

func (h *Handler) prepareManagedCloudWorkspaceDeletion(ctx context.Context, workspaceID string) error {
	if err := h.prepareCloudWorkspaceDeletion(ctx, qoderProviderID, workspaceID); err != nil {
		return err
	}
	return h.prepareCloudWorkspaceDeletion(ctx, agentsAPIProviderID, workspaceID)
}
