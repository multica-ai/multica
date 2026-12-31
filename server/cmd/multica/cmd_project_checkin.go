package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

var projectCheckinCmd = &cobra.Command{
	Use:   "checkin",
	Short: "Manage a project's proactive Lead Agent check-in",
	Long: `View, run, configure, or silently conclude a project's proactive Lead Agent check-in.

get and run require a human credential (agents cannot inspect or trigger check-ins).
set updates enabled state, cadence preset (30m, 1h, 4h, 1d), and quiet hours.
silent ends an active [PROJECT CHECK-IN] turn without sending a chat message.`,
}

var projectCheckinGetCmd = &cobra.Command{
	Use:   "get <id>",
	Short: "Show a project's proactive check-in status (human-only)",
	Args:  exactArgs(1),
	RunE:  runProjectCheckinGet,
}

var projectCheckinRunCmd = &cobra.Command{
	Use:   "run <id>",
	Short: "Run a manual proactive check-in now (human-only)",
	Args:  exactArgs(1),
	RunE:  runProjectCheckinRun,
}

var projectCheckinSetCmd = &cobra.Command{
	Use:   "set <id>",
	Short: "Configure a project's proactive check-in settings",
	Long: `Configure a project's proactive Lead Agent check-in: enable/disable it,
set its cadence preset (30m, 1h, 4h, 1d), or set/disable local quiet hours.

Examples:
  multica project checkin set <id> --enabled --every 1h
  multica project checkin set <id> --quiet-hours 23:00-08:00 --timezone Asia/Shanghai
  multica project checkin set <id> --no-quiet-hours
  multica project checkin set <id> --disabled`,
	Args: exactArgs(1),
	RunE: runProjectCheckinSet,
}

var projectCheckinSubSilentCmd = &cobra.Command{
	Use:   "silent <id>",
	Short: "End a Project proactive check-in turn quietly with no chat message",
	Long: `Run this from a [PROJECT CHECK-IN] turn when nothing warrants interrupting the user.
Records the brief note on the Project's check-in history and suppresses this turn's reply.`,
	Args: exactArgs(1),
	RunE: runProjectCheckinSilent,
}

func init() {
	projectCmd.AddCommand(projectCheckinCmd)
	projectCheckinCmd.AddCommand(projectCheckinGetCmd)
	projectCheckinCmd.AddCommand(projectCheckinRunCmd)
	projectCheckinCmd.AddCommand(projectCheckinSetCmd)
	projectCheckinCmd.AddCommand(projectCheckinSubSilentCmd)

	registerProjectCheckinGetFlags(projectCheckinGetCmd)
	registerProjectCheckinRunFlags(projectCheckinRunCmd)
	registerProjectCheckinSetFlags(projectCheckinSetCmd)
	registerProjectCheckinSilentFlags(projectCheckinSubSilentCmd)
}

func registerProjectCheckinGetFlags(cmd *cobra.Command) {
	cmd.Flags().String("output", "table", "Output format: table or json")
}

func registerProjectCheckinRunFlags(cmd *cobra.Command) {
	cmd.Flags().String("output", "table", "Output format: table or json")
}

func registerProjectCheckinSetFlags(cmd *cobra.Command) {
	cmd.Flags().Bool("enabled", false, "Enable proactive check-in")
	cmd.Flags().Bool("disabled", false, "Disable proactive check-in")
	cmd.Flags().String("every", "", "Check-in interval preset: 30m, 1h, 4h, or 1d")
	cmd.Flags().String("quiet-hours", "", "Quiet hours window in 24-hour HH:MM-HH:MM local wall-clock (e.g. 23:00-08:00)")
	cmd.Flags().String("timezone", "", "IANA timezone for quiet hours (e.g. Asia/Shanghai; defaults to this machine's IANA timezone)")
	cmd.Flags().Bool("no-quiet-hours", false, "Disable quiet hours")
	cmd.Flags().String("output", "table", "Output format: table or json")
}

