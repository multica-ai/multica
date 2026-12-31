package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/internal/issueproperty"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// multica property {list|get|create|update|archive|unarchive} — workspace
// custom property definitions, and multica issue property {list|set|unset} —
// typed values on a single issue. See server/internal/handler/property.go
// for the validation contract (11 types, 20 active definitions/workspace,
// owner/admin-only definition management, agents rejected on definition
// writes).
//
// CLI ergonomics: properties, select options and actor values are addressed BY
// NAME (case-insensitive); the CLI translates names to the UUIDs the API
// expects, so agents never have to juggle option ids or actor references.

type propertyOptionDTO struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color"`
}

type propertyDTO struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Type        string `json:"type"`
	Description string `json:"description"`
	Icon        string `json:"icon"`
	Config      struct {
		Options []propertyOptionDTO `json:"options"`
	} `json:"config"`
	Position   float64 `json:"position"`
	Archived   bool    `json:"archived"`
	UsageCount int64   `json:"usage_count"`
	CreatedAt  string  `json:"created_at"`
	UpdatedAt  string  `json:"updated_at"`
}

var propertyCmd = &cobra.Command{
	Use:   "property",
	Short: "Manage workspace custom issue properties",
}

var propertyListCmd = &cobra.Command{
	Use:   "list",
	Short: "List property definitions",
	Args:  exactArgs(0),
	RunE:  runPropertyList,
}

var propertyGetCmd = &cobra.Command{
	Use:   "get <id-or-name>",
	Short: "Show one property definition",
	Args:  exactArgs(1),
	RunE:  runPropertyGet,
}

var propertyCreateCmd = &cobra.Command{
	Use:   "create",
	Short: "Create a property definition (workspace owner/admin only)",
	Long: `Create a property definition. Types: text, number, select, multi_select,
date, checkbox, url, actor, multi_actor, issue, multi_issue, multi_text, multi_url. Select types
take repeatable --option flags:
  multica property create --name Severity --type select \
      --option "Critical:#ef4444" --option "Major:#f59e0b" --option "Minor:#6b7280"
The ":#rrggbb" color suffix is optional.

The actor types hold workspace members; they take no options:
  multica property create --name Reviewer --type actor

Use issue or multi_issue for links to existing issues:
  multica property create --name "Related work" --type multi_issue

multi_text / multi_url hold free-form lists without options:
  multica property create --name "Related links" --type multi_url
Set their values with issue property set --value or issue create --property.
Use comma-separated values for simple entries, or a JSON array of strings.
JSON is required for entries containing commas or input starting with "[":
  multica issue property set <issue-id> --name "Related links" \
      --value '["https://en.wikipedia.org/wiki/Washington,_D.C."]'
  multica issue property set <issue-id> --name Aliases --value '["[draft] spec"]'`,
	Args: exactArgs(0),
	RunE: runPropertyCreate,
}

var propertyUpdateCmd = &cobra.Command{
	Use:   "update <id-or-name>",
	Short: "Update a property definition (owner/admin only; type is immutable)",
	Long: `Update a property definition. --option flags REPLACE the full option list;
existing options are matched by name so their ids (and issue values) survive.`,
	Args: exactArgs(1),
	RunE: runPropertyUpdate,
}

var propertyArchiveCmd = &cobra.Command{
	Use:   "archive <id-or-name>",
	Short: "Archive a property definition (hidden from pickers; values preserved)",
	Args:  exactArgs(1),
	RunE:  makePropertyArchiveRun(true),
}

var propertyUnarchiveCmd = &cobra.Command{
	Use:   "unarchive <id-or-name>",
	Short: "Restore an archived property definition",
	Args:  exactArgs(1),
	RunE:  makePropertyArchiveRun(false),
}

var issuePropertyCmd = &cobra.Command{
	Use:   "property",
	Short: "Manage custom property values on an issue",
}

var issuePropertyListCmd = &cobra.Command{
	Use:   "list <issue-id>",
	Short: "List custom property values set on an issue",
	Args:  exactArgs(1),
	RunE:  runIssuePropertyList,
}

var issuePropertySetCmd = &cobra.Command{
	Use:   "set <issue-id>",
	Short: "Set a custom property value on an issue",
	Long: `Set a custom property value. The property is addressed by --name
(case-insensitive) or UUID. Value forms by type:
  select        --value Staging            (option name or id)
  multi_select  --value "iOS,Android"      (comma-separated option names or ids)
  issue         --value MUL-12             (issue key or UUID)
  multi_issue   --value "MUL-12,MUL-28"    (comma-separated keys or UUIDs)
  actor         --value Bohan             (member name, email, or id)
  multi_actor   --value "Bohan,Jiayuan"   (comma-separated members)
  checkbox      --value true|false
  number        --value 3.5
  date          --value 2026-07-13
  text / url    --value "any string"
  multi_text    --value "alpha,beta"      (comma-separated strings)
  multi_url     --value "https://a.example,https://b.example"
For multi_text / multi_url, entries containing commas or input starting with
"[" must use a JSON array of strings instead:
  multi_url     --value '["https://en.wikipedia.org/wiki/Washington,_D.C."]'
  multi_text    --value '["Smith, John","Doe, Jane"]'
  multi_text    --value '["[draft] spec"]'`,
	Args: exactArgs(1),
	RunE: runIssuePropertySet,
}

var issuePropertyUnsetCmd = &cobra.Command{
	Use:   "unset <issue-id>",
	Short: "Remove a custom property value from an issue",
	Args:  exactArgs(1),
	RunE:  runIssuePropertyUnset,
}

