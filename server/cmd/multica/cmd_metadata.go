package main

import (
	"context"
	"fmt"
	"net/url"
	"os"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

// metadataResource describes a resource whose metadata follows the issue
// metadata contract, exposed at <basePath>/<id>/metadata.
type metadataResource struct {
	noun     string
	basePath string
	resolve  func(ctx context.Context, client *cli.APIClient, input string) (string, error)
}

// newMetadataCmd builds `<noun> metadata {list|get|set|delete}` with the same
// flags, value typing and output as `issue metadata`.
func newMetadataCmd(res metadataResource) *cobra.Command {
	idArg := "<" + res.noun + "-id>"
	parent := &cobra.Command{
		Use:   "metadata",
		Short: fmt.Sprintf("Manage custom %s metadata (KV)", res.noun),
	}

	list := &cobra.Command{
		Use:   "list " + idArg,
		Short: "List all metadata keys",
		Args:  exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			metadata, err := res.fetch(cmd, args[0])
			if err != nil {
				return err
			}
			return printMetadata(cmd, metadata)
		},
	}
	list.Flags().String("output", "table", "Output format: table or json")

	get := &cobra.Command{
		Use:   "get " + idArg,
		Short: "Get a single metadata key value",
		Args:  exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			key, _ := cmd.Flags().GetString("key")
			if key == "" {
				return fmt.Errorf("--key is required")
			}
			metadata, err := res.fetch(cmd, args[0])
			if err != nil {
				return err
			}
			value, present := metadata[key]
			if !present {
				return fmt.Errorf("key %q not found on %s", key, res.noun)
			}
			if output, _ := cmd.Flags().GetString("output"); output == "json" {
				return cli.PrintJSON(os.Stdout, value)
			}
			printMetadataTable(map[string]any{key: value})
			return nil
		},
	}
	get.Flags().String("output", "json", "Output format: table or json")
	get.Flags().String("key", "", "Metadata key (required)")

	set := &cobra.Command{
		Use:   "set " + idArg,
		Short: "Set a single metadata key value",
		Args:  exactArgs(1),
		RunE:  res.runSet,
	}
	set.Flags().String("output", "table", "Output format: table or json")
	set.Flags().String("key", "", "Metadata key (required)")
	set.Flags().String("value", "", "Metadata value (required)")
	set.Flags().String("type", "", "Force value type: string, number, or bool (default: auto-infer via JSON parsing)")

	del := &cobra.Command{
		Use:   "delete " + idArg,
		Short: "Delete a single metadata key",
		Args:  exactArgs(1),
		RunE:  res.runDelete,
	}
	del.Flags().String("output", "table", "Output format: table or json")
	del.Flags().String("key", "", "Metadata key (required)")

	parent.AddCommand(list, get, set, del)
	return parent
}

func (res metadataResource) path(ctx context.Context, client *cli.APIClient, input string) (string, error) {
	id, err := res.resolve(ctx, client, input)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", res.noun, err)
	}
	return res.basePath + "/" + url.PathEscape(id) + "/metadata", nil
}

func (res metadataResource) fetch(cmd *cobra.Command, input string) (map[string]any, error) {
	client, err := newAPIClient(cmd)
	if err != nil {
		return nil, err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	path, err := res.path(ctx, client, input)
	if err != nil {
		return nil, err
	}
	return getMetadata(ctx, client, path)
}

func (res metadataResource) runSet(cmd *cobra.Command, args []string) error {
	key, _ := cmd.Flags().GetString("key")
	if err := validateIssueMetadataPathKey(key); err != nil {
		return err
	}
	if !cmd.Flags().Changed("value") {
		return fmt.Errorf("--value is required")
	}
	rawValue, _ := cmd.Flags().GetString("value")
	forcedType, _ := cmd.Flags().GetString("type")
	value, err := parseMetadataValue(rawValue, forcedType)
	if err != nil {
		return err
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	path, err := res.path(ctx, client, args[0])
	if err != nil {
		return err
	}
	var result struct {
		Metadata map[string]any `json:"metadata"`
	}
	if err := client.PutJSON(ctx, path+"/"+url.PathEscape(key), map[string]any{"value": value}, &result); err != nil {
		return fmt.Errorf("set metadata: %w", err)
	}
	return printMetadata(cmd, result.Metadata)
}

func (res metadataResource) runDelete(cmd *cobra.Command, args []string) error {
	key, _ := cmd.Flags().GetString("key")
	if err := validateIssueMetadataPathKey(key); err != nil {
		return err
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	path, err := res.path(ctx, client, args[0])
	if err != nil {
		return err
	}
	if err := client.DeleteJSON(ctx, path+"/"+url.PathEscape(key)); err != nil {
		return fmt.Errorf("delete metadata: %w", err)
	}
	metadata, err := getMetadata(ctx, client, path)
	if err != nil {
		return fmt.Errorf("key deleted, but reading the remaining metadata failed: %w", err)
	}
	return printMetadata(cmd, metadata)
}

func getMetadata(ctx context.Context, client *cli.APIClient, path string) (map[string]any, error) {
	var result struct {
		Metadata map[string]any `json:"metadata"`
	}
	if err := client.GetJSON(ctx, path, &result); err != nil {
		return nil, fmt.Errorf("get metadata: %w", err)
	}
	return result.Metadata, nil
}

func printMetadata(cmd *cobra.Command, metadata map[string]any) error {
	if output, _ := cmd.Flags().GetString("output"); output == "json" {
		return cli.PrintJSON(os.Stdout, metadata)
	}
	printMetadataTable(metadata)
	return nil
}

// setMetadataFilterParam adds the --metadata flag's pairs to a list request.
func setMetadataFilterParam(cmd *cobra.Command, params url.Values) error {
	pairs, _ := cmd.Flags().GetStringSlice("metadata")
	if len(pairs) == 0 {
		return nil
	}
	filter, err := buildMetadataFilterQueryParam(pairs)
	if err != nil {
		return err
	}
	params.Set("metadata", filter)
	return nil
}

// literalID is the resolver for resources the CLI addresses by full ID only.
func literalID(_ context.Context, _ *cli.APIClient, input string) (string, error) {
	return input, nil
}

const metadataFilterUsage = "Filter by metadata key=value (repeatable; combined with AND). Value is JSON-parsed: 'true'/'false' → bool, numbers → number, otherwise string. Wrap as '\"42\"' to force a string when the value would otherwise sniff as a number."
