package main

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

func init() { chatCmd.AddCommand(newChatWakeupCommand()) }

const chatWakeupLong = `Come back to this conversation later, on your own, to report.

Create one when you act toward someone else for the user and they want the
outcome back (a decision, an answer, a review, work done), and whenever you
tell the user you will report back: at a time they named, or while you keep an
eye on something. Skip it when the user only wanted someone told. The wakeup
starts a new turn in THIS conversation (and its IM
thread, when it came from one), so your reply lands where the user asked.

Kinds (pick exactly one):
  --until-*            the platform checks a fact and wakes you once it holds
  --until-exit -- CMD  the daemon runs CMD past this turn and wakes you when it
                       ends, with its exit code, a log tail and the log path
                       (--timeout stops it; default 1h)
  --until-callback     a hook outside the run (CI, a script) reports back with
                       the single-use token in --callback-token-file
  --until-report ISSUE the agent you delegated ISSUE to reports back by the
                       printed report ID; you wake at once with its status
                       and summary, or if ISSUE closes without a report, or if
                       its stall watchdog finds the delegate idle (--watchdog,
                       --activity-window). No timer, and no deadline unless
                       you set one
  --at / --after       a single reminder at a time
  --every              a periodic check; quiet check-ins send nothing

Every wakeup ends. Conditions and checks run until --expires-in/--expires-at
(default 24h, at most 7 days; a report wait defaults to and may last a year); if the deadline comes first you are woken once
more to tell the user where things stand. Tell the user what you are waiting
for and until when. A conversation holds at most 10 active wakeups.

Recurring work (every morning, every Friday) is not a chat wakeup: suggest an
Autopilot instead.`