func init() {
	propertyCmd.AddCommand(propertyListCmd)
	propertyCmd.AddCommand(propertyGetCmd)
	propertyCmd.AddCommand(propertyCreateCmd)
	propertyCmd.AddCommand(propertyUpdateCmd)
	propertyCmd.AddCommand(propertyArchiveCmd)
	propertyCmd.AddCommand(propertyUnarchiveCmd)

	propertyListCmd.Flags().String("output", "table", "Output format: table or json")
	propertyListCmd.Flags().Bool("include-archived", false, "Include archived properties")
	propertyGetCmd.Flags().String("output", "json", "Output format: table or json")
	propertyCreateCmd.Flags().String("output", "table", "Output format: table or json")
	propertyCreateCmd.Flags().String("name", "", "Property name (required)")
	propertyCreateCmd.Flags().String("type", "", "Property type: text, number, select, multi_select, date, checkbox, url, actor, multi_actor, issue, multi_issue, multi_text, multi_url (required)")
	propertyCreateCmd.Flags().String("description", "", "Property description")
	propertyCreateCmd.Flags().String("icon", "", "Property icon key from the Web picker (for example, flag, tag, or shield)")
	propertyCreateCmd.Flags().StringArray("option", nil, `Select option as "Name" or "Name:#rrggbb" (repeatable; select types only)`)
	propertyUpdateCmd.Flags().String("output", "table", "Output format: table or json")
	propertyUpdateCmd.Flags().String("name", "", "New property name")
	propertyUpdateCmd.Flags().String("description", "", "New property description")
	propertyUpdateCmd.Flags().String("icon", "", "New property icon key from the Web picker; pass an empty value to clear")
	propertyUpdateCmd.Flags().StringArray("option", nil, `Replacement option list as "Name" or "Name:#rrggbb" (repeatable)`)
	propertyArchiveCmd.Flags().String("output", "table", "Output format: table or json")
	propertyUnarchiveCmd.Flags().String("output", "table", "Output format: table or json")

	issuePropertyCmd.AddCommand(issuePropertyListCmd)
	issuePropertyCmd.AddCommand(issuePropertySetCmd)
	issuePropertyCmd.AddCommand(issuePropertyUnsetCmd)

	issuePropertyListCmd.Flags().String("output", "table", "Output format: table or json")
	issuePropertySetCmd.Flags().String("output", "table", "Output format: table or json")
	issuePropertySetCmd.Flags().String("name", "", "Property name or UUID (required)")
	issuePropertySetCmd.Flags().String("value", "", "Property value (required; see --help for per-type forms)")
	issuePropertyUnsetCmd.Flags().String("output", "table", "Output format: table or json")
	issuePropertyUnsetCmd.Flags().String("name", "", "Property name or UUID (required)")

	issueCmd.AddCommand(issuePropertyCmd)
}

// fetchProperties loads the full definition catalog (including archived — the
// callers that must exclude archived filter locally, and value resolution for
// display needs archived definitions too). usage_count is left at 0: counting
// costs a pass over the workspace's issues, which name resolution does not
// need. Commands that print usage_count use fetchPropertiesWithUsage.
func fetchProperties(ctx context.Context, client *cli.APIClient) ([]propertyDTO, error) {
	return fetchPropertyCatalog(ctx, client, "/api/properties?include_archived=true&include_usage=false")
}

// fetchPropertiesWithUsage is fetchProperties with real usage counts.
func fetchPropertiesWithUsage(ctx context.Context, client *cli.APIClient) ([]propertyDTO, error) {
	return fetchPropertyCatalog(ctx, client, "/api/properties?include_archived=true")
}

func fetchPropertyCatalog(ctx context.Context, client *cli.APIClient, path string) ([]propertyDTO, error) {
	var result struct {
		Properties []propertyDTO `json:"properties"`
	}
	if err := client.GetJSON(ctx, path, &result); err != nil {
		return nil, fmt.Errorf("list properties: %w", err)
	}
	return result.Properties, nil
}

// resolvePropertyRef matches a CLI ref against the catalog by UUID first,
// then case-insensitive name.
func resolvePropertyRef(properties []propertyDTO, ref string) (propertyDTO, error) {
	for _, p := range properties {
		if p.ID == ref {
			return p, nil
		}
	}
	lower := strings.ToLower(strings.TrimSpace(ref))
	for _, p := range properties {
		if strings.ToLower(p.Name) == lower {
			return p, nil
		}
	}
	names := make([]string, len(properties))
	for i, p := range properties {
		names[i] = p.Name
	}
	return propertyDTO{}, fmt.Errorf("property %q not found; available: %s", ref, strings.Join(names, ", "))
}

// parseOptionFlags converts repeatable --option flags ("Name" or
// "Name:#rrggbb") into config options. When updating, pass the existing
// options so same-named options keep their ids (issue values reference ids).
const defaultOptionColor = "#6b7280"

func parseOptionFlags(flags []string, existing []propertyOptionDTO) []map[string]string {
	byName := make(map[string]string, len(existing))
	for _, opt := range existing {
		byName[strings.ToLower(opt.Name)] = opt.ID
	}
	out := make([]map[string]string, 0, len(flags))
	for _, raw := range flags {
		name := raw
		color := defaultOptionColor
		if idx := strings.LastIndex(raw, ":#"); idx > 0 {
			name = raw[:idx]
			color = raw[idx+1:]
		}
		name = strings.TrimSpace(name)
		opt := map[string]string{"name": name, "color": color}
		if id, ok := byName[strings.ToLower(name)]; ok {
			opt["id"] = id
		}
		out = append(out, opt)
	}
	return out
}

func printPropertyTable(properties []propertyDTO) {
	headers := []string{"ID", "ICON", "NAME", "TYPE", "OPTIONS", "USED", "ARCHIVED"}
	rows := make([][]string, 0, len(properties))
	for _, p := range properties {
		names := make([]string, len(p.Config.Options))
		for i, opt := range p.Config.Options {
			names[i] = opt.Name
		}
		archived := ""
		if p.Archived {
			archived = "yes"
		}
		rows = append(rows, []string{p.ID, p.Icon, p.Name, p.Type, strings.Join(names, ", "), strconv.FormatInt(p.UsageCount, 10), archived})
	}
	cli.PrintTable(os.Stdout, headers, rows)
}

func runPropertyList(cmd *cobra.Command, _ []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	includeArchived, _ := cmd.Flags().GetBool("include-archived")
	path := "/api/properties"
	if includeArchived {
		path += "?include_archived=true"
	}
	var result struct {
		Properties []propertyDTO `json:"properties"`
	}
	if err := client.GetJSON(ctx, path, &result); err != nil {
		return fmt.Errorf("list properties: %w", err)
	}
	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, result.Properties)
	}
	printPropertyTable(result.Properties)
	return nil
}

func runPropertyGet(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	properties, err := fetchPropertiesWithUsage(ctx, client)
	if err != nil {
		return err
	}
	property, err := resolvePropertyRef(properties, args[0])
	if err != nil {
		return err
	}
	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, property)
	}
	printPropertyTable([]propertyDTO{property})
	return nil
}

