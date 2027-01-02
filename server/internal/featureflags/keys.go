package featureflags

import (
	"context"

	"github.com/multica-ai/multica/server/pkg/featureflag"
)

const (
	// BillingWorkspaceSubscriptions gates the workspace-scoped entitlement,
	// Stripe Checkout, seat reconcile, and Billing Portal proxy surface. It is
	// deliberately off by default so the main repository can ship before the
	// managed cloud enables its matching billing.subscriptions capability.
	BillingWorkspaceSubscriptions = "billing_workspace_subscriptions"
	// ComposioMCPApps gates the Composio app management UI and — together with
	// the MUL-3963 permission_mode / invocation_targets access model it depends
	// on — the aligned Private / Public-to picker in the agent create flow.
	// The access model exists to gate Composio sharing, so the two ship on the
	// same switch.
	ComposioMCPApps = "composio_mcp_apps"
	// PluginsV1 gates the user-facing Plugin catalog and lifecycle management
	// APIs while the first product slice is dogfooded. It deliberately does not
	// gate pinned Task/Run execution: disabling discovery and management must not
	// mutate an immutable execution manifest that is already in flight.
	PluginsV1 = "plugins_v1"
	// LocalSearchIndex gates the sync endpoints behind Web/Desktop local search
	// (MUL-7754). On by default. Turning it off (FF_LOCAL_SEARCH_INDEX=off)
	// makes those endpoints answer 404, so clients stop syncing and search
	// through the server again without a client release.
	LocalSearchIndex = "local_search_index"
	// IssueDescriptionLive lets people and agents edit an issue's description
	// together in real time (MUL-9778), on the collaboration service Docs use.
	// Off by default; FF_ISSUE_DESCRIPTION_LIVE=true turns it on where that
	// service is configured. It is a GLOBAL switch. Turning it off sends
	// editors back to saving through the API; sessions already open still
	// save what was typed.
	IssueDescriptionLive = "issue_description_live"
	// DashboardHistory365d offers the 365-day range on the workspace dashboard
	// (MUL-9490). On by default; FF_DASHBOARD_HISTORY_365D=off hides the range
	// again if the year-long dashboard queries turn out too slow for a
	// deployment. It only hides the range in the client; the plan's history
	// limit is enforced on the server either way. Clients treat a missing key
	// as off, so a newer client never offers 365 days to a server that would
	// read days=371 as the default 30.
	DashboardHistory365d = "dashboard_history_365d"
	// MulticaV1 gates Multica 1.0 workspace-scoped rollout capabilities (starting
	// with the layout, inbox, automation and tour, and shared by subsequent 1.0
	// slices) so internal dogfood workspaces can enable them on main without affecting
	// external users (MUL-11612). Off by default; FF_MULTICA_V1 overrides globally.
	MulticaV1 = "multica_v1"
	// NewLayout and NewInbox are optional workspace overrides. A missing
	// decision inherits the original trial, including local classic opt-outs.
	NewLayout = "new_layout"
	NewInbox  = "new_inbox"
	// TwoFactorRuns lets a machine's owner ask for two-step verification before
	// agents run on it (MUL-12583). Off by default; FF_TWO_FACTOR_RUNS=true
	// turns it on. Turning it off stops holding new runs; runs already held
	// stay held until they are released, cancelled or a day old.
	TwoFactorRuns = "two_factor_runs"
	// MinimalRuntimeBrief lets an agent opt into the minimal runtime brief for
	// its issue runs (MUL-12567): the "Minimal runtime brief" switch in agent
	// settings and the `runtime_brief` key of runtime_config it saves. Off by
	// default; FF_MINIMAL_RUNTIME_BRIEF=true turns it on. It is a GLOBAL
	// switch. While it is off the switch is hidden and a claim leaves the key
	// out, so every run gets the full brief whatever an agent has saved; the
	// saved choice is kept and applies again once the flag is on.
	MinimalRuntimeBrief = "minimal_runtime_brief"
	// agentBuilderCompat is no longer a release flag. Keep publishing the key
	// as enabled so installed desktop clients that still gate the AI creation
	// entry on this config decision receive the permanently enabled behavior.
	agentBuilderCompat = "agents_agent_builder"
	// agentSkillTogglesCompat is no longer a release flag. Keep publishing the
	// key as enabled so installed v0.4.0 desktop clients, which still gate the
	// switch on this config decision, receive the permanently enabled behavior.
	agentSkillTogglesCompat = "agents_skill_toggles"
	// resourceLabelsCompat is no longer a release flag. Keep publishing the key
	// as enabled for installed desktop clients from v0.4.0 through at least
	// v0.4.15, every release shipped before this change. Unlike the skill-toggle
	// gate above, which was removed client-side in v0.4.1, the resource-label
	// gate remained in every such client and fails closed (default false) if
	// the key stops being published.
	resourceLabelsCompat = "settings_resource_labels"
	// projectWorkflowsCompat keeps workflow UI available in installed desktop
	// clients that still gate it on this config decision and default to false.
	projectWorkflowsCompat = "project_workflows_v1"
	// docsCompat is no longer a release flag: Docs launched for everyone.
	// Keep publishing the key as enabled so installed desktop clients, which
	// gate the Docs space on this config decision and default to false, show
	// it too.
	docsCompat = "docs_v1"
	// newProjectCompat is no longer a release flag: the new Projects launched
	// for everyone (MUL-12655) and FF_NEW_PROJECT has no effect. Keep publishing
	// the key as enabled on every workspace: web, desktop and mobile clients
	// from v0.18.0 on read it to tell a server with the new Projects from an
	// older one that rejects its requests, and show the classic project page
	// when it is missing.
	newProjectCompat = "new_project"
)

