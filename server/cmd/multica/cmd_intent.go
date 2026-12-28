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

// Intent commands: the outcomes a workspace works toward, and the war table
// that shows where each stands. The server answers 404 on every intent route
// while its intents_v1 feature flag is off.

var intentCmd = &cobra.Command{
	Use:   "intent",
	Short: "Work with intents (the outcomes issues work toward)",
	Long: `Intents are the outcomes a workspace works toward. Each has a title (the
outcome), a measure (how you will know it is met), a status (on_track, at_risk,
stuck, met, paused), an owner and an optional target date and parent intent.

An issue belongs to at most one intent; a sub-issue without one of its own
follows its parent. Set an issue's intent with
  multica issue create ... --intent <intent>
  multica issue update <issue> --intent <intent|none>

<intent> is an intent UUID, the start of one, or its exact title.`,
}

var intentListCmd = &cobra.Command{
	Use:   "list",
	Short: "List intents in the workspace",
	RunE:  runIntentList,
}

var intentShowCmd = &cobra.Command{
	Use:     "show <intent>",
	Aliases: []string{"get"},
	Short:   "Show an intent with its issues, timeline and decisions",
	Args:    exactArgs(1),
	RunE:    runIntentShow,
}

var intentCreateCmd = &cobra.Command{
	Use:   "create",
	Short: "Create an intent",
	RunE:  runIntentCreate,
}

var intentUpdateCmd = &cobra.Command{
	Use:   "update <intent>",
	Short: "Update an intent",
	Args:  exactArgs(1),
	RunE:  runIntentUpdate,
}

var intentDeleteCmd = &cobra.Command{
	Use:   "delete <intent>",
	Short: "Delete an intent (its issues fall back to a parent issue's intent or none)",
	Args:  exactArgs(1),
	RunE:  runIntentDelete,
}

var intentWarTableCmd = &cobra.Command{
	Use:   "war-table",
	Short: "Show where every intent stands: moving, stuck, live runs and what waits on people",
	RunE:  runIntentWarTable,
}

var validIntentStatusList = []string{"on_track", "at_risk", "stuck", "met", "paused"}

func validateIntentStatusFlag(v string) error {
	for _, s := range validIntentStatusList {
		if v == s {
			return nil
		}
	}
	return fmt.Errorf("--status must be one of %s", strings.Join(validIntentStatusList, ", "))
}

func init() {
	intentCmd.AddCommand(intentListCmd)
	intentCmd.AddCommand(intentShowCmd)
	intentCmd.AddCommand(intentCreateCmd)
	intentCmd.AddCommand(intentUpdateCmd)
	intentCmd.AddCommand(intentDeleteCmd)
	intentCmd.AddCommand(intentWarTableCmd)

	intentListCmd.Flags().String("output", "table", "Output format: table or json")
	intentListCmd.Flags().Bool("full-id", false, "Show full UUIDs in table output")
	intentShowCmd.Flags().String("output", "table", "Output format: table or json")
	intentWarTableCmd.Flags().String("output", "table", "Output format: table or json")

	for _, c := range []*cobra.Command{intentCreateCmd, intentUpdateCmd} {
		c.Flags().String("title", "", "The outcome, in one line")
		c.Flags().String("measure", "", "How you will know it is met")
		c.Flags().String("status", "", "on_track, at_risk, stuck, met or paused")
		c.Flags().String("owner", "", "Owner: a member's name, email or UUID (update: \"\" clears)")
		c.Flags().String("target-date", "", "Target date, YYYY-MM-DD (update: \"\" clears)")
		c.Flags().String("parent", "", "Parent intent (update: \"\" clears)")
		c.Flags().String("output", "json", "Output format: table or json")
	}
	intentDeleteCmd.Flags().String("output", "table", "Output format: table or json")
}

type intentRef struct {
	ID    string
	Title string
}