func runPropertyCreate(cmd *cobra.Command, _ []string) error {
	name, _ := cmd.Flags().GetString("name")
	propType, _ := cmd.Flags().GetString("type")
	if name == "" {
		return fmt.Errorf("--name is required")
	}
	if propType == "" {
		return fmt.Errorf("--type is required")
	}
	description, _ := cmd.Flags().GetString("description")
	icon, _ := cmd.Flags().GetString("icon")
	optionFlags, _ := cmd.Flags().GetStringArray("option")

	body := map[string]any{"name": name, "type": propType, "description": description, "icon": icon}
	if len(optionFlags) > 0 {
		body["config"] = map[string]any{"options": parseOptionFlags(optionFlags, nil)}
	}

	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	var created propertyDTO
	if err := client.PostJSON(ctx, "/api/properties", body, &created); err != nil {
		return fmt.Errorf("create property: %w", err)
	}
	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, created)
	}
	fmt.Fprintf(os.Stdout, "Property %q created.\n", created.Name)
	printPropertyTable([]propertyDTO{created})
	return nil
}

func runPropertyUpdate(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	properties, err := fetchProperties(ctx, client)
	if err != nil {
		return err
	}
	property, err := resolvePropertyRef(properties, args[0])
	if err != nil {
		return err
	}

	body := map[string]any{}
	if cmd.Flags().Changed("name") {
		name, _ := cmd.Flags().GetString("name")
		body["name"] = name
	}
	if cmd.Flags().Changed("description") {
		description, _ := cmd.Flags().GetString("description")
		body["description"] = description
	}
	if cmd.Flags().Changed("icon") {
		icon, _ := cmd.Flags().GetString("icon")
		body["icon"] = icon
	}
	if cmd.Flags().Changed("option") {
		optionFlags, _ := cmd.Flags().GetStringArray("option")
		body["config"] = map[string]any{"options": parseOptionFlags(optionFlags, property.Config.Options)}
	}
	if len(body) == 0 {
		return fmt.Errorf("nothing to update; pass --name, --description, --icon, or --option")
	}

	var updated propertyDTO
	if err := client.PatchJSON(ctx, "/api/properties/"+property.ID, body, &updated); err != nil {
		return fmt.Errorf("update property: %w", err)
	}
	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, updated)
	}
	fmt.Fprintf(os.Stdout, "Property %q updated.\n", updated.Name)
	printPropertyTable([]propertyDTO{updated})
	return nil
}

func makePropertyArchiveRun(archive bool) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		client, err := newAPIClient(cmd)
		if err != nil {
			return err
		}
		ctx, cancel := cli.APIContext(context.Background())
		defer cancel()

		properties, err := fetchProperties(ctx, client)
		if err != nil {
			return err
		}
		property, err := resolvePropertyRef(properties, args[0])
		if err != nil {
			return err
		}
		var updated propertyDTO
		if err := client.PatchJSON(ctx, "/api/properties/"+property.ID, map[string]any{"archived": archive}, &updated); err != nil {
			if archive {
				return fmt.Errorf("archive property: %w", err)
			}
			return fmt.Errorf("unarchive property: %w", err)
		}
		output, _ := cmd.Flags().GetString("output")
		if output == "json" {
			return cli.PrintJSON(os.Stdout, updated)
		}
		if archive {
			fmt.Fprintf(os.Stdout, "Property %q archived.\n", updated.Name)
		} else {
			fmt.Fprintf(os.Stdout, "Property %q restored.\n", updated.Name)
		}
		return nil
	}
}

// issue property {list|set|unset}

// memberDirectory serves every member lookup in one command from a single
// request. An actor --property filter, an actor --value and
// --resolve-properties all read the list, and each used to fetch its own.
type memberDirectory struct {
	members []map[string]any
	loaded  bool
}

func (d *memberDirectory) load(ctx context.Context, client *cli.APIClient) ([]map[string]any, error) {
	if d.loaded {
		return d.members, nil
	}
	if client.WorkspaceID == "" {
		return nil, fmt.Errorf("workspace ID is required to resolve members; use --workspace-id or set MULTICA_WORKSPACE_ID")
	}
	var members []map[string]any
	if err := getAssigneeJSON(ctx, client, "/api/workspaces/"+client.WorkspaceID+"/members", &members); err != nil {
		return nil, fmt.Errorf("list members: %w", err)
	}
	d.members, d.loaded = members, true
	return members, nil
}

// resolveActorPropertyRef turns one --value token into a "member:<uuid>"
// actor reference. An already-prefixed token is taken as-is (after checking
// the id parses); anything else is matched the way `--assignee` matches
// members, so names, emails, UUIDs and short ids all work.
func resolveActorPropertyRef(ctx context.Context, client *cli.APIClient, directory *memberDirectory, raw string) (string, error) {
	token := strings.TrimSpace(raw)
	if token == "" {
		return "", fmt.Errorf("actor value cannot be empty")
	}
	if kind, id, found := strings.Cut(token, ":"); found && kind == "member" {
		parsed, err := uuid.Parse(strings.TrimSpace(id))
		if err != nil {
			return "", fmt.Errorf("actor id in %q must be a UUID", token)
		}
		// Return the canonical lowercase-hyphenated spelling. Stored actor
		// values are normalized on write, and the issue list filter matches
		// the stored string exactly — an uppercase or braced input would
		// store fine via `property set` but silently miss as a filter.
		return kind + ":" + parsed.String(), nil
	}
	members, err := directory.load(ctx, client)
	if err != nil {
		return "", fmt.Errorf("failed to resolve assignee: %w", err)
	}
	actorType, actorID, err := matchAssignee(token, memberOnlyKinds, memberCandidates(members))
	if err != nil {
		return "", err
	}
	return actorType + ":" + actorID, nil
}

// resolveSelectOptionRef matches a select/multi_select value reference
// against a definition's options by id first, then case-insensitive name —
// the same addressing contract resolvePropertyRef gives definitions.
func resolveSelectOptionRef(property propertyDTO, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	for _, opt := range property.Config.Options {
		if opt.ID == ref || strings.EqualFold(opt.Name, ref) {
			return opt.ID, nil
		}
	}
	optionNames := make([]string, len(property.Config.Options))
	for i, opt := range property.Config.Options {
		optionNames[i] = opt.Name
	}
	return "", fmt.Errorf("option %q not found on property %q; valid options: %s", ref, property.Name, strings.Join(optionNames, ", "))
}

