package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func initTempGitRepo(t *testing.T, remoteURL string) string {
	t.Helper()
	dir := t.TempDir()
	cmd := exec.Command("git", "init", "-q", dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v (%s)", err, out)
	}
	cmd = exec.Command("git", "-C", dir, "remote", "add", "origin", remoteURL)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git remote add: %v (%s)", err, out)
	}
	return dir
}

func TestClassifyGHInvocation(t *testing.T) {
	repoADir := initTempGitRepo(t, "https://github.com/org/repo-a.git")

	cases := []struct {
		name      string
		args      []string
		envGHRepo string
		cwd       string
		wantRepo  string
		wantOp    string
		wantPRMut bool
		wantPRNum int
	}{
		{
			name:      "pr create with explicit -R overrides GH_REPO and cwd",
			args:      []string{"pr", "create", "-R", "multica-ai/multica", "--title", "Fix"},
			envGHRepo: "org/repo-b",
			cwd:       repoADir,
			wantRepo:  "https://github.com/multica-ai/multica",
			wantOp:    "repo",
			wantPRMut: true,
		},
		{
			name:      "GH_REPO overrides cwd git remote",
			args:      []string{"pr", "view", "12"},
			envGHRepo: "org/repo-b",
			cwd:       repoADir,
			wantRepo:  "https://github.com/org/repo-b",
			wantOp:    "repo",
			wantPRMut: false,
			wantPRNum: 12,
		},
		{
			name:      "pr merge -m with URL treats -m as boolean merge strategy",
			args:      []string{"pr", "merge", "-m", "https://github.com/org/repo-b/pull/73"},
			cwd:       repoADir,
			wantRepo:  "https://github.com/org/repo-b",
			wantOp:    "repo",
			wantPRMut: true,
			wantPRNum: 73,
		},
		{
			name:      "pr view -c with URL treats -c as boolean comments flag",
			args:      []string{"pr", "view", "-c", "https://github.com/org/repo-b/pull/73"},
			cwd:       repoADir,
			wantRepo:  "https://github.com/org/repo-b",
			wantOp:    "repo",
			wantPRMut: false,
			wantPRNum: 73,
		},
		{
			name:      "pr merge -s -d 73 preserves PR number",
			args:      []string{"pr", "merge", "-s", "-d", "73"},
			cwd:       repoADir,
			wantRepo:  "https://github.com/org/repo-a",
			wantOp:    "repo",
			wantPRMut: true,
			wantPRNum: 73,
		},
		{
			name:      "pr merge -r 73 treats -r as boolean rebase flag",
			args:      []string{"pr", "merge", "-r", "73"},
			cwd:       repoADir,
			wantRepo:  "https://github.com/org/repo-a",
			wantOp:    "repo",
			wantPRMut: true,
			wantPRNum: 73,
		},
		{
			name:      "attached short -Rowner/repo overrides cwd",
			args:      []string{"pr", "view", "-Rorg/repo-b", "73"},
			cwd:       repoADir,
			wantRepo:  "https://github.com/org/repo-b",
			wantOp:    "repo",
			wantPRMut: false,
			wantPRNum: 73,
		},
		{
			name:      "pr merge with attached -R and boolean short flags",
			args:      []string{"pr", "merge", "-Rorg/repo-b", "-s", "-d", "73"},
			cwd:       repoADir,
			wantRepo:  "https://github.com/org/repo-b",
			wantOp:    "repo",
			wantPRMut: true,
			wantPRNum: 73,
		},
		{
			name:      "pr close comment referencing another repo PR does not hijack target",
			args:      []string{"pr", "close", "12", "-c", "superseded by https://github.com/org/repo-b/pull/29"},
			cwd:       repoADir,
			wantRepo:  "https://github.com/org/repo-a",
			wantOp:    "repo",
			wantPRMut: true,
			wantPRNum: 12,
		},
		{
			name:      "pr create body referencing another repo URL does not hijack target",
			args:      []string{"pr", "create", "--title", "Fix", "--body", "Follow-up to https://github.com/org/repo-b/pull/29"},
			cwd:       repoADir,
			wantRepo:  "https://github.com/org/repo-a",
			wantOp:    "repo",
			wantPRMut: true,
		},
		{
			name:      "pr view by URL overrides GH_REPO and cwd",
			args:      []string{"pr", "view", "https://github.com/n8n-io/n8n/pull/99"},
			envGHRepo: "org/repo-b",
			cwd:       repoADir,
			wantRepo:  "https://github.com/n8n-io/n8n",
			wantOp:    "repo",
			wantPRMut: false,
			wantPRNum: 99,
		},
		{
			name:      "pr merge marks mutating",
			args:      []string{"pr", "merge", "12", "--repo=Acme/App", "--squash"},
			cwd:       repoADir,
			wantRepo:  "https://github.com/acme/app",
			wantOp:    "repo",
			wantPRMut: true,
			wantPRNum: 12,
		},
		{
			name:     "repo create is host_only",
			args:     []string{"repo", "create", "my-org/new-repo", "--private"},
			wantRepo: "",
			wantOp:   "host_only",
		},
		{
			name:     "secret set is host_only",
			args:     []string{"secret", "set", "API_KEY", "-R", "multica-ai/multica"},
			wantRepo: "https://github.com/multica-ai/multica",
			wantOp:   "host_only",
		},
		{
			name:     "api branch protection is host_only",
			args:     []string{"api", "-X", "PUT", "repos/multica-ai/multica/branches/main/protection"},
			wantRepo: "https://github.com/multica-ai/multica",
			wantOp:   "host_only",
		},
		{
			name:     "api pulls is standard repo op",
			args:     []string{"api", "repos/multica-ai/multica/pulls"},
			wantRepo: "https://github.com/multica-ai/multica",
			wantOp:   "repo",
		},
		{
			name:     "api /user/repos is host_only",
			args:     []string{"api", "-X", "POST", "/user/repos"},
			wantRepo: "",
			wantOp:   "host_only",
		},
		{
			name:     "api PATCH repo settings is host_only",
			args:     []string{"api", "--method=PATCH", "repos/multica-ai/multica"},
			wantRepo: "https://github.com/multica-ai/multica",
			wantOp:   "host_only",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyGHInvocation(tc.args, tc.envGHRepo, tc.cwd)
			if got.RepoURL != tc.wantRepo {
				t.Errorf("RepoURL = %q, want %q", got.RepoURL, tc.wantRepo)
			}
			if got.OperationKind != tc.wantOp {
				t.Errorf("OperationKind = %q, want %q", got.OperationKind, tc.wantOp)
			}
			if got.PRMutating != tc.wantPRMut {
				t.Errorf("PRMutating = %v, want %v", got.PRMutating, tc.wantPRMut)
			}
			if tc.wantPRNum > 0 && got.TargetPRNumber != tc.wantPRNum {
				t.Errorf("TargetPRNumber = %d, want %d", got.TargetPRNumber, tc.wantPRNum)
			}
		})
	}
}

