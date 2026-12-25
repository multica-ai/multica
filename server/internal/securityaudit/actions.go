package securityaudit

import (
	"github.com/prometheus/client_golang/prometheus"
)

// Action names. The prefix before the first dot is the category the audit
// page filters on.
const (
	// Sign-in and access (account-level unless noted).
	ActionLoginSucceeded     = "auth.login.succeeded"
	ActionLoginFailed        = "auth.login.failed"
	ActionLogout             = "auth.logout"
	ActionSessionsRevokedAll = "auth.sessions.revoked_all"
	ActionNewIP              = "auth.new_ip" // workspace-level
	ActionHTTPDenied         = "http.denied"

	// Credentials (account-level).
	ActionPATCreated          = "credential.pat.created"
	ActionPATRevoked          = "credential.pat.revoked"
	ActionMCPOAuthGranted     = "credential.mcp_oauth.granted"
	ActionMCPOAuthRevoked     = "credential.mcp_oauth.revoked"
	ActionDaemonTokenIssued   = "credential.daemon_token.issued"
	ActionCLILoginCodeCreated = "credential.cli_login_code.created"
	ActionTwoFactorEnabled    = "credential.two_factor.enabled"
	ActionTwoFactorDisabled   = "credential.two_factor.disabled"
	// ActionTwoFactorChanged is a change that leaves two-step verification
	// on: a passkey or authenticator added or removed, recovery codes renewed
	// or spent (details.change).
	ActionTwoFactorChanged = "credential.two_factor.changed"

	// Members and workspace.
	ActionInvitationCreated         = "member.invitation.created"
	ActionInvitationRevoked         = "member.invitation.revoked"
	ActionInvitationAccepted        = "member.invitation.accepted"
	ActionShareLinkCreated          = "member.share_link.created"
	ActionShareLinkReset            = "member.share_link.reset"
	ActionShareLinkRevoked          = "member.share_link.revoked"
	ActionMemberRoleChanged         = "member.role_changed"
	ActionMemberRemoved             = "member.removed"
	ActionMemberLeft                = "member.left"
	ActionRejoinBlockAdded          = "member.rejoin_block.added"
	ActionRejoinBlockRemoved        = "member.rejoin_block.removed"
	ActionWorkspaceOwnerTransferred = "workspace.ownership_transferred"
	ActionWorkspaceDeleted          = "workspace.deleted"

	// Runtimes.
	ActionRuntimeRegistered   = "runtime.registered"
	ActionRuntimeDeregistered = "runtime.deregistered"
	ActionRuntimeDeleted      = "runtime.deleted"
	ActionTaskClaimed         = "runtime.task_claimed"

	// Agents.
	ActionAgentEnvRevealed       = "agent.env.revealed"
	ActionAgentEnvUpdated        = "agent.env.updated"
	ActionAgentMCPConfigUpdated  = "agent.mcp_config.updated"
	ActionAgentVisibilityChanged = "agent.visibility_changed"
	ActionAgentRuntimeChanged    = "agent.runtime_changed"
	ActionAgentArchived          = "agent.archived"
	ActionAgentRestored          = "agent.restored"
	ActionAgentDeleted           = "agent.deleted"
	ActionAgentInvoked           = "agent.invoked"

	// Automation and integrations.
	ActionAutopilotCreated            = "automation.autopilot.created"
	ActionAutopilotUpdated            = "automation.autopilot.updated"
	ActionAutopilotDeleted            = "automation.autopilot.deleted"
	ActionWebhookTriggerCreated       = "automation.webhook_trigger.created"
	ActionWebhookTriggerSecretRotated = "automation.webhook_trigger.secret_rotated"
	ActionWebhookTriggerTokenRotated  = "automation.webhook_trigger.token_rotated"
	ActionIMAccountBound              = "integration.im_account.bound"
	ActionIMBotInstalled              = "integration.im_bot.installed"
	ActionRepoConnected               = "integration.repo.connected"
)

// baseSeverity is the severity of an action from a known address. Actions not
// listed are info.
var baseSeverity = map[string]string{
	ActionNewIP:                       SeverityMedium,
	ActionSessionsRevokedAll:          SeverityMedium,
	ActionPATCreated:                  SeverityMedium,
	ActionMCPOAuthGranted:             SeverityMedium,
	ActionDaemonTokenIssued:           SeverityMedium,
	ActionTwoFactorDisabled:           SeverityMedium,
	ActionTwoFactorChanged:            SeverityMedium,
	ActionMemberRoleChanged:           SeverityMedium,
	ActionMemberRemoved:               SeverityMedium,
	ActionWorkspaceOwnerTransferred:   SeverityHigh,
	ActionWorkspaceDeleted:            SeverityHigh,
	ActionRuntimeRegistered:           SeverityMedium,
	ActionAgentEnvRevealed:            SeverityMedium,
	ActionAgentEnvUpdated:             SeverityMedium,
	ActionAgentMCPConfigUpdated:       SeverityMedium,
	ActionAgentRuntimeChanged:         SeverityMedium,
	ActionWebhookTriggerSecretRotated: SeverityMedium,
	ActionWebhookTriggerTokenRotated:  SeverityMedium,
}

// sensitiveActions are raised to high severity when the member performs them
// from an address that is new in the workspace.
var sensitiveActions = map[string]bool{
	ActionAgentEnvRevealed:  true,
	ActionAgentEnvUpdated:   true,
	ActionPATCreated:        true,
	ActionRuntimeRegistered: true,
	ActionAgentInvoked:      true,
	ActionDaemonTokenIssued: true,
	ActionTwoFactorDisabled: true,
	ActionTwoFactorChanged:  true,
}

func severityFor(action, outcome string) string {
	if s, ok := baseSeverity[action]; ok {
		return s
	}
	if action == ActionLoginFailed {
		return SeverityMedium
	}
	return SeverityInfo
}

func isSensitive(action string) bool { return sensitiveActions[action] }

// failClosed actions must not happen unrecorded: reading secret values.
var failClosed = map[string]bool{
	ActionAgentEnvRevealed: true,
}

// FailClosed reports whether a failed audit write must stop action.
func FailClosed(action string) bool { return failClosed[action] }

// Collectors returns the package's metrics for the server registry.
func Collectors() []prometheus.Collector { return []prometheus.Collector{writeFailures} }

var writeFailures = prometheus.NewCounterVec(prometheus.CounterOpts{
	Namespace: "multica",
	Subsystem: "security_audit",
	Name:      "write_failures_total",
	Help:      "Security audit rows that could not be written, by action.",
}, []string{"action"})
