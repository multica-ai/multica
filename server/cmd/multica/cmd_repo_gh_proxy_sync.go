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

// syncObservedGHPR best-effort fetches the mutated PR's current metadata via
// `gh pr view --json` and pushes it to the local daemon's /repo/gh-sync-pr
// endpoint so non-App repositories show up immediately in the issue PR sidebar.
func syncObservedGHPR(realGH string, cmdEnv []string, cwd string, info ghInvocationInfo, stdoutText, daemonPort, taskToken string) {
	owner, repo, number := resolveObservedPRTarget(info, stdoutText)
	viewArgs := []string{"pr", "view"}
	if number > 0 {
		viewArgs = append(viewArgs, strconv.Itoa(number))
	}
	if owner != "" && repo != "" {
		viewArgs = append(viewArgs, "-R", owner+"/"+repo)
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
// never hijack which PR gets synced. Only `gh pr create` extracts the created
// PR URL from stdout (taking the final matching URL line that `gh pr create`
// prints).
func resolveObservedPRTarget(info ghInvocationInfo, stdoutText string) (owner, repo string, number int) {
	if info.PRSubcommand == "create" {
		matches := ghPRURLPattern.FindAllStringSubmatch(stdoutText, -1)
		if len(matches) > 0 {
			last := matches[len(matches)-1]
			if n, err := strconv.Atoi(last[3]); err == nil && n > 0 {
				return last[1], last[2], n
			}
		}
	}
	if u := extractGitHubRepoURL(info.RepoURL); u != "" {
		parts := strings.Split(strings.TrimPrefix(u, "https://github.com/"), "/")
		if len(parts) == 2 {
			owner, repo = parts[0], parts[1]
		}
	}
	return owner, repo, info.TargetPRNumber
}