func registerProjectCheckinSilentFlags(cmd *cobra.Command) {
	cmd.Flags().String("note", "", "Brief note on what the check-in saw (required, up to 500 chars)")
	cmd.Flags().String("output", "table", "Output format: table or json")
}

func parseProjectCheckinInterval(raw string) (int32, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "30m":
		return 1800, nil
	case "1h":
		return 3600, nil
	case "4h":
		return 14400, nil
	case "1d", "24h":
		return 86400, nil
	default:
		return 0, fmt.Errorf("invalid check-in interval %q; valid presets: 30m, 1h, 4h, 1d", raw)
	}
}

func formatCheckinInterval(seconds int32) string {
	switch seconds {
	case 1800:
		return "30m"
	case 3600:
		return "1h"
	case 0, 14400:
		return "4h"
	case 86400:
		return "1d"
	default:
		return fmt.Sprintf("%ds", seconds)
	}
}

func parseQuietHoursWindow(raw string) (string, string, error) {
	start, end, ok := strings.Cut(strings.TrimSpace(raw), "-")
	if !ok {
		return "", "", fmt.Errorf("invalid --quiet-hours %q; expected HH:MM-HH:MM (e.g. 23:00-08:00)", raw)
	}
	start, end = strings.TrimSpace(start), strings.TrimSpace(end)
	for _, v := range []string{start, end} {
		if len(v) != 5 {
			return "", "", fmt.Errorf("invalid --quiet-hours %q; expected 24-hour HH:MM-HH:MM (e.g. 23:00-08:00)", raw)
		}
		if _, err := time.Parse("15:04", v); err != nil {
			return "", "", fmt.Errorf("invalid --quiet-hours %q; expected 24-hour HH:MM-HH:MM (e.g. 23:00-08:00)", raw)
		}
	}
	if start == end {
		return "", "", fmt.Errorf("invalid --quiet-hours %q; start and end times must differ", raw)
	}
	return start, end, nil
}

func validateIANATimezone(tz string) error {
	tz = strings.TrimSpace(tz)
	if tz == "" || tz == "Local" {
		return fmt.Errorf("invalid --timezone %q; use an IANA name such as Asia/Shanghai or UTC", tz)
	}
	if _, err := time.LoadLocation(tz); err != nil {
		return fmt.Errorf("invalid --timezone %q; use an IANA name such as Asia/Shanghai or UTC", tz)
	}
	return nil
}

func resolveDefaultIANATimezone() (string, error) {
	tz := localTimeZone()
	if tz != "" && tz != "Local" {
		if _, err := time.LoadLocation(tz); err == nil {
			return tz, nil
		}
	}
	return "", fmt.Errorf("could not detect an IANA timezone from this machine; pass --timezone (e.g. Asia/Shanghai or UTC)")
}

func formatQuietHours(raw any) string {
	m, ok := raw.(map[string]any)
	if !ok {
		return "off"
	}
	enabled, _ := m["enabled"].(bool)
	if !enabled {
		return "off"
	}
	start, end := strVal(m, "start"), strVal(m, "end")
	if start == "" || end == "" {
		return "off"
	}
	if tz := strVal(m, "timezone"); tz != "" {
		return fmt.Sprintf("%s-%s (%s)", start, end, tz)
	}
	return fmt.Sprintf("%s-%s", start, end)
}

func formatProjectCheckin(project map[string]any) string {
	if strVal(project, "lead_agent_id") == "" {
		return "-"
	}
	if enabled, _ := project["checkin_enabled"].(bool); enabled {
		interval := formatCheckinInterval(int32(progressInt(project, "checkin_interval_seconds")))
		if m, ok := project["checkin_quiet_hours"].(map[string]any); ok {
			if qEnabled, _ := m["enabled"].(bool); qEnabled {
				if start, end := strVal(m, "start"), strVal(m, "end"); start != "" && end != "" {
					return fmt.Sprintf("every %s (quiet %s-%s)", interval, start, end)
				}
			}
		}
		return "every " + interval
	}
	if reason := strVal(project, "checkin_paused_reason"); reason != "" {
		return fmt.Sprintf("paused (%s)", reason)
	}
	return "off"
}

