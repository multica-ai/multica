package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/spf13/cobra"
)

func init() {
	skills := &cobra.Command{Use: "skill", Short: "Manage workspace skills used on this project's issues"}
	list := &cobra.Command{Use: "list <project-id>", Short: "List attached skills you can view", Args: cobra.ExactArgs(1), RunE: runProjectSkill}
	add := &cobra.Command{Use: "add <project-id> --skill <id-or-name>", Short: "Attach a workspace skill", Args: cobra.ExactArgs(1), RunE: runProjectSkill}
	remove := &cobra.Command{Use: "remove <project-id> <skill-id>", Short: "Detach a workspace skill", Args: cobra.ExactArgs(2), RunE: runProjectSkill}
	add.Flags().String("skill", "", "Workspace skill ID or exact name")
	_ = add.MarkFlagRequired("skill")
	list.Flags().String("output", "table", "Output format: table or json")
	skills.AddCommand(list, add, remove)
	projectCmd.AddCommand(skills)
}

type projectSkill struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

func runProjectSkill(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	project, err := resolveProjectID(ctx, client, args[0])
	if err != nil {
		return err
	}
	path := "/api/projects/" + project.ID + "/skills"
	switch cmd.Name() {
	case "add":
		input, _ := cmd.Flags().GetString("skill")
		id, err := projectSkillID(ctx, client, strings.TrimSpace(input))
		if err != nil {
			return err
		}
		if err := client.PutJSON(ctx, path+"/"+id, struct{}{}, nil); err != nil {
			return fmt.Errorf("add project skill: %w", err)
		}
		fmt.Fprintf(os.Stderr, "Skill %s attached to project %s.\n", id, project.Display)
	case "remove":
		if !uuidRegexp.MatchString(args[1]) {
			return fmt.Errorf("a full skill ID is required")
		}
		if err := client.DeleteJSON(ctx, path+"/"+args[1]); err != nil {
			return fmt.Errorf("remove project skill: %w", err)
		}
		fmt.Fprintf(os.Stderr, "Skill %s removed from project %s.\n", args[1], project.Display)
	case "list":
		var result struct {
			Skills []projectSkill `json:"skills"`
		}
		if err := client.GetJSON(ctx, path, &result); err != nil {
			return fmt.Errorf("list project skills: %w", err)
		}
		if output, _ := cmd.Flags().GetString("output"); output == "json" {
			return cli.PrintJSON(os.Stdout, result.Skills)
		}
		rows := make([][]string, 0, len(result.Skills))
		for _, s := range result.Skills {
			rows = append(rows, []string{s.ID, s.Name, s.Description})
		}
		cli.PrintTable(os.Stdout, []string{"ID", "NAME", "DESCRIPTION"}, rows)
	}
	return nil
}

func projectSkillID(ctx context.Context, client *cli.APIClient, input string) (string, error) {
	if uuidRegexp.MatchString(input) {
		return input, nil
	}
	if input == "" {
		return "", fmt.Errorf("--skill needs a skill ID or name")
	}
	var skills []projectSkill
	if err := client.GetJSON(ctx, "/api/skills", &skills); err != nil {
		return "", fmt.Errorf("list workspace skills: %w", err)
	}
	var id string
	for _, s := range skills {
		if s.Name != input {
			continue
		}
		if id != "" {
			return "", fmt.Errorf("more than one skill named %q, use a full ID", input)
		}
		id = s.ID
	}
	if !uuidRegexp.MatchString(id) {
		return "", fmt.Errorf("workspace skill %q not found", input)
	}
	return id, nil
}
