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

// Telepathy: a live run messages the person it works for without ending its
// turn. `send` returns at once; the reply goes back into this same run, read
// at the agent's next step, or straight to `send --wait` / `wait` when the
// agent cannot go on without it.

// telepathyWaitHold is how long one held request waits on the server; the CLI
// holds again until --timeout. The server caps a hold at 50 seconds.
const telepathyWaitHold = 45 * time.Second

// errTelepathyNoReply is returned when a wait ends without a reply. It maps
// to exit status 6 so a script can tell "no answer yet" from a failure.
var errTelepathyNoReply = errors.New("no reply yet")

const telepathyNoReplyExitCode = 6

var telepathyCmd = &cobra.Command{
	Use:   "telepathy",
	Short: "Message the person your run works for, without ending your turn",
	Long: "Telepathy lets a running agent reach the person its run works for while it keeps working: " +
		"in an issue run the message is posted as a comment in the run's thread, in a chat run as a message in the chat, " +
		"marked as coming from the live run and with its own reply box. The person is notified.\n\n" +
		"Their reply comes back into this same run. Without --wait it arrives at your next step as an added message " +
		"that names the Telepathy message it answers. With --wait the command blocks until the reply arrives and prints it. " +
		"If the run has ended by the time they reply, the reply starts a follow-up run instead.",
}

var telepathySendCmd = &cobra.Command{
	Use:   "send [message]",
	Short: "Send a Telepathy message and keep working",
	Long: "Send a Telepathy message from this run to the person it works for, and return at once.\n\n" +
		"--kind ask (the default) is for something you need from them mid-run (a value, a choice, a code shown on their phone, a yes, a file only they have). " +
		"--kind share tells them something they would want to know now (a finding, a risk, a heads-up on what you are about to do); a reply is optional. " +
		"Also use it to answer a question they asked into this run. " +
		"Keep working on everything that does not need the answer after it returns: the reply reaches this run at your next step.\n\n" +
		"--wait blocks until the reply arrives and prints it on stdout (exit 0), or exits " + fmt.Sprint(telepathyNoReplyExitCode) +
		" when --timeout passes without one; the message stays open and a later reply still reaches this run. " +
		"Set your shell tool's own timeout above --timeout.\n\n" +
		"--sensitive-reply asks for a value that must not stay in the visible history, such as a sign-in code: " +
		"the reply box starts masked, the history keeps a placeholder, and the value reaches you once.",
	Args: cobra.MaximumNArgs(1),
	RunE: runTelepathySend,
}

var telepathyWaitCmd = &cobra.Command{
	Use:   "wait <telepathy-id>",
	Short: "Wait for the reply to a Telepathy message this run sent",
	Args:  exactArgs(1),
	RunE:  runTelepathyWait,
}

var telepathyReadCmd = &cobra.Command{
	Use:   "read <telepathy-id>",
	Short: "Read the reply to a Telepathy message (a sensitive reply can be read once)",
	Args:  exactArgs(1),
	RunE:  runTelepathyRead,
}

func init() {
	telepathyCmd.AddCommand(telepathySendCmd, telepathyWaitCmd, telepathyReadCmd)

	f := telepathySendCmd.Flags()
	f.String("content", "", "Message text (or pass it as the argument)")
	f.Bool("content-stdin", false, "Read the message from stdin")
	f.String("content-file", "", "Read the message from a UTF-8 file inside the current working directory")
	f.String("kind", "ask", "ask (you want something from them) or share (tell them something now; a reply is optional)")
	f.Bool("sensitive-reply", false, "Ask for a reply that is not kept in the visible history, such as a sign-in code")
	f.Bool("wait", false, "Block until the person replies, then print the reply (asks only)")
	f.Duration("timeout", 5*time.Minute, "With --wait: how long to wait for the reply")
	f.String("output", "text", "Output format: text or json")

	wf := telepathyWaitCmd.Flags()
	wf.Duration("timeout", 5*time.Minute, "How long to wait for the reply")
	wf.String("output", "text", "Output format: text or json")

	telepathyReadCmd.Flags().String("output", "text", "Output format: text or json")
}

