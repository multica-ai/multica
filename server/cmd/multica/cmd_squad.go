package main

import (
	"context"
	"fmt"
	"mime"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/internal/squadpack"
)

var squadCmd = &cobra.Command{
	Use:   "squad",
	Short: "Work with squads",
}

// ── List ────────────────────────────────────────────────────────────────────

var squadListCmd = &cobra.Command{
	Use:   "list",
	Short: "List squads in the workspace",
	Args:  cobra.NoArgs,
	RunE:  runSquadList,
}

func runSquadList(cmd *cobra.Command, _ []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	params := url.Values{}
	if err := setMetadataFilterParam(cmd, params); err != nil {
		return err
	}
	path := "/api/squads"
	if len(params) > 0 {
		path += "?" + params.Encode()
	}
	var squads []map[string]any
	if err := client.GetJSON(ctx, path, &squads); err != nil {
		return fmt.Errorf("list squads: %w", err)
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, squads)
	}

	if len(squads) == 0 {
		fmt.Fprintln(os.Stderr, "No squads found.")
		return nil
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tNAME\tLEADER ID\tMEMBERS")
	for _, s := range squads {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n",
			strVal(s, "id"), strVal(s, "name"), strVal(s, "leader_id"),
			memberCountDisplay(s))
	}
	return w.Flush()
}

func memberCountDisplay(m map[string]any) string {
	v, ok := m["member_count"]
	if !ok || v == nil {
		return "-"
	}
	n, ok := v.(float64)
	if !ok || n <= 0 {
		return "-"
	}
	return strconv.Itoa(int(n))
}

// ── Get ─────────────────────────────────────────────────────────────────────

var squadGetCmd = &cobra.Command{
	Use:   "get <squad-id>",
	Short: "Get squad details",
	Args:  exactArgs(1),
	RunE:  runSquadGet,
}

func runSquadGet(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	var squad map[string]any
	if err := client.GetJSON(ctx, "/api/squads/"+args[0], &squad); err != nil {
		return fmt.Errorf("get squad: %w", err)
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, squad)
	}

	fmt.Printf("ID:           %s\n", strVal(squad, "id"))
	fmt.Printf("Name:         %s\n", strVal(squad, "name"))
	fmt.Printf("Description:  %s\n", strVal(squad, "description"))
	fmt.Printf("Leader ID:    %s\n", strVal(squad, "leader_id"))
	fmt.Printf("Handoff mode: %s\n", squadHandoffModeDisplay(squad))
	fmt.Printf("Created:      %s\n", strVal(squad, "created_at"))
	if inst := strVal(squad, "instructions"); inst != "" {
		fmt.Printf("Instructions: %s\n", inst)
	}
	return nil
}

// squadHandoffModeDisplay reads handoff_mode, treating a server that predates
// the field as the original leader mode.
func squadHandoffModeDisplay(squad map[string]any) string {
	if mode := strVal(squad, "handoff_mode"); mode != "" {
		return mode
	}
	return squadHandoffModeLeader
}

const (
	squadHandoffModeLeader = "leader"
	squadHandoffModeDirect = "direct"
)

// ── Create ──────────────────────────────────────────────────────────────────

var squadCreateCmd = &cobra.Command{
	Use:   "create",
	Short: "Create a new squad",
	Args:  cobra.NoArgs,
	RunE:  runSquadCreate,
}

// readInstructionsFlag resolves mutually exclusive --instructions and
// --instructions-file flags, validating UTF-8 file input.
func readInstructionsFlag(cmd *cobra.Command) (string, bool, error) {
	hasInline := cmd.Flags().Changed("instructions")
	hasFile := cmd.Flags().Changed("instructions-file")
	if hasInline && hasFile {
		return "", false, fmt.Errorf("--instructions and --instructions-file are mutually exclusive")
	}
	if hasFile {
		filePath, _ := cmd.Flags().GetString("instructions-file")
		if strings.TrimSpace(filePath) == "" {
			return "", false, fmt.Errorf("--instructions-file path is required")
		}
		data, err := os.ReadFile(filePath)
		if err != nil {
			return "", false, fmt.Errorf("read --instructions-file: %w", err)
		}
		if !utf8.Valid(data) {
			return "", false, fmt.Errorf("--instructions-file must be valid UTF-8")
		}
		return string(data), true, nil
	}
	if hasInline {
		v, _ := cmd.Flags().GetString("instructions")
		return v, true, nil
	}
	return "", false, nil
}