func printProjectCheckinStatusTable(status map[string]any) {
	rows := [][]string{
		{"STATUS", strVal(status, "status")},
	}
	if at := strVal(status, "at"); at != "" {
		kind := "scheduled"
		if manual, _ := status["manual"].(bool); manual {
			kind = "manual"
		}
		rows = append(rows, []string{"LAST RUN", fmt.Sprintf("%s (%s)", at, kind)})
	}
	next := strVal(status, "next_at")
	if next == "" {
		next = "-"
	}
	rows = append(rows, []string{"NEXT CHECK-IN", next})
	if overdue, _ := status["overdue"].(bool); overdue {
		rows = append(rows, []string{"OVERDUE", "true"})
	}
	quiet, _ := status["quiet"].(bool)
	quietBoundary := strVal(status, "quiet_boundary")
	if quiet {
		if quietBoundary != "" {
			rows = append(rows, []string{"QUIET", "active (until " + quietBoundary + ")"})
		} else {
			rows = append(rows, []string{"QUIET", "active"})
		}
	} else if quietBoundary != "" {
		rows = append(rows, []string{"QUIET", "next at " + quietBoundary})
	}
	if failure := strVal(status, "failure_reason"); failure != "" {
		rows = append(rows, []string{"FAILURE", failure})
	}
	if msgID := strVal(status, "message_id"); msgID != "" {
		rows = append(rows, []string{"MESSAGE ID", msgID})
	}
	if brief := strVal(status, "brief"); brief != "" {
		rows = append(rows, []string{"BRIEF", brief})
	}
	cli.PrintTable(os.Stdout, []string{"FIELD", "VALUE"}, rows)
}

func runProjectCheckinGet(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	projectRef, err := resolveProjectID(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve project: %w", err)
	}

	var result map[string]any
	if err := client.GetJSON(ctx, "/api/projects/"+projectRef.ID+"/checkin", &result); err != nil {
		return fmt.Errorf("get project check-in status: %w", err)
	}
	if output, _ := cmd.Flags().GetString("output"); output == "json" {
		return cli.PrintJSON(os.Stdout, result)
	}
	printProjectCheckinStatusTable(result)
	return nil
}

func runProjectCheckinRun(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	projectRef, err := resolveProjectID(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve project: %w", err)
	}

	var result map[string]any
	if err := client.PostJSON(ctx, "/api/projects/"+projectRef.ID+"/checkin/run", map[string]any{}, &result); err != nil {
		return fmt.Errorf("run project check-in: %w", err)
	}
	if output, _ := cmd.Flags().GetString("output"); output == "json" {
		return cli.PrintJSON(os.Stdout, result)
	}
	printProjectCheckinStatusTable(result)
	return nil
}

