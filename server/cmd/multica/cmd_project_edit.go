package main

import (
	"context"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

var projectEditDescriptionCmd = &cobra.Command{
	Use:   "edit-description <id>",
	Short: "Apply a targeted old -> new edit to a project's Overview/description",
	Long: `Apply a targeted exact-text replacement to a project's description (Overview)
without overwriting concurrent human edits. Use --expected-revision to enforce
optimistic concurrency against description_revision from project get.`,
	Args: exactArgs(1),
	RunE: runProjectEditDescription,
}

func init() {
	projectCmd.AddCommand(projectEditDescriptionCmd)
	projectEditDescriptionCmd.Flags().String("old", "", "Exact text to replace")
	projectEditDescriptionCmd.Flags().String("new", "", "Replacement text")
	projectEditDescriptionCmd.Flags().String("old-file", "", "Read exact text to replace from a UTF-8 file")
	projectEditDescriptionCmd.Flags().String("new-file", "", "Read replacement text from a UTF-8 file")
	projectEditDescriptionCmd.Flags().Int64("expected-revision", -1, "Expected description_revision for conflict detection")
	projectEditDescriptionCmd.Flags().String("output", "table", "Output format: table or json")

	projectCmd.AddCommand(projectCheckinSilentCmd)
	projectCheckinSilentCmd.Flags().String("note", "", "Brief note on what the check-in saw (required, up to 500 chars)")
	projectCheckinSilentCmd.Flags().String("output", "table", "Output format: table or json")
}

var projectCheckinSilentCmd = &cobra.Command{
	Use:   "checkin-silent <id>",
	Short: "End a Project proactive check-in turn quietly with no chat message",
	Long: `Run this from a [PROJECT CHECK-IN] turn when nothing warrants interrupting the user.
Records the brief note on the Project's check-in history and suppresses this turn's reply.`,
	Args: exactArgs(1),
	RunE: runProjectCheckinSilent,
}

func runProjectCheckinSilent(cmd *cobra.Command, args []string) error {
	note, _ := cmd.Flags().GetString("note")
	output, _ := cmd.Flags().GetString("output")
	if note == "" {
		return fmt.Errorf("--note is required")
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

	var result map[string]any
	if err := client.PostJSON(ctx, "/api/projects/"+projectRef.ID+"/checkin/silent", map[string]any{
		"note": note,
	}, &result); err != nil {
		return fmt.Errorf("record silent project check-in: %w", err)
	}
	if output == "json" {
		return cli.PrintJSON(os.Stdout, result)
	}
	fmt.Fprintln(os.Stderr, "Project check-in recorded silently; this turn's reply will not be sent.")
	return nil
}

func runProjectEditDescription(cmd *cobra.Command, args []string) error {
	oldText, _ := cmd.Flags().GetString("old")
	newText, _ := cmd.Flags().GetString("new")
	oldFile, _ := cmd.Flags().GetString("old-file")
	newFile, _ := cmd.Flags().GetString("new-file")
	expectedRev, _ := cmd.Flags().GetInt64("expected-revision")
	output, _ := cmd.Flags().GetString("output")

	if oldFile != "" {
		b, err := os.ReadFile(oldFile)
		if err != nil {
			return fmt.Errorf("read --old-file: %w", err)
		}
		oldText = string(b)
	}
	if newFile != "" {
		b, err := os.ReadFile(newFile)
		if err != nil {
			return fmt.Errorf("read --new-file: %w", err)
		}
		newText = string(b)
	}
	if oldText == "" {
		return fmt.Errorf("--old or --old-file is required")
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

	body := map[string]any{
		"edits": []map[string]any{
			{"old_text": oldText, "new_text": newText},
		},
	}
	if expectedRev >= 0 {
		body["expected_description_revision"] = expectedRev
	}

	var result map[string]any
	if err := client.PostJSON(ctx, "/api/projects/"+projectRef.ID+"/description/edits", body, &result); err != nil {
		return fmt.Errorf("edit project description: %w", err)
	}
	if output == "json" {
		return cli.PrintJSON(os.Stdout, result)
	}
	fmt.Fprintf(os.Stdout, "Updated project %s description (revision %v).\n", projectRef.ID, result["description_revision"])
	return nil
}
