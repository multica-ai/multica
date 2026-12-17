package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

func init() { chatCmd.AddCommand(newChatTopicCommand()) }

const chatTopicLong = `Work with the topics of this conversation.

A chat can be split into topics, each with its own number (T1, T2, ...), title,
status (open or closed) and a short note: a summary, a one-line status,
decisions, open questions and links. A turn filed into a topic resumes only
that topic's session and gets the topic's note before the message.

A topic reference is T7, 7 or the topic's id; a merged topic's reference leads
to the topic it was merged into. Where a command takes an optional [ref], the
default is the topic of the turn you are running in (it fails in a turn that
belongs to no topic).

Update the note at the end of a turn, and only when something changed: a
decision made, a question asked or answered, a link worth keeping. Note
commands read the note and write it back; if someone edited it meanwhile they
read it again and retry once.`

func newChatTopicCommand() *cobra.Command {
	topic := &cobra.Command{Use: "topic", Short: "Work with the topics of this conversation", Long: chatTopicLong}

	list := &cobra.Command{Use: "list", Args: cobra.NoArgs, Short: "List this conversation's open topics (--all adds closed ones)",
		RunE: runChatTopicList}
	list.Flags().Bool("all", false, "Include closed topics")

	show := &cobra.Command{Use: "show [ref]", Args: cobra.MaximumNArgs(1), Short: "Show a topic and its note (default: this turn's topic)",
		RunE: func(cmd *cobra.Command, args []string) error {
			detail, err := getChatTopicDetail(cmd, optionalChatTopicRef(args))
			if err != nil {
				return err
			}
			return printChatTopicDetail(cmd, detail)
		}}

	create := &cobra.Command{Use: "create <title>", Args: cobra.ExactArgs(1), Short: "Open a new topic in this conversation",
		RunE: func(cmd *cobra.Command, args []string) error {
			return chatTopicWrite(cmd, http.MethodPost, "/api/chat/topics", map[string]any{"title": args[0]})
		}}
	rename := &cobra.Command{Use: "rename <ref> <title>", Args: cobra.ExactArgs(2), Short: "Rename a topic",
		RunE: func(cmd *cobra.Command, args []string) error {
			return chatTopicWrite(cmd, http.MethodPatch, chatTopicPath(args[0]), map[string]any{"title": args[1]})
		}}
	closeCmd := &cobra.Command{Use: "close <ref>", Args: cobra.ExactArgs(1), Short: "Close a topic whose work is done",
		RunE: func(cmd *cobra.Command, args []string) error {
			return chatTopicWrite(cmd, http.MethodPatch, chatTopicPath(args[0]), map[string]any{"status": "closed"})
		}}
	reopen := &cobra.Command{Use: "reopen <ref>", Args: cobra.ExactArgs(1), Short: "Reopen a closed topic",
		RunE: func(cmd *cobra.Command, args []string) error {
			return chatTopicWrite(cmd, http.MethodPatch, chatTopicPath(args[0]), map[string]any{"status": "open"})
		}}
	merge := &cobra.Command{Use: "merge <ref> --into <ref>", Args: cobra.ExactArgs(1), Short: "Fold a topic into another one",
		Long: "Fold a topic into another one: its messages, wakeups and queued turns move over, and its decisions, open questions and links are appended to the other topic's note. The merged topic's number then leads to the other topic.",
		RunE: func(cmd *cobra.Command, args []string) error {
			into, _ := cmd.Flags().GetString("into")
			if strings.TrimSpace(into) == "" {
				return fmt.Errorf("--into is required")
			}
			return chatTopicWrite(cmd, http.MethodPost, chatTopicPath(args[0])+"/merge", map[string]any{"into": into})
		}}
	merge.Flags().String("into", "", "The topic to merge into (required)")
	move := &cobra.Command{Use: "move <message-id> <ref|general>", Args: cobra.ExactArgs(2), Short: "File a message into another topic, or into the general stream",
		RunE: func(cmd *cobra.Command, args []string) error {
			client, ctx, cancel, err := chatWakeupClient(cmd)
			if err != nil {
				return err
			}
			defer cancel()
			var row map[string]any
			if err := client.PostJSON(ctx, "/api/chat/messages/"+url.PathEscape(args[0])+"/topic", map[string]any{"topic": args[1]}, &row); err != nil {
				return err
			}
			return printChatTopicResult(cmd, row)
		}}

	topic.AddCommand(list, show, create, rename, closeCmd, reopen, merge, move, newChatTopicNoteCommand())
	for _, c := range []*cobra.Command{list, show, create, rename, closeCmd, reopen, merge, move} {
		c.Flags().String("output", "json", "Output format (json or table)")
	}
	return topic
}