// resolveIntentRef accepts a UUID, the start of one (at least 4 characters)
// or an exact title, case-insensitive. Ambiguous input is an error that lists
// the candidates.
func resolveIntentRef(ctx context.Context, client *cli.APIClient, input string) (intentRef, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		return intentRef{}, fmt.Errorf("intent is empty")
	}
	var result struct {
		Intents []map[string]any `json:"intents"`
	}
	if err := client.GetJSON(ctx, "/api/intents", &result); err != nil {
		return intentRef{}, fmt.Errorf("list intents: %w", err)
	}
	var byPrefix, byTitle []intentRef
	lower := strings.ToLower(input)
	for _, it := range result.Intents {
		ref := intentRef{ID: strVal(it, "id"), Title: strVal(it, "title")}
		if ref.ID == lower {
			return ref, nil
		}
		if len(lower) >= 4 && strings.HasPrefix(ref.ID, lower) {
			byPrefix = append(byPrefix, ref)
		}
		if strings.EqualFold(ref.Title, input) {
			byTitle = append(byTitle, ref)
		}
	}
	for _, matches := range [][]intentRef{byPrefix, byTitle} {
		if len(matches) == 1 {
			return matches[0], nil
		}
		if len(matches) > 1 {
			names := make([]string, len(matches))
			for i, m := range matches {
				names[i] = m.ID + " (" + m.Title + ")"
			}
			return intentRef{}, fmt.Errorf("%q matches more than one intent: %s", input, strings.Join(names, "; "))
		}
	}
	return intentRef{}, fmt.Errorf("no intent matches %q", input)
}

// intentBody turns the create/update flags into a request body. On update,
// a flag given as "" clears that field.
func intentBody(ctx context.Context, client *cli.APIClient, cmd *cobra.Command, update bool) (map[string]any, error) {
	body := map[string]any{}
	if cmd.Flags().Changed("title") {
		v, _ := cmd.Flags().GetString("title")
		body["title"] = v
	}
	if cmd.Flags().Changed("measure") {
		v, _ := cmd.Flags().GetString("measure")
		body["measure"] = v
	}
	if cmd.Flags().Changed("status") {
		v, _ := cmd.Flags().GetString("status")
		if err := validateIntentStatusFlag(v); err != nil {
			return nil, err
		}
		body["status"] = v
	}
	if cmd.Flags().Changed("owner") {
		v, _ := cmd.Flags().GetString("owner")
		if strings.TrimSpace(v) == "" {
			if update {
				body["owner_id"] = nil
			}
		} else {
			id, err := resolveMemberUserID(ctx, client, v)
			if err != nil {
				return nil, err
			}
			body["owner_id"] = id
		}
	}
	if cmd.Flags().Changed("target-date") {
		v, _ := cmd.Flags().GetString("target-date")
		if strings.TrimSpace(v) == "" {
			if update {
				body["target_date"] = nil
			}
		} else {
			body["target_date"] = strings.TrimSpace(v)
		}
	}
	if cmd.Flags().Changed("parent") {
		v, _ := cmd.Flags().GetString("parent")
		if strings.TrimSpace(v) == "" {
			if update {
				body["parent_intent_id"] = nil
			}
		} else {
			ref, err := resolveIntentRef(ctx, client, v)
			if err != nil {
				return nil, fmt.Errorf("resolve parent intent: %w", err)
			}
			body["parent_intent_id"] = ref.ID
		}
	}
	return body, nil
}

// resolveMemberUserID finds a workspace member by UUID, email or name and
// returns the user id intents store as owner.
func resolveMemberUserID(ctx context.Context, client *cli.APIClient, input string) (string, error) {
	input = strings.TrimSpace(input)
	var members []map[string]any
	path := "/api/workspaces/" + url.PathEscape(client.WorkspaceID) + "/members"
	if err := client.GetJSON(ctx, path, &members); err != nil {
		return "", fmt.Errorf("list members: %w", err)
	}
	var matches []map[string]any
	for _, m := range members {
		if strVal(m, "user_id") == input || strings.EqualFold(strVal(m, "email"), input) {
			return strVal(m, "user_id"), nil
		}
		if strings.Contains(strings.ToLower(strVal(m, "name")), strings.ToLower(input)) {
			matches = append(matches, m)
		}
	}
	if len(matches) == 1 {
		return strVal(matches[0], "user_id"), nil
	}
	if len(matches) > 1 {
		return "", fmt.Errorf("%q matches more than one member; use their email", input)
	}
	return "", fmt.Errorf("no member matches %q", input)
}

func printIntentTable(intents []map[string]any, fullID bool) {
	headers := []string{"ID", "STATUS", "TITLE", "TARGET", "PARENT"}
	rows := make([][]string, 0, len(intents))
	for _, it := range intents {
		parent := strVal(it, "parent_intent_id")
		if parent != "" {
			parent = displayID(parent, fullID)
		}
		rows = append(rows, []string{
			displayID(strVal(it, "id"), fullID),
			strVal(it, "status"),
			strVal(it, "title"),
			strVal(it, "target_date"),
			parent,
		})
	}
	cli.PrintTable(os.Stdout, headers, rows)
}

