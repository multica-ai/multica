package main

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

var chatCmd = &cobra.Command{
	Use:   "chat",
	Short: "Work with the current chat conversation",
}

var chatHistoryCmd = &cobra.Command{
	Use:   "history",
	Short: "Read this conversation's history (or a window around a specific message)",
	Long: `Show the history of the chat conversation you are running in.

For Slack-backed sessions, this returns the channel overview (recent top-level
messages plus each thread's thread_id and reply_count; use "multica chat thread
<thread_id>" to expand one thread). For stored Multica chats (Project main chat,
direct agent chat, Feishu/WeCom/DingTalk), this returns the stored transcript.

Pass --around <message_id> (from "multica chat search") to fetch a bounded
chronological window of messages centered on that message instead of paging from
the latest turn.

It reads only the conversation you are currently running for — it cannot read
any other session or channel.`,
	Args: cobra.NoArgs,
	RunE: runChatHistory,
}

var chatSearchCmd = &cobra.Command{
	Use:   "search <query>",
	Short: "Search earlier messages in the current chat conversation",
	Long: `Search stored messages within the current chat conversation by keyword(s).

All space-separated terms must match (case-insensitive). Only the first 6
distinct terms are used. Interactive messages rank ahead of automated check-in
briefs by default; pass --exclude-checkins to omit automated check-in briefs
altogether.

Use the returned message id with "multica chat history --around <id> --window 4"
to inspect the surrounding conversation around a hit.

Scoped strictly to the conversation you are currently running for — it cannot
search any other session or channel.`,
	Args: cobra.MinimumNArgs(1),
	RunE: runChatSearch,
}

var chatThreadCmd = &cobra.Command{
	Use:   "thread [id]",
	Short: "Read one thread's messages (the current thread, or a specific id)",
	Long: `Read the messages of a single thread.

With no id, read the thread you are currently in (the one you were @mentioned in).
With an id — a thread_id from "multica chat history" — read that specific thread.
Either way the thread is within the channel you are in; you cannot read another
channel.`,
	Args: cobra.MaximumNArgs(1),
	RunE: runChatThread,
}

func init() {
	for _, c := range []*cobra.Command{chatHistoryCmd, chatThreadCmd} {
		c.Flags().Int("limit", 0, "Maximum number of messages to return (the server clamps the range)")
		c.Flags().String("before", "", "Opaque cursor (a next_cursor from a prior page) to read older messages")
		c.Flags().String("output", "json", "Output format: table or json")
	}
	chatHistoryCmd.Flags().String("around", "", "Message ID (from multica chat search) to center a chronological context window on")
	chatHistoryCmd.Flags().Int("window", 0, "Messages to include on each side of --around (default 4, server clamps to 1–10)")

	chatSearchCmd.Flags().Int("limit", 0, "Maximum number of matching messages to return (default 10, server clamps to 1–20)")
	chatSearchCmd.Flags().Bool("exclude-checkins", false, "Exclude automated check-in briefs from search results")
	chatSearchCmd.Flags().String("output", "json", "Output format: table or json")

	chatHistoryCmd.Flags().String("topic", "", "In a chat with topics, read only one topic's messages (T7) or the general stream (general)")
	chatCmd.AddCommand(chatHistoryCmd)
	chatCmd.AddCommand(chatSearchCmd)
	chatCmd.AddCommand(chatThreadCmd)
}

func runChatHistory(cmd *cobra.Command, _ []string) error {
	around, _ := cmd.Flags().GetString("around")
	before, _ := cmd.Flags().GetString("before")
	if strings.TrimSpace(around) != "" && strings.TrimSpace(before) != "" {
		return fmt.Errorf("cannot combine --around and --before")
	}
	resp, err := fetchChatRead(cmd, "/api/chat/history", "")
	if err != nil {
		return err
	}
	return renderChatRead(cmd, resp, true)
}

