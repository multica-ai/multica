package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

const chatSessionsPath = "/api/chat/sessions"

func newChatSessionCommand() *cobra.Command {
	group := &cobra.Command{Use: "session", Short: "Manage your chat sessions in this workspace"}
	list := &cobra.Command{Use: "list", Short: "List your active chat sessions", Args: cobra.NoArgs, RunE: runChatSessionList}
	list.Flags().Bool("archived", false, "List archived sessions instead of active sessions")
	list.Flags().String("agent", "", "Filter by agent UUID")
	list.Flags().String("search", "", "Match text in the session title (case-insensitive)")

	get := &cobra.Command{Use: "get <session-id>", Short: "Show a chat session", Args: chatSessionIDArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			return chatSessionJSON(cmd, chatSessionsPath+"/"+args[0], nil)
		}}
	create := &cobra.Command{Use: "create", Short: "Start a chat session with an agent", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			body := map[string]string{"agent_id": flagString(cmd, "agent")}
			if title := flagString(cmd, "title"); title != "" {
				body["title"] = title
			}
			return chatSessionJSON(cmd, chatSessionsPath, body)
		}}
	create.Flags().String("agent", "", "Agent UUID (required)")
	_ = create.MarkFlagRequired("agent")
	create.Flags().String("title", "", "Session title")
	var archiveDryRun bool
	archive := &cobra.Command{
		Use: "archive <session-id>...", Short: "Archive one or more chat sessions", Args: minimumArgs(1),
		Long: "Archive chats and keep their messages. Archiving ends wakeups, disconnects external channels and cancels in-flight runs in channel-bound chats. With multiple IDs, each distinct session is processed in order and reported in a JSON array. The command exits non-zero if any request fails.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return setChatSessionsArchived(cmd, args, true, archiveDryRun)
		},
	}
	archive.Flags().BoolVar(&archiveDryRun, "dry-run", false, "Print the selected session UUIDs without contacting the server")
	unarchive := &cobra.Command{Use: "unarchive <session-id>", Short: "Restore an archived chat session", Args: chatSessionIDArg,
		Long: "Restore the chat so it can receive messages again. Previous external channel bindings and wakeups stay closed.",
		RunE: func(cmd *cobra.Command, args []string) error { return setChatSessionsArchived(cmd, args, false, false) }}
	remove := &cobra.Command{Use: "delete <session-id>", Short: "Permanently delete an archived chat session", Args: chatSessionIDArg,
		Long: "Archive the session before deleting it. Deletion removes its messages and cancels in-flight runs. It cannot be undone.",
		RunE: runChatSessionDelete}
	remove.Flags().Bool("dry-run", false, "Preview the archived session without deleting it")
	remove.Flags().BoolP("yes", "y", false, "Skip the deletion confirmation")
	registerChatJSONCommands(group, list, get, create, archive, unarchive, remove)
	return group
}

func newChatMessageCommand() *cobra.Command {
	group := &cobra.Command{Use: "message", Short: "Read and send messages in a chat session"}
	list := &cobra.Command{Use: "list <session-id>", Short: "Read a page of messages, oldest first within the page", Args: chatSessionIDArg, RunE: runChatMessageList}
	list.Flags().Int("limit", 50, "Messages per page (1 to 100)")
	list.Flags().String("before", "", "Read older messages using the previous page's next_cursor JSON object")

	send := &cobra.Command{Use: "send <session-id>", Short: "Send a message to the agent in a chat session", Args: chatSessionIDArg, RunE: runChatMessageSend}
	send.Flags().String("content", "", "Message text")
	send.Flags().String("content-file", "", "Read message text from a UTF-8 file")
	send.Flags().Bool("content-stdin", false, "Read message text from standard input")
	send.Flags().Bool("allow-external-file", false, "Allow --content-file outside the working directory")
	send.Flags().String("idempotency-key", "", "Submission UUID to reuse when retrying the same message")
	registerChatJSONCommands(group, list, send)
	return group
}

func registerChatJSONCommands(group *cobra.Command, commands ...*cobra.Command) {
	for _, cmd := range commands {
		cmd.Flags().String("output", "json", "Output format (json)")
		cmd.PreRunE = func(cmd *cobra.Command, _ []string) error {
			if cmd.Flags().Changed("agent") && !uuidRegexp.MatchString(flagString(cmd, "agent")) {
				return fmt.Errorf("--agent must be a UUID")
			}
			if flagString(cmd, "output") != "json" {
				return fmt.Errorf("--output must be json")
			}
			return nil
		}
	}
	group.AddCommand(commands...)
}

func chatSessionIDArg(cmd *cobra.Command, args []string) error {
	if err := cobra.ExactArgs(1)(cmd, args); err != nil {
		return err
	}
	if !uuidRegexp.MatchString(args[0]) {
		return fmt.Errorf("session ID must be a UUID")
	}
	return nil
}

func runChatSessionList(cmd *cobra.Command, _ []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(cmd.Context())
	defer cancel()

	path := chatSessionsPath
	archived, _ := cmd.Flags().GetBool("archived")
	if archived {
		// The API supports active sessions or all sessions, so filter archived rows below.
		path += "?status=all"
	}
	var sessions []map[string]any
	if err := client.GetJSON(ctx, path, &sessions); err != nil {
		return err
	}
	agent := flagString(cmd, "agent")
	search := strings.ToLower(flagString(cmd, "search"))
	matches := make([]map[string]any, 0, len(sessions))
	for _, session := range sessions {
		if archived && strVal(session, "status") != "archived" {
			continue
		}
		if agent != "" && !strings.EqualFold(strVal(session, "agent_id"), agent) {
			continue
		}
		if strings.Contains(strings.ToLower(strVal(session, "title")), search) {
			matches = append(matches, session)
		}
	}
	return cli.PrintJSON(cmd.OutOrStdout(), matches)
}