func runSquadCreate(cmd *cobra.Command, _ []string) error {
	name, _ := cmd.Flags().GetString("name")
	if name == "" {
		return fmt.Errorf("--name is required")
	}
	leader, _ := cmd.Flags().GetString("leader")
	if leader == "" {
		return fmt.Errorf("--leader is required (agent name or ID)")
	}
	instructions, hasInstructions, err := readInstructionsFlag(cmd)
	if err != nil {
		return err
	}

	body := map[string]any{
		"name": name,
	}
	if cmd.Flags().Changed("handoff-mode") {
		v, _ := cmd.Flags().GetString("handoff-mode")
		if v != squadHandoffModeLeader && v != squadHandoffModeDirect {
			return fmt.Errorf("--handoff-mode must be 'leader' or 'direct'")
		}
		body["handoff_mode"] = v
	}
	if v, _ := cmd.Flags().GetString("description"); v != "" {
		body["description"] = v
	}
	if v, _ := cmd.Flags().GetString("avatar-url"); v != "" {
		body["avatar_url"] = v
	}
	if hasInstructions {
		body["instructions"] = instructions
	}

	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	leaderID, err := resolveAgent(ctx, client, leader)
	if err != nil {
		return fmt.Errorf("resolve leader: %w", err)
	}
	body["leader_id"] = leaderID

	var result map[string]any
	if err := client.PostJSON(ctx, "/api/squads", body, &result); err != nil {
		return fmt.Errorf("create squad: %w", err)
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, result)
	}
	fmt.Printf("Squad created: %s (%s)\n", strVal(result, "name"), strVal(result, "id"))
	return nil
}

// ── Update ──────────────────────────────────────────────────────────────────

var squadUpdateCmd = &cobra.Command{
	Use:   "update <squad-id>",
	Short: "Update a squad",
	Long: `Update a squad's fields. Only the flags you pass are changed.

--handoff-mode decides who picks the next step after a member finishes:
  leader  a member reply returns to the leader unless it @mentions an agent
          or squad that can start, which then runs instead (default)
  direct  members hand off to each other by @mention; the leader assigns the
          first step and gets the issue back when a guard trips (3 rounds
          between two members, 20 member handoffs per issue per day, a failed
          member run, or a reply that names no person and no agent or squad
          that can start)

Changing the handoff mode requires permission to manage the squad.`,
	Args: exactArgs(1),
	RunE: runSquadUpdate,
}

func runSquadUpdate(cmd *cobra.Command, args []string) error {
	body := map[string]any{}
	if cmd.Flags().Changed("handoff-mode") {
		v, _ := cmd.Flags().GetString("handoff-mode")
		if v != squadHandoffModeLeader && v != squadHandoffModeDirect {
			return fmt.Errorf("--handoff-mode must be 'leader' or 'direct'")
		}
		body["handoff_mode"] = v
	}

	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	if cmd.Flags().Changed("name") {
		v, _ := cmd.Flags().GetString("name")
		body["name"] = v
	}
	if cmd.Flags().Changed("description") {
		v, _ := cmd.Flags().GetString("description")
		body["description"] = v
	}
	instructions, hasInstructions, err := readInstructionsFlag(cmd)
	if err != nil {
		return err
	}
	if hasInstructions {
		body["instructions"] = instructions
	}
	if cmd.Flags().Changed("leader") {
		v, _ := cmd.Flags().GetString("leader")
		leaderID, err := resolveAgent(ctx, client, v)
		if err != nil {
			return fmt.Errorf("resolve leader: %w", err)
		}
		body["leader_id"] = leaderID
	}
	if cmd.Flags().Changed("avatar-url") {
		v, _ := cmd.Flags().GetString("avatar-url")
		body["avatar_url"] = v
	}

	if len(body) == 0 {
		return fmt.Errorf("no fields to update; use flags like --name, --description, --instructions, --instructions-file, --leader, --handoff-mode")
	}

	var result map[string]any
	if err := client.PutJSON(ctx, "/api/squads/"+args[0], body, &result); err != nil {
		return fmt.Errorf("update squad: %w", err)
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, result)
	}
	fmt.Printf("Squad updated: %s (%s)\n", strVal(result, "name"), strVal(result, "id"))
	return nil
}