func newChatTopicNoteCommand() *cobra.Command {
	note := &cobra.Command{Use: "note", Short: "Read or update a topic's note"}

	show := &cobra.Command{Use: "show [ref]", Args: cobra.MaximumNArgs(1), Short: "Show a topic's note (default: this turn's topic)",
		RunE: func(cmd *cobra.Command, args []string) error {
			detail, err := getChatTopicDetail(cmd, optionalChatTopicRef(args))
			if err != nil {
				return err
			}
			return printChatTopicResult(cmd, detail["note"])
		}}

	set := &cobra.Command{Use: "set [ref]", Args: cobra.MaximumNArgs(1), Short: "Set a topic note's summary and/or status line",
		RunE: func(cmd *cobra.Command, args []string) error {
			summary, hasSummary, err := resolveTextFlag(cmd, "summary")
			if err != nil {
				return err
			}
			status, _ := cmd.Flags().GetString("status")
			hasStatus := cmd.Flags().Changed("status")
			if !hasSummary && !hasStatus {
				return fmt.Errorf("give --summary, --summary-file or --status")
			}
			return editChatTopicNote(cmd, optionalChatTopicRef(args), func(n map[string]any) error {
				if hasSummary {
					n["summary"] = summary
				}
				if hasStatus {
					n["status"] = status
				}
				return nil
			})
		}}
	set.Flags().String("summary", "", "The topic's summary (up to 2,000 characters)")
	set.Flags().String("summary-file", "", "Read the summary from a UTF-8 file")
	set.Flags().Bool("summary-stdin", false, "Read the summary from stdin")
	set.Flags().String("status", "", "One line on where the topic stands (up to 200 characters); empty clears it")

	decision := &cobra.Command{Use: "decision", Short: "Record decisions in a topic's note"}
	decisionAdd := &cobra.Command{Use: "add [ref]", Args: cobra.MaximumNArgs(1), Short: "Record a decision",
		RunE: func(cmd *cobra.Command, args []string) error {
			text, err := requiredStringFlag(cmd, "text")
			if err != nil {
				return err
			}
			return editChatTopicNote(cmd, optionalChatTopicRef(args), func(n map[string]any) error {
				n["decisions"] = append(noteItems(n, "decisions"), map[string]any{"text": text})
				return nil
			})
		}}
	decisionAdd.Flags().String("text", "", "The decision (required, up to 500 characters)")
	decision.AddCommand(decisionAdd)

	question := &cobra.Command{Use: "question", Short: "Track open questions in a topic's note"}
	questionAdd := &cobra.Command{Use: "add [ref]", Args: cobra.MaximumNArgs(1), Short: "Record an open question",
		Long: "Record a question waiting for an answer. Asked from a turn, a short reply to that turn's message is filed into this topic.",
		RunE: func(cmd *cobra.Command, args []string) error {
			text, err := requiredStringFlag(cmd, "text")
			if err != nil {
				return err
			}
			return editChatTopicNote(cmd, optionalChatTopicRef(args), func(n map[string]any) error {
				n["open_questions"] = append(noteItems(n, "open_questions"), map[string]any{"text": text})
				return nil
			})
		}}
	questionAdd.Flags().String("text", "", "The question (required, up to 500 characters)")
	questionAnswer := &cobra.Command{Use: "answer [ref] <question-id>", Args: cobra.RangeArgs(1, 2), Short: "Mark an open question answered",
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, qid := "", args[0]
			if len(args) == 2 {
				ref, qid = args[0], args[1]
			}
			answer, _ := cmd.Flags().GetString("answer")
			return editChatTopicNote(cmd, ref, func(n map[string]any) error {
				for _, item := range noteItems(n, "open_questions") {
					q, ok := item.(map[string]any)
					if !ok || strVal(q, "id") != qid {
						continue
					}
					q["answer"] = answer
					q["answered_at"] = time.Now().UTC().Format(time.RFC3339)
					return nil
				}
				return fmt.Errorf("question %s is not in this topic's note", qid)
			})
		}}
	questionAnswer.Flags().String("answer", "", "The answer, in a sentence (up to 500 characters)")
	question.AddCommand(questionAdd, questionAnswer)

	link := &cobra.Command{Use: "link", Short: "Keep links in a topic's note"}
	linkAdd := &cobra.Command{Use: "add [ref]", Args: cobra.MaximumNArgs(1), Short: "Add a link (an issue, pull request, doc or URL)",
		RunE: func(cmd *cobra.Command, args []string) error {
			kind, err := requiredStringFlag(cmd, "kind")
			if err != nil {
				return err
			}
			target, err := requiredStringFlag(cmd, "ref")
			if err != nil {
				return err
			}
			title, _ := cmd.Flags().GetString("title")
			return editChatTopicNote(cmd, optionalChatTopicRef(args), func(n map[string]any) error {
				n["links"] = append(noteItems(n, "links"), map[string]any{"kind": kind, "ref": target, "title": title})
				return nil
			})
		}}
	linkAdd.Flags().String("kind", "", "issue, pull_request, doc or url (required)")
	linkAdd.Flags().String("ref", "", "What it points to: an issue key, owner/repo#N, a doc id or a URL (required)")
	linkAdd.Flags().String("title", "", "A short title")
	link.AddCommand(linkAdd)

	for _, c := range []*cobra.Command{show, set, decisionAdd, questionAdd, questionAnswer, linkAdd} {
		c.Flags().String("output", "json", "Output format (json or table)")
	}
	note.AddCommand(show, set, decision, question, link)
	return note
}