func newChatWakeupCommand() *cobra.Command {
	wake := &cobra.Command{Use: "wakeup", Short: "Come back to this conversation when something happens",
		Long: "Come back to this conversation later. See `multica chat wakeup create --help` for when to create one and the condition kinds."}

	create := &cobra.Command{Use: "create [-- <command> [args...]]", Args: callbackArgs(0), Short: "Create a wakeup for this conversation", Long: chatWakeupLong,
		RunE: func(cmd *cobra.Command, args []string) error { return runChatWakeupWrite(cmd, "", args) }}
	addCallbackFlags(create)
	addReportFlags(create)
	update := &cobra.Command{Use: "update <wakeup-id>", Args: cobra.ExactArgs(1), Short: "Replace a wakeup's configuration (deadlines restart from now)",
		RunE: func(cmd *cobra.Command, args []string) error { return runChatWakeupWrite(cmd, args[0], nil) }}
	for _, c := range []*cobra.Command{create, update} {
		f := c.Flags()
		f.String("title", "", "What you are waiting for, in the user's words; shown to them (required)")
		f.String("instruction", "", "What to do when you wake up (required)")
		f.String("instruction-file", "", "Read the instruction from a UTF-8 file")
		f.String("until-issue", "", "Condition: issue ISSUE reaches --state (or --status)")
		f.String("until-issues", "", "Condition: comma-separated issues (IDs or identifiers, up to 50) all reach --state (or --status)")
		f.Bool("wake-on-blocked", true, "With --until-issues: wake early if any watched issue enters blocked or awaiting_decision")
		f.String("state", "", "With --until-issue / --until-issues: ready (in_review or a done/closed category), done, ended (done or cancelled), in_review or blocked. Default: done with --until-issue, ready with --until-issues")
		f.String("status", "", "With --until-issue / --until-issues: one exact status key instead of --state")
		f.String("until-children-done", "", "Condition: every sub-issue of ISSUE is closed (or those up to --stage)")
		f.Int32("stage", 0, "With --until-children-done: this stage and earlier ones")
		f.String("until-pr", "", "Condition: owner/repo#N[:merged|closed|checks] (GitHub; default merged)")
		f.String("until-run", "", "Condition: run TASK_ID completes, fails or is cancelled")
		f.String("until-reply", "", "Condition: a member comments on issue ISSUE")
		f.String("from", "", "With --until-reply: only this member (user id)")
		f.String("at", "", "Reminder at this RFC3339 time")
		f.String("after", "", "Reminder after this delay, e.g. 2h")
		f.String("every", "", "Check at this interval, e.g. 30m (at least 10m)")
		f.String("expires-in", "", "Stop waiting after, e.g. 48h (default 24h, at most 168h)")
		f.String("expires-at", "", "Stop waiting at this RFC3339 time")
		f.String("output", "json", "Output format (json or table)")
	}

	list := &cobra.Command{Use: "list", Args: cobra.NoArgs, Short: "List this conversation's wakeups",
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, ctx, cancel, err := chatWakeupClient(cmd)
			if err != nil {
				return err
			}
			defer cancel()
			var rows []map[string]any
			if err := client.GetJSON(ctx, "/api/chat/wakeups", &rows); err != nil {
				return err
			}
			return printChatWakeups(cmd, rows)
		}}
	get := &cobra.Command{Use: "get <wakeup-id>", Args: cobra.ExactArgs(1), Short: "Show one wakeup",
		RunE: func(cmd *cobra.Command, args []string) error {
			client, ctx, cancel, err := chatWakeupClient(cmd)
			if err != nil {
				return err
			}
			defer cancel()
			var rows []map[string]any
			if err := client.GetJSON(ctx, "/api/chat/wakeups", &rows); err != nil {
				return err
			}
			for _, row := range rows {
				if strVal(row, "id") == args[0] {
					return printChatWakeups(cmd, row)
				}
			}
			return fmt.Errorf("wakeup not found in this conversation")
		}}
	cancelCmd := &cobra.Command{Use: "cancel <wakeup-id>", Args: cobra.ExactArgs(1), Short: "Stop a wakeup (when the user no longer needs it)",
		RunE: func(cmd *cobra.Command, args []string) error { return runChatWakeupAction(cmd, args[0], "cancel", nil) }}
	finish := &cobra.Command{Use: "finish <wakeup-id>", Args: cobra.ExactArgs(1), Short: "End a wakeup (use --silent --note to close quietly without replying)",
		RunE: func(cmd *cobra.Command, args []string) error {
			silent, _ := cmd.Flags().GetBool("silent")
			note, _ := cmd.Flags().GetString("note")
			if silent {
				if strings.TrimSpace(note) == "" {
					return fmt.Errorf("--note is required when using --silent")
				}
				if err := runChatWakeupAction(cmd, args[0], "finish", map[string]any{"silent": true, "note": note}); err != nil {
					return err
				}
				fmt.Fprintln(os.Stderr, "Finished silently; this turn's reply will not be sent.")
				return nil
			}
			return runChatWakeupAction(cmd, args[0], "finish", nil)
		}}
	finish.Flags().Bool("silent", false, "End this wakeup quietly without posting a reply (requires --note)")
	finish.Flags().String("note", "", "Brief reason for silent dismissal (required with --silent, up to 500 characters)")
	checkin := &cobra.Command{Use: "checkin <wakeup-id>", Args: cobra.ExactArgs(1), Short: "End a check turn quietly: nothing is sent to the user",
		Long: "Run this from a turn a check (--every) started, when nothing needs the user's attention yet. The note is shown on the wakeup, this turn's reply is not delivered, and the next check runs on schedule.",
		RunE: func(cmd *cobra.Command, args []string) error {
			note, _ := cmd.Flags().GetString("note")
			if strings.TrimSpace(note) == "" {
				return fmt.Errorf("--note is required")
			}
			if err := runChatWakeupAction(cmd, args[0], "checkin", map[string]any{"note": note}); err != nil {
				return err
			}
			fmt.Fprintln(os.Stderr, "Checked in; this turn's reply will not be sent.")
			return nil
		}}
	checkin.Flags().String("note", "", "What the check saw, e.g. \"CI still running\" (up to 500 characters)")
	for _, c := range []*cobra.Command{list, get, cancelCmd, finish, checkin} {
		c.Flags().String("output", "json", "Output format (json or table)")
	}
	wake.AddCommand(create, list, get, update, cancelCmd, finish, checkin)
	return wake
}

func chatWakeupClient(cmd *cobra.Command) (*cli.APIClient, context.Context, context.CancelFunc, error) {
	client, err := newAPIClient(cmd)
	if err != nil {
		return nil, nil, nil, err
	}
	ctx, cancel := cli.APIContext(context.Background())
	return client, ctx, cancel, nil
}

func runChatWakeupAction(cmd *cobra.Command, id, action string, body map[string]any) error {
	client, ctx, cancel, err := chatWakeupClient(cmd)
	if err != nil {
		return err
	}
	defer cancel()
	if body == nil {
		body = map[string]any{}
	}
	var row map[string]any
	if err := client.PostJSON(ctx, "/api/chat/wakeups/"+url.PathEscape(id)+"/"+action, body, &row); err != nil {
		return err
	}
	if action == "checkin" {
		return nil
	}
	return printChatWakeups(cmd, row)
}