// encodeIssuePropertyValue converts the CLI --value string into the typed
// JSON the API expects, translating option names to ids for select types and
// member names to actor references for actor types.
func encodeIssuePropertyValue(ctx context.Context, client *cli.APIClient, directory *memberDirectory, property propertyDTO, raw string) (json.RawMessage, error) {
	optionNames := make([]string, len(property.Config.Options))
	for i, opt := range property.Config.Options {
		optionNames[i] = opt.Name
	}

	switch property.Type {
	case "select":
		id, err := resolveSelectOptionRef(property, raw)
		if err != nil {
			return nil, err
		}
		return json.Marshal(id)
	case "multi_select":
		parts := strings.Split(raw, ",")
		ids := make([]string, 0, len(parts))
		for _, part := range parts {
			if strings.TrimSpace(part) == "" {
				continue
			}
			id, err := resolveSelectOptionRef(property, part)
			if err != nil {
				return nil, err
			}
			ids = append(ids, id)
		}
		if len(ids) == 0 {
			return nil, fmt.Errorf("--value must list at least one option; valid options: %s", strings.Join(optionNames, ", "))
		}
		return json.Marshal(ids)
	case "issue", "multi_issue":
		parts := strings.Split(raw, ",")
		if (property.Type == "issue" && len(parts) != 1) || len(parts) > issueproperty.MaxListValues {
			return nil, fmt.Errorf("invalid number of issue references for %s", property.Type)
		}
		var keys []string
		for i, part := range parts {
			part = strings.TrimSpace(part)
			if uuidRegexp.MatchString(part) {
				parts[i] = strings.ToLower(part)
			} else if looksLikeIssueIdentifier(part) {
				parts[i] = strings.ToUpper(part)
				keys = append(keys, parts[i])
			} else {
				return nil, fmt.Errorf("expected an issue key or UUID, got %q", part)
			}
		}
		if len(keys) > 0 {
			rows, err := fetchIssueReferences(ctx, client, keys)
			if err != nil {
				return nil, err
			}
			ids := make(map[string]string, len(rows))
			for _, row := range rows {
				ids[row.Identifier] = row.ID
			}
			for i, key := range parts {
				if uuidRegexp.MatchString(key) {
					continue
				}
				if ids[key] == "" {
					return nil, fmt.Errorf("issue %q not found in this workspace", key)
				}
				parts[i] = ids[key]
			}
		}
		if property.Type == "issue" {
			return json.Marshal(parts[0])
		}
		return json.Marshal(parts)
	case "actor":
		ref, err := resolveActorPropertyRef(ctx, client, directory, raw)
		if err != nil {
			return nil, err
		}
		return json.Marshal(ref)
	case "multi_actor":
		parts := strings.Split(raw, ",")
		refs := make([]string, 0, len(parts))
		for _, part := range parts {
			if strings.TrimSpace(part) == "" {
				continue
			}
			ref, err := resolveActorPropertyRef(ctx, client, directory, part)
			if err != nil {
				return nil, err
			}
			refs = append(refs, ref)
		}
		if len(refs) == 0 {
			return nil, fmt.Errorf("--value must list at least one member")
		}
		return json.Marshal(refs)
	case "multi_text", "multi_url":
		// JSON array form first: it round-trips every entry the API accepts,
		// including ones that contain commas ("Smith, John",
		// "https://en.wikipedia.org/wiki/Washington,_D.C."), which the comma
		// form below would split. Comma form stays for simple entries.
		if strings.HasPrefix(raw, "[") {
			var items []string
			if err := json.Unmarshal([]byte(raw), &items); err != nil {
				return nil, fmt.Errorf("--value must be a JSON array of strings (or a comma-separated list for entries without commas)")
			}
			return json.Marshal(items)
		}
		parts := strings.Split(raw, ",")
		items := make([]string, 0, len(parts))
		for _, part := range parts {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				items = append(items, trimmed)
			}
		}
		if len(items) == 0 {
			return nil, fmt.Errorf("--value must list at least one entry")
		}
		return json.Marshal(items)
	case "number":
		if _, err := strconv.ParseFloat(raw, 64); err != nil {
			return nil, fmt.Errorf("value %q is not a valid number", raw)
		}
		return json.RawMessage(raw), nil
	case "checkbox":
		if raw != "true" && raw != "false" {
			return nil, fmt.Errorf("value %q is not a valid bool (expected true or false)", raw)
		}
		return json.RawMessage(raw), nil
	default: // text, date, url — validated server-side
		return json.Marshal(raw)
	}
}

// buildIssueCreateProperties resolves repeatable Name=Value flags into the
// API's ID-keyed typed bag. A definition may appear only once, including when
// one flag uses its name and another its UUID.
func buildIssueCreateProperties(ctx context.Context, client *cli.APIClient, pairs []string) (map[string]json.RawMessage, error) {
	return buildIssuePropertyValues(ctx, client, pairs, "when creating an issue", "cannot unset a property during create")
}

// buildIssuePropertyValues is the shared Name=Value resolver; when and
// sentinelHint finish the two error messages that depend on the command.
func buildIssuePropertyValues(ctx context.Context, client *cli.APIClient, pairs []string, when, sentinelHint string) (map[string]json.RawMessage, error) {
	properties, err := fetchProperties(ctx, client)
	if err != nil {
		return nil, err
	}
	result := make(map[string]json.RawMessage, len(pairs))
	var members memberDirectory
	for _, pair := range pairs {
		name, rawValue, found := strings.Cut(pair, "=")
		name = strings.TrimSpace(name)
		if !found || name == "" {
			return nil, fmt.Errorf(`--property %q must be in "Name=Value" form`, pair)
		}
		if strings.HasSuffix(name, "<") || strings.HasSuffix(name, ">") || strings.HasSuffix(name, "!") {
			return nil, fmt.Errorf(`--property %q: filter comparison operators are not valid %s; use a property UUID if its name ends with that character`, pair, when)
		}
		if strings.TrimSpace(rawValue) == "" {
			return nil, fmt.Errorf("--property %s: value cannot be empty", name)
		}
		if strings.TrimSpace(rawValue) == propertyNoValueSentinel {
			return nil, fmt.Errorf("--property %s: %s is a list-filter value and %s", name, propertyNoValueSentinel, sentinelHint)
		}
		property, err := resolvePropertyRef(properties, name)
		if err != nil {
			return nil, err
		}
		if property.Archived {
			return nil, fmt.Errorf("property %q is archived and cannot receive new values", property.Name)
		}
		if _, duplicate := result[property.ID]; duplicate {
			return nil, fmt.Errorf("property %q was provided more than once", property.Name)
		}
		encoded, err := encodeIssuePropertyValue(ctx, client, &members, property, rawValue)
		if err != nil {
			return nil, fmt.Errorf("--property %s: %w", name, err)
		}
		config, err := json.Marshal(property.Config)
		if err != nil {
			return nil, fmt.Errorf("encode property %q config: %w", property.Name, err)
		}
		canonical, err := issueproperty.ValidateValue(db.IssueProperty{Type: property.Type, Config: config}, encoded)
		if err != nil {
			return nil, fmt.Errorf("--property %s: %w", name, err)
		}
		result[property.ID] = canonical
	}
	return result, nil
}

