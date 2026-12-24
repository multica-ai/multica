package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/spf13/cobra"
)

var repoCmd = &cobra.Command{
	Use:   "repo",
	Short: "Work with repositories",
}

var repoListCmd = &cobra.Command{
	Use:   "list",
	Short: "List workspace repositories",
	Long:  "Lists the repository registry for the current workspace. These are workspace-level repos, separate from project resources.",
	Args:  cobra.NoArgs,
	RunE:  runRepoList,
}

var repoAddCmd = &cobra.Command{
	Use:   "add [url]...",
	Short: "Add repositories to the workspace registry",
	Long: "Adds one or more repository URLs to the current workspace repository registry. " +
		"Existing URLs are not duplicated. Use project resources when you need project-specific context instead.",
	Args: cobra.ArbitraryArgs,
	RunE: runRepoAdd,
}

var repoRemoveCmd = &cobra.Command{
	Use:     "remove [url]...",
	Aliases: []string{"rm"},
	Short:   "Remove repositories from the workspace registry",
	Long:    "Removes one or more repository URLs from the current workspace repository registry.",
	Args:    cobra.ArbitraryArgs,
	RunE:    runRepoRemove,
}

var repoCheckoutCmd = &cobra.Command{
	Use:   "checkout <url>",
	Short: "Check out a repository into the working directory",
	Long: "Creates a git worktree from the daemon's bare clone cache. Used by agents to check out repos on demand.\n\n" +
		"The checkout goes in a subdirectory of the current directory named after the repository. Run from inside " +
		"an existing checkout of the same repository, it targets that checkout instead of nesting a second one in it; " +
		"a different repository is still placed inside the current directory.\n\n" +
		"Running it again where the repository is already checked out never silently discards work: a checkout " +
		"that has uncommitted changes, untracked files, or unpushed commits, or is already on this task's branch, " +
		"is kept as it is and only its remote refs are fetched. Pass --fresh to discard its uncommitted changes and " +
		"untracked files and start over on a new branch; commits stay on the old branch, but push any you still need first.",
	Args: exactArgs(1),
	RunE: runRepoCheckout,
}

var (
	repoCheckoutRef         string
	repoCheckoutFresh       bool
	repoCheckoutSparsePaths []string
	repoCheckoutNoSparse    bool
)

// defaultRepoCheckoutTimeout bounds how long the CLI waits for the daemon's
// /repo/checkout to finish. It must stay comfortably above the daemon's own
// internal git timeout (MULTICA_REPO_GIT_TIMEOUT, default 10m — see
// repocache.DefaultGitTimeout) so a legitimately slow checkout of a large
// repo is bounded by the daemon's timeout, not cut off early by this one
// with a confusing "context deadline exceeded" (multica-ai/multica#6879).
const defaultRepoCheckoutTimeout = 15 * time.Minute

// repoCheckoutTimeout returns the CLI's wait budget for a single checkout
// request, honoring MULTICA_REPO_CHECKOUT_TIMEOUT (a Go duration string,
// e.g. "20m", or a plain integer number of seconds). Invalid or
// non-positive values fall back to the default.
func repoCheckoutTimeout() time.Duration {
	v := strings.TrimSpace(os.Getenv("MULTICA_REPO_CHECKOUT_TIMEOUT"))
	if v == "" {
		return defaultRepoCheckoutTimeout
	}
	if d, err := time.ParseDuration(v); err == nil && d > 0 {
		return d
	}
	if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	return defaultRepoCheckoutTimeout
}

