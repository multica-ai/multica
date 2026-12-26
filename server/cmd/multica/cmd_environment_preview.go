package main

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
)

var environmentPreviewCmd = &cobra.Command{
	Use:   "preview <name>",
	Short: "Print the authenticated HTTPS preview link for a running declared server",
	Long:  "Run after multica env start. Paste the resulting link into a conversation. Each viewer signs in with their own account. Requires a server with the environment relay enabled.",
	Args:  exactArgs(1),
	RunE:  runEnvironmentPreview,
}

// Keep the additional identity fields out of start/list's JSON output.
type previewEnvironment struct {
	daemonEnvironment
	IssueID string `json:"issue_id"`
	TaskID  string `json:"task_id"`
	Source  string `json:"source"`
	Kind    string `json:"kind"`
}

type previewRow struct {
	previewEnvironment
	ID       string     `json:"id"`
	LocalKey string     `json:"local_key"`
	EndedAt  *time.Time `json:"ended_at"`
}

func runEnvironmentPreview(cmd *cobra.Command, args []string) error {
	var local struct {
		Environments []previewEnvironment `json:"environments"`
	}
	if err := callDaemonEnvironment(cmd.Context(), "/environments/list", map[string]any{}, &local, 30*time.Second); err != nil {
		return err
	}
	var server *previewEnvironment
	for i := range local.Environments {
		e := &local.Environments[i]
		if e.Name != args[0] || e.Source != "config" || e.Kind != "server" || e.State != "running" {
			continue
		}
		if server != nil {
			return fmt.Errorf("multiple running servers named %q on this issue", args[0])
		}
		server = e
	}
	if server == nil {
		return fmt.Errorf("no running declared server named %q on this issue", args[0])
	}
	if uuid.Validate(server.IssueID) != nil || server.TaskID == "" || server.Key == "" || server.StartedAt.IsZero() {
		return fmt.Errorf("missing environment identity from daemon")
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	// The issue list is JSON. A redirect must never take the task token to a preview.
	client.HTTPClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	var remote struct {
		Environments []previewRow `json:"environments"`
	}
	if err := client.GetJSON(cmd.Context(), "/api/issues/"+url.PathEscape(server.IssueID)+"/environments", &remote); err != nil {
		return err
	}
	link, err := previewLink(*server, remote.Environments, time.Now())
	if err != nil {
		return err
	}
	fmt.Fprintln(cmd.OutOrStdout(), link)
	return nil
}

func previewLink(local previewEnvironment, rows []previewRow, now time.Time) (string, error) {
	src, err := url.Parse(local.URL)
	if err != nil || (src.Scheme != "http" && src.Scheme != "https") || src.User != nil || local.Port <= 0 || src.Port() != strconv.Itoa(local.Port) ||
		(!strings.EqualFold(src.Hostname(), "localhost") && !net.ParseIP(src.Hostname()).IsLoopback()) {
		return "", fmt.Errorf("preview requires a loopback URL on the declared server port")
	}
	// The issue API serializes timestamps at RFC3339 second precision.
	var match *previewRow
	for i := range rows {
		row := &rows[i]
		if row.IssueID != local.IssueID || row.TaskID != local.TaskID || row.LocalKey != local.Key || row.Name != local.Name || row.Port != local.Port ||
			row.Source != "config" || row.Kind != "server" || row.State != "running" || row.EndedAt != nil ||
			!row.StartedAt.Truncate(time.Second).Equal(local.StartedAt.Truncate(time.Second)) {
			continue
		}
		if match != nil {
			return "", fmt.Errorf("ambiguous environment snapshot")
		}
		match = row
	}
	if match == nil {
		return "", fmt.Errorf("running server has not been reported yet; retry after the daemon syncs")
	}
	if (local.ExpiresAt != nil && !now.Before(*local.ExpiresAt)) || (match.ExpiresAt != nil && !now.Before(*match.ExpiresAt)) {
		return "", fmt.Errorf("environment has expired")
	}
	// Only a relay rewrites a reported loopback URL to the row's dedicated origin.
	// Never follow it with the task credential or share a query string or fragment.
	id, err := uuid.Parse(match.ID)
	u, parseErr := url.Parse(match.URL)
	if err != nil || parseErr != nil || u.Scheme != "https" || u.User != nil || !strings.HasPrefix(u.Hostname(), "env-"+strings.ReplaceAll(id.String(), "-", "")+".") {
		return "", fmt.Errorf("no HTTPS environment relay available for %q", local.Name)
	}
	return (&url.URL{Scheme: "https", Host: u.Host, Path: src.Path, RawPath: src.RawPath}).String(), nil
}
