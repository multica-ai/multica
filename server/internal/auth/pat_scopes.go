package auth

import (
	"fmt"
	"slices"
	"strings"
)

// Personal Access Token scopes.
//
// Legacy PATs have NULL/empty scopes in Postgres and are treated as full access
// ("full") so existing CLI, daemon, and script tokens keep working identically.
// Explicit MCP scopes ("mcp:read", "mcp:write") restrict a PAT to the public
// MCP gateway and are rejected on regular REST /api/*, daemon, and WebSocket
// routes.
const (
	PATScopeFull     = "full"
	PATScopeMCPRead  = "mcp:read"
	PATScopeMCPWrite = "mcp:write"
)

// NormalizePATScopes validates and canonicalizes requested PAT scopes.
//
// Empty input returns (nil, nil), which persists as NULL and represents legacy
// full access. Requesting "full" alongside narrower scopes collapses to
// ["full"]. Requesting "mcp:write" automatically includes "mcp:read" so write
// callers can inspect resources before mutating them.
func NormalizePATScopes(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	hasFull := false
	hasMCPRead := false
	hasMCPWrite := false
	for _, item := range raw {
		s := strings.TrimSpace(item)
		switch s {
		case PATScopeFull:
			hasFull = true
		case PATScopeMCPRead:
			hasMCPRead = true
		case PATScopeMCPWrite:
			hasMCPWrite = true
			hasMCPRead = true
		default:
			return nil, fmt.Errorf("unsupported token scope %q", item)
		}
	}
	if hasFull {
		return []string{PATScopeFull}, nil
	}
	var out []string
	if hasMCPRead {
		out = append(out, PATScopeMCPRead)
	}
	if hasMCPWrite {
		out = append(out, PATScopeMCPWrite)
	}
	return out, nil
}

// EffectivePATScopes returns the user-facing scope list for a PAT row.
func EffectivePATScopes(scopes []string) []string {
	if len(scopes) == 0 {
		return []string{PATScopeFull}
	}
	out := make([]string, len(scopes))
	copy(out, scopes)
	return out
}

// PATAllowsREST reports whether a PAT with the given scopes may authenticate
// against regular REST (/api/*), daemon, and WebSocket endpoints.
func PATAllowsREST(scopes []string) bool {
	return len(scopes) == 0 || slices.Contains(scopes, PATScopeFull)
}

// PATAllowsMCPRead reports whether a PAT may call read-only MCP tools.
func PATAllowsMCPRead(scopes []string) bool {
	if len(scopes) == 0 {
		return true
	}
	return slices.Contains(scopes, PATScopeFull) ||
		slices.Contains(scopes, PATScopeMCPRead) ||
		slices.Contains(scopes, PATScopeMCPWrite)
}

// PATAllowsMCPWrite reports whether a PAT may call mutating MCP tools.
func PATAllowsMCPWrite(scopes []string) bool {
	if len(scopes) == 0 {
		return true
	}
	return slices.Contains(scopes, PATScopeFull) || slices.Contains(scopes, PATScopeMCPWrite)
}