func runIntentList(cmd *cobra.Command, _ []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	var result struct {
		Intents []map[string]any `json:"intents"`
	}
	if err := client.GetJSON(ctx, "/api/intents", &result); err != nil {
		return fmt.Errorf("list intents: %w", err)
	}
	if output, _ := cmd.Flags().GetString("output"); output == "json" {
		return cli.PrintJSON(os.Stdout, result.Intents)
	}
	fullID, _ := cmd.Flags().GetBool("full-id")
	printIntentTable(result.Intents, fullID)
	return nil
}

func runIntentShow(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	id := "unassigned"
	if args[0] != "unassigned" {
		ref, err := resolveIntentRef(ctx, client, args[0])
		if err != nil {
			return err
		}
		id = ref.ID
	}
	var detail map[string]any
	if err := client.GetJSON(ctx, "/api/intents/"+url.PathEscape(id)+"/detail", &detail); err != nil {
		return fmt.Errorf("get intent: %w", err)
	}
	if output, _ := cmd.Flags().GetString("output"); output == "json" {
		return cli.PrintJSON(os.Stdout, detail)
	}
	if intent, ok := detail["intent"].(map[string]any); ok {
		fmt.Fprintf(os.Stdout, "%s  [%s]\n", strVal(intent, "title"), strVal(intent, "status"))
		if m := strVal(intent, "measure"); m != "" {
			fmt.Fprintf(os.Stdout, "Measure: %s\n", m)
		}
	} else {
		fmt.Fprintln(os.Stdout, "Issues with no intent")
	}
	if card, ok := detail["card"].(map[string]any); ok {
		fmt.Fprintln(os.Stdout, warTableCardLine(card))
	}
	if issues, ok := detail["issues"].([]any); ok && len(issues) > 0 {
		fmt.Fprintln(os.Stdout)
		headers := []string{"KEY", "LANE", "TITLE"}
		rows := make([][]string, 0, len(issues))
		for _, raw := range issues {
			is, _ := raw.(map[string]any)
			rows = append(rows, []string{strVal(is, "identifier"), strVal(is, "bucket"), strVal(is, "title")})
		}
		cli.PrintTable(os.Stdout, headers, rows)
	}
	return nil
}

