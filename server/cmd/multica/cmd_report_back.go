package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

// Report-back by ID. The delegating side waits with
//
//	multica issue wakeup create <my-issue> --until-report <delegated-issue> --instruction ...
//	multica chat wakeup create --until-report <delegated-issue> --title ... --instruction ...
//
// which prints a report ID. The delegate's runs on the delegated issue are told
// a report is pending, and the delegate hands back with
//
//	multica report-back <report-id> --status done|blocked|needs-decision --summary-file F
//
// which wakes the waiting chat or issue at once. Nothing is inferred from a run
// ending or a status change, and a stall watchdog checked by the platform (not
// by waking anyone) covers a delegate that stops without reporting.

const reportBackLong = `Hand the result of delegated work back to whoever is waiting for it.

When a chat or another issue delegates an issue to you and waits with
--until-report, your runs on that issue are told the report ID in a
[Report-back pending] block. Ending a run, changing the status or commenting
does not report back; only this call does. When the work is finished, blocked,
or needs a decision from them, write a short summary to a file and run:

  multica report-back <report-id> --status done|blocked|needs-decision --summary-file <file>

That wakes the waiting chat or issue at once with your status and summary, and
ends the report. --status progress stores a note and wakes nobody; the waiter
reads it with the final report. Only a run of the delegated agent on the
delegated issue may report (403 otherwise); a second final report is refused
(409), as is a report nobody waits for any more (410).

The waiting side reads a report with ` + "`multica report-back get <id>`" + ` and, after a
stall wake, re-arms the watchdog with ` + "`multica report-back watchdog <id>`" + `.`

const reportFlagsLong = "\n\nTo wait for an agent you delegated an issue to, use --until-report ISSUE. It prints a report ID; that agent's runs on ISSUE are told it is pending, and its `multica report-back` call wakes you at once with its status and summary. You also wake if ISSUE closes without a report, or if its stall watchdog finds the delegate idle: by default every hour the platform checks for a run queued or active on ISSUE or its sub-issues, the delegate's own wakeup there, or a run or comment in the last two hours, and only wakes you when it finds none (tune with --watchdog and --activity-window, or --watchdog off). Nothing else wakes you, and waiting costs no agent turns."

func addReportFlags(c *cobra.Command) {
	f := c.Flags()
	f.String("until-report", "", "Condition: the agent working on issue ISSUE reports back by report ID (printed on create)")
	f.String("watchdog", "", "With --until-report: how often the platform checks the delegate is still active (e.g. 30m, 4h, 1d; default 1h; off for none). Short for quick asks, long for builds")
	f.String("activity-window", "", "With --until-report: how recent a run or comment must be to count as activity (default twice the watchdog interval)")
}

// parseReportDuration reads Go durations plus whole days (1d, 3d).
func parseReportDuration(flag, v string) (int64, error) {
	v = strings.TrimSpace(v)
	if days, ok := strings.CutSuffix(v, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil || n <= 0 {
			return 0, fmt.Errorf("--%s takes a duration such as 30m, 4h or 2d", flag)
		}
		return int64(n) * 86400, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("--%s takes a duration such as 30m, 4h or 2d", flag)
	}
	return int64(d / time.Second), nil
}

// reportConditionFromFlags builds a report condition from --until-report and
// its watchdog flags, or nil when --until-report is not set.
func reportConditionFromFlags(ctx context.Context, cmd *cobra.Command, client *cli.APIClient) (map[string]any, error) {
	v, _ := cmd.Flags().GetString("until-report")
	watchdog, _ := cmd.Flags().GetString("watchdog")
	activity, _ := cmd.Flags().GetString("activity-window")
	if v == "" {
		if watchdog != "" || activity != "" {
			return nil, fmt.Errorf("--watchdog and --activity-window require --until-report")
		}
		return nil, nil
	}
	ref, err := resolveIssueRef(ctx, client, v)
	if err != nil {
		return nil, err
	}
	c := map[string]any{"type": "report", "issue_id": ref.ID}
	switch watchdog {
	case "":
	case "off", "none":
		if activity != "" {
			return nil, fmt.Errorf("--activity-window needs the watchdog")
		}
		c["watchdog_seconds"] = -1
	default:
		n, err := parseReportDuration("watchdog", watchdog)
		if err != nil {
			return nil, err
		}
		c["watchdog_seconds"] = n
	}
	if activity != "" {
		n, err := parseReportDuration("activity-window", activity)
		if err != nil {
			return nil, err
		}
		c["activity_seconds"] = n
	}
	return c, nil
}

// noteReportID tells the delegating agent the report ID a new wakeup got.
func noteReportID(row map[string]any) {
	condition, _ := row["condition"].(map[string]any)
	if condition == nil || condition["type"] != "report" {
		return
	}
	id, _ := condition["report_id"].(string)
	issue, _ := condition["identifier"].(string)
	if id == "" {
		return
	}
	fmt.Fprintf(os.Stderr, "Report ID %s: runs on %s are told to hand back with `multica report-back %s --status done|blocked|needs-decision --summary-file <file>`, which wakes this wakeup at once.\n", id, issue, id)
}