func optionalChatTopicRef(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return args[0]
}

// chatTopicPath is a topic's agent route; an empty ref means this turn's
// topic.
func chatTopicPath(ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		ref = "current"
	}
	return "/api/chat/topics/" + url.PathEscape(ref)
}

func requiredStringFlag(cmd *cobra.Command, name string) (string, error) {
	v, _ := cmd.Flags().GetString(name)
	if strings.TrimSpace(v) == "" {
		return "", fmt.Errorf("--%s is required", name)
	}
	return v, nil
}

func noteItems(n map[string]any, key string) []any {
	items, _ := n[key].([]any)
	return items
}

func runChatTopicList(cmd *cobra.Command, _ []string) error {
	client, ctx, cancel, err := chatWakeupClient(cmd)
	if err != nil {
		return err
	}
	defer cancel()
	status := "open"
	if all, _ := cmd.Flags().GetBool("all"); all {
		status = "all"
	}
	var resp map[string]any
	if err := client.GetJSON(ctx, "/api/chat/topics?status="+status, &resp); err != nil {
		return err
	}
	output, _ := cmd.Flags().GetString("output")
	if output != "table" {
		return cli.PrintJSON(os.Stdout, resp)
	}
	topics, _ := resp["topics"].([]any)
	rows := make([][]string, 0, len(topics))
	for _, item := range topics {
		t, ok := item.(map[string]any)
		if !ok {
			continue
		}
		rows = append(rows, []string{strVal(t, "ref"), strVal(t, "title"), strVal(t, "status"), numVal(t, "open_question_count"), strVal(t, "status_line"), strVal(t, "last_activity_at")})
	}
	cli.PrintTable(os.Stdout, []string{"REF", "TITLE", "STATUS", "OPEN Q", "STATUS LINE", "LAST ACTIVITY"}, rows)
	return nil
}

func getChatTopicDetail(cmd *cobra.Command, ref string) (map[string]any, error) {
	client, ctx, cancel, err := chatWakeupClient(cmd)
	if err != nil {
		return nil, err
	}
	defer cancel()
	var detail map[string]any
	if err := client.GetJSON(ctx, chatTopicPath(ref), &detail); err != nil {
		return nil, err
	}
	return detail, nil
}

func chatTopicWrite(cmd *cobra.Command, method, path string, body map[string]any) error {
	client, ctx, cancel, err := chatWakeupClient(cmd)
	if err != nil {
		return err
	}
	defer cancel()
	var row map[string]any
	switch method {
	case http.MethodPost:
		err = client.PostJSON(ctx, path, body, &row)
	case http.MethodPatch:
		err = client.PatchJSON(ctx, path, body, &row)
	default:
		err = client.PutJSON(ctx, path, body, &row)
	}
	if err != nil {
		return err
	}
	return printChatTopicResult(cmd, row)
}

