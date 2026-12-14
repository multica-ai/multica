package cli

import (
	"context"
	"fmt"
	"strings"
)

// FetchServerVersion returns the build version a self-hosted server reports
// as server_version in /api/config. The managed cloud and unstamped dev builds
// leave the field out, so an empty string with a nil error means "unknown",
// not "old".
func (c *APIClient) FetchServerVersion(ctx context.Context) (string, error) {
	var config struct {
		ServerVersion string `json:"server_version"`
	}
	if err := c.GetJSON(ctx, "/api/config", &config); err != nil {
		return "", err
	}
	return strings.TrimSpace(config.ServerVersion), nil
}

// ServerVersionDetail renders both versions for an error that tells the user
// to update the server, e.g. " (server v0.6.3, CLI 0.14.1)", so the reader
// can see how far apart the two are. It returns "" when the server reports no
// version, which leaves the error reading exactly as it did before.
func ServerVersionDetail(serverVersion, cliVersion string) string {
	serverVersion = strings.TrimSpace(serverVersion)
	if serverVersion == "" {
		return ""
	}
	cliVersion = strings.TrimSpace(cliVersion)
	if cliVersion == "" {
		return fmt.Sprintf(" (server %s)", serverVersion)
	}
	return fmt.Sprintf(" (server %s, CLI %s)", serverVersion, cliVersion)
}

// CLINewerThanServerWarning returns a one-line warning when this CLI is a
// newer release than the server, whose commands that rely on newer server
// features will fail until the server is updated. It returns "" when either
// version is missing or not a tagged release (cloud, dev builds), and when
// the CLI is not newer.
func CLINewerThanServerWarning(cliVersion, serverVersion string) string {
	if !IsNewerVersion(cliVersion, serverVersion) {
		return ""
	}
	return fmt.Sprintf("Warning: this CLI (%s) is newer than the server (%s); commands that need newer server features will fail until the server is updated.",
		strings.TrimSpace(cliVersion), strings.TrimSpace(serverVersion))
}