func newReportBackCommand() *cobra.Command {
	root := &cobra.Command{
		Use:   "report-back <report-id>",
		Short: "Hand delegated work back to whoever is waiting for it",
		Long:  reportBackLong,
		Args:  cobra.ExactArgs(1),
		RunE:  runReportBack,
	}
	f := root.Flags()
	f.String("status", "", "done, blocked, needs-decision, or progress (a note that wakes nobody)")
	f.String("summary-file", "", "File holding the summary: what was done, what blocks it, or the decision needed")
	f.String("summary", "", "The summary inline (prefer --summary-file)")
	f.String("output", "json", "Output format (json or table)")

	get := &cobra.Command{
		Use:   "get <report-id>",
		Short: "Show a report: its final report, progress notes and watchdog log",
		Args:  cobra.ExactArgs(1),
		RunE:  runReportBackGet,
	}
	get.Flags().String("output", "json", "Output format (json or table)")

	watchdog := &cobra.Command{
		Use:   "watchdog <report-id>",
		Short: "Re-arm a report's stall watchdog (waiting side), e.g. after a stall wake",
		Long:  "Starts the stall watchdog again from now, keeping the report ID and the wait. Only the waiting chat or issue, or the person its wakeup belongs to, may re-arm it. Without flags it keeps the report's interval and activity window.",
		Args:  cobra.ExactArgs(1),
		RunE:  runReportBackWatchdog,
	}
	wf := watchdog.Flags()
	wf.String("every", "", "New watchdog interval (e.g. 30m, 4h, 1d)")
	wf.String("activity-window", "", "New activity window")
	wf.String("output", "json", "Output format (json or table)")

	root.AddCommand(get, watchdog)
	return root
}

var reportBackCmd = newReportBackCommand()

func init() {
	rootCmd.AddCommand(reportBackCmd)
}

func reportBackPath(id string) string {
	return "/api/report-backs/" + url.PathEscape(strings.TrimSpace(id))
}

func runReportBack(cmd *cobra.Command, args []string) error {
	status, _ := cmd.Flags().GetString("status")
	if status == "" {
		return fmt.Errorf("--status is required: done, blocked, needs-decision or progress")
	}
	summary, _ := cmd.Flags().GetString("summary")
	if file, _ := cmd.Flags().GetString("summary-file"); file != "" {
		if summary != "" {
			return fmt.Errorf("use --summary-file or --summary, not both")
		}
		raw, err := os.ReadFile(file)
		if err != nil {
			return fmt.Errorf("read --summary-file: %w", err)
		}
		summary = string(raw)
	}
	if strings.TrimSpace(summary) == "" {
		return fmt.Errorf("a summary is required (--summary-file or --summary)")
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	var out map[string]any
	if err := client.PostJSON(ctx, reportBackPath(args[0]), map[string]any{"status": status, "summary": summary}, &out); err != nil {
		return reportBackError(err)
	}
	return printReportBack(cmd, out)
}

func runReportBackGet(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	var out map[string]any
	if err := client.GetJSON(ctx, reportBackPath(args[0]), &out); err != nil {
		return reportBackError(err)
	}
	return printReportBack(cmd, out)
}

func runReportBackWatchdog(cmd *cobra.Command, args []string) error {
	body := map[string]any{}
	if v, _ := cmd.Flags().GetString("every"); v != "" {
		n, err := parseReportDuration("every", v)
		if err != nil {
			return err
		}
		body["watchdog_seconds"] = n
	}
	if v, _ := cmd.Flags().GetString("activity-window"); v != "" {
		n, err := parseReportDuration("activity-window", v)
		if err != nil {
			return err
		}
		body["activity_seconds"] = n
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	var out map[string]any
	if err := client.PostJSON(ctx, reportBackPath(args[0])+"/watchdog", body, &out); err != nil {
		return reportBackError(err)
	}
	return printReportBack(cmd, out)
}

// reportBackError keeps the server's reason for a refused report. The generic
// 403/409/410 copy says nothing a delegate can act on, and a caller that holds
// the report ID learns nothing new from being told why.
func reportBackError(err error) error {
	var httpErr *cli.HTTPError
	if !errors.As(err, &httpErr) {
		return err
	}
	switch httpErr.StatusCode {
	case http.StatusForbidden, http.StatusConflict, http.StatusGone, http.StatusBadRequest:
		if msg := cli.ServerMessage(err); msg != "" {
			return cli.WithUserMessage(msg, err)
		}
	}
	return err
}

func printReportBack(cmd *cobra.Command, row map[string]any) error {
	output, _ := cmd.Flags().GetString("output")
	if output != "table" {
		return cli.PrintJSON(os.Stdout, row)
	}
	keys := []string{"report_id", "id", "status", "final", "woke", "final_status", "final_at", "watchdog_at", "watchdog_extensions", "watchdog_wakes"}
	cells := [][]string{}
	for _, k := range keys {
		if v, ok := row[k]; ok && v != nil && fmt.Sprint(v) != "" {
			cells = append(cells, []string{k, fmt.Sprint(v)})
		}
	}
	cli.PrintTable(os.Stdout, []string{"FIELD", "VALUE"}, cells)
	return nil
}