// ── Briefs ──────────────────────────────────────────────────────────────────

var squadBriefsCmd = &cobra.Command{
	Use:   "briefs <squad-id>",
	Short: "Show the squad context each agent receives",
	Long: `Show the squad section Multica appends to each agent's instructions when it
works on an issue assigned to this squad: the leader briefing for the leader,
and the member brief for every other agent member. Use --agent to print one.

Requires permission to manage the squad.`,
	Args: exactArgs(1),
	RunE: runSquadBriefs,
}

func runSquadBriefs(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	var resp struct {
		HandoffMode string           `json:"handoff_mode"`
		Briefs      []map[string]any `json:"briefs"`
	}
	if err := client.GetJSON(ctx, "/api/squads/"+args[0]+"/briefs", &resp); err != nil {
		return fmt.Errorf("get squad briefs: %w", err)
	}

	briefs := resp.Briefs
	if cmd.Flags().Changed("agent") {
		v, _ := cmd.Flags().GetString("agent")
		agentID, err := resolveAgent(ctx, client, v)
		if err != nil {
			return fmt.Errorf("resolve agent: %w", err)
		}
		briefs = nil
		for _, b := range resp.Briefs {
			if strVal(b, "member_id") == agentID {
				briefs = append(briefs, b)
			}
		}
		if len(briefs) == 0 {
			return fmt.Errorf("agent %s is not an agent member of this squad", agentID)
		}
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		if resp.HandoffMode == "" {
			resp.HandoffMode = squadHandoffModeLeader
		}
		return cli.PrintJSON(os.Stdout, map[string]any{"handoff_mode": resp.HandoffMode, "briefs": briefs})
	}

	if len(briefs) == 0 {
		fmt.Fprintln(os.Stderr, "No agent members.")
		return nil
	}
	for i, b := range briefs {
		if i > 0 {
			fmt.Println()
		}
		role := "member"
		if leader, _ := b["is_leader"].(bool); leader {
			role = "leader"
		}
		fmt.Printf("==> %s (%s)\n", strVal(b, "member_id"), role)
		fmt.Println(strVal(b, "brief"))
	}
	return nil
}

// ── Delete ──────────────────────────────────────────────────────────────────

var squadDeleteCmd = &cobra.Command{
	Use:   "delete <squad-id>",
	Short: "Delete (archive) a squad",
	Args:  exactArgs(1),
	RunE:  runSquadDelete,
}

func runSquadDelete(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	if err := client.DeleteJSON(ctx, "/api/squads/"+args[0]); err != nil {
		return fmt.Errorf("delete squad: %w", err)
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, map[string]any{"id": args[0], "deleted": true})
	}
	fmt.Fprintf(os.Stderr, "Squad %s deleted.\n", args[0])
	return nil
}

// ── Members ─────────────────────────────────────────────────────────────────

var squadMemberCmd = &cobra.Command{
	Use:   "member",
	Short: "Work with squad members",
}

var squadMemberListCmd = &cobra.Command{
	Use:   "list <squad-id>",
	Short: "List members of a squad",
	Args:  exactArgs(1),
	RunE:  runSquadMemberList,
}

func runSquadMemberList(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	var members []map[string]any
	if err := client.GetJSON(ctx, "/api/squads/"+args[0]+"/members", &members); err != nil {
		return fmt.Errorf("list members: %w", err)
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, members)
	}

	if len(members) == 0 {
		fmt.Fprintln(os.Stderr, "No members found.")
		return nil
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "MEMBER ID\tTYPE\tROLE")
	for _, m := range members {
		fmt.Fprintf(w, "%s\t%s\t%s\n",
			strVal(m, "member_id"), strVal(m, "member_type"), strVal(m, "role"))
	}
	return w.Flush()
}