func init() {
	repoListCmd.Flags().String("output", "table", "Output format: table or json")

	repoAddCmd.Flags().StringArray("url", nil, "Repository URL to add (may be repeated)")
	repoAddCmd.Flags().String("description", "", "Optional description; only valid when adding one URL")
	repoAddCmd.Flags().StringSlice("sparse-paths", nil, "Optional default cone-mode sparse-checkout directories (comma-separated or repeated); only valid for one URL")
	repoAddCmd.Flags().Bool("clear-sparse-paths", false, "Clear default sparse-checkout directories on an existing repository; only valid for one URL")
	repoAddCmd.Flags().String("output", "json", "Output format: table or json")

	repoRemoveCmd.Flags().StringArray("url", nil, "Repository URL to remove (may be repeated)")
	repoRemoveCmd.Flags().String("output", "json", "Output format: table or json")

	repoCheckoutCmd.Flags().StringVar(&repoCheckoutRef, "ref", "", "branch, tag, or commit to check out instead of the remote default branch")
	repoCheckoutCmd.Flags().BoolVar(&repoCheckoutFresh, "fresh", false, "discard an existing checkout's uncommitted changes and untracked files and start over on a new branch from the latest default branch (or --ref); commits stay on the old branch")
	repoCheckoutCmd.Flags().StringSliceVar(&repoCheckoutSparsePaths, "sparse-paths", nil, "repository-relative directories to materialize with cone-mode sparse checkout (comma-separated or repeated)")
	repoCheckoutCmd.Flags().BoolVar(&repoCheckoutNoSparse, "no-sparse", false, "force a full checkout, ignoring any project or workspace default sparse paths")

	repoCmd.AddCommand(repoListCmd)
	repoCmd.AddCommand(repoAddCmd)
	repoCmd.AddCommand(repoRemoveCmd)
	repoCmd.AddCommand(repoCheckoutCmd)
	repoCmd.AddCommand(repoGHProxyCmd)
}

type workspaceRepo struct {
	URL         string   `json:"url"`
	Description string   `json:"description,omitempty"`
	SparsePaths []string `json:"sparse_paths,omitempty"`
}

type repoWorkspaceResponse struct {
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Slug  string          `json:"slug"`
	Repos []workspaceRepo `json:"repos"`
}

type repoMutationResult struct {
	WorkspaceID string          `json:"workspace_id"`
	Added       []workspaceRepo `json:"added,omitempty"`
	Updated     []workspaceRepo `json:"updated,omitempty"`
	Removed     []workspaceRepo `json:"removed,omitempty"`
	Repos       []workspaceRepo `json:"repos"`
}

func repoURLsFromArgsAndFlags(cmd *cobra.Command, args []string) ([]string, error) {
	flagURLs, _ := cmd.Flags().GetStringArray("url")
	raw := append([]string{}, flagURLs...)
	raw = append(raw, args...)
	if len(raw) == 0 {
		return nil, fmt.Errorf("at least one repository URL is required")
	}

	urls := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, u := range raw {
		u = strings.TrimSpace(u)
		if u == "" {
			return nil, fmt.Errorf("repository URL cannot be empty")
		}
		if _, ok := seen[u]; ok {
			continue
		}
		seen[u] = struct{}{}
		urls = append(urls, u)
	}
	return urls, nil
}

func fetchRepoWorkspace(ctx context.Context, client *cli.APIClient, workspaceID string) (repoWorkspaceResponse, error) {
	var ws repoWorkspaceResponse
	if err := client.GetJSON(ctx, "/api/workspaces/"+workspaceID, &ws); err != nil {
		return repoWorkspaceResponse{}, fmt.Errorf("get workspace: %w", err)
	}
	if ws.Repos == nil {
		ws.Repos = []workspaceRepo{}
	}
	return ws, nil
}

func patchWorkspaceRepos(ctx context.Context, client *cli.APIClient, workspaceID string, repos []workspaceRepo) (repoWorkspaceResponse, error) {
	var ws repoWorkspaceResponse
	if err := client.PatchJSON(ctx, "/api/workspaces/"+workspaceID, map[string]any{"repos": repos}, &ws); err != nil {
		return repoWorkspaceResponse{}, fmt.Errorf("update workspace repos: %w", err)
	}
	if ws.Repos == nil {
		ws.Repos = []workspaceRepo{}
	}
	return ws, nil
}

func repoCommandClient(cmd *cobra.Command) (*cli.APIClient, string, error) {
	workspaceID, err := requireWorkspaceID(cmd)
	if err != nil {
		return nil, "", err
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return nil, "", err
	}
	return client, workspaceID, nil
}