func runChatWakeupWrite(cmd *cobra.Command, id string, args []string) error {
	client, ctx, cancel, err := chatWakeupClient(cmd)
	if err != nil {
		return err
	}
	defer cancel()
	title, _ := cmd.Flags().GetString("title")
	instruction, _, err := resolveTextFlag(cmd, "instruction")
	if err != nil {
		return err
	}
	body := map[string]any{"title": title, "instruction": instruction}
	condition, err := chatWakeupConditionFromFlags(ctx, cmd, client)
	if err != nil {
		return err
	}
	if condition != nil {
		body["condition"] = condition
	}
	var callback *callbackPlan
	if id == "" {
		if callback, err = callbackPlanFromFlags(cmd, args, 0); err != nil {
			return err
		}
	}
	if callback != nil {
		if condition != nil {
			return fmt.Errorf("use one --until-* condition per wakeup")
		}
		body["condition"] = callback.condition()
		if !cmd.Flags().Changed("expires-in") && !cmd.Flags().Changed("expires-at") {
			body["expires_in_seconds"] = int64(callback.deadline() / time.Second)
		}
	}
	for flag, key := range map[string]string{"at": "at", "expires-at": "expires_at"} {
		if v, _ := cmd.Flags().GetString(flag); v != "" {
			if _, err := time.Parse(time.RFC3339, v); err != nil {
				return fmt.Errorf("--%s takes an RFC3339 time, e.g. 2026-05-01T09:00:00+08:00", flag)
			}
			body[key] = v
		}
	}
	for flag, key := range map[string]string{"after": "after_seconds", "every": "interval_seconds", "expires-in": "expires_in_seconds"} {
		if v, _ := cmd.Flags().GetString(flag); v != "" {
			d, err := time.ParseDuration(v)
			if err != nil || d <= 0 || d%time.Second != 0 {
				return fmt.Errorf("--%s requires a positive whole-second duration, e.g. 30m", flag)
			}
			body[key] = int64(d / time.Second)
		}
	}
	var row map[string]any
	if id == "" {
		err = client.PostJSON(ctx, "/api/chat/wakeups", body, &row)
	} else {
		err = client.PutJSON(ctx, "/api/chat/wakeups/"+url.PathEscape(id), body, &row)
	}
	if err != nil {
		return err
	}
	if callback != nil {
		if err := callback.complete(ctx, "chat", row, func() error {
			return client.PostJSON(ctx, "/api/chat/wakeups/"+url.PathEscape(strVal(row, "id"))+"/cancel", map[string]any{}, nil)
		}); err != nil {
			return err
		}
	}
	noteReportID(row)
	return printChatWakeups(cmd, row)
}