// propertyOptionName maps a stored option id to its name, or returns the id
// when the option is no longer in the definition (the server sorts such a
// value as NULL rather than failing; display does the same).
func propertyOptionName(property propertyDTO, id string) string {
	for _, opt := range property.Config.Options {
		if opt.ID == id {
			return opt.Name
		}
	}
	return id
}

func actorPropertyName(referenceNames map[string]string, ref string) string {
	if name, ok := referenceNames[ref]; ok {
		return name
	}
	return ref
}

// issuePropertyDisplayValues resolves each item of a multi-value property to
// its display string: option ids to names (multi_select), actor references to
// member names (multi_actor), issue links (multi_issue), or raw list entries. The
// result stays index-parallel with the stored array (a non-string item renders
// as JSON rather than being dropped) and is nil for every other type or a
// non-array value.
func issuePropertyDisplayValues(property propertyDTO, value any, referenceNames map[string]string) []string {
	if property.Type != "multi_select" && property.Type != "multi_actor" && property.Type != "multi_issue" &&
		property.Type != "multi_text" && property.Type != "multi_url" {
		return nil
	}
	items, ok := value.([]any)
	if !ok {
		return nil
	}
	names := make([]string, 0, len(items))
	for _, item := range items {
		s, ok := item.(string)
		switch {
		case !ok:
			names = append(names, formatMetadataValue(item))
		case property.Type == "multi_select":
			names = append(names, propertyOptionName(property, s))
		case property.Type == "multi_issue":
			names = append(names, issuePropertyName(referenceNames, s))
		case property.Type == "multi_actor":
			names = append(names, actorPropertyName(referenceNames, s))
		default:
			// multi_text and multi_url are free-form. A string that happens to
			// equal a member reference is still the text the user stored.
			names = append(names, s)
		}
	}
	return names
}

// formatIssuePropertyValue renders a stored value for humans: option ids
// become option names, actor references become member names, everything
// else prints via formatMetadataValue. referenceNames may be nil — references then
// print in their raw "<kind>:<uuid>" form rather than failing.
func formatIssuePropertyValue(property propertyDTO, value any, referenceNames map[string]string) string {
	if names := issuePropertyDisplayValues(property, value, referenceNames); names != nil {
		return strings.Join(names, ", ")
	}
	switch property.Type {
	case "select":
		if s, ok := value.(string); ok {
			return propertyOptionName(property, s)
		}
	case "issue":
		if s, ok := value.(string); ok {
			return issuePropertyName(referenceNames, s)
		}
	case "actor":
		if s, ok := value.(string); ok {
			return actorPropertyName(referenceNames, s)
		}
	case "checkbox":
		if b, ok := value.(bool); ok {
			if b {
				return "✓"
			}
			return "✗"
		}
	}
	return formatMetadataValue(value)
}

// issuePropertyValueRow is one set property on an issue. display is the
// human rendering; display_values carries the per-item names of a
// multi-value property, since a joined string is ambiguous
// once an option name contains a comma.
type issuePropertyValueRow struct {
	PropertyID    string   `json:"property_id"`
	Name          string   `json:"name"`
	Type          string   `json:"type"`
	Value         any      `json:"value"`
	Display       string   `json:"display"`
	DisplayValues []string `json:"display_values,omitempty"`
	Archived      bool     `json:"archived,omitempty"`
}

func buildIssuePropertyRows(properties []propertyDTO, bag map[string]any, referenceNames map[string]string) []issuePropertyValueRow {
	rows := make([]issuePropertyValueRow, 0, len(bag))
	for _, p := range properties {
		value, present := bag[p.ID]
		if !present {
			continue
		}
		rows = append(rows, issuePropertyValueRow{
			PropertyID:    p.ID,
			Name:          p.Name,
			Type:          p.Type,
			Value:         value,
			Display:       formatIssuePropertyValue(p, value, referenceNames),
			DisplayValues: issuePropertyDisplayValues(p, value, referenceNames),
			Archived:      p.Archived,
		})
	}
	return rows
}

type propertyIssueRef struct {
	ID         string `json:"id"`
	Identifier string `json:"identifier"`
	Title      string `json:"title"`
}

func fetchIssueReferences(ctx context.Context, client *cli.APIClient, refs []string) ([]propertyIssueRef, error) {
	var response struct {
		Issues []propertyIssueRef `json:"issues"`
	}
	if err := client.GetJSON(ctx, "/api/issues/references?ids="+url.QueryEscape(strings.Join(refs, ",")), &response); err != nil {
		return nil, err
	}
	return response.Issues, nil
}

func issuePropertyName(names map[string]string, id string) string {
	if name := names[id]; name != "" {
		return name
	}
	return "Unavailable"
}