func TestResolveObservedPRTarget(t *testing.T) {
	// gh pr create uses the created URL printed on stdout.
	createInfo := classifyGHInvocation([]string{"pr", "create", "--title", "Fix"}, "", "")
	owner, repo, selector := resolveObservedPRTarget(createInfo, "Creating pull request...\nhttps://github.com/n8n-io/n8n/pull/456\n")
	if owner != "n8n-io" || repo != "n8n" || selector != "456" {
		t.Fatalf("got (%q, %q, %q), want (n8n-io, n8n, 456)", owner, repo, selector)
	}

	// gh pr close with a comment referencing another repo's PR must sync the
	// closed PR (org/repo-a#12), NOT the referenced PR (org/repo-b#29).
	repoADir := initTempGitRepo(t, "https://github.com/org/repo-a.git")
	closeInfo := classifyGHInvocation([]string{"pr", "close", "12", "-c", "superseded by https://github.com/org/repo-b/pull/29"}, "", repoADir)
	owner, repo, selector = resolveObservedPRTarget(closeInfo, "superseded by https://github.com/org/repo-b/pull/29\n")
	if owner != "org" || repo != "repo-a" || selector != "12" {
		t.Fatalf("got (%q, %q, %q), want (org, repo-a, 12)", owner, repo, selector)
	}

	// gh pr merge with boolean short flags (-m / -s -d) and attached -R resolves the exact same target for sync.
	mergeURLInfo := classifyGHInvocation([]string{"pr", "merge", "-m", "https://github.com/org/repo-b/pull/73"}, "", repoADir)
	owner, repo, selector = resolveObservedPRTarget(mergeURLInfo, "")
	if owner != "org" || repo != "repo-b" || selector != "73" {
		t.Fatalf("pr merge -m URL got (%q, %q, %q), want (org, repo-b, 73)", owner, repo, selector)
	}
	mergeShortInfo := classifyGHInvocation([]string{"pr", "merge", "-Rorg/repo-b", "-s", "-d", "73"}, "", repoADir)
	owner, repo, selector = resolveObservedPRTarget(mergeShortInfo, "")
	if owner != "org" || repo != "repo-b" || selector != "73" {
		t.Fatalf("pr merge -Rorg/repo-b -s -d 73 got (%q, %q, %q), want (org, repo-b, 73)", owner, repo, selector)
	}

	// gh pr merge with explicit repo flag uses unified target resolution.
	mergeInfo := classifyGHInvocation([]string{"pr", "merge", "#78", "-R", "acme/demo", "--squash"}, "", "")
	owner, repo, selector = resolveObservedPRTarget(mergeInfo, "")
	if owner != "acme" || repo != "demo" || selector != "78" {
		t.Fatalf("got (%q, %q, %q), want (acme, demo, 78)", owner, repo, selector)
	}
}

