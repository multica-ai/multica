package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

var repoGHProxyCmd = &cobra.Command{
	Use:                "gh-proxy",
	Short:              "Internal proxy for task gh CLI authentication and PR sync",
	Hidden:             true,
	DisableFlagParsing: true,
	RunE:               runRepoGHProxy,
}

type ghProxyAuthRequest struct {
	RepoURL       string `json:"repo_url,omitempty"`
	OperationKind string `json:"operation_kind,omitempty"`
}

type ghProxyAuthResponse struct {
	Mode   string `json:"mode"`
	Token  string `json:"token,omitempty"`
	Reason string `json:"reason,omitempty"`
}

type ghInvocationInfo struct {
	RepoURL       string
	OperationKind string // "repo" | "host_only"
	PRMutating    bool
}

var ghPRURLPattern = regexp.MustCompile(`https?://github\.com/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)/pull/(\d+)`)

func runRepoGHProxy(_ *cobra.Command, args []string) error {
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	realGH := resolveRealGHExecutable()
	if realGH == "" {
		return fmt.Errorf("gh executable not found in PATH")
	}

	cwd, _ := os.Getwd()
	info := classifyGHInvocation(args, cwd)

	daemonPort := strings.TrimSpace(os.Getenv("MULTICA_DAEMON_PORT"))
	taskToken := strings.TrimSpace(os.Getenv("MULTICA_TOKEN"))

	authResp := ghProxyAuthResponse{Mode: "host"}
	if daemonPort != "" && taskToken != "" {
		resp, err := requestDaemonGHAuth(daemonPort, taskToken, ghProxyAuthRequest{
			RepoURL:       info.RepoURL,
			OperationKind: info.OperationKind,
		})
		if err != nil {
			// If the daemon rejected the task token or cannot be reached while
			// GH_CONFIG_DIR was isolated, fail safely rather than silently
			// bypassing policy.
			if strings.TrimSpace(os.Getenv("GH_CONFIG_DIR")) != "" {
				fmt.Fprintf(os.Stderr, "[multica] gh auth error: %v\n", err)
				os.Exit(1)
			}
		} else {
			authResp = resp
		}
	}

	if authResp.Mode == "blocked" {
		reason := authResp.Reason
		if reason == "" {
			reason = "operation is not permitted in this task context"
		}
		fmt.Fprintf(os.Stderr, "[multica] gh blocked: %s\n", reason)
		os.Exit(1)
	}
	if authResp.Mode == "host_fallback" && authResp.Reason != "" {
		fmt.Fprintf(os.Stderr, "[multica] Using local gh identity (%s)\n", authResp.Reason)
	}

	cmdEnv := buildGHEnv(os.Environ(), authResp)
	execCmd := exec.Command(realGH, args...)
	execCmd.Env = cmdEnv
	execCmd.Stdin = os.Stdin
	execCmd.Stderr = os.Stderr

	var stdoutBuf bytes.Buffer
	if info.PRMutating && daemonPort != "" && taskToken != "" {
		execCmd.Stdout = io.MultiWriter(os.Stdout, &stdoutBuf)
	} else {
		execCmd.Stdout = os.Stdout
	}

	runErr := execCmd.Run()
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			os.Exit(exitErr.ExitCode())
		}
		return runErr
	}

	// Best-effort instant PR sync for non-App (or host-mode) PR mutations so
	// the Multica issue PR sidebar reflects newly created/updated/merged PRs
	// immediately without waiting for a polling tick (#8111).
	if info.PRMutating && daemonPort != "" && taskToken != "" {
		syncObservedGHPR(realGH, cmdEnv, cwd, info.RepoURL, args, stdoutBuf.String(), daemonPort, taskToken)
	}
	return nil
}

func resolveRealGHExecutable() string {
	if explicit := strings.TrimSpace(os.Getenv("MULTICA_REAL_GH_PATH")); explicit != "" {
		if info, err := os.Stat(explicit); err == nil && !info.IsDir() {
			return explicit
		}
	}
	rawPath := os.Getenv("PATH")
	names := []string{"gh"}
	if runtime.GOOS == "windows" {
		names = []string{"gh.exe", "gh.cmd", "gh.bat", "gh"}
	}
	for _, dir := range filepath.SplitList(rawPath) {
		if dir == "" || strings.EqualFold(filepath.Base(filepath.Clean(dir)), ".multica-shims") {
			continue
		}
		for _, name := range names {
			candidate := filepath.Join(dir, name)
			info, err := os.Stat(candidate)
			if err != nil || info.IsDir() {
				continue
			}
			if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
				continue
			}
			return candidate
		}
	}
	return ""
}