// Load the member directory at most once and batch distinct issue IDs across
// all bags. Member keys are prefixed, issue keys are bare UUIDs.
func fetchPropertyNames(ctx context.Context, client *cli.APIClient, directory *memberDirectory, properties []propertyDTO, bags ...map[string]any) (map[string]string, error) {
	if client.WorkspaceID == "" {
		return nil, nil
	}
	actors := false
	var ids []string
	seen := map[string]bool{}
	add := func(id string) {
		if !seen[id] && uuidRegexp.MatchString(id) {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	for _, p := range properties {
		if !issueproperty.IsActor(p.Type) && !issueproperty.IsIssue(p.Type) {
			continue
		}
		for _, bag := range bags {
			value, ok := bag[p.ID]
			if !ok {
				continue
			}
			if issueproperty.IsActor(p.Type) {
				actors = true
				break
			}
			switch v := value.(type) {
			case string:
				add(v)
			case []any:
				for _, item := range v {
					if id, ok := item.(string); ok {
						add(id)
					}
				}
			}
		}
	}
	names := make(map[string]string)
	if actors {
		members, err := directory.load(ctx, client)
		if err != nil {
			return nil, err
		}
		for _, m := range members {
			if id := strVal(m, "user_id"); id != "" {
				names["member:"+id] = strVal(m, "name")
			}
		}
	}
	for batch := range slices.Chunk(ids, 100) {
		rows, err := fetchIssueReferences(ctx, client, batch)
		if err != nil {
			return names, err
		}
		for _, row := range rows {
			names[row.ID] = row.Identifier + " " + row.Title
		}
	}
	return names, nil
}

const resolvePropertiesHelp = "JSON output only: replace the properties id map with the rows \"issue property list\" prints (property name and type, option names, member names and issue titles beside the stored ids). Omit for the raw map. No effect on --output table."

// resolveIssueProperties rewrites each issue's properties bag in place into
// the rows issue property list prints. A nil catalog is fetched on demand,
// after the page and only when some bag holds a value, so a server without
// the endpoint still serves pages with nothing to resolve. A bag key with no
// definition is an error rather than a dropped value: --property and --sort
// fetch the catalog before the page, so a definition can be newer than it.
func resolveIssueProperties(ctx context.Context, client *cli.APIClient, catalog []propertyDTO, directory *memberDirectory, issues []any) error {
	type target struct {
		issue map[string]any
		bag   map[string]any
	}
	var targets []target
	var bags []map[string]any
	for _, raw := range issues {
		issue, ok := raw.(map[string]any)
		if !ok {
			return fmt.Errorf("resolve properties: issue is %T, expected an object", raw)
		}
		value, present := issue["properties"]
		if !present {
			continue
		}
		bag, ok := value.(map[string]any)
		if !ok {
			return fmt.Errorf("resolve properties: %s: properties is %T, expected an object", issueDisplayKey(issue), value)
		}
		targets = append(targets, target{issue: issue, bag: bag})
		if len(bag) > 0 {
			bags = append(bags, bag)
		}
	}
	if len(bags) > 0 && catalog == nil {
		var err error
		if catalog, err = fetchProperties(ctx, client); err != nil {
			return err
		}
	}
	referenceNames, err := fetchPropertyNames(ctx, client, directory, catalog, bags...)
	if err != nil {
		return err
	}
	known := make(map[string]bool, len(catalog))
	for _, p := range catalog {
		known[p.ID] = true
	}
	for _, t := range targets {
		var unknown []string
		for id := range t.bag {
			if !known[id] {
				unknown = append(unknown, id)
			}
		}
		if len(unknown) > 0 {
			sort.Strings(unknown)
			return fmt.Errorf("resolve properties: %s has values for property definitions missing from the catalog (%s); re-run to fetch a current catalog", issueDisplayKey(t.issue), strings.Join(unknown, ", "))
		}
		t.issue["properties"] = buildIssuePropertyRows(catalog, t.bag, referenceNames)
	}
	return nil
}

func fetchIssuePropertyBag(ctx context.Context, client *cli.APIClient, issueID string) (map[string]any, error) {
	var issue struct {
		Properties map[string]any `json:"properties"`
	}
	if err := client.GetJSON(ctx, "/api/issues/"+issueID, &issue); err != nil {
		return nil, fmt.Errorf("get issue: %w", err)
	}
	if issue.Properties == nil {
		return map[string]any{}, nil
	}
	return issue.Properties, nil
}

func printIssuePropertyRows(rows []issuePropertyValueRow) {
	headers := []string{"NAME", "VALUE", "TYPE"}
	tableRows := make([][]string, len(rows))
	for i, row := range rows {
		tableRows[i] = []string{row.Name, row.Display, row.Type}
	}
	cli.PrintTable(os.Stdout, headers, tableRows)
}

func runIssuePropertyList(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	issueRef, err := resolveIssueRef(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve issue: %w", err)
	}
	properties, err := fetchProperties(ctx, client)
	if err != nil {
		return err
	}
	bag, err := fetchIssuePropertyBag(ctx, client, issueRef.ID)
	if err != nil {
		return err
	}
	// Display unavailable issues without exposing their IDs in the table.
	referenceNames, _ := fetchPropertyNames(ctx, client, &memberDirectory{}, properties, bag)
	rows := buildIssuePropertyRows(properties, bag, referenceNames)
	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, rows)
	}
	printIssuePropertyRows(rows)
	return nil
}

func runIssuePropertySet(cmd *cobra.Command, args []string) error {
	name, _ := cmd.Flags().GetString("name")
	if name == "" {
		return fmt.Errorf("--name is required")
	}
	if !cmd.Flags().Changed("value") {
		return fmt.Errorf("--value is required")
	}
	rawValue, _ := cmd.Flags().GetString("value")

	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	issueRef, err := resolveIssueRef(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve issue: %w", err)
	}
	properties, err := fetchProperties(ctx, client)
	if err != nil {
		return err
	}
	property, err := resolvePropertyRef(properties, name)
	if err != nil {
		return err
	}
	var members memberDirectory
	value, err := encodeIssuePropertyValue(ctx, client, &members, property, rawValue)
	if err != nil {
		return err
	}

	var result struct {
		Properties map[string]any `json:"properties"`
	}
	path := "/api/issues/" + issueRef.ID + "/properties/" + property.ID
	if err := client.PutJSON(ctx, path, map[string]any{"value": value}, &result); err != nil {
		return fmt.Errorf("set property: %w", err)
	}
	// The value is already written; a failed member lookup must not fail the command.
	referenceNames, _ := fetchPropertyNames(ctx, client, &members, properties, result.Properties)
	rows := buildIssuePropertyRows(properties, result.Properties, referenceNames)
	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, rows)
	}
	printIssuePropertyRows(rows)
	return nil
}

func runIssuePropertyUnset(cmd *cobra.Command, args []string) error {
	name, _ := cmd.Flags().GetString("name")
	if name == "" {
		return fmt.Errorf("--name is required")
	}

	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	issueRef, err := resolveIssueRef(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve issue: %w", err)
	}
	properties, err := fetchProperties(ctx, client)
	if err != nil {
		return err
	}
	property, err := resolvePropertyRef(properties, name)
	if err != nil {
		return err
	}

	path := "/api/issues/" + issueRef.ID + "/properties/" + property.ID
	if err := client.DeleteJSON(ctx, path); err != nil {
		return fmt.Errorf("unset property: %w", err)
	}
	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, map[string]any{"deleted": true})
	}
	fmt.Fprintf(os.Stdout, "Property %q unset.\n", property.Name)
	return nil
}

