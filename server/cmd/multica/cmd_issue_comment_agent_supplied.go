package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/internal/fieldlimit"
	"github.com/spf13/cobra"
)

var issueCommentAddAgentSuppliedCmd = &cobra.Command{
	Use:   "add-agent-supplied <issue-id>",
	Short: "Record an agent-supplied comment without dispatching work",
	Long: "Record text in issue history using your member session, marked as agent-supplied. " +
		"This does not wake or steer agents, count as direct member input, or reopen a thread. " +
		"Pass a request UUID and use the same UUID and inputs when retrying. " +
		"Replies require the parent comment's current revision and an open thread. " +
		"Requires a server that supports this operation; there is no fallback to comment add.",
	Args: exactArgs(1),
	RunE: runIssueCommentAddAgentSupplied,
}

func init() {
	flags := issueCommentAddAgentSuppliedCmd.Flags()
	flags.String("content", "", "Comment text")
	flags.Bool("content-stdin", false, "Read comment text from stdin")
	flags.String("content-file", "", "Read comment text from a UTF-8 file in the working directory")
	flags.Bool("allow-external-file", false, "Allow --content-file outside the working directory")
	flags.String("request-id", "", "Client-generated request UUID (required)")
	flags.String("parent", "", "Parent comment UUID for a reply")
	flags.Int64("expected-parent-revision", 0, "Positive parent revision required for a reply")
	flags.Int64("expected-issue-revision", 0, "Optional issue revision to guard against a concurrent issue change")
	flags.String("output", "json", "Output format: json")
}

func runIssueCommentAddAgentSupplied(cmd *cobra.Command, args []string) error {
	output, _ := cmd.Flags().GetString("output")
	if output != "json" {
		return errors.New("add-agent-supplied only supports --output json")
	}
	requestID, _ := cmd.Flags().GetString("request-id")
	parentID, _ := cmd.Flags().GetString("parent")
	parentRevision, _ := cmd.Flags().GetInt64("expected-parent-revision")
	issueRevision, _ := cmd.Flags().GetInt64("expected-issue-revision")
	if !uuidRegexp.MatchString(requestID) {
		return errors.New("--request-id must be a UUID")
	}
	if (parentID != "" && (!uuidRegexp.MatchString(parentID) || parentRevision <= 0)) ||
		(parentID == "" && parentRevision != 0) {
		return errors.New("a reply requires --parent <UUID> and a positive --expected-parent-revision")
	}
	if issueRevision < 0 {
		return errors.New("--expected-issue-revision must be positive when supplied")
	}
	content, hasContent, err := resolveTextFlag(cmd, "content")
	if err != nil {
		return err
	}
	if !hasContent || strings.TrimSpace(content) == "" || !utf8.ValidString(content) || strings.ContainsRune(content, 0) {
		return errors.New("nonempty UTF-8 content without NUL bytes is required")
	}
	if err := fieldlimit.CheckCommentContent(content, ""); err != nil {
		return err
	}
	if err := guardLocalPathLinks(content, "comment body", "Remove the local link; agent-supplied comments do not support attachments."); err != nil {
		return err
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	client.HTTPClient.CheckRedirect = func(*http.Request, []*http.Request) error {
		return errors.New("agent-supplied comment endpoint redirected; refusing to follow")
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), cli.APITimeout())
	defer cancel()
	issue, err := resolveIssueRef(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve issue: %w", err)
	}
	body := map[string]any{
		"content": content, "parent_id": parentID,
		"expected_parent_revision": parentRevision, "expected_issue_revision": issueRevision,
	}
	var result map[string]any
	headers, err := client.PostJSONWithHeaders(ctx, "/api/issues/"+issue.ID+"/comments/agent-supplied",
		body, map[string]string{"Idempotency-Key": requestID}, &result)
	if err != nil {
		var httpErr *cli.HTTPError
		if errors.As(err, &httpErr) && (httpErr.StatusCode == http.StatusNotFound || httpErr.StatusCode == http.StatusMethodNotAllowed) {
			return fmt.Errorf("agent-supplied comment operation unavailable or issue not accessible: %w", err)
		}
		return fmt.Errorf("record agent-supplied comment: %w", err)
	}
	id, _ := result["id"].(string)
	if !uuidRegexp.MatchString(id) || result["actor_source"] != "agent_supplied" || result["issue_id"] != issue.ID {
		return errors.New("server did not return a valid agent-supplied comment receipt; delivery is unconfirmed")
	}
	result["replayed"] = headers.Get("Idempotent-Replayed") == "true"
	return cli.PrintJSON(cmd.OutOrStdout(), result)
}