func runRepoList(cmd *cobra.Command, _ []string) error {
	client, workspaceID, err := repoCommandClient(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	ws, err := fetchRepoWorkspace(ctx, client, workspaceID)
	if err != nil {
		return err
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, ws.Repos)
	}
	if len(ws.Repos) == 0 {
		fmt.Fprintln(os.Stderr, "No repositories found.")
		return nil
	}
	hasSparse := false
	for _, repo := range ws.Repos {
		if len(repo.SparsePaths) > 0 {
			hasSparse = true
			break
		}
	}
	rows := make([][]string, 0, len(ws.Repos))
	for _, repo := range ws.Repos {
		if hasSparse {
			rows = append(rows, []string{repo.URL, repo.Description, strings.Join(repo.SparsePaths, ", ")})
		} else {
			rows = append(rows, []string{repo.URL, repo.Description})
		}
	}
	if hasSparse {
		cli.PrintTable(os.Stdout, []string{"URL", "DESCRIPTION", "SPARSE PATHS"}, rows)
	} else {
		cli.PrintTable(os.Stdout, []string{"URL", "DESCRIPTION"}, rows)
	}
	return nil
}

func runRepoAdd(cmd *cobra.Command, args []string) error {
	urls, err := repoURLsFromArgsAndFlags(cmd, args)
	if err != nil {
		return err
	}
	description, _ := cmd.Flags().GetString("description")
	descriptionChanged := cmd.Flags().Changed("description")
	if descriptionChanged && len(urls) > 1 {
		return fmt.Errorf("--description can only be used when adding one repository URL")
	}
	rawSparsePaths, _ := cmd.Flags().GetStringSlice("sparse-paths")
	sparsePathsChanged := cmd.Flags().Changed("sparse-paths")
	clearSparsePaths, _ := cmd.Flags().GetBool("clear-sparse-paths")
	if sparsePathsChanged && clearSparsePaths {
		return fmt.Errorf("--sparse-paths cannot be combined with --clear-sparse-paths")
	}
	if (sparsePathsChanged || clearSparsePaths) && len(urls) > 1 {
		return fmt.Errorf("--sparse-paths and --clear-sparse-paths can only be used with one repository URL")
	}
	var sparsePaths []string
	if sparsePathsChanged {
		sparsePaths, err = util.NormalizeSparsePaths(rawSparsePaths)
		if err != nil {
			return err
		}
		if len(sparsePaths) == 0 {
			return fmt.Errorf("--sparse-paths requires at least one directory (use --clear-sparse-paths to clear)")
		}
	}

	client, workspaceID, err := repoCommandClient(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	ws, err := fetchRepoWorkspace(ctx, client, workspaceID)
	if err != nil {
		return err
	}

	indexByURL := make(map[string]int, len(ws.Repos))
	for i, repo := range ws.Repos {
		indexByURL[repo.URL] = i
	}

	added := []workspaceRepo{}
	updated := []workspaceRepo{}
	repos := append([]workspaceRepo{}, ws.Repos...)
	for _, u := range urls {
		if idx, ok := indexByURL[u]; ok {
			changed := false
			if descriptionChanged && repos[idx].Description != description {
				repos[idx].Description = description
				changed = true
			}
			if sparsePathsChanged && !slices.Equal(repos[idx].SparsePaths, sparsePaths) {
				repos[idx].SparsePaths = sparsePaths
				changed = true
			}
			if clearSparsePaths && len(repos[idx].SparsePaths) > 0 {
				repos[idx].SparsePaths = nil
				changed = true
			}
			if changed {
				updated = append(updated, repos[idx])
			}
			continue
		}
		repo := workspaceRepo{URL: u}
		if descriptionChanged {
			repo.Description = description
		}
		if sparsePathsChanged {
			repo.SparsePaths = sparsePaths
		}
		indexByURL[u] = len(repos)
		repos = append(repos, repo)
		added = append(added, repo)
	}

	if len(added) > 0 || len(updated) > 0 {
		ws, err = patchWorkspaceRepos(ctx, client, workspaceID, repos)
		if err != nil {
			return err
		}
	} else {
		ws.Repos = repos
	}

	result := repoMutationResult{
		WorkspaceID: ws.ID,
		Added:       added,
		Updated:     updated,
		Repos:       ws.Repos,
	}
	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, result)
	}
	if len(added) == 0 && len(updated) == 0 {
		fmt.Fprintln(os.Stdout, "No repository changes.")
		return nil
	}
	rows := make([][]string, 0, len(added)+len(updated))
	for _, repo := range added {
		rows = append(rows, []string{"added", repo.URL, repo.Description})
	}
	for _, repo := range updated {
		rows = append(rows, []string{"updated", repo.URL, repo.Description})
	}
	cli.PrintTable(os.Stdout, []string{"ACTION", "URL", "DESCRIPTION"}, rows)
	return nil
}