func requestDaemonGHAuth(daemonPort, taskToken string, reqBody ghProxyAuthRequest) (ghProxyAuthResponse, error) {
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return ghProxyAuthResponse{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	endpoint := fmt.Sprintf("http://127.0.0.1:%s/repo/gh-auth", daemonPort)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return ghProxyAuthResponse{}, err
	}
	req.Header.Set("Authorization", "Bearer "+taskToken)
	req.Header.Set("Content-Type", "application/json")
	res, err := (&http.Client{Timeout: 8 * time.Second}).Do(req)
	if err != nil {
		return ghProxyAuthResponse{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 4<<10))
		return ghProxyAuthResponse{}, fmt.Errorf("daemon gh-auth status %d: %s", res.StatusCode, strings.TrimSpace(string(body)))
	}
	var out ghProxyAuthResponse
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&out); err != nil {
		return ghProxyAuthResponse{}, err
	}
	return out, nil
}

func buildGHEnv(base []string, auth ghProxyAuthResponse) []string {
	out := make([]string, 0, len(base)+1)
	for _, kv := range base {
		key, _, _ := strings.Cut(kv, "=")
		upper := strings.ToUpper(key)
		if auth.Mode == "bot" && (upper == "GH_TOKEN" || upper == "GITHUB_TOKEN") {
			continue
		}
		out = append(out, kv)
	}
	if auth.Mode == "bot" && auth.Token != "" {
		out = append(out, "GH_TOKEN="+auth.Token)
	}
	return out
}

// classifyGHInvocation inspects a `gh` command line and working directory to
// determine the target GitHub repository, whether the command requires
// account/admin permissions outside a single-repo GitHub App token, and
// whether it mutates a pull request (for immediate sidebar sync).
func classifyGHInvocation(args []string, cwd string) ghInvocationInfo {
	var info ghInvocationInfo
	info.OperationKind = "repo"

	var positionals []string
	var explicitRepo string
	var apiMethod string

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positionals = append(positionals, args[i+1:]...)
			break
		}
		if arg == "-R" || arg == "--repo" {
			if i+1 < len(args) {
				explicitRepo = args[i+1]
				i++
			}
			continue
		}
		if strings.HasPrefix(arg, "--repo=") {
			explicitRepo = strings.TrimPrefix(arg, "--repo=")
			continue
		}
		if strings.HasPrefix(arg, "-R=") {
			explicitRepo = strings.TrimPrefix(arg, "-R=")
			continue
		}
		if arg == "-X" || arg == "--method" {
			if i+1 < len(args) {
				apiMethod = strings.ToUpper(strings.TrimSpace(args[i+1]))
				i++
			}
			continue
		}
		if strings.HasPrefix(arg, "--method=") {
			apiMethod = strings.ToUpper(strings.TrimSpace(strings.TrimPrefix(arg, "--method=")))
			continue
		}
		if strings.HasPrefix(arg, "-") {
			// Skip value for common short/long flags that take a parameter so
			// flag values are not mistaken for subcommands.
			if ghFlagTakesValue(arg) && i+1 < len(args) {
				if repoFromURL := extractGitHubRepoURL(args[i+1]); repoFromURL != "" && explicitRepo == "" {
					explicitRepo = repoFromURL
				}
				i++
			}
			continue
		}
		if repoFromURL := extractGitHubRepoURL(arg); repoFromURL != "" && explicitRepo == "" {
			explicitRepo = repoFromURL
		}
		positionals = append(positionals, arg)
	}

	var topCmd, subCmd string
	if len(positionals) >= 1 {
		topCmd = strings.ToLower(positionals[0])
	}
	if len(positionals) >= 2 {
		subCmd = strings.ToLower(positionals[1])
	}

	switch topCmd {
	case "secret", "variable", "ssh-key", "gpg-key", "auth", "config", "gist", "org", "codespace", "extension", "project", "copilot", "ruleset":
		info.OperationKind = "host_only"
	case "repo":
		switch subCmd {
		case "create", "delete", "rename", "fork", "archive", "unarchive", "edit", "deploy-key", "set-default", "sync", "autolink", "gitignore", "license":
			info.OperationKind = "host_only"
		case "view", "clone", "list":
			if len(positionals) >= 3 && explicitRepo == "" {
				if u := normalizeGHRepoSpec(positionals[2]); u != "" {
					explicitRepo = u
				}
			}
		}
	case "api":
		if len(positionals) >= 2 {
			apiPath := strings.TrimSpace(positionals[1])
			if u := extractGitHubRepoFromAPIPath(apiPath); u != "" && explicitRepo == "" {
				explicitRepo = u
			}
			if isHostOnlyGitHubAPIPath(apiPath, apiMethod) {
				info.OperationKind = "host_only"
			}
		}
	case "pr":
		switch subCmd {
		case "create", "edit", "merge", "close", "reopen", "ready":
			info.PRMutating = true
		}
	}

	if normalized := normalizeGHRepoSpec(explicitRepo); normalized != "" {
		info.RepoURL = normalized
	} else if cwd != "" {
		info.RepoURL = detectGitHubRepoFromDir(cwd)
	}
	return info
}

