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
func syncObservedGHPR(realGH string, cmdEnv []string, cwd, repoURL string, args []string, stdoutText, daemonPort, taskToken string) {
	owner, repo, number := extractPRTarget(stdoutText, args, repoURL)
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

func extractPRTarget(stdoutText string, args []string, repoURL string) (owner, repo string, number int) {
	// 1. Check stdout first (`gh pr create` prints the canonical PR URL).
	if m := ghPRURLPattern.FindStringSubmatch(stdoutText); len(m) == 4 {
		if n, err := strconv.Atoi(m[3]); err == nil && n > 0 {
			return m[1], m[2], n
		}
	}
	// 2. Check command args for a PR URL or explicit PR number.
	for _, arg := range args {
		if m := ghPRURLPattern.FindStringSubmatch(arg); len(m) == 4 {
			if n, err := strconv.Atoi(m[3]); err == nil && n > 0 {
				return m[1], m[2], n
			}
		}
	}
	if u := extractGitHubRepoURL(repoURL); u != "" {
		parts := strings.Split(strings.TrimPrefix(u, "https://github.com/"), "/")
		if len(parts) == 2 {
			owner, repo = parts[0], parts[1]
		}
	}
	// Look for positional PR number after `pr <subcmd>`.
	seenSub := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if strings.HasPrefix(arg, "-") {
			if ghFlagTakesValue(arg) && i+1 < len(args) {
				i++
			}
			continue
		}
		if !seenSub {
			if strings.EqualFold(arg, "pr") {
				continue
			}
			seenSub = true
			continue
		}
		if n, err := strconv.Atoi(strings.TrimPrefix(arg, "#")); err == nil && n > 0 {
			number = n
			break
		}
	}
	return owner, repo, number
}
