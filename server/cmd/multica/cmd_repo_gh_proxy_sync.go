package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon"
)

const ghProxyPRViewJSONFields = "number,title,body,state,isDraft,url,headRefName,headRefOid,author,createdAt,updatedAt,mergedAt,closedAt,additions,deletions,changedFiles,mergeable,mergeStateStatus,statusCheckRollup"

// preResolveCurrentBranchPR resolves the current branch's PR number and repo
// BEFORE an implicit current-branch mutation (`gh pr ready`, `gh pr merge
// --delete-branch`, `gh pr edit`, `gh pr close`, `gh pr reopen`) executes, so
// post-command readback keeps a concrete PR selector even if the command
// deletes or switches the branch.
func preResolveCurrentBranchPR(realGH string, cmdEnv []string, cwd string, info *ghInvocationInfo) {
	if info == nil || info.TargetPRSelector != "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	// Omit -R intentionally: `gh pr view -R ...` without a selector fails with
	// "argument required when using the --repo flag".
	viewCmd := exec.CommandContext(ctx, realGH, "pr", "view", "--json", "number,url")
	viewCmd.Env = cmdEnv
	if cwd != "" {
		viewCmd.Dir = cwd
	}
	raw, err := viewCmd.Output()
	if err != nil || len(raw) == 0 {
		return
	}
	var payload struct {
		Number int    `json:"number"`
		URL    string `json:"url"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return
	}
	if payload.Number > 0 {
		info.TargetPRNumber = payload.Number
		info.TargetPRSelector = strconv.Itoa(payload.Number)
	}
	if m := ghPRURLPattern.FindStringSubmatch(payload.URL); len(m) == 4 {
		info.RepoURL = fmt.Sprintf("https://github.com/%s/%s", strings.ToLower(m[1]), strings.ToLower(m[2]))
		if info.TargetPRSelector == "" {
			if n, convErr := strconv.Atoi(m[3]); convErr == nil && n > 0 {
				info.TargetPRNumber = n
				info.TargetPRSelector = strconv.Itoa(n)
			}
		}
	}
}

// syncObservedGHPR best-effort fetches the mutated PR's current metadata via
// `gh pr view --json` and pushes it to the local daemon's /repo/gh-sync-pr
// endpoint so non-App repositories show up immediately in the issue PR sidebar.
func syncObservedGHPR(realGH string, cmdEnv []string, cwd string, info ghInvocationInfo, stdoutText, daemonPort, taskToken string) {
	owner, repo, selector := resolveObservedPRTarget(info, stdoutText)
	viewArgs := []string{"pr", "view"}
	if selector != "" {
		viewArgs = append(viewArgs, selector)
		// Only pass -R when a selector (PR number or branch) is present:
		// real `gh` rejects `gh pr view -R owner/repo` without a selector.
		if owner != "" && repo != "" {
			viewArgs = append(viewArgs, "-R", owner+"/"+repo)
		}
	}
	viewArgs = append(viewArgs, "--json", ghProxyPRViewJSONFields)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	viewCmd := exec.CommandContext(ctx, realGH, viewArgs...)
	viewCmd.Env = cmdEnv
	if cwd != "" {
		viewCmd.Dir = cwd
	}
	raw, err := viewCmd.Output()
	if err != nil || len(raw) == 0 {
		return
	}

	item, ok := daemon.ParseGHPRViewJSON(raw, owner, repo)
	if !ok {
		return
	}
	payload, err := json.Marshal(item)
	if err != nil {
		return
	}
	postCtx, postCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer postCancel()
	endpoint := fmt.Sprintf("http://127.0.0.1:%s/repo/gh-sync-pr", daemonPort)
	req, err := http.NewRequestWithContext(postCtx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+taskToken)
	req.Header.Set("Content-Type", "application/json")
	res, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		return
	}
	_ = res.Body.Close()
}

// resolveObservedPRTarget shares the unified target resolver from
// classifyGHInvocation so comment/body text containing links to other PRs can
// never hijack which PR gets synced, while preserving PR numbers AND explicit
// branch selectors (such as `gh pr edit feature/update` or `gh pr reopen
// feature/update -R acme/widget`). Only `gh pr create` extracts the created PR
// URL from stdout.
func resolveObservedPRTarget(info ghInvocationInfo, stdoutText string) (owner, repo, selector string) {
	if info.PRSubcommand == "create" {
		matches := ghPRURLPattern.FindAllStringSubmatch(stdoutText, -1)
		if len(matches) > 0 {
			last := matches[len(matches)-1]
			if n, err := strconv.Atoi(last[3]); err == nil && n > 0 {
				return last[1], last[2], strconv.Itoa(n)
			}
		}
	}
	if u := extractGitHubRepoURL(info.RepoURL); u != "" {
		parts := strings.Split(strings.TrimPrefix(u, "https://github.com/"), "/")
		if len(parts) == 2 {
			owner, repo = parts[0], parts[1]
		}
	}
	selector = strings.TrimSpace(info.TargetPRSelector)
	if selector == "" && info.TargetPRNumber > 0 {
		selector = strconv.Itoa(info.TargetPRNumber)
	}
	return owner, repo, selector
}
