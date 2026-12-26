package agentsapiruntime

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/pkg/remotemcp"
)

func ManagedBaseURL(raw string) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(raw), "/")
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", fmt.Errorf("ContextDB Agents API URL must use HTTPS without credentials, a query, or a fragment")
	}
	return managedAPIBase(base), nil
}

func managedAPIBase(raw string) string {
	base := strings.TrimRight(strings.TrimSpace(raw), "/")
	const publicPath = "/v1/agents-api"
	const nativePath = "/api/v1/cloud"
	if strings.HasSuffix(base, publicPath+nativePath) {
		return strings.TrimSuffix(base, nativePath)
	}
	if strings.HasSuffix(base, publicPath) || strings.HasSuffix(base, nativePath) {
		return base
	}
	return base + publicPath
}

func ManagedHTTPClient(ctx context.Context, baseURL string) (*http.Client, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	endpoint, err := remotemcp.ValidatePublicHTTPSEndpoint(ctx, baseURL, nil, nil)
	if err != nil {
		return nil, fmt.Errorf("ContextDB Agents API URL must resolve to a public HTTPS endpoint")
	}
	// Revalidate DNS on every connection and never forward credentials through redirects.
	return remotemcp.NewSecureHTTPClient(endpoint), nil
}

func CancelRemoteSession(ctx context.Context, baseURL, token, sessionID string) error {
	remote, err := newAPI(baseURL, token, "")
	if err != nil {
		return err
	}
	remote.client, err = ManagedHTTPClient(ctx, baseURL)
	if err != nil {
		return err
	}
	return (&Bridge{remote: remote}).cancelSession(ctx, sessionID)
}