// issue list --property / --sort property:<ref>

// propertyNoValueSentinel is the server's reserved filter value meaning "the
// property is not set" (see parsePropertiesFilterParam in
// internal/handler/property.go). It short-circuits value resolution for every
// property type, so an option or member literally named "__none__" can only be
// filtered by its UUID.
const propertyNoValueSentinel = "__none__"

// Store-side caps from validatePropertyValue in internal/handler/property.go.
// A filter value past them could never match anything.
const (
	maxPropertyTextValueLen = 2000 // runes
	maxPropertyURLValueLen  = 2048 // bytes
)

// issueSortablePropertyTypes are the property types the server gives a
// meaningful ORDER BY (see propertySortExpr). This is an allowlist on purpose:
// a type the CLI does not know — multi_select, checkbox, actor kinds, or a
// future type from a newer backend — would be silently degraded to position
// order by the server, and a passed-but-ignored flag is a footgun in scripts.
var issueSortablePropertyTypes = []string{"select", "number", "date", "text", "url"}

// propertyFilterMember is one OR-alternative of a properties filter: a plain
// value (equality, or the __none__ sentinel) or a server comparison.
type propertyFilterMember struct {
	Op    string
	Value string
}

func (m propertyFilterMember) MarshalJSON() ([]byte, error) {
	if m.Op == "" {
		return json.Marshal(m.Value)
	}
	return json.Marshal(map[string]string{"op": m.Op, "value": m.Value})
}

// propertyFilterOperators maps each --property comparison spelling to the
// server op per property type, mirroring PROPERTY_FILTER_OPS_BY_TYPE in
// packages/core/types/property.ts. A known type without entries is
// equality-only; a type missing here belongs to a newer backend.
var propertyFilterOperators = map[string]map[string]string{
	"number":       {">": "gt", ">=": "gte", "<": "lt", "<=": "lte"},
	"date":         {">": "after", "<": "before"},
	"text":         {"~=": "contains"},
	"url":          {"~=": "contains"},
	"select":       {},
	"multi_select": {},
	"checkbox":     {},
	"actor":        {},
	"multi_actor":  {},
	"multi_text":   {},
	"multi_url":    {},
}

// propertyFilterSpellings orders the comparison forms for error messages.
var propertyFilterSpellings = []string{">", ">=", "<", "<=", "~="}

// splitPropertyFilter cuts one --property flag into name, operator and value.
// With an "=", the name is everything before the first one, minus a trailing
// <, >, ! or ~ that makes it >=, <=, != or ~=. Without one, the first < or >
// is a strict comparison. A name that carries those characters in those
// positions has to be given by UUID.
func splitPropertyFilter(pair string) (name, op, value string, ok bool) {
	if name, value, found := strings.Cut(pair, "="); found {
		name = strings.TrimSpace(name)
		for _, c := range []string{">", "<", "!", "~"} {
			if strings.HasSuffix(name, c) {
				return strings.TrimSpace(strings.TrimSuffix(name, c)), c + "=", value, true
			}
		}
		return name, "=", value, true
	}
	if i := strings.IndexAny(pair, "<>"); i >= 0 {
		return strings.TrimSpace(pair[:i]), pair[i : i+1], pair[i+1:], true
	}
	return "", "", "", false
}

// buildPropertiesFilterQueryParam converts repeated `--property` flags into
// the JSON object passed as the `properties` query parameter to /api/issues.
// Each flag carries exactly one member, an equality value or a comparison;
// repeating the same property ORs its members (server semantics: OR within a
// definition, AND across definitions), keyed by the RESOLVED definition id so
// name and UUID addressing aggregate into one entry.
func buildPropertiesFilterQueryParam(ctx context.Context, client *cli.APIClient, directory *memberDirectory, properties []propertyDTO, pairs []string) (string, error) {
	filter := make(map[string][]propertyFilterMember, len(pairs))
	for _, pair := range pairs {
		name, op, rawValue, found := splitPropertyFilter(pair)
		if !found || name == "" {
			return "", fmt.Errorf(`--property %q must be in "Name=Value" form, or a comparison such as "Score>=3" (see --help)`, pair)
		}
		if op == "!=" {
			return "", fmt.Errorf("--property %q: != is not supported; the server has no not-equal filter", pair)
		}
		if strings.TrimSpace(rawValue) == "" {
			if op == "=" {
				return "", fmt.Errorf("--property %s: value cannot be empty (use %s to match issues where the property is unset)", name, propertyNoValueSentinel)
			}
			return "", fmt.Errorf("--property %s: value after %s cannot be empty", name, op)
		}
		property, err := resolvePropertyRef(properties, name)
		if err != nil {
			return "", err
		}
		if property.Archived {
			return "", fmt.Errorf("property %q is archived; archived properties are hidden from filtering (matching the web UI) — restore it with `multica property unarchive` if you need it", property.Name)
		}
		var member propertyFilterMember
		if op == "=" {
			member.Value, err = resolvePropertyFilterValue(ctx, client, directory, property, rawValue)
		} else {
			member, err = resolvePropertyFilterOperator(property, name, op, rawValue)
		}
		if err != nil {
			return "", err
		}
		if !slices.Contains(filter[property.ID], member) {
			filter[property.ID] = append(filter[property.ID], member)
		}
	}
	buf, err := json.Marshal(filter)
	if err != nil {
		return "", fmt.Errorf("encode properties filter: %w", err)
	}
	return string(buf), nil
}