func runRepoRemove(cmd *cobra.Command, args []string) error {
	urls, err := repoURLsFromArgsAndFlags(cmd, args)
	if err != nil {
		return err
	}

	client, workspaceID, err := repoCommandClient(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	ws, err := fetchRepoWorkspace(ctx, client, workspaceID)
	if err != nil {
		return err
	}

	removeSet := make(map[string]struct{}, len(urls))
	for _, u := range urls {
		removeSet[u] = struct{}{}
	}
	removedSet := make(map[string]struct{}, len(urls))
	removed := []workspaceRepo{}
	repos := make([]workspaceRepo, 0, len(ws.Repos))
	for _, repo := range ws.Repos {
		if _, ok := removeSet[repo.URL]; ok {
			removed = append(removed, repo)
			removedSet[repo.URL] = struct{}{}
			continue
		}
		repos = append(repos, repo)
	}
	missing := []string{}
	for _, u := range urls {
		if _, ok := removedSet[u]; !ok {
			missing = append(missing, u)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("repository not found in workspace registry: %s", strings.Join(missing, ", "))
	}

	ws, err = patchWorkspaceRepos(ctx, client, workspaceID, repos)
	if err != nil {
		return err
	}

	result := repoMutationResult{
		WorkspaceID: ws.ID,
		Removed:     removed,
		Repos:       ws.Repos,
	}
	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, result)
	}
	rows := make([][]string, 0, len(removed))
	for _, repo := range removed {
		rows = append(rows, []string{repo.URL, repo.Description})
	}
	cli.PrintTable(os.Stdout, []string{"REMOVED URL", "DESCRIPTION"}, rows)
	return nil
}