func TestSyncObservedGHPR_PreservesBranchSelectorsAndCurrentBranch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix fake gh script")
	}
	dir := initTempGitRepo(t, "https://github.com/acme/widget.git")
	fixture := filepath.Join(dir, "fake-gh")
	record := filepath.Join(dir, "requested-args")
	if err := os.WriteFile(fixture, []byte("#!/bin/sh\necho \"$@\" > \"$RECORD\"\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name     string
		selector string
		args     []string
	}{
		{"edit-number", "73", []string{"pr", "edit", "73", "--title", "TEST-1"}},
		{"edit-branch", "feature/update", []string{"pr", "edit", "feature/update", "--title", "TEST-1"}},
		{"ready-current", "", []string{"pr", "ready"}},
		{"reopen-branch", "feature/update", []string{"pr", "reopen", "feature/update", "-R", "acme/widget"}},
		{"reopen-url", "73", []string{"pr", "reopen", "https://github.com/acme/widget/pull/73"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_ = os.Remove(record)
			info := classifyGHInvocation(tc.args, "", dir)
			if !info.PRMutating {
				t.Fatal("expected PRMutating=true")
			}
			syncObservedGHPR(fixture, []string{"RECORD=" + record}, dir, info, "", "0", "fake")
			raw, err := os.ReadFile(record)
			if err != nil {
				t.Fatalf("read recorded args: %v", err)
			}
			prefix, _, _ := strings.Cut(string(raw), " --json ")
			if tc.selector != "" && !strings.Contains(" "+prefix+" ", " "+tc.selector+" ") {
				t.Fatalf("selector %q missing from %q", tc.selector, prefix)
			}
			if strings.HasPrefix(prefix, "pr view -R ") {
				t.Fatalf("gh rejects `pr view -R` without a selector: got %q", prefix)
			}
		})
	}

	// Pre-resolving an implicit current-branch mutation captures the PR number
	// before the mutating command runs so post-command sync keeps `73 -R acme/widget`.
	preResolveGH := filepath.Join(dir, "pre-resolve-gh")
	if err := os.WriteFile(preResolveGH, []byte("#!/bin/sh\necho '{\"number\":73,\"url\":\"https://github.com/acme/widget/pull/73\"}'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	readyInfo := classifyGHInvocation([]string{"pr", "ready"}, "", dir)
	preResolveCurrentBranchPR(preResolveGH, os.Environ(), dir, &readyInfo)
	if readyInfo.TargetPRSelector != "73" || readyInfo.RepoURL != "https://github.com/acme/widget" {
		t.Fatalf("preResolveCurrentBranchPR = %+v, want selector=73 repo=https://github.com/acme/widget", readyInfo)
	}
}

func TestBuildGHEnv_BotHostFallbackAndExplicitHost(t *testing.T) {
	isolated := "/ws/.multica-shims/empty-gh-config"
	hostCustom := "/Users/alice/.config/gh-custom"

	baseBot := []string{
		"PATH=/usr/bin",
		"GH_TOKEN=old_token",
		"GITHUB_TOKEN=old_gh_token",
		"GH_CONFIG_DIR=" + isolated,
		"MULTICA_ISOLATED_GH_CONFIG_DIR=" + isolated,
		"MULTICA_HOST_GH_CONFIG_DIR=" + hostCustom,
	}

	// Bot mode injects fresh bot token and preserves GH_CONFIG_DIR isolation.
	botEnv := envSliceToMap(buildGHEnv(baseBot, ghProxyAuthResponse{Mode: "bot", Token: "ghs_fresh"}))
	if botEnv["GH_TOKEN"] != "ghs_fresh" {
		t.Fatalf("bot GH_TOKEN = %q, want ghs_fresh", botEnv["GH_TOKEN"])
	}
	if _, hasOld := botEnv["GITHUB_TOKEN"]; hasOld {
		t.Fatal("expected GITHUB_TOKEN stripped in bot mode")
	}
	if botEnv["GH_CONFIG_DIR"] != isolated {
		t.Fatalf("bot GH_CONFIG_DIR = %q, want %q", botEnv["GH_CONFIG_DIR"], isolated)
	}

	// host_fallback restores host GH_CONFIG_DIR (dropping isolated dir).
	fbEnv := envSliceToMap(buildGHEnv(baseBot, ghProxyAuthResponse{Mode: "host_fallback"}))
	if fbEnv["GH_CONFIG_DIR"] != hostCustom {
		t.Fatalf("host_fallback GH_CONFIG_DIR = %q, want %q", fbEnv["GH_CONFIG_DIR"], hostCustom)
	}

	// Explicit host compatibility mode preserves user's custom GH_CONFIG_DIR
	// when daemon did not isolate it.
	baseHost := []string{
		"PATH=/usr/bin",
		"GH_CONFIG_DIR=" + hostCustom,
	}
	hostEnv := envSliceToMap(buildGHEnv(baseHost, ghProxyAuthResponse{Mode: "host"}))
	if hostEnv["GH_CONFIG_DIR"] != hostCustom {
		t.Fatalf("explicit host GH_CONFIG_DIR = %q, want %q", hostEnv["GH_CONFIG_DIR"], hostCustom)
	}
}

func TestHelperProcessGHProxy(t *testing.T) {
	if os.Getenv("GO_WANT_GH_PROXY_HELPER") != "1" {
		return
	}
	os.Setenv("MULTICA_DAEMON_PORT", os.Getenv("TEST_GH_PROXY_DAEMON_PORT"))
	os.Setenv("MULTICA_TOKEN", os.Getenv("TEST_GH_PROXY_TOKEN"))
	os.Setenv("MULTICA_REAL_GH_PATH", os.Getenv("TEST_GH_PROXY_REAL_GH"))
	if err := runRepoGHProxy(nil, []string{"pr", "list"}); err != nil {
		os.Exit(2)
	}
	os.Exit(0)
}

func TestRequestDaemonGHAuth_FailsClosedOn401(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)

	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")
	if _, err := requestDaemonGHAuth(port, "expired-token", ghProxyAuthRequest{RepoURL: "https://github.com/org/repo"}); err == nil {
		t.Fatal("expected error when daemon returns 401")
	}

	// Verify end-to-end via subprocess that real `gh` is NEVER executed on 401.
	if runtime.GOOS == "windows" {
		return
	}
	tmp := t.TempDir()
	marker := filepath.Join(tmp, "real-gh-ran")
	fakeGH := filepath.Join(tmp, "gh")
	if err := os.WriteFile(fakeGH, []byte("#!/bin/sh\necho ran > \""+marker+"\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcessGHProxy$")
	cmd.Env = append(os.Environ(),
		"GO_WANT_GH_PROXY_HELPER=1",
		"TEST_GH_PROXY_REAL_GH="+fakeGH,
		"TEST_GH_PROXY_DAEMON_PORT="+port,
		"TEST_GH_PROXY_TOKEN=expired-token",
	)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected non-zero exit on daemon 401, got 0 (out=%s)", out)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatalf("real gh was invoked despite daemon 401 (out=%s)", out)
	}
}

func envSliceToMap(env []string) map[string]string {
	m := make(map[string]string, len(env))
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		m[k] = v
	}
	return m
}
