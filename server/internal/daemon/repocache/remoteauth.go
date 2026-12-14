package repocache

import (
	"context"
	"encoding/base64"
	"strings"
)

// RemoteAuthFunc returns HTTP Basic credentials for remoteURL, or ok=false to
// leave the remote to the host's own Git credentials. It is consulted only for
// cache operations that contact a remote (initial clone and refresh fetch).
type RemoteAuthFunc func(ctx context.Context, remoteURL string) (username, password string, ok bool)

type remoteAuthFuncKey struct{}
type gitConfigEnvKey struct{}

// WithRemoteAuth makes the cache's clone and fetch of a repository ask fn for
// credentials before contacting the remote. Managed Bot mode uses it so a
// runtime with no host GitHub credentials can still populate and refresh its
// cache with the workspace GitHub App token (multica-ai/multica#12723).
func WithRemoteAuth(ctx context.Context, fn RemoteAuthFunc) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, remoteAuthFuncKey{}, fn)
}

// withRemoteAuthFor resolves credentials for remoteURL and returns a context
// whose Git commands send them only to that URL. The credentials travel as
// per-command GIT_CONFIG_* environment entries: never in the URL, never in a
// config file, so nothing is left behind in the shared cache.
func withRemoteAuthFor(ctx context.Context, remoteURL string) context.Context {
	fn, _ := ctx.Value(remoteAuthFuncKey{}).(RemoteAuthFunc)
	remoteURL = strings.TrimSpace(remoteURL)
	if fn == nil || remoteURL == "" {
		return ctx
	}
	username, password, ok := fn(ctx, remoteURL)
	if !ok || password == "" {
		return ctx
	}
	basic := base64.StdEncoding.EncodeToString([]byte(username + ":" + password))
	// http.<url>.extraHeader matches by URL prefix, so the header reaches this
	// repository only. An empty value first clears any extraHeader the host
	// configured for the same URL, so it cannot be sent alongside.
	key := "http." + remoteURL + ".extraHeader"
	return context.WithValue(ctx, gitConfigEnvKey{}, [][2]string{
		{key, ""},
		{key, "Authorization: Basic " + basic},
	})
}

func gitConfigFromContext(ctx context.Context) [][2]string {
	if ctx == nil {
		return nil
	}
	entries, _ := ctx.Value(gitConfigEnvKey{}).([][2]string)
	return entries
}

// withRemoteAuthForCache is withRemoteAuthFor for a fetch of an existing bare
// cache: the credentials are scoped to its origin URL, the URL the fetch
// contacts. Without a RemoteAuthFunc it costs nothing.
func withRemoteAuthForCache(ctx context.Context, barePath string) context.Context {
	if _, ok := ctx.Value(remoteAuthFuncKey{}).(RemoteAuthFunc); !ok {
		return ctx
	}
	out, err := runGitOutputContext(ctx, "-C", barePath, "config", "--get", "remote.origin.url")
	if err != nil {
		return ctx
	}
	return withRemoteAuthFor(ctx, strings.TrimSpace(string(out)))
}