func runRepoCheckout(cmd *cobra.Command, args []string) error {
	repoURL := args[0]

	sparsePathsChanged := cmd != nil && cmd.Flags().Changed("sparse-paths")
	if repoCheckoutNoSparse && (len(repoCheckoutSparsePaths) > 0 || sparsePathsChanged) {
		return fmt.Errorf("--no-sparse cannot be combined with --sparse-paths")
	}
	sparsePaths, err := util.NormalizeSparsePaths(repoCheckoutSparsePaths)
	if err != nil {
		return err
	}
	if sparsePathsChanged && len(sparsePaths) == 0 {
		return fmt.Errorf("--sparse-paths requires at least one directory (use --no-sparse for a full checkout)")
	}

	daemonPort := os.Getenv("MULTICA_DAEMON_PORT")
	if daemonPort == "" {
		return fmt.Errorf("MULTICA_DAEMON_PORT not set (this command is intended to be run by an agent inside a daemon task)")
	}

	workspaceID := os.Getenv("MULTICA_WORKSPACE_ID")
	agentName := os.Getenv("MULTICA_AGENT_NAME")
	taskID := os.Getenv("MULTICA_TASK_ID")
	taskToken := os.Getenv("MULTICA_TOKEN")
	if taskToken == "" {
		return fmt.Errorf("MULTICA_TOKEN not set (repo checkout requires the active task credential)")
	}

	// Use current working directory as the checkout target.
	workDir, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("get working directory: %w", err)
	}

	reqBody := map[string]any{
		"url":           repoURL,
		"workspace_id":  workspaceID,
		"workdir":       workDir,
		"ref":           repoCheckoutRef,
		"agent_name":    agentName,
		"task_id":       taskID,
		"checkout_mode": strings.TrimSpace(os.Getenv("MULTICA_REPO_CHECKOUT_MODE")),
		"retry_busy":    true,
		"fresh":         repoCheckoutFresh,
	}
	if len(sparsePaths) > 0 {
		reqBody["sparse_paths"] = sparsePaths
	}
	if repoCheckoutNoSparse {
		reqBody["no_sparse"] = true
	}

	data, err := json.Marshal(reqBody)
	if err != nil {
		return fmt.Errorf("encode request: %w", err)
	}

	parentCtx := cmd.Context()
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithTimeout(parentCtx, repoCheckoutTimeout())
	defer cancel()
	client := &http.Client{}
	checkoutURL := fmt.Sprintf("http://127.0.0.1:%s/repo/checkout", daemonPort)
	var body []byte
	started := time.Now()
	sawBusy := false
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, checkoutURL, bytes.NewReader(data))
		if err != nil {
			return fmt.Errorf("create daemon checkout request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+taskToken)
		resp, err := client.Do(req)
		if err != nil {
			// The daemon holds a retried request while it waits for the
			// repository lock, so a busy wait usually ends here, mid-request.
			if sawBusy && ctx.Err() != nil {
				return repoCheckoutBusyError(ctx, time.Since(started))
			}
			return fmt.Errorf("connect to daemon: %w", err)
		}
		body, err = io.ReadAll(resp.Body)
		closeErr := resp.Body.Close()
		if err != nil {
			return fmt.Errorf("read daemon checkout response: %w", err)
		}
		if closeErr != nil {
			return fmt.Errorf("close daemon checkout response: %w", closeErr)
		}
		if resp.StatusCode == http.StatusServiceUnavailable && resp.Header.Get("X-Multica-Retryable") == "repo-busy" {
			sawBusy = true
			delay := repoCheckoutRetryDelay(resp.Header.Get("Retry-After"), time.Now())
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return repoCheckoutBusyError(ctx, time.Since(started))
			case <-timer.C:
				continue
			}
		}
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("checkout failed: %s", string(body))
		}
		break
	}

	var result repoCheckoutResult
	if err := json.Unmarshal(body, &result); err != nil {
		return fmt.Errorf("parse response: %w", err)
	}

	fmt.Fprintf(os.Stdout, "%s\n", result.Path)
	fmt.Fprintln(os.Stderr, repoCheckoutSummaryWithOptions(repoURL, result, sparsePaths, repoCheckoutNoSparse))

	return nil
}

// repoCheckoutResult is the daemon's /repo/checkout response. Daemons older
// than MUL-7284 never keep an existing checkout and omit Kept and the counts;
// older daemons also omit FetchError and only log a failed fetch.
type repoCheckoutResult struct {
	Path             string   `json:"path"`
	BranchName       string   `json:"branch_name"`
	Kept             string   `json:"kept"`
	UncommittedFiles int      `json:"uncommitted_files"`
	UnpushedCommits  int      `json:"unpushed_commits"`
	FetchError       string   `json:"fetch_error"`
	RefreshSkipped   bool     `json:"refresh_skipped"`
	SparsePaths      []string `json:"sparse_paths,omitempty"`
}

// repoCheckoutSummary says what the checkout did. A kept checkout has to read
// differently from a new branch off the default branch, or the agent works on
// as if the checkout were fresh and loses track of what it holds.
func repoCheckoutSummary(repoURL string, result repoCheckoutResult) string {
	return repoCheckoutSummaryWithOptions(repoURL, result, nil, false)
}

func repoCheckoutSummaryWithOptions(repoURL string, result repoCheckoutResult, requestedSparse []string, noSparse bool) string {
	return repoCheckoutOutcome(repoURL, result) +
		repoCheckoutSparseNotice(result, requestedSparse, noSparse) +
		repoCheckoutFetchWarning(result) +
		repoCheckoutRefreshNotice(result)
}

// repoCheckoutRefreshNotice flags a checkout of a commit the daemon already
// had cached, for which it fetched nothing (MUL-11514). The commit is exact,
// but origin/* is as of the cache's last fetch.
func repoCheckoutRefreshNotice(result repoCheckoutResult) string {
	if !result.RefreshSkipped {
		return ""
	}
	return "\nNote: the requested commit was already cached, so nothing was fetched and origin/* may be behind the remote. " +
		"Run `git fetch origin` before comparing against a remote branch."
}