// ── Member Add ──────────────────────────────────────────────────────────────

var squadMemberAddCmd = &cobra.Command{
	Use:   "add <squad-id>",
	Short: "Add a member to a squad",
	Args:  exactArgs(1),
	RunE:  runSquadMemberAdd,
}

func runSquadMemberAdd(cmd *cobra.Command, args []string) error {
	memberID, _ := cmd.Flags().GetString("member-id")
	memberType, _ := cmd.Flags().GetString("type")
	role, _ := cmd.Flags().GetString("role")

	if memberID == "" {
		return fmt.Errorf("--member-id is required")
	}
	if memberType != "agent" && memberType != "member" {
		return fmt.Errorf("--type must be 'agent' or 'member'")
	}

	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	body := map[string]any{
		"member_type": memberType,
		"member_id":   memberID,
		"role":        role,
	}

	var result map[string]any
	if err := client.PostJSON(ctx, "/api/squads/"+args[0]+"/members", body, &result); err != nil {
		return fmt.Errorf("add member: %w", err)
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, result)
	}
	fmt.Printf("Member %s added to squad.\n", memberID)
	return nil
}

// ── Member Set Role ─────────────────────────────────────────────────────────

var squadMemberSetRoleCmd = &cobra.Command{
	Use:   "set-role <squad-id>",
	Short: "Change a squad member's role",
	Args:  exactArgs(1),
	RunE:  runSquadMemberSetRole,
}

func runSquadMemberSetRole(cmd *cobra.Command, args []string) error {
	memberID, _ := cmd.Flags().GetString("member-id")
	memberType, _ := cmd.Flags().GetString("member-type")
	role, _ := cmd.Flags().GetString("role")

	if memberID == "" {
		return fmt.Errorf("--member-id is required")
	}
	if memberType != "agent" && memberType != "member" {
		return fmt.Errorf("--member-type must be 'agent' or 'member'")
	}
	if role == "" {
		return fmt.Errorf("--role is required")
	}

	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	body := map[string]any{
		"member_type": memberType,
		"member_id":   memberID,
		"role":        role,
	}

	var result map[string]any
	if err := client.PatchJSON(ctx, "/api/squads/"+args[0]+"/members/role", body, &result); err != nil {
		return fmt.Errorf("set member role: %w", err)
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, result)
	}
	fmt.Fprintf(os.Stderr, "Member %s role updated to %s.\n", memberID, role)
	return nil
}

// ── Member Remove ───────────────────────────────────────────────────────────

var squadMemberRemoveCmd = &cobra.Command{
	Use:   "remove <squad-id>",
	Short: "Remove a member from a squad",
	Args:  exactArgs(1),
	RunE:  runSquadMemberRemove,
}

func runSquadMemberRemove(cmd *cobra.Command, args []string) error {
	memberID, _ := cmd.Flags().GetString("member-id")
	memberType, _ := cmd.Flags().GetString("type")

	if memberID == "" {
		return fmt.Errorf("--member-id is required")
	}
	if memberType != "agent" && memberType != "member" {
		return fmt.Errorf("--type must be 'agent' or 'member'")
	}

	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	body := map[string]any{
		"member_type": memberType,
		"member_id":   memberID,
	}

	if err := client.DeleteJSONWithBody(ctx, "/api/squads/"+args[0]+"/members", body); err != nil {
		return fmt.Errorf("remove member: %w", err)
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, map[string]any{"squad_id": args[0], "member_id": memberID, "removed": true})
	}
	fmt.Fprintf(os.Stderr, "Member %s removed from squad.\n", memberID)
	return nil
}

// ── Activity ────────────────────────────────────────────────────────────────