func runTelepathySend(cmd *cobra.Command, args []string) error {
	text, err := telepathyMessageText(cmd, args)
	if err != nil {
		return err
	}
	if os.Getenv("MULTICA_TASK_ID") == "" {
		return errors.New("telepathy works only inside an agent run (MULTICA_TASK_ID is not set); post an ordinary comment or message instead")
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	kind, _ := cmd.Flags().GetString("kind")
	sensitive, _ := cmd.Flags().GetBool("sensitive-reply")
	wait, _ := cmd.Flags().GetBool("wait")
	timeout, _ := cmd.Flags().GetDuration("timeout")
	output, _ := cmd.Flags().GetString("output")
	switch kind {
	case "ask":
	case "share":
		if sensitive || wait {
			return errors.New("a share asks for nothing: drop --sensitive-reply and --wait, or send --kind ask")
		}
	default:
		return fmt.Errorf("--kind must be ask or share, not %q", kind)
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	var sent map[string]any
	if err := client.PostJSON(ctx, "/api/telepathy", map[string]any{
		"content":         text,
		"kind":            kind,
		"sensitive_reply": sensitive,
	}, &sent); err != nil {
		var httpErr *cli.HTTPError
		if errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusNotFound {
			return errors.New("this Multica server does not support Telepathy; post an ordinary comment or message instead")
		}
		return fmt.Errorf("send: %w", err)
	}
	id, _ := sent["id"].(string)
	if !wait {
		if kind == "share" {
			fmt.Fprintf(os.Stderr, "Telepathy message %s shared. Keep working: if they reply, it reaches this run at your next step.\n", id)
		} else {
			fmt.Fprintf(os.Stderr, "Telepathy message %s sent. Keep working on what does not need the answer: the reply reaches this run at your next step.\n", id)
		}
		if output == "json" {
			return cli.PrintJSON(os.Stdout, sent)
		}
		fmt.Fprintln(os.Stdout, id)
		return nil
	}
	fmt.Fprintf(os.Stderr, "Telepathy message %s sent. Waiting up to %s for the reply…\n", id, timeout)
	return telepathyWaitAndPrint(cmd, client, id, timeout, output)
}

func runTelepathyWait(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	timeout, _ := cmd.Flags().GetDuration("timeout")
	output, _ := cmd.Flags().GetString("output")
	return telepathyWaitAndPrint(cmd, client, strings.TrimSpace(args[0]), timeout, output)
}

func runTelepathyRead(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	output, _ := cmd.Flags().GetString("output")
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	var resp telepathyReplyResponse
	if err := client.PostJSON(ctx, "/api/telepathy/"+url.PathEscape(strings.TrimSpace(args[0]))+"/read", map[string]any{}, &resp); err != nil {
		return fmt.Errorf("read: %w", err)
	}
	return printTelepathyReply(resp, output)
}

type telepathyReplyResponse struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Reply  *struct {
		Content    string `json:"content"`
		AuthorName string `json:"author_name"`
		Sensitive  bool   `json:"sensitive"`
		Delivery   string `json:"delivery"`
	} `json:"reply,omitempty"`
	RunLive bool `json:"run_live"`
}

// telepathyWaitAndPrint holds GET /api/telepathy/{id}/reply until the reply
// arrives or timeout passes. Each request is held by the server (no polling):
// it returns as soon as the reply is recorded, or after the hold.
func telepathyWaitAndPrint(cmd *cobra.Command, client *cli.APIClient, id string, timeout time.Duration, output string) error {
	if id == "" {
		return errors.New("telepathy id is required")
	}
	// One held request outlives the CLI's default HTTP timeout.
	if client.HTTPClient != nil {
		c := *client.HTTPClient
		c.Timeout = telepathyWaitHold + 15*time.Second
		client.HTTPClient = &c
	}
	parent := cmd.Context()
	if parent == nil {
		parent = context.Background()
	}
	deadline := time.Now().Add(timeout)
	for {
		remaining := time.Until(deadline)
		hold := min(remaining, telepathyWaitHold)
		if hold < 0 {
			hold = 0
		}
		ctx, cancel := context.WithTimeout(parent, hold+20*time.Second)
		var resp telepathyReplyResponse
		err := client.GetJSON(ctx, fmt.Sprintf("/api/telepathy/%s/reply?wait=%d", url.PathEscape(id), int(hold.Round(time.Second)/time.Second)), &resp)
		cancel()
		if err != nil {
			return fmt.Errorf("wait: %w", err)
		}
		if resp.Status == "answered" && resp.Reply != nil {
			return printTelepathyReply(resp, output)
		}
		// Each request is held by the server; stop when the run has ended
		// or under a second is left, so nothing ever loops hot.
		if !resp.RunLive || time.Until(deadline) < time.Second {
			fmt.Fprintf(os.Stderr, "No reply to Telepathy message %s within %s. It stays open: a later reply reaches this run at its next step, or wait again with `multica telepathy wait %s`.\n", id, timeout, id)
			return &telepathyExitError{err: errTelepathyNoReply}
		}
	}
}

func printTelepathyReply(resp telepathyReplyResponse, output string) error {
	if output == "json" {
		return cli.PrintJSON(os.Stdout, resp)
	}
	if resp.Reply == nil {
		return errTelepathyNoReply
	}
	if resp.Reply.Sensitive {
		fmt.Fprintln(os.Stderr, "This reply is sensitive: use it, and do not repeat it in comments, messages or files.")
	}
	fmt.Fprintln(os.Stdout, resp.Reply.Content)
	return nil
}

func telepathyMessageText(cmd *cobra.Command, args []string) (string, error) {
	if len(args) == 1 {
		if v, _ := cmd.Flags().GetString("content"); v != "" {
			return "", errors.New("pass the message as the argument or with --content, not both")
		}
		if err := cmd.Flags().Set("content", args[0]); err != nil {
			return "", err
		}
	}
	text, ok, err := resolveTextFlag(cmd, "content")
	if err != nil {
		return "", err
	}
	text = strings.TrimSpace(text)
	if !ok || text == "" {
		return "", errors.New("a message is required: pass it as the argument, --content, --content-file or --content-stdin")
	}
	return text, nil
}

// telepathyExitError carries the "no reply yet" exit status.
type telepathyExitError struct{ err error }

func (e *telepathyExitError) Error() string { return e.err.Error() }
func (e *telepathyExitError) Unwrap() error { return e.err }
func (e *telepathyExitError) ExitCode() int { return telepathyNoReplyExitCode }