func ghFlagTakesValue(flag string) bool {
	if strings.Contains(flag, "=") {
		return false
	}
	switch flag {
	case "-t", "--title", "-b", "--body", "-F", "--body-file", "-B", "--base", "-H", "--head",
		"-l", "--label", "-a", "--assignee", "-r", "--reviewer", "-m", "--milestone", "-p", "--project",
		"-f", "--field", "--raw-field", "--header", "--input", "--jq", "--template", "--json", "--hostname",
		"-L", "--limit", "-S", "--search", "--state", "--author", "-e", "--env", "-o", "--org":
		return true
	}
	return false
}

func normalizeGHRepoSpec(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if u := extractGitHubRepoURL(s); u != "" {
		return u
	}
	s = strings.TrimPrefix(s, "github.com/")
	s = strings.TrimSuffix(strings.TrimSuffix(s, "/"), ".git")
	parts := strings.Split(s, "/")
	if len(parts) == 2 && isSafeGitHubSlug(parts[0]) && isSafeGitHubSlug(parts[1]) {
		return fmt.Sprintf("https://github.com/%s/%s", strings.ToLower(parts[0]), strings.ToLower(parts[1]))
	}
	return ""
}

func extractGitHubRepoURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "git@github.com:") {
		rest := strings.TrimPrefix(s, "git@github.com:")
		rest = strings.TrimSuffix(strings.TrimSuffix(rest, "/"), ".git")
		parts := strings.Split(rest, "/")
		if len(parts) >= 2 && isSafeGitHubSlug(parts[0]) && isSafeGitHubSlug(parts[1]) {
			return fmt.Sprintf("https://github.com/%s/%s", strings.ToLower(parts[0]), strings.ToLower(parts[1]))
		}
		return ""
	}
	parsed, err := url.Parse(s)
	if err != nil || !strings.EqualFold(parsed.Hostname(), "github.com") {
		return ""
	}
	cleanPath := strings.TrimPrefix(parsed.Path, "/")
	parts := strings.Split(cleanPath, "/")
	if len(parts) < 2 {
		return ""
	}
	owner := parts[0]
	repo := strings.TrimSuffix(parts[1], ".git")
	if isSafeGitHubSlug(owner) && isSafeGitHubSlug(repo) {
		return fmt.Sprintf("https://github.com/%s/%s", strings.ToLower(owner), strings.ToLower(repo))
	}
	return ""
}

func extractGitHubRepoFromAPIPath(rawPath string) string {
	p := strings.TrimPrefix(strings.TrimSpace(rawPath), "/")
	if idx := strings.IndexByte(p, '?'); idx >= 0 {
		p = p[:idx]
	}
	if !strings.HasPrefix(strings.ToLower(p), "repos/") {
		return ""
	}
	parts := strings.Split(p, "/")
	if len(parts) < 3 {
		return ""
	}
	owner, repo := parts[1], parts[2]
	// Placeholders like repos/{owner}/{repo} defer to cwd git remote.
	if strings.HasPrefix(owner, "{") || strings.HasPrefix(owner, ":") ||
		strings.HasPrefix(repo, "{") || strings.HasPrefix(repo, ":") {
		return ""
	}
	if isSafeGitHubSlug(owner) && isSafeGitHubSlug(repo) {
		return fmt.Sprintf("https://github.com/%s/%s", strings.ToLower(owner), strings.ToLower(repo))
	}
	return ""
}

func isHostOnlyGitHubAPIPath(rawPath, method string) bool {
	p := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(rawPath), "/"))
	if idx := strings.IndexByte(p, '?'); idx >= 0 {
		p = p[:idx]
	}
	if p == "" {
		return false
	}
	if p == "user" || strings.HasPrefix(p, "user/") || p == "orgs" || strings.HasPrefix(p, "orgs/") {
		return true
	}
	if strings.HasPrefix(p, "repos/") {
		parts := strings.Split(p, "/")
		// PATCH/DELETE on /repos/{owner}/{repo} edits or deletes repo settings.
		if len(parts) == 3 && (method == http.MethodPatch || method == http.MethodDelete) {
			return true
		}
		if len(parts) >= 4 {
			switch parts[3] {
			case "rulesets", "environments", "hooks", "keys", "collaborators", "teams", "transfer", "pages", "forks", "autolinks":
				return true
			case "branches":
				if len(parts) >= 6 && parts[5] == "protection" {
					return true
				}
			case "actions":
				if len(parts) >= 5 && (parts[4] == "secrets" || parts[4] == "variables" || parts[4] == "permissions") {
					return true
				}
			case "dependabot", "codespaces":
				if len(parts) >= 5 && parts[4] == "secrets" {
					return true
				}
			}
		}
	}
	return false
}

func isSafeGitHubSlug(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			continue
		}
		return false
	}
	return true
}

func detectGitHubRepoFromDir(cwd string) string {
	for _, remote := range []string{"origin", "upstream"} {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		cmd := exec.CommandContext(ctx, "git", "-C", cwd, "remote", "get-url", remote)
		out, err := cmd.Output()
		cancel()
		if err != nil {
			continue
		}
		if u := extractGitHubRepoURL(strings.TrimSpace(string(out))); u != "" {
			return u
		}
	}
	return ""
}