var squadActivityCmd = &cobra.Command{
	Use:   "activity <issue-id> <outcome>",
	Short: "Record a squad leader evaluation on an issue",
	Long: `Record the squad leader's evaluation decision for an issue.

Outcome must be one of:
  action     — leader delegated or took action
  no_action  — leader evaluated and decided no action needed
  failed     — leader encountered an error

This command is intended to be called by squad leader agents after each
trigger to record their decision in the issue timeline.

Pass the issue the current turn is running on. That issue does not need to
be assigned to your squad — authorization comes from the leader task itself,
so @squad mentions on an individually owned issue and leader tasks bound to a
child issue both record fine. A leader woken by a stage barrier runs on the
parent issue, so record against the parent.`,
	Args: exactArgs(2),
	RunE: runSquadActivity,
}

func runSquadActivity(cmd *cobra.Command, args []string) error {
	issueID := args[0]
	outcome := args[1]

	if outcome != "action" && outcome != "no_action" && outcome != "failed" {
		return fmt.Errorf("invalid outcome %q; valid values: action, no_action, failed", outcome)
	}

	reason, _ := cmd.Flags().GetString("reason")

	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	issueRef, err := resolveIssueRef(ctx, client, issueID)
	if err != nil {
		return fmt.Errorf("resolve issue: %w", err)
	}

	body := map[string]any{
		"outcome": outcome,
		"reason":  reason,
	}
	var result map[string]any
	if err := client.PostJSON(ctx, "/api/issues/"+issueRef.ID+"/squad-evaluated", body, &result); err != nil {
		return fmt.Errorf("record evaluation: %w", err)
	}

	fmt.Fprintf(os.Stderr, "Squad evaluation recorded: %s (issue %s)\n", outcome, issueRef.Display)

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, result)
	}
	return nil
}

// ── Export ──────────────────────────────────────────────────────────────────

var squadExportCmd = &cobra.Command{
	Use:   "export <squad-id-or-name>",
	Short: "Export a squad as a portable SQUAD.md package (.squad archive or directory)",
	Long: `Export a squad, its selected members, and their enabled skills as an
open-standard SQUAD.md package.

By default writes <slug>.squad (a standard ZIP archive) into the current
directory. Pass --out <path> to choose the archive filename, or --dir <path>
to unpack directly into a Git-ready directory.

System-managed fields (environment variables, MCP configs, runtime bindings,
OAuth tokens, member emails, and inaccessible agents/skills) are excluded
automatically. Prompts, bundled skill files, and external skill URLs are
exported as written — review them (or use --exclude-member / --exclude-skill)
before sharing.`,
	Args: exactArgs(1),
	RunE: runSquadExport,
}

func filenameFromContentDisposition(header string) string {
	if header == "" {
		return ""
	}
	_, params, err := mime.ParseMediaType(header)
	if err != nil {
		return ""
	}
	name := filepath.Base(strings.TrimSpace(params["filename"]))
	if name == "." || name == "/" || name == "" {
		return ""
	}
	return name
}

