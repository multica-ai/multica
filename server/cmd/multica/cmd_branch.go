package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/internal/gitbranch"
)

// Delivered branches live in the member's own repository, so these commands work
// on a folder and need no server: the same answer the desktop app shows is
// available from a terminal.

var branchCmd = &cobra.Command{
	Use:   "branch",
	Short: "Inspect and merge the branches runs delivered into a folder",
	Long: "Work with the branches Multica's worktree runs handed back into a folder.\n\n" +
		"Both commands act on the folder itself, so they need no login and no server:\n" +
		"the repository is the only source of truth for what exists and what is merged.",
}

var branchListCmd = &cobra.Command{
	Use:   "list",
	Short: "List delivered branches and whether each one is merged",
	Long: "List the branches runs delivered into --path, newest outstanding work first.\n\n" +
		"A branch counts as merged when it is contained in the branch the folder is\n" +
		"checked out on or in the remote's default branch. A squash or rebase merge\n" +
		"rewrites the commits, so those show as \"already applied\" instead of unmerged.",
	Args: cobra.NoArgs,
	RunE: runBranchList,
}

var branchMergeCmd = &cobra.Command{
	Use:   "merge",
	Short: "Merge a delivered branch into the folder's current branch",
	Long: "Merge --branch into the branch --path is checked out on.\n\n" +
		"It refuses unless the working copy is clean (untracked files included) and the\n" +
		"folder is on a branch, and it rolls back to the commit it started from if the\n" +
		"merge fails. Nothing is pushed.",
	Args: cobra.NoArgs,
	RunE: runBranchMerge,
}

func init() {
	branchListCmd.Flags().String("path", "", "Folder inside the repository (required)")
	branchListCmd.Flags().String("output", "table", "Output format: table or json")

	branchMergeCmd.Flags().String("path", "", "Folder inside the repository (required)")
	branchMergeCmd.Flags().String("branch", "", "Branch to merge (required)")
	branchMergeCmd.Flags().String("output", "json", "Output format: table or json")

	branchCmd.AddCommand(branchListCmd)
	branchCmd.AddCommand(branchMergeCmd)
}

// branchListResult is the CLI's JSON contract with the desktop app, which shells
// out to this command rather than reimplementing the git checks.
type branchListResult struct {
	OK       bool               `json:"ok"`
	Path     string             `json:"path"`
	Branches []gitbranch.Branch `json:"branches"`
	Error    string             `json:"error,omitempty"`
}

func runBranchList(cmd *cobra.Command, _ []string) error {
	path, _ := cmd.Flags().GetString("path")
	if path == "" {
		return errors.New("--path is required")
	}
	output, _ := cmd.Flags().GetString("output")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	branches, err := gitbranch.List(ctx, path)
	if err != nil {
		if output == "json" {
			_ = cli.PrintJSON(os.Stdout, branchListResult{Path: path, Branches: []gitbranch.Branch{}, Error: err.Error()})
		}
		return err
	}

	if output == "json" {
		return cli.PrintJSON(os.Stdout, branchListResult{OK: true, Path: path, Branches: branches})
	}

	rows := make([][]string, 0, len(branches))
	for _, b := range branches {
		state := b.State
		if b.MergedInto != "" {
			state = fmt.Sprintf("%s (%s)", b.State, b.MergedInto)
		}
		changes := ""
		if b.FilesTotal > 0 {
			changes = fmt.Sprintf("%d files, +%d -%d", b.FilesTotal, b.Additions, b.Deletions)
		}
		rows = append(rows, []string{b.Name, state, changes, b.DeliveredAt})
	}
	cli.PrintTable(os.Stdout, []string{"BRANCH", "STATE", "CHANGES", "DELIVERED"}, rows)
	return nil
}

func runBranchMerge(cmd *cobra.Command, _ []string) error {
	path, _ := cmd.Flags().GetString("path")
	branch, _ := cmd.Flags().GetString("branch")
	output, _ := cmd.Flags().GetString("output")
	if path == "" {
		return errors.New("--path is required")
	}
	if branch == "" {
		return errors.New("--branch is required")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	result := gitbranch.Merge(ctx, path, branch)
	if output == "json" {
		if err := cli.PrintJSON(os.Stdout, result); err != nil {
			return err
		}
	} else if result.OK {
		fmt.Printf("merged %s (%s)\n", branch, result.Reason)
	} else {
		fmt.Printf("merge failed (%s): %s\n", result.Reason, result.Message)
	}

	if !result.OK {
		// Non-zero exit so a script notices; the JSON on stdout is still the
		// full answer, which is what the desktop app reads.
		return fmt.Errorf("merge failed: %s", result.Reason)
	}
	return nil
}