func patchChatSessionArchived(parent context.Context, client *cli.APIClient, id string, archived bool) (json.RawMessage, error) {
	ctx, cancel := cli.APIContext(parent)
	defer cancel()
	var session json.RawMessage
	err := client.PatchJSON(ctx, chatSessionsPath+"/"+id+"/archive", map[string]bool{"archived": archived}, &session)
	return session, err
}

func setChatSessionsArchived(cmd *cobra.Command, args []string, archived, dryRun bool) error {
	// Validate every ID before the first write so a typo cannot partially archive a batch.
	ids := make([]string, 0, len(args))
	for _, arg := range args {
		if !uuidRegexp.MatchString(arg) {
			return fmt.Errorf("session ID %q must be a UUID", arg)
		}
		ids = append(ids, strings.ToLower(arg))
	}
	ids = appendUniqueStrings(nil, ids...)
	if dryRun {
		return cli.PrintJSON(cmd.OutOrStdout(), map[string]any{"dry_run": true, "ids": ids})
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	if len(args) == 1 {
		session, err := patchChatSessionArchived(cmd.Context(), client, ids[0], archived)
		if err != nil {
			return err
		}
		return cli.PrintJSON(cmd.OutOrStdout(), session)
	}

	type archiveResult struct {
		ID      string          `json:"id"`
		Session json.RawMessage `json:"session,omitempty"`
		Error   string          `json:"error,omitempty"`
	}
	results := make([]archiveResult, 0, len(ids))
	failed := 0
	for _, id := range ids {
		result := archiveResult{ID: id}
		session, err := patchChatSessionArchived(cmd.Context(), client, id, archived)
		if err != nil {
			result.Error = cli.FormatError(err, debugFlag)
			failed++
		} else {
			result.Session = session
		}
		results = append(results, result)
	}
	if err := cli.PrintJSON(cmd.OutOrStdout(), results); err != nil {
		return err
	}
	if failed > 0 {
		return fmt.Errorf("failed to archive %d of %d chat sessions", failed, len(ids))
	}
	return nil
}

func runChatSessionDelete(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	id := args[0]
	path := chatSessionsPath + "/" + id
	var session struct {
		Title  string `json:"title"`
		Status string `json:"status"`
	}
	readCtx, cancelRead := cli.APIContext(cmd.Context())
	err = client.GetJSON(readCtx, path, &session)
	cancelRead()
	if err != nil {
		return err
	}
	if session.Status != "archived" {
		return fmt.Errorf("archive the session first with 'multica chat session archive %s'", id)
	}
	if dryRun, _ := cmd.Flags().GetBool("dry-run"); dryRun {
		return cli.PrintJSON(cmd.OutOrStdout(), map[string]any{"id": id, "title": session.Title, "status": session.Status, "dry_run": true})
	}
	prompt := fmt.Sprintf("Permanently delete chat %q (%s), remove its messages and cancel in-flight runs?", session.Title, id)
	if confirmed, err := confirmCLIAction(cmd, prompt); !confirmed {
		return err
	}

	// Start a fresh timeout after the user has had time to answer.
	ctx, cancel := cli.APIContext(cmd.Context())
	defer cancel()
	if err := client.DeleteJSON(ctx, path); err != nil {
		return err
	}
	return cli.PrintJSON(cmd.OutOrStdout(), map[string]any{"id": id, "deleted": true})
}

func runChatMessageList(cmd *cobra.Command, args []string) error {
	limit, _ := cmd.Flags().GetInt("limit")
	if limit < 1 || limit > 100 {
		return fmt.Errorf("--limit must be between 1 and 100")
	}
	query := url.Values{"limit": {strconv.Itoa(limit)}}
	// The message ID breaks ties when two messages have the same timestamp.
	if before := flagString(cmd, "before"); cmd.Flags().Changed("before") {
		var cursor struct {
			CreatedAt string `json:"created_at"`
			ID        string `json:"id"`
		}
		if err := json.Unmarshal([]byte(before), &cursor); err != nil || cursor.CreatedAt == "" || !uuidRegexp.MatchString(cursor.ID) {
			return fmt.Errorf("--before requires a next_cursor object with created_at and id")
		}
		query.Set("before_created_at", cursor.CreatedAt)
		query.Set("before_id", cursor.ID)
	}
	return chatSessionJSON(cmd, chatSessionsPath+"/"+args[0]+"/messages/page?"+query.Encode(), nil)
}

func runChatMessageSend(cmd *cobra.Command, args []string) error {
	content, _, err := resolveTextFlag(cmd, "content")
	if err != nil {
		return err
	}
	if strings.TrimSpace(content) == "" {
		return fmt.Errorf("provide message text with --content, --content-file, or --content-stdin")
	}
	body := map[string]any{"content": content, "steer": true}
	if key := flagString(cmd, "idempotency-key"); cmd.Flags().Changed("idempotency-key") {
		if !uuidRegexp.MatchString(key) {
			return fmt.Errorf("--idempotency-key must be a UUID")
		}
		body["submission_id"] = key
	}
	return chatSessionJSON(cmd, chatSessionsPath+"/"+args[0]+"/messages", body)
}

func chatSessionJSON(cmd *cobra.Command, path string, body any) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(cmd.Context())
	defer cancel()
	var response json.RawMessage
	if body == nil {
		err = client.GetJSON(ctx, path, &response)
	} else {
		err = client.PostJSON(ctx, path, body, &response)
	}
	if err != nil {
		return err
	}
	return cli.PrintJSON(cmd.OutOrStdout(), response)
}