func repoCheckoutSparseNotice(result repoCheckoutResult, requestedSparse []string, noSparse bool) string {
	var b strings.Builder
	if len(result.SparsePaths) > 0 {
		fmt.Fprintf(&b, "\nSparse checkout (cone mode): materialized directories: %s (plus root files).\n"+
			"To materialize additional directories on demand, run: git -C %s sparse-checkout add <dir>",
			strings.Join(result.SparsePaths, ", "), result.Path)
	}
	if result.Kept != "" {
		if noSparse && len(result.SparsePaths) > 0 {
			b.WriteString("\nNote: --no-sparse was not applied because the existing checkout was kept; re-run with --fresh --no-sparse or run `git sparse-checkout disable` to expand it.")
		} else if len(requestedSparse) > 0 && !util.SparsePathsEqual(requestedSparse, result.SparsePaths) {
			fmt.Fprintf(&b, "\nNote: requested --sparse-paths (%s) was not applied because the existing checkout was kept; re-run with --fresh or run `git sparse-checkout add/set` to adjust it.",
				strings.Join(requestedSparse, ", "))
		}
	}
	return b.String()
}

func repoCheckoutOutcome(repoURL string, result repoCheckoutResult) string {
	if result.Kept == "" {
		return fmt.Sprintf("Checked out %s → %s (branch: %s)", repoURL, result.Path, result.BranchName)
	}
	branch := result.BranchName
	if branch == "" {
		branch = "detached HEAD"
	}
	if result.Kept == "task_branch" {
		branch += ", this task's branch"
	}
	untouched := "nothing was reset, cleaned, or switched; only remote refs were fetched."
	if result.FetchError != "" || result.RefreshSkipped {
		// The fetch warning or refresh notice that follows says the remote
		// refs were not updated.
		untouched = "nothing was reset, cleaned, or switched."
	}
	return fmt.Sprintf("Kept the existing checkout of %s at %s (branch: %s; %d uncommitted file%s, %d unpushed commit%s): %s\n"+
		"To discard its uncommitted changes and untracked files and start over on a new branch from the latest default branch (or --ref), "+
		"re-run with --fresh; commits stay on the old branch, but push any you still need first.",
		repoURL, result.Path, branch,
		result.UncommittedFiles, pluralS(result.UncommittedFiles),
		result.UnpushedCommits, pluralS(result.UnpushedCommits),
		untouched)
}

// repoCheckoutFetchWarning flags a checkout made from the daemon's cached copy
// because fetching the remote failed. Without it the checkout reads as current
// while its branches may be behind the remote.
func repoCheckoutFetchWarning(result repoCheckoutResult) string {
	if result.FetchError == "" {
		return ""
	}
	return "\nWarning: fetching the remote failed, so this checkout comes from the cached copy and may be behind the remote. " +
		"Compare its commit with the remote before relying on it.\n" +
		"Fetch error: " + result.FetchError
}

// repoCheckoutBusyError explains why checkout stopped after the daemon reported
// the repository busy. Running out of time means another checkout held the
// repository too long, not that the daemon is unreachable; any other ending is
// the caller's cancellation.
func repoCheckoutBusyError(ctx context.Context, waited time.Duration) error {
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return context.Cause(ctx)
	}
	return fmt.Errorf("repository checkout timed out after %s: the repository was busy with another checkout; retry after that checkout finishes", waited.Round(time.Second))
}

func repoCheckoutRetryDelay(value string, now time.Time) time.Duration {
	const (
		defaultDelay = time.Second
		maxDelay     = 30 * time.Second
	)
	value = strings.TrimSpace(value)
	if seconds, err := strconv.Atoi(value); err == nil && seconds >= 0 {
		return min(time.Duration(seconds)*time.Second, maxDelay)
	}
	if retryAt, err := http.ParseTime(value); err == nil {
		return min(max(retryAt.Sub(now), time.Duration(0)), maxDelay)
	}
	return defaultDelay
}