func runSquadExport(cmd *cobra.Command, args []string) error {
	outPath, _ := cmd.Flags().GetString("out")
	dirPath, _ := cmd.Flags().GetString("dir")
	if outPath != "" && dirPath != "" {
		return fmt.Errorf("--out and --dir are mutually exclusive")
	}
	excludeMembers, _ := cmd.Flags().GetStringSlice("exclude-member")
	excludeSkills, _ := cmd.Flags().GetStringSlice("exclude-skill")

	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	squadID, err := resolveSquad(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve squad: %w", err)
	}

	reqBody := map[string]any{}
	if len(excludeMembers) > 0 || len(excludeSkills) > 0 {
		var preview struct {
			Members []struct {
				Key        string `json:"key"`
				MemberID   string `json:"member_id"`
				Name       string `json:"name"`
				Role       string `json:"role"`
				IsLeader   bool   `json:"is_leader"`
				IsArchived bool   `json:"is_archived"`
				Accessible bool   `json:"accessible"`
			} `json:"members"`
			Skills []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"skills"`
		}
		if err := client.GetJSON(ctx, "/api/squads/"+squadID+"/export-preview", &preview); err != nil {
			return fmt.Errorf("load squad export preview: %w", err)
		}

		if len(excludeMembers) > 0 {
			excluded := func(memberID, name, role, key string) bool {
				for _, needle := range excludeMembers {
					n := strings.TrimSpace(needle)
					if n == "" {
						continue
					}
					if strings.EqualFold(n, memberID) || strings.EqualFold(n, name) || strings.EqualFold(n, role) || strings.EqualFold(n, key) {
						return true
					}
				}
				return false
			}
			var includeKeys []string
			for _, m := range preview.Members {
				if !m.Accessible || (m.IsArchived && !m.IsLeader) {
					continue
				}
				if excluded(m.MemberID, m.Name, m.Role, m.Key) {
					if m.IsLeader {
						return fmt.Errorf("cannot exclude squad leader %q", m.Name)
					}
					continue
				}
				includeKeys = append(includeKeys, m.Key)
			}
			reqBody["include_member_keys"] = includeKeys
		}

		if len(excludeSkills) > 0 {
			excluded := func(id, name string) bool {
				for _, needle := range excludeSkills {
					n := strings.TrimSpace(needle)
					if n == "" {
						continue
					}
					if strings.EqualFold(n, id) || strings.EqualFold(n, name) {
						return true
					}
				}
				return false
			}
			includeSkills := make([]string, 0, len(preview.Skills))
			for _, s := range preview.Skills {
				if excluded(s.ID, s.Name) {
					continue
				}
				includeSkills = append(includeSkills, s.ID)
			}
			reqBody["include_skill_ids"] = includeSkills
		}
	}

	zipBytes, headers, err := client.PostJSONRaw(ctx, "/api/squads/"+squadID+"/export", reqBody)
	if err != nil {
		return fmt.Errorf("export squad: %w", err)
	}

	output, _ := cmd.Flags().GetString("output")

	const exportReviewNotice = "Note: Env vars, MCP configs, runtimes, and member emails are excluded automatically. Prompts, bundled skill files, and external skill URLs are exported as written — review before sharing or re-run with --exclude-member / --exclude-skill.\n"

	if dirPath != "" {
		if err := squadpack.UnpackZipToDir(zipBytes, dirPath); err != nil {
			return fmt.Errorf("unpack squad directory: %w", err)
		}
		fmt.Fprint(os.Stderr, exportReviewNotice)
		if output == "json" {
			return cli.PrintJSON(os.Stdout, map[string]any{
				"squad_id": squadID,
				"dir":      dirPath,
				"bytes":    len(zipBytes),
			})
		}
		fmt.Printf("Squad exported to directory: %s\n", dirPath)
		return nil
	}

	if outPath == "" {
		outPath = filenameFromContentDisposition(headers.Get("Content-Disposition"))
		if outPath == "" {
			outPath = "squad.squad"
		}
	}
	if parent := filepath.Dir(outPath); parent != "" && parent != "." {
		if err := os.MkdirAll(parent, 0o755); err != nil {
			return fmt.Errorf("create output directory: %w", err)
		}
	}
	if err := os.WriteFile(outPath, zipBytes, 0o644); err != nil {
		return fmt.Errorf("write squad archive: %w", err)
	}

	fmt.Fprint(os.Stderr, exportReviewNotice)
	if output == "json" {
		return cli.PrintJSON(os.Stdout, map[string]any{
			"squad_id": squadID,
			"file":     outPath,
			"bytes":    len(zipBytes),
		})
	}
	fmt.Printf("Squad exported: %s (%d bytes)\n", outPath, len(zipBytes))
	return nil
}

// ── Init ────────────────────────────────────────────────────────────────────

func init() {
	// list
	squadListCmd.Flags().String("output", "table", "Output format: table or json")
	squadListCmd.Flags().StringSlice("metadata", nil, metadataFilterUsage)

	// get
	squadGetCmd.Flags().String("output", "table", "Output format: table or json")

	// create
	squadCreateCmd.Flags().String("name", "", "Squad name (required)")
	squadCreateCmd.Flags().String("description", "", "Squad description")
	squadCreateCmd.Flags().String("leader", "", "Leader agent (name or ID) — required")
	squadCreateCmd.Flags().String("instructions", "", "Squad coordination instructions")
	squadCreateCmd.Flags().String("instructions-file", "", "Read squad instructions from a UTF-8 file (mutually exclusive with --instructions)")
	squadCreateCmd.Flags().String("avatar-url", "", "Avatar URL (e.g. emoji:🚀)")
	squadCreateCmd.Flags().String("handoff-mode", "", "How members hand off: leader or direct")
	squadCreateCmd.Flags().String("output", "json", "Output format: table or json")

	// update
	squadUpdateCmd.Flags().String("name", "", "New name")
	squadUpdateCmd.Flags().String("description", "", "New description")
	squadUpdateCmd.Flags().String("instructions", "", "New instructions")
	squadUpdateCmd.Flags().String("instructions-file", "", "Read new instructions from a UTF-8 file (mutually exclusive with --instructions)")
	squadUpdateCmd.Flags().String("leader", "", "New leader agent (name or ID)")
	squadUpdateCmd.Flags().String("avatar-url", "", "New avatar URL")
	squadUpdateCmd.Flags().String("handoff-mode", "", "How members hand off: leader or direct")
	squadUpdateCmd.Flags().String("output", "json", "Output format: table or json")

	// export
	squadExportCmd.Flags().StringP("out", "o", "", "Output .squad archive path (default: ./<slug>.squad; mutually exclusive with --dir)")
	squadExportCmd.Flags().String("dir", "", "Unpack exported package into this directory (mutually exclusive with --out)")
	squadExportCmd.Flags().StringSlice("exclude-member", nil, "Member ID, name, or role to exclude from export (repeatable)")
	squadExportCmd.Flags().StringSlice("exclude-skill", nil, "Skill ID or name to exclude from export (repeatable)")
	squadExportCmd.Flags().String("output", "table", "Output format: table or json")

	// briefs
	squadBriefsCmd.Flags().String("agent", "", "Only this agent member (name or ID)")
	squadBriefsCmd.Flags().String("output", "table", "Output format: table or json")

	// delete
	squadDeleteCmd.Flags().String("output", "table", "Output format: table or json")

	// member list
	squadMemberListCmd.Flags().String("output", "table", "Output format: table or json")

	// member add
	squadMemberAddCmd.Flags().String("member-id", "", "Member or agent ID (required)")
	squadMemberAddCmd.Flags().String("type", "agent", "Member type: agent or member")
	squadMemberAddCmd.Flags().String("role", "member", "Role in the squad")
	squadMemberAddCmd.Flags().String("output", "json", "Output format: table or json")

	// member remove
	squadMemberRemoveCmd.Flags().String("member-id", "", "Member or agent ID (required)")
	squadMemberRemoveCmd.Flags().String("type", "agent", "Member type: agent or member")
	squadMemberRemoveCmd.Flags().String("output", "table", "Output format: table or json")

	// member set-role
	squadMemberSetRoleCmd.Flags().String("member-id", "", "Member or agent ID (required)")
	squadMemberSetRoleCmd.Flags().String("member-type", "agent", "Member type: agent or member")
	squadMemberSetRoleCmd.Flags().String("role", "", "New role in the squad (required)")
	squadMemberSetRoleCmd.Flags().String("output", "json", "Output format: table or json")

	// activity
	squadActivityCmd.Flags().String("reason", "", "Short explanation of the decision")
	squadActivityCmd.Flags().String("output", "table", "Output format: table or json")

	squadMemberCmd.AddCommand(squadMemberListCmd)
	squadMemberCmd.AddCommand(squadMemberAddCmd)
	squadMemberCmd.AddCommand(squadMemberRemoveCmd)
	squadMemberCmd.AddCommand(squadMemberSetRoleCmd)

	squadCmd.AddCommand(squadListCmd)
	squadCmd.AddCommand(squadGetCmd)
	squadCmd.AddCommand(squadCreateCmd)
	squadCmd.AddCommand(squadUpdateCmd)
	squadCmd.AddCommand(squadBriefsCmd)
	squadCmd.AddCommand(squadExportCmd)
	squadCmd.AddCommand(squadDeleteCmd)
	squadCmd.AddCommand(squadMemberCmd)
	squadCmd.AddCommand(squadActivityCmd)
	squadCmd.AddCommand(newMetadataCmd(metadataResource{noun: "squad", basePath: "/api/squads", resolve: literalID}))
}