func runChatSearch(cmd *cobra.Command, args []string) error {
	query := strings.TrimSpace(strings.Join(args, " "))
	if query == "" {
		return fmt.Errorf("search query cannot be empty")
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	q := url.Values{}
	q.Set("q", query)
	if limit, _ := cmd.Flags().GetInt("limit"); limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if excludeCheckins, _ := cmd.Flags().GetBool("exclude-checkins"); excludeCheckins {
		q.Set("exclude_checkins", "true")
	}

	var resp map[string]any
	if err := client.GetJSON(ctx, "/api/chat/history/search?"+q.Encode(), &resp); err != nil {
		return fmt.Errorf("search chat: %w", err)
	}
	return renderChatSearch(cmd, resp)
}

func runChatThread(cmd *cobra.Command, args []string) error {
	threadID := ""
	if len(args) == 1 {
		threadID = args[0]
	}
	resp, err := fetchChatRead(cmd, "/api/chat/thread", threadID)
	if err != nil {
		return err
	}
	return renderChatRead(cmd, resp, false)
}

// fetchChatRead builds the request (shared --limit/--before paging, plus the
// optional thread id) and decodes the response.
func fetchChatRead(cmd *cobra.Command, basePath, threadID string) (map[string]any, error) {
	client, err := newAPIClient(cmd)
	if err != nil {
		return nil, err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	limit, _ := cmd.Flags().GetInt("limit")
	before, _ := cmd.Flags().GetString("before")
	around, _ := cmd.Flags().GetString("around")
	window, _ := cmd.Flags().GetInt("window")

	q := url.Values{}
	if threadID != "" {
		q.Set("id", threadID)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if before != "" {
		q.Set("before", before)
	}
	if strings.TrimSpace(around) != "" {
		q.Set("around", strings.TrimSpace(around))
	}
	if window > 0 {
		q.Set("window", strconv.Itoa(window))
	}
	if cmd.Flags().Lookup("topic") != nil {
		if topic, _ := cmd.Flags().GetString("topic"); topic != "" {
			q.Set("topic", topic)
		}
	}
	path := basePath
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}

	var resp map[string]any
	if err := client.GetJSON(ctx, path, &resp); err != nil {
		return nil, fmt.Errorf("read chat: %w", err)
	}
	return resp, nil
}

// renderChatRead prints the response as JSON (default) or a table. The overview
// table adds the thread columns so the agent can pick a thread_id to drill into.
func renderChatRead(cmd *cobra.Command, resp map[string]any, overview bool) error {
	output, _ := cmd.Flags().GetString("output")
	if output != "table" {
		return cli.PrintJSON(os.Stdout, resp)
	}
	if note := strVal(resp, "note"); note != "" {
		fmt.Fprintln(os.Stdout, note)
		return nil
	}
	msgs, _ := resp["messages"].([]any)
	var headers []string
	if overview {
		headers = []string{"TS", "ROLE", "AUTHOR", "THREAD_ID", "REPLIES", "TEXT"}
	} else {
		headers = []string{"TS", "ROLE", "AUTHOR", "TEXT"}
	}
	rows := make([][]string, 0, len(msgs))
	for _, mi := range msgs {
		m, ok := mi.(map[string]any)
		if !ok {
			continue
		}
		if overview {
			rows = append(rows, []string{strVal(m, "ts"), strVal(m, "role"), strVal(m, "author"), strVal(m, "thread_id"), numVal(m, "reply_count"), strVal(m, "text")})
		} else {
			rows = append(rows, []string{strVal(m, "ts"), strVal(m, "role"), strVal(m, "author"), strVal(m, "text")})
		}
	}
	cli.PrintTable(os.Stdout, headers, rows)
	return nil
}

func renderChatSearch(cmd *cobra.Command, resp map[string]any) error {
	output, _ := cmd.Flags().GetString("output")
	if output != "table" {
		return cli.PrintJSON(os.Stdout, resp)
	}
	if note := strVal(resp, "note"); note != "" {
		fmt.Fprintln(os.Stdout, note)
		return nil
	}
	matches, _ := resp["matches"].([]any)
	headers := []string{"ID", "TS", "AUTHOR", "CHECKIN", "SNIPPET"}
	rows := make([][]string, 0, len(matches))
	for _, mi := range matches {
		m, ok := mi.(map[string]any)
		if !ok {
			continue
		}
		checkin := ""
		if b, ok := m["is_checkin"].(bool); ok && b {
			checkin = "yes"
		}
		rows = append(rows, []string{
			strVal(m, "id"),
			strVal(m, "ts"),
			strVal(m, "author"),
			checkin,
			strVal(m, "snippet"),
		})
	}
	cli.PrintTable(os.Stdout, headers, rows)
	return nil
}

// numVal renders a numeric JSON field as a string, blank when zero/absent.
func numVal(m map[string]any, key string) string {
	if v, ok := m[key].(float64); ok && v != 0 {
		return strconv.Itoa(int(v))
	}
	return ""
}