func runProjectCheckinSet(cmd *cobra.Command, args []string) error {
	enabledChanged := cmd.Flags().Changed("enabled")
	disabledChanged := cmd.Flags().Changed("disabled")
	everyChanged := cmd.Flags().Changed("every")
	quietHoursChanged := cmd.Flags().Changed("quiet-hours")
	tzChanged := cmd.Flags().Changed("timezone")
	noQuietHours, _ := cmd.Flags().GetBool("no-quiet-hours")

	if enabledChanged && disabledChanged {
		return fmt.Errorf("--enabled and --disabled cannot be combined")
	}
	if quietHoursChanged && noQuietHours {
		return fmt.Errorf("--quiet-hours and --no-quiet-hours cannot be combined")
	}
	if noQuietHours && tzChanged {
		return fmt.Errorf("--timezone cannot be combined with --no-quiet-hours")
	}

	body := map[string]any{}
	if enabledChanged {
		enabled, _ := cmd.Flags().GetBool("enabled")
		body["checkin_enabled"] = enabled
	} else if disabledChanged {
		disabled, _ := cmd.Flags().GetBool("disabled")
		body["checkin_enabled"] = !disabled
	}
	if everyChanged {
		raw, _ := cmd.Flags().GetString("every")
		seconds, err := parseProjectCheckinInterval(raw)
		if err != nil {
			return err
		}
		body["checkin_interval_seconds"] = seconds
	}

	var tzRaw string
	if tzChanged {
		tzRaw, _ = cmd.Flags().GetString("timezone")
		tzRaw = strings.TrimSpace(tzRaw)
		if err := validateIANATimezone(tzRaw); err != nil {
			return err
		}
	}

	if quietHoursChanged {
		raw, _ := cmd.Flags().GetString("quiet-hours")
		start, end, err := parseQuietHoursWindow(raw)
		if err != nil {
			return err
		}
		tz := tzRaw
		if !tzChanged {
			tz, err = resolveDefaultIANATimezone()
			if err != nil {
				return err
			}
		}
		body["checkin_quiet_hours"] = map[string]any{
			"enabled":  true,
			"start":    start,
			"end":      end,
			"timezone": tz,
		}
	}

	needsProjectFetch := noQuietHours || (tzChanged && !quietHoursChanged)
	if len(body) == 0 && !needsProjectFetch {
		return fmt.Errorf("no check-in settings to update; use --enabled, --disabled, --every, --quiet-hours, --timezone, or --no-quiet-hours")
	}

	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	projectRef, err := resolveProjectID(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve project: %w", err)
	}

	if needsProjectFetch {
		var existing map[string]any
		if err := client.GetJSON(ctx, "/api/projects/"+projectRef.ID, &existing); err != nil {
			return fmt.Errorf("get project: %w", err)
		}
		existingQH, _ := existing["checkin_quiet_hours"].(map[string]any)
		start := strVal(existingQH, "start")
		end := strVal(existingQH, "end")
		tz := strVal(existingQH, "timezone")

		if noQuietHours {
			if start == "" || end == "" || start == end {
				start, end = "23:00", "08:00"
			}
			if validateIANATimezone(tz) != nil {
				if detected, detErr := resolveDefaultIANATimezone(); detErr == nil {
					tz = detected
				} else {
					tz = "UTC"
				}
			}
			body["checkin_quiet_hours"] = map[string]any{
				"enabled":  false,
				"start":    start,
				"end":      end,
				"timezone": tz,
			}
		} else if tzChanged && !quietHoursChanged {
			if start == "" || end == "" {
				return fmt.Errorf("--timezone requires --quiet-hours when no quiet hours are configured yet")
			}
			qhEnabled, _ := existingQH["enabled"].(bool)
			body["checkin_quiet_hours"] = map[string]any{
				"enabled":  qhEnabled,
				"start":    start,
				"end":      end,
				"timezone": tzRaw,
			}
		}
	}

	var result map[string]any
	if err := client.PutJSON(ctx, "/api/projects/"+projectRef.ID, body, &result); err != nil {
		return fmt.Errorf("update project check-in: %w", err)
	}

	if output, _ := cmd.Flags().GetString("output"); output == "json" {
		return cli.PrintJSON(os.Stdout, result)
	}
	enabledStr := "off"
	if enabled, _ := result["checkin_enabled"].(bool); enabled {
		enabledStr = "on"
	} else if paused := strVal(result, "checkin_paused_reason"); paused != "" {
		enabledStr = "paused (" + paused + ")"
	}
	next := strVal(result, "checkin_next_at")
	if next == "" {
		next = "-"
	}
	rows := [][]string{
		{"PROJECT", strVal(result, "title")},
		{"CHECK-IN", enabledStr},
		{"INTERVAL", formatCheckinInterval(int32(progressInt(result, "checkin_interval_seconds")))},
		{"QUIET HOURS", formatQuietHours(result["checkin_quiet_hours"])},
		{"NEXT CHECK-IN", next},
	}
	cli.PrintTable(os.Stdout, []string{"FIELD", "VALUE"}, rows)
	return nil
}