func intNum(m map[string]any, key string) int {
	switch v := m[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return 0
}

// warTableCardLine is the one-line summary of a card for terminals.
func warTableCardLine(card map[string]any) string {
	counts, _ := card["counts"].(map[string]any)
	stuck, _ := card["stuck"].(map[string]any)
	runs, _ := card["active_runs"].([]any)
	waiting, _ := card["waiting"].([]any)
	parts := []string{
		fmt.Sprintf("open %d (todo %d, in progress %d, in review %d, blocked %d), done this week %d",
			intNum(counts, "open"), intNum(counts, "todo"), intNum(counts, "in_progress"),
			intNum(counts, "in_review"), intNum(counts, "blocked"), intNum(counts, "done_7d")),
	}
	if len(runs) > 0 {
		parts = append(parts, fmt.Sprintf("%d live run(s)", len(runs)))
	}
	if len(waiting) > 0 {
		mine := 0
		for _, raw := range waiting {
			if w, ok := raw.(map[string]any); ok && w["for_viewer"] == true {
				mine++
			}
		}
		s := fmt.Sprintf("%d waiting on people", len(waiting))
		if mine > 0 {
			s += fmt.Sprintf(" (%d on you)", mine)
		}
		parts = append(parts, s)
	}
	if n := intNum(stuck, "blocked") + intNum(stuck, "stalled_runs") + intNum(stuck, "stale_reviews"); n > 0 {
		parts = append(parts, fmt.Sprintf("stuck signals %d", n))
	}
	if mv, ok := card["last_movement"].(map[string]any); ok {
		parts = append(parts, "last movement "+strVal(mv, "kind")+" "+strVal(mv, "issue_identifier")+" "+strVal(mv, "at"))
	}
	return strings.Join(parts, " · ")
}

func runIntentWarTable(cmd *cobra.Command, _ []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	var table map[string]any
	if err := client.GetJSON(ctx, "/api/intents/war-table", &table); err != nil {
		return fmt.Errorf("get war table: %w", err)
	}
	if output, _ := cmd.Flags().GetString("output"); output == "json" {
		return cli.PrintJSON(os.Stdout, table)
	}
	cards, _ := table["intents"].([]any)
	headers := []string{"STATUS", "INTENT", "OPEN", "REVIEW", "BLOCKED", "RUNS", "WAITING", "LAST MOVEMENT"}
	rows := make([][]string, 0, len(cards)+1)
	row := func(status, title string, card map[string]any) []string {
		counts, _ := card["counts"].(map[string]any)
		runs, _ := card["active_runs"].([]any)
		waiting, _ := card["waiting"].([]any)
		last := ""
		if mv, ok := card["last_movement"].(map[string]any); ok {
			last = strVal(mv, "kind") + " " + strVal(mv, "issue_identifier")
		}
		return []string{status, title,
			strconv.Itoa(intNum(counts, "open")), strconv.Itoa(intNum(counts, "in_review")),
			strconv.Itoa(intNum(counts, "blocked")), strconv.Itoa(len(runs)), strconv.Itoa(len(waiting)), last}
	}
	for _, raw := range cards {
		card, _ := raw.(map[string]any)
		intent, _ := card["intent"].(map[string]any)
		title := strVal(intent, "title")
		if strVal(intent, "parent_intent_id") != "" {
			title = "  " + title
		}
		rows = append(rows, row(strVal(intent, "status"), title, card))
	}
	if un, ok := table["unassigned"].(map[string]any); ok {
		if counts, _ := un["counts"].(map[string]any); intNum(counts, "open") > 0 {
			rows = append(rows, row("", "(no intent)", un))
		}
	}
	cli.PrintTable(os.Stdout, headers, rows)
	return nil
}

func printIntentResult(cmd *cobra.Command, result map[string]any) error {
	if output, _ := cmd.Flags().GetString("output"); output == "table" {
		printIntentTable([]map[string]any{result}, true)
		return nil
	}
	return cli.PrintJSON(os.Stdout, result)
}

func runIntentCreate(cmd *cobra.Command, _ []string) error {
	if v, _ := cmd.Flags().GetString("title"); strings.TrimSpace(v) == "" {
		return fmt.Errorf("--title is required")
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	body, err := intentBody(ctx, client, cmd, false)
	if err != nil {
		return err
	}
	var result map[string]any
	if err := client.PostJSON(ctx, "/api/intents", body, &result); err != nil {
		return fmt.Errorf("create intent: %w", err)
	}
	return printIntentResult(cmd, result)
}

func runIntentUpdate(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	ref, err := resolveIntentRef(ctx, client, args[0])
	if err != nil {
		return err
	}
	body, err := intentBody(ctx, client, cmd, true)
	if err != nil {
		return err
	}
	if len(body) == 0 {
		return fmt.Errorf("nothing to update: pass --title, --measure, --status, --owner, --target-date or --parent")
	}
	var result map[string]any
	if err := client.PatchJSON(ctx, "/api/intents/"+url.PathEscape(ref.ID), body, &result); err != nil {
		return fmt.Errorf("update intent: %w", err)
	}
	return printIntentResult(cmd, result)
}

func runIntentDelete(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	ref, err := resolveIntentRef(ctx, client, args[0])
	if err != nil {
		return err
	}
	if err := client.DeleteJSON(ctx, "/api/intents/"+url.PathEscape(ref.ID)); err != nil {
		return fmt.Errorf("delete intent: %w", err)
	}
	if output, _ := cmd.Flags().GetString("output"); output == "json" {
		return cli.PrintJSON(os.Stdout, map[string]any{"id": ref.ID, "deleted": true})
	}
	fmt.Fprintf(os.Stdout, "Intent %q deleted.\n", ref.Title)
	return nil
}

// issueIntentFlag resolves `--intent` before any write so a typo fails before
// the issue is created or changed. clear is true for "none" or "".
func issueIntentFlag(ctx context.Context, client *cli.APIClient, cmd *cobra.Command) (set bool, clear bool, ref intentRef, err error) {
	if !cmd.Flags().Changed("intent") {
		return false, false, intentRef{}, nil
	}
	v, _ := cmd.Flags().GetString("intent")
	if strings.TrimSpace(v) == "" || strings.EqualFold(strings.TrimSpace(v), "none") {
		return true, true, intentRef{}, nil
	}
	ref, err = resolveIntentRef(ctx, client, v)
	if err != nil {
		return false, false, intentRef{}, fmt.Errorf("resolve --intent: %w", err)
	}
	return true, false, ref, nil
}

// applyIssueIntent writes the resolved intent and records the effective
// intent on the printed issue.
func applyIssueIntent(ctx context.Context, client *cli.APIClient, issueID string, clear bool, ref intentRef, issue map[string]any) error {
	var body map[string]any
	if clear {
		body = map[string]any{"intent_id": nil}
	} else {
		body = map[string]any{"intent_id": ref.ID}
	}
	var resp map[string]any
	if err := client.PutJSON(ctx, "/api/issues/"+url.PathEscape(issueID)+"/intent", body, &resp); err != nil {
		return err
	}
	if issue != nil {
		issue["intent_id"] = resp["intent_id"]
	}
	return nil
}
