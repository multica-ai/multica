package handler

import (
	"context"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// prAutoLinkResponse tells a client whether pull requests can link to this
// workspace's issues and via which mechanism. PRs arrive continuously through a
// connected GitHub App installation or Git host connection, or opportunistically
// via owner-bound local gh sync once observed on the workspace. With none of
// those, an empty PR list next to an enabled auto-complete rule is not
// "nothing merged yet": no active PR event source is observed.
type prAutoLinkResponse struct {
	Active bool `json:"active"`
	// Reason is set when Active is false ("no_integration" | "disabled"), or
	// "local_gh_only" when Active is true solely via owner-bound local gh sync
	// without a connected GitHub App or Git host integration.
	Reason string `json:"reason,omitempty"`
}

const (
	// No GitHub App installation, Git host connection, or observed local gh PR
	// sync source belongs to the workspace.
	prAutoLinkReasonNoIntegration = "no_integration"
	// A PR sync source exists, but the workspace turned GitHub or PR
	// auto-linking off in its settings.
	prAutoLinkReasonDisabled = "disabled"
	// No GitHub App or VCS host is connected, so auto-linking is active only
	// for PRs synced or polled by an online owner-bound local runtime using gh.
	prAutoLinkReasonLocalGHOnly = "local_gh_only"
)

// prAutoLinkStatus mirrors the gates the webhook and local-gh sync handlers
// apply before linking a PR: a Git host connection links on its own, a GitHub
// App links while GitHub and auto-link settings are on, and a workspace with
// observed local-synced GitHub PRs (installation_id = 0) reports active with
// reason "local_gh_only" while those settings are on (or "disabled" when
// turned off). Having a local runtime alone does not prove `gh` is configured.
func (h *Handler) prAutoLinkStatus(ctx context.Context, ws db.Workspace) (prAutoLinkResponse, error) {
	if h.isVCSAvailable(ctx) {
		conns, err := h.Queries.ListVCSConnectionsByWorkspace(ctx, ws.ID)
		if err != nil {
			return prAutoLinkResponse{}, err
		}
		if len(conns) > 0 {
			return prAutoLinkResponse{Active: true}, nil
		}
	}
	insts, err := h.Queries.ListGitHubInstallationsByWorkspace(ctx, ws.ID)
	if err != nil {
		return prAutoLinkResponse{}, err
	}
	// Same reading as the webhook/local-sync link step: an unreadable settings
	// blob keeps the default (on).
	autoLink, _ := autoLinkPRsEnabledForWorkspace(ws)
	settingsAllowAutoLink := githubFeaturesEnabled(ws) && autoLink

	if len(insts) == 0 {
		hasLocalSource, err := h.Queries.WorkspaceHasLocalGitHubPRSyncSource(ctx, ws.ID)
		if err != nil {
			return prAutoLinkResponse{}, err
		}
		if !hasLocalSource {
			return prAutoLinkResponse{Reason: prAutoLinkReasonNoIntegration}, nil
		}
		if !settingsAllowAutoLink {
			return prAutoLinkResponse{Reason: prAutoLinkReasonDisabled}, nil
		}
		return prAutoLinkResponse{Active: true, Reason: prAutoLinkReasonLocalGHOnly}, nil
	}
	if !settingsAllowAutoLink {
		return prAutoLinkResponse{Reason: prAutoLinkReasonDisabled}, nil
	}
	return prAutoLinkResponse{Active: true}, nil
}