// resolvePropertyFilterOperator turns a comparison flag into the {op, value}
// member the server matches with. ref is the name or UUID as typed, so a
// suggested rewrite stays addressable. The server checks the value shape but
// not the op against the definition's type, so an op the type cannot honour
// is rejected here instead of being sent to match nothing. Value rules mirror
// validatePropertyFilterOperator in internal/handler/property.go.
func resolvePropertyFilterOperator(property propertyDTO, ref, spelling, raw string) (propertyFilterMember, error) {
	ops, known := propertyFilterOperators[property.Type]
	if !known { // a property type only a newer backend knows about
		return propertyFilterMember{}, fmt.Errorf("--property %s: this CLI does not know how to filter %s properties; update with `multica update`", property.Name, property.Type)
	}
	op, ok := ops[spelling]
	if !ok {
		if property.Type == "date" && (spelling == ">=" || spelling == "<=") {
			// The server only compares dates strictly. Values are whole days,
			// so the inclusive bound is the strict one shifted by a day.
			day, err := dateFilterValue(property, raw)
			if err != nil {
				return propertyFilterMember{}, err
			}
			shift := -1
			if spelling == "<=" {
				shift = 1
			}
			strict := ref + spelling[:1] + day.AddDate(0, 0, shift).Format("2006-01-02")
			return propertyFilterMember{}, fmt.Errorf("--property %s: %s is not available on a date property (the server only compares dates strictly); use %q", property.Name, spelling, strict)
		}
		var supported []string
		for _, s := range propertyFilterSpellings {
			if _, ok := ops[s]; ok {
				supported = append(supported, s)
			}
		}
		if len(supported) == 0 {
			return propertyFilterMember{}, fmt.Errorf("--property %s: %s is not available on a %s property; %s properties only support =", property.Name, spelling, property.Type, property.Type)
		}
		return propertyFilterMember{}, fmt.Errorf("--property %s: %s is not available on a %s property; %s properties support %s", property.Name, spelling, property.Type, property.Type, strings.Join(supported, ", "))
	}
	switch op {
	case "gt", "gte", "lt", "lte":
		value, err := numberFilterValue(property, raw)
		return propertyFilterMember{Op: op, Value: value}, err
	case "before", "after":
		if _, err := dateFilterValue(property, raw); err != nil {
			return propertyFilterMember{}, err
		}
		return propertyFilterMember{Op: op, Value: strings.TrimSpace(raw)}, nil
	}
	// contains: the needle is matched as typed, so it is sent as typed. The
	// server caps it in runes; a url needle past the url store cap could
	// never match either.
	if utf8.RuneCountInString(raw) > maxPropertyTextValueLen {
		return propertyFilterMember{}, fmt.Errorf("--property %s: value must be %d characters or fewer", property.Name, maxPropertyTextValueLen)
	}
	if property.Type == "url" && len(raw) > maxPropertyURLValueLen {
		return propertyFilterMember{}, fmt.Errorf("--property %s: value must be %d characters or fewer", property.Name, maxPropertyURLValueLen)
	}
	return propertyFilterMember{Op: op, Value: raw}, nil
}

// numberFilterValue validates a number filter value and returns it trimmed.
func numberFilterValue(property propertyDTO, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	num, err := strconv.ParseFloat(trimmed, 64)
	if err != nil {
		return "", fmt.Errorf("--property %s: value %q is not a valid number", property.Name, trimmed)
	}
	if math.IsNaN(num) || math.IsInf(num, 0) {
		// NaN and infinity have no JSON spelling, so the server never
		// builds a numeric match for them and the filter would come
		// back empty for the wrong reason.
		return "", fmt.Errorf("--property %s: value %q is not a finite number", property.Name, trimmed)
	}
	return trimmed, nil
}

// dateFilterValue validates a YYYY-MM-DD filter value.
func dateFilterValue(property propertyDTO, raw string) (time.Time, error) {
	trimmed := strings.TrimSpace(raw)
	day, err := time.Parse("2006-01-02", trimmed)
	if err != nil {
		return time.Time{}, fmt.Errorf("--property %s: value %q is not a date in YYYY-MM-DD form", property.Name, trimmed)
	}
	return day, nil
}

// resolvePropertyFilterValue turns one human-facing filter value into the
// string the server matches stored values against. The CLI filters the same
// property types the web UI offers — see isFilterablePropertyType in
// packages/core/types/property.ts.
//
// Scalars match by exact containment, so whatever we send has to be spelled
// the way the value was stored. validatePropertyValue keeps text as written,
// trims url and only stores http(s), holds date to YYYY-MM-DD, and caps text
// and url length; the branches below follow it. A value that could never
// match is rejected here rather than sent, because an empty result reads
// like a real answer.
func resolvePropertyFilterValue(ctx context.Context, client *cli.APIClient, directory *memberDirectory, property propertyDTO, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == propertyNoValueSentinel {
		return propertyNoValueSentinel, nil
	}
	switch property.Type {
	case "select", "multi_select":
		return resolveSelectOptionRef(property, trimmed)
	case "checkbox":
		if trimmed != "true" && trimmed != "false" {
			return "", fmt.Errorf("--property %s: value %q is not a valid bool (expected true or false)", property.Name, trimmed)
		}
		return trimmed, nil
	case "actor", "multi_actor":
		return resolveActorPropertyRef(ctx, client, directory, trimmed)
	case "number":
		return numberFilterValue(property, raw)
	case "date":
		if _, err := dateFilterValue(property, raw); err != nil {
			return "", err
		}
		return trimmed, nil
	case "url", "multi_url":
		// One --value token matches one element exactly.
		if len(trimmed) > maxPropertyURLValueLen {
			return "", fmt.Errorf("--property %s: value must be %d characters or fewer", property.Name, maxPropertyURLValueLen)
		}
		if u, err := url.Parse(trimmed); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return "", fmt.Errorf("--property %s: value %q is not an http(s) URL", property.Name, trimmed)
		}
		return trimmed, nil
	case "text", "multi_text":
		if utf8.RuneCountInString(raw) > maxPropertyTextValueLen {
			return "", fmt.Errorf("--property %s: value must be %d characters or fewer", property.Name, maxPropertyTextValueLen)
		}
		// Text is stored exactly as written, so trimming here would miss a
		// value that genuinely has spaces around it.
		return raw, nil
	default: // a property type only a newer backend knows about
		return "", fmt.Errorf("--property %s: this CLI does not know how to filter %s properties; update with `multica update`, or use the %s unset filter", property.Name, property.Type, propertyNoValueSentinel)
	}
}

// resolveSortableProperty resolves a `--sort property:<ref>` target and
// applies the loud-failure guards for cases the server would silently degrade
// to position order: archived definitions and types with no sort order.
func resolveSortableProperty(properties []propertyDTO, ref string) (propertyDTO, error) {
	property, err := resolvePropertyRef(properties, ref)
	if err != nil {
		return propertyDTO{}, err
	}
	if property.Archived {
		return propertyDTO{}, fmt.Errorf("property %q is archived and the server would fall back to position order; restore it first with `multica property unarchive`", property.Name)
	}
	for _, sortable := range issueSortablePropertyTypes {
		if property.Type == sortable {
			return property, nil
		}
	}
	return propertyDTO{}, fmt.Errorf("%s property %q has no server-side sort order; sortable property types: %s", property.Type, property.Name, strings.Join(issueSortablePropertyTypes, ", "))
}