// editChatTopicNote reads a topic's note, applies edit and writes it back on
// the revision it read. When someone else wrote the note in between, it reads
// the note again and retries once.
func editChatTopicNote(cmd *cobra.Command, ref string, edit func(note map[string]any) error) error {
	client, ctx, cancel, err := chatWakeupClient(cmd)
	if err != nil {
		return err
	}
	defer cancel()
	path := chatTopicPath(ref)
	for attempt := 0; ; attempt++ {
		note, err := readChatTopicNote(ctx, client, path)
		if err != nil {
			return err
		}
		if err := edit(note); err != nil {
			return err
		}
		topicID := strVal(note, "topic_id")
		body := map[string]any{"base_revision": note["revision"]}
		for _, key := range []string{"summary", "status", "decisions", "open_questions", "links"} {
			body[key] = note[key]
		}
		// Write to the topic the read resolved, so a retry cannot land on
		// another topic if this turn's topic changed in between.
		var written map[string]any
		err = client.PutJSON(ctx, "/api/chat/topics/"+url.PathEscape(topicID)+"/note", body, &written)
		var httpErr *cli.HTTPError
		if err != nil && errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusConflict && attempt == 0 {
			continue
		}
		if err != nil {
			return err
		}
		return printChatTopicResult(cmd, written)
	}
}

func readChatTopicNote(ctx context.Context, client *cli.APIClient, path string) (map[string]any, error) {
	var detail map[string]any
	if err := client.GetJSON(ctx, path, &detail); err != nil {
		return nil, err
	}
	note, ok := detail["note"].(map[string]any)
	if !ok || strVal(note, "topic_id") == "" {
		return nil, fmt.Errorf("the server returned no note for this topic")
	}
	return note, nil
}

func printChatTopicDetail(cmd *cobra.Command, detail map[string]any) error {
	output, _ := cmd.Flags().GetString("output")
	if output != "table" {
		return cli.PrintJSON(os.Stdout, detail)
	}
	t, _ := detail["topic"].(map[string]any)
	n, _ := detail["note"].(map[string]any)
	fmt.Fprintf(os.Stdout, "%s %s (%s)\n", strVal(t, "ref"), strVal(t, "title"), strVal(t, "status"))
	if s := strVal(n, "status"); s != "" {
		fmt.Fprintf(os.Stdout, "Status: %s\n", s)
	}
	if s := strVal(n, "summary"); s != "" {
		fmt.Fprintf(os.Stdout, "Summary: %s\n", s)
	}
	for _, section := range []struct{ key, label string }{{"decisions", "Decisions"}, {"open_questions", "Questions"}, {"links", "Links"}} {
		items := noteItems(n, section.key)
		if len(items) == 0 {
			continue
		}
		fmt.Fprintf(os.Stdout, "%s:\n", section.label)
		for _, item := range items {
			m, _ := item.(map[string]any)
			switch section.key {
			case "links":
				fmt.Fprintf(os.Stdout, "- %s %s: %s %s\n", strVal(m, "id"), strVal(m, "kind"), strVal(m, "ref"), strVal(m, "title"))
			case "open_questions":
				state := "open"
				if strVal(m, "answered_at") != "" {
					state = "answered: " + strVal(m, "answer")
				}
				fmt.Fprintf(os.Stdout, "- %s %s (%s)\n", strVal(m, "id"), strVal(m, "text"), state)
			default:
				fmt.Fprintf(os.Stdout, "- %s %s\n", strVal(m, "id"), strVal(m, "text"))
			}
		}
	}
	return nil
}

func printChatTopicResult(cmd *cobra.Command, result any) error {
	output, _ := cmd.Flags().GetString("output")
	if output == "table" {
		if m, ok := result.(map[string]any); ok && strVal(m, "ref") != "" {
			cli.PrintTable(os.Stdout, []string{"REF", "TITLE", "STATUS"}, [][]string{{strVal(m, "ref"), strVal(m, "title"), strVal(m, "status")}})
			return nil
		}
	}
	return cli.PrintJSON(os.Stdout, result)
}
