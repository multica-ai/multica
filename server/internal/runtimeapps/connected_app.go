package runtimeapps

import (
	"encoding/json"
	"strings"
)

// ConnectedApp is non-secret task-scoped metadata that tells the daemon which
// external app capabilities were actually mounted for a run.
type ConnectedApp struct {
	Provider    string `json:"provider"`
	ServerName  string `json:"server_name"`
	ToolkitSlug string `json:"toolkit_slug"`
	ToolkitName string `json:"toolkit_name,omitempty"`
	// AccountScope, Level and AccountStatus describe apps served by the Multica
	// gateway: whose account a call acts as, what the agent may do, and whether
	// that account is connected yet ("connected" / "not_connected").
	AccountScope  string `json:"account_scope,omitempty"`
	Level         string `json:"level,omitempty"`
	AccountStatus string `json:"account_status,omitempty"`
	// PolicyDigest is a non-secret digest of the effective account binding and
	// permission policy (resolved connection ID, action rules, or granted CLI
	// scopes) so resumed sessions and local MCP proxies detect permission or
	// account changes even when AccountStatus remains "connected".
	PolicyDigest string `json:"policy_digest,omitempty"`
	// Non-secret CLI app hints (Provider == "multica_cli"). Credentials remain
	// on the server and are injected through the daemon's local auth sidecar.
	CLIBrand         string   `json:"cli_brand,omitempty"`
	CLIAppID         string   `json:"cli_app_id,omitempty"`
	CLIProxyURL      string   `json:"cli_proxy_url,omitempty"`
	CLIDomains       []string `json:"cli_domains,omitempty"`
	CLIBinaryMissing bool     `json:"cli_binary_missing,omitempty"`
	// CLIProxyUnavailable marks a connected CLI app whose task-local auth
	// sidecar did not start, so the CLI cannot be used in this run.
	CLIProxyUnavailable bool `json:"cli_proxy_unavailable,omitempty"`
	// MCPUnavailable marks an app in a run whose runtime cannot load
	// Multica-managed MCP servers, so neither the app's own server nor the
	// `multica_apps` gateway is mounted. Set by the daemon.
	MCPUnavailable bool `json:"mcp_unavailable,omitempty"`
}

// MCPOverlayResult carries both the secret-bearing MCP config overlay and the
// non-secret app list used to brief the agent.
type MCPOverlayResult struct {
	MCPOverlay    json.RawMessage
	ConnectedApps []ConnectedApp
}

// DisplayNameForToolkitSlug returns a compact human-readable label without
// making a catalog call in the enqueue path. Brand casing here is intentionally
// best-effort; the slug remains the functional identifier in every brief.
func DisplayNameForToolkitSlug(slug string) string {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return ""
	}
	switch slug {
	case "feishu":
		return "Feishu / Lark"
	case "github":
		return "GitHub"
	case "gmail":
		return "Gmail"
	case "linkedin":
		return "LinkedIn"
	}
	words := strings.FieldsFunc(slug, func(r rune) bool {
		return r == '_' || r == '-'
	})
	if len(words) == 0 {
		return slug
	}
	for i, word := range words {
		words[i] = titleASCII(word)
	}
	return strings.Join(words, " ")
}

func titleASCII(s string) string {
	if s == "" {
		return ""
	}
	b := []byte(strings.ToLower(s))
	if b[0] >= 'a' && b[0] <= 'z' {
		b[0] -= 'a' - 'A'
	}
	return string(b)
}
