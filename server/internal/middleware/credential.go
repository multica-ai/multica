package middleware

import "context"

type credentialContextKey struct{}

// PATAuth records the verified authorization attributes of a mul_ personal
// access token or moa_ MCP OAuth 2.1 access token authenticated on the current
// request.
type PATAuth struct {
	UserID      string
	TokenID     string
	TokenPrefix string
	Scopes      []string
	WorkspaceID string
	AuthType    string // "pat" or "oauth"
	GrantID     string
	ClientName  string
}

// WithPersonalAccessToken marks a request authenticated by a mul_ personal
// access token and carries its scope and optional workspace binding.
// It is stored in context rather than X-Actor-Source on regular REST routes
// because handlers treat any non-empty X-Actor-Source as a machine credential
// (see requireInboxOwnerAccess); the public MCP gateway additionally stamps
// X-Actor-Source: mcp so external MCP traffic is always treated as a machine
// credential.
func WithPersonalAccessToken(ctx context.Context, pat PATAuth) context.Context {
	return context.WithValue(ctx, credentialContextKey{}, pat)
}

func withPersonalAccessToken(ctx context.Context, pat PATAuth) context.Context {
	return WithPersonalAccessToken(ctx, pat)
}

// PersonalAccessTokenFromContext returns the verified PAT metadata when the
// request was authenticated with a mul_ personal access token.
func PersonalAccessTokenFromContext(ctx context.Context) (PATAuth, bool) {
	v, ok := ctx.Value(credentialContextKey{}).(PATAuth)
	return v, ok
}

// IsPersonalAccessToken reports whether Auth authenticated this request with a
// mul_ personal access token. Only Auth / MCPAuth sets it, so clients cannot
// forge it.
func IsPersonalAccessToken(ctx context.Context) bool {
	_, ok := ctx.Value(credentialContextKey{}).(PATAuth)
	return ok
}