// chatWakeupConditionFromFlags builds the one condition the --until-* flags
// describe, or nil when none is set.
func chatWakeupConditionFromFlags(ctx context.Context, cmd *cobra.Command, client *cli.APIClient) (map[string]any, error) {
	var conditions []map[string]any
	issueID := func(ref string) (string, error) {
		r, err := resolveIssueRef(ctx, client, ref)
		if err != nil {
			return "", err
		}
		return r.ID, nil
	}
	state, _ := cmd.Flags().GetString("state")
	status, _ := cmd.Flags().GetString("status")
	untilIssue, _ := cmd.Flags().GetString("until-issue")
	untilIssues, _ := cmd.Flags().GetString("until-issues")
	if untilIssue != "" {
		id, err := issueID(untilIssue)
		if err != nil {
			return nil, err
		}
		c := map[string]any{"type": "issue", "issue_id": id}
		switch {
		case state != "" && status != "":
			return nil, fmt.Errorf("use --state or --status, not both")
		case status != "":
			c["status"] = status
		case state != "":
			c["state"] = state
		default:
			c["state"] = "done"
		}
		conditions = append(conditions, c)
	}
	if untilIssues != "" {
		rawRefs := strings.Split(untilIssues, ",")
		ids := make([]string, 0, len(rawRefs))
		for _, raw := range rawRefs {
			ref := strings.TrimSpace(raw)
			if ref == "" {
				continue
			}
			id, err := issueID(ref)
			if err != nil {
				return nil, err
			}
			ids = append(ids, id)
		}
		if len(ids) == 0 {
			return nil, fmt.Errorf("--until-issues requires at least one issue identifier or UUID")
		}
		wakeOnBlocked, _ := cmd.Flags().GetBool("wake-on-blocked")
		c := map[string]any{
			"type":            "issues",
			"issue_ids":       ids,
			"wake_on_blocked": wakeOnBlocked,
		}
		switch {
		case state != "" && status != "":
			return nil, fmt.Errorf("use --state or --status, not both")
		case status != "":
			c["status"] = status
		case state != "":
			c["state"] = state
		default:
			c["state"] = "ready"
		}
		conditions = append(conditions, c)
	}
	if untilIssue == "" && untilIssues == "" && (state != "" || status != "") {
		return nil, fmt.Errorf("--state and --status require --until-issue or --until-issues")
	}
	stage, _ := cmd.Flags().GetInt32("stage")
	if v, _ := cmd.Flags().GetString("until-children-done"); v != "" {
		id, err := issueID(v)
		if err != nil {
			return nil, err
		}
		c := map[string]any{"type": "children_done", "issue_id": id}
		if stage != 0 {
			c["stage"] = stage
		}
		conditions = append(conditions, c)
	} else if stage != 0 {
		return nil, fmt.Errorf("--stage requires --until-children-done")
	}
	if v, _ := cmd.Flags().GetString("until-pr"); v != "" {
		c, err := parseChatWakeupPR(v)
		if err != nil {
			return nil, err
		}
		conditions = append(conditions, c)
	}
	if v, _ := cmd.Flags().GetString("until-run"); v != "" {
		conditions = append(conditions, map[string]any{"type": "run", "task_id": v})
	}
	from, _ := cmd.Flags().GetString("from")
	if v, _ := cmd.Flags().GetString("until-reply"); v != "" {
		id, err := issueID(v)
		if err != nil {
			return nil, err
		}
		c := map[string]any{"type": "issue_reply", "issue_id": id}
		if from != "" {
			c["author_id"] = from
		}
		conditions = append(conditions, c)
	} else if from != "" {
		return nil, fmt.Errorf("--from requires --until-reply")
	}
	if cmd.Flags().Lookup("until-report") != nil {
		report, err := reportConditionFromFlags(ctx, cmd, client)
		if err != nil {
			return nil, err
		}
		if report != nil {
			conditions = append(conditions, report)
		}
	}
	switch len(conditions) {
	case 0:
		return nil, nil
	case 1:
		return conditions[0], nil
	default:
		return nil, fmt.Errorf("use one --until-* condition per wakeup")
	}
}

// parseChatWakeupPR reads owner/repo#N[:merged|closed|checks].
func parseChatWakeupPR(v string) (map[string]any, error) {
	ref, event, _ := strings.Cut(v, ":")
	repo, num, ok := strings.Cut(ref, "#")
	n, err := strconv.Atoi(num)
	if !ok || err != nil || n <= 0 || strings.Count(repo, "/") != 1 {
		return nil, fmt.Errorf("--until-pr takes owner/repo#N[:merged|closed|checks]")
	}
	events := map[string]string{"": "merged", "merged": "merged", "closed": "closed", "checks": "checks_finished"}
	e, ok := events[event]
	if !ok {
		return nil, fmt.Errorf("--until-pr event must be merged, closed or checks")
	}
	return map[string]any{"type": "pull_request", "repo": repo, "number": n, "event": e}, nil
}

func printChatWakeups(cmd *cobra.Command, result any) error {
	output, _ := cmd.Flags().GetString("output")
	if output != "table" {
		return cli.PrintJSON(os.Stdout, result)
	}
	var rows []map[string]any
	switch r := result.(type) {
	case []map[string]any:
		rows = r
	case map[string]any:
		rows = []map[string]any{r}
	}
	cells := [][]string{}
	for _, r := range rows {
		next := strVal(r, "next_eval_at")
		if strVal(r, "status") != "active" {
			next = ""
		}
		cells = append(cells, []string{strVal(r, "id"), strVal(r, "kind"), strVal(r, "status"), strVal(r, "title"), next, strVal(r, "expires_at")})
	}
	cli.PrintTable(os.Stdout, []string{"ID", "KIND", "STATUS", "TITLE", "NEXT", "EXPIRES"}, cells)
	return nil
}