var frontendPublicFlags = []string{
	BillingWorkspaceSubscriptions,
	ComposioMCPApps,
	PluginsV1,
	MinimalRuntimeBrief,
}

func BillingWorkspaceSubscriptionsEnabled(ctx context.Context, flags *featureflag.Service) bool {
	return flags.IsEnabled(ctx, BillingWorkspaceSubscriptions, false)
}

func ComposioMCPAppsEnabled(ctx context.Context, flags *featureflag.Service) bool {
	return flags.IsEnabled(ctx, ComposioMCPApps, false)
}

func PluginsV1Enabled(ctx context.Context, flags *featureflag.Service) bool {
	return flags.IsEnabled(ctx, PluginsV1, false)
}

func LocalSearchIndexEnabled(ctx context.Context, flags *featureflag.Service) bool {
	return flags.IsEnabled(ctx, LocalSearchIndex, true)
}

func IssueDescriptionLiveEnabled(ctx context.Context, flags *featureflag.Service) bool {
	return flags.IsEnabled(ctx, IssueDescriptionLive, false)
}

func DashboardHistory365dEnabled(ctx context.Context, flags *featureflag.Service) bool {
	return flags.IsEnabled(ctx, DashboardHistory365d, true)
}

func MulticaV1Enabled(ctx context.Context, flags *featureflag.Service) bool {
	return flags.IsEnabled(ctx, MulticaV1, false)
}

func TwoFactorRunsEnabled(ctx context.Context, flags *featureflag.Service) bool {
	return flags.IsEnabled(ctx, TwoFactorRuns, false)
}

func MinimalRuntimeBriefEnabled(ctx context.Context, flags *featureflag.Service) bool {
	return flags.IsEnabled(ctx, MinimalRuntimeBrief, false)
}

// EvaluateWorkspaceFlags returns feature flags evaluated with the caller's
// workspace/user EvalContext on ctx. Clients read these from WorkspaceResponse
// so workspace-targeted rollouts (e.g. allow_by: workspace_id) work without
// exposing internal rollout rules on the unauthenticated /api/config endpoint.
//
// Keep `multica_v1` and `new_project` independent on the wire: `new_project` is
// always on, and folding it into `multica_v1` would open the 1.0 layout.
func EvaluateWorkspaceFlags(ctx context.Context, flags *featureflag.Service) map[string]bool {
	out := map[string]bool{
		MulticaV1:        MulticaV1Enabled(ctx, flags),
		newProjectCompat: true,
	}
	// Workspace responses (including realtime updates) are shared. Use
	// the same workspace bucket for the overrides on every request path.
	wsCtx := featureflag.WithEvalContext(ctx, featureflag.EvalContext{WorkspaceID: featureflag.EvalContextFrom(ctx).WorkspaceID})
	for _, key := range []string{NewLayout, NewInbox} {
		if d := flags.Decision(wsCtx, key, false); d.Reason != featureflag.ReasonDefault {
			out[key] = d.Enabled
		}
	}
	return out
}

func EvaluateFrontendPublicFlags(ctx context.Context, flags *featureflag.Service) map[string]bool {
	out := make(map[string]bool, len(frontendPublicFlags)+6)
	for _, key := range frontendPublicFlags {
		out[key] = flags.IsEnabled(ctx, key, false)
	}
	out[DashboardHistory365d] = DashboardHistory365dEnabled(ctx, flags)
	out[agentBuilderCompat] = true
	out[agentSkillTogglesCompat] = true
	out[resourceLabelsCompat] = true
	out[projectWorkflowsCompat] = true
	out[docsCompat] = true
	return out
}
