package execenv

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/runtimeapps"
)

// platformSkillFixture is the built-in every issue brief expects to be able to
// point at. The pointer is resolved from the task's actual skills, so a brief
// built without it deliberately carries no pointer at all.
func platformSkillFixture() SkillContextForEnv {
	return SkillContextForEnv{
		Name:        "multica-platform",
		BuiltinName: "multica-platform",
		Content:     "---\nname: multica-platform\n---\n\nbody",
	}
}

// TestWriteRuntimeConfigFile checks the exact bytes around the managed block:
// user content stays as it was, one block exists after any number of writes,
// and the separator has a fixed width, which cleanup relies on.
func TestWriteRuntimeConfigFile(t *testing.T) {
	t.Parallel()
	const user = "# User file\n\n- rule one\n"
	oldBlock := runtimeMarkerBegin + "\nOLD BRIEF\n" + runtimeMarkerEnd + "\n"
	// User docs that show the format put an end marker before any begin marker.
	strayEnd := user + runtimeMarkerEnd + "\n\n"
	content := func(s string) *string { return &s }

	for _, tc := range []struct {
		name          string
		seed          *string // nil: the file does not exist
		before, after string
	}{
		{"missing file", nil, "", ""},
		{"empty file", content(""), runtimeManagedSeparator, ""},
		{"no trailing newline", content("rules"), "rules" + runtimeManagedSeparator, ""},
		{"user content", content(user), user + runtimeManagedSeparator, ""},
		{"many trailing newlines", content("rules\n\n\n\n"), "rules\n\n\n\n" + runtimeManagedSeparator, ""},
		{"existing block", content(user + oldBlock + "\nuser line below\n"), user, "\nuser line below\n"},
		{"stray end marker above the block", content(strayEnd + oldBlock + "user line below\n"), strayEnd, "user line below\n"},
		{"half block from a crashed write", content(user + runtimeMarkerBegin + "\nOLD BRIEF\n"), user, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "CLAUDE.md")
			if tc.seed != nil {
				if err := os.WriteFile(path, []byte(*tc.seed), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			for i := range 3 {
				if err := writeRuntimeConfigFile(path, "NEW BRIEF"); err != nil {
					t.Fatal(err)
				}
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				got := string(data)
				begin := strings.Index(got, runtimeMarkerBegin)
				end := strings.LastIndex(got, runtimeMarkerEnd+"\n")
				if begin < 0 || end < begin {
					t.Fatalf("write %d: no managed block in %q", i, got)
				}
				if before := got[:begin]; before != tc.before {
					t.Errorf("write %d: before the block = %q, want %q", i, before, tc.before)
				}
				if after := got[end+len(runtimeMarkerEnd)+1:]; after != tc.after {
					t.Errorf("write %d: after the block = %q, want %q", i, after, tc.after)
				}
				if strings.Count(got, runtimeMarkerBegin) != 1 || strings.Count(got, "NEW BRIEF") != 1 || strings.Contains(got, "OLD BRIEF") {
					t.Errorf("write %d: want one block with only the new brief, got %q", i, got)
				}
			}
		})
	}
}

// TestRuntimeConfigFilePerProvider injects and cleans up through the production
// entry points: each provider reads its own file name, and cleanup must use the
// same one or the brief stays in the user's repository.
func TestRuntimeConfigFilePerProvider(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"claude":    "CLAUDE.md",
		"codebuddy": "CODEBUDDY.md",
		"qwen":      "QWEN.md",
		"unknown":   "", // no file this runtime is known to read
	}
	// antigravity writes split rule files; runtime_config_rules_test.go covers it.
	for _, provider := range []string{
		"codex", "copilot", "opencode", "codearts", "deveco", "openclaw", "hermes", "pi", "omp", "cursor", "kimi",
		"reasonix", "dsh", "kiro", "qoder", "qoderclicn", "traecli", "grok", "qwenpaw", "droid", "amp", "mcode",
		"muse", "dim", "zeroclaw", "devin", "museapp", "zcode",
	} {
		files[provider] = "AGENTS.md"
	}
	for provider, file := range files {
		t.Run(provider, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			const user = "# User file\n"
			candidates := []string{"CLAUDE.md", "CODEBUDDY.md", "QWEN.md", "AGENTS.md"}
			for _, name := range candidates {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(user), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			read := func(name string) string {
				data, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil {
					t.Fatal(err)
				}
				return string(data)
			}

			// The brief is returned even when no file carries it, so the
			// daemon can send it inline.
			brief, err := InjectRuntimeConfig(dir, provider, TaskContextForEnv{IssueID: "issue-1"})
			if err != nil || brief == "" {
				t.Fatalf("InjectRuntimeConfig = %d bytes, %v", len(brief), err)
			}
			for _, name := range candidates {
				got := read(name)
				if name == file {
					if !strings.HasPrefix(got, user) || !strings.Contains(got, strings.TrimRight(brief, "\n")) {
						t.Errorf("%s must hold the user content and the brief, got:\n%s", name, got)
					}
				} else if got != user {
					t.Errorf("%s must not change, got:\n%s", name, got)
				}
			}
			if err := CleanupRuntimeConfig(dir, provider); err != nil {
				t.Fatal(err)
			}
			for _, name := range candidates {
				if got := read(name); got != user {
					t.Errorf("%s after cleanup = %q, want %q", name, got, user)
				}
			}
		})
	}
}

// TestRuntimeConfigRoundTripIsByteExact: a run in the user's own repository
// must leave no diff, also when a second run re-injects before the cleanup.
func TestRuntimeConfigRoundTripIsByteExact(t *testing.T) {
	t.Parallel()
	for _, seed := range []string{
		"",
		"   \n",
		"rules",
		"# Rules\n\nbody\n",
		"rules\n\n",
		"rules\n\n\n\n",
		"rule A\r\nrule B\r\n",
		"para 1\n\npara 2\n\npara 3",
		"missing", // the file does not exist
	} {
		t.Run(strconv.Quote(seed), func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			path := filepath.Join(dir, "CLAUDE.md")
			if seed != "missing" {
				if err := os.WriteFile(path, []byte(seed), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			for _, injects := range []int{1, 2, 1} {
				for range injects {
					if _, err := InjectRuntimeConfig(dir, "claude", TaskContextForEnv{IssueID: "issue-1"}); err != nil {
						t.Fatal(err)
					}
				}
				if err := CleanupRuntimeConfig(dir, "claude"); err != nil {
					t.Fatal(err)
				}
				got, err := os.ReadFile(path)
				if seed == "missing" {
					if !os.IsNotExist(err) {
						t.Fatalf("a file the run created must be removed, got %q (err %v)", got, err)
					}
				} else if err != nil || string(got) != seed {
					t.Fatalf("after %d injects and a cleanup: got %q (err %v), want %q", injects, got, err, seed)
				}
			}
		})
	}
}

// TestCleanupRuntimeConfigOfForeignState covers files that the current inject
// did not write: cleanup runs on every exit path, also after a crash or an
// upgrade from a daemon that recorded no boundary metadata.
func TestCleanupRuntimeConfigOfForeignState(t *testing.T) {
	t.Parallel()
	block := runtimeMarkerBegin + "\nbrief\n" + runtimeMarkerEnd + "\n"
	for _, tc := range []struct {
		name, content, want string
		removed             bool
	}{
		{name: "no block", content: "rules\n", want: "rules\n"},
		{name: "half block", content: "rules\n" + runtimeMarkerBegin + "\nhalf-written", want: "rules\n"},
		{name: "legacy appended block", content: "rules\n" + runtimeManagedSeparator + block, want: "rules\n"},
		{name: "legacy created file", content: block, removed: true},
	} {
		dir := t.TempDir()
		path := filepath.Join(dir, "CLAUDE.md")
		if err := os.WriteFile(path, []byte(tc.content), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := CleanupRuntimeConfig(dir, "claude"); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(path)
		if tc.removed {
			if !os.IsNotExist(err) {
				t.Errorf("%s: file must be removed, got %q (err %v)", tc.name, got, err)
			}
		} else if err != nil || string(got) != tc.want {
			t.Errorf("%s: got %q (err %v), want %q", tc.name, got, err, tc.want)
		}
	}
	if err := CleanupRuntimeConfig(t.TempDir(), "claude"); err != nil {
		t.Errorf("missing file must be a no-op, got %v", err)
	}
}

// Markdown formatters collapse the blank lines before an HTML block to one
// and drop leading blank lines entirely. lfFormatter also rewrites CRLF to LF
// (Prettier's default endOfLine); crlfFormatter keeps the file's CRLF style
// and applies it to the whole file, including the managed block.
func lfFormatter(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	for strings.Contains(s, "\n\n\n") {
		s = strings.ReplaceAll(s, "\n\n\n", "\n\n")
	}
	return strings.TrimLeft(s, "\n")
}

func crlfFormatter(s string) string {
	return strings.ReplaceAll(lfFormatter(s), "\n", "\r\n")
}

func TestCleanupRuntimeConfigAfterFormatting(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, seed string
		format     func(string) string
		want       string
	}{
		{"no newline", "rules", lfFormatter, "rules"},
		{"one newline", "rules\n", lfFormatter, "rules\n"},
		{"two newlines", "rules\n\n", lfFormatter, "rules\n\n"},
		{"multi-line", "# Rules\n\n- a\n- b\n", lfFormatter, "# Rules\n\n- a\n- b\n"},
		{"empty file", "", lfFormatter, ""},
		{"blank file", "\n\n", lfFormatter, "\n\n"},
		// The formatter rewrote the user's line endings itself; the restored
		// boundary follows that style instead of leaving a stray CRLF.
		{"crlf to lf", "a\r\nb\r\n", lfFormatter, "a\nb\n"},
		{"crlf preserved", "a\r\nb\r\n", crlfFormatter, "a\r\nb\r\n"},
		{"crlf two newlines preserved", "a\r\n\r\n", crlfFormatter, "a\r\n\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			path := filepath.Join(dir, "CLAUDE.md")
			if err := os.WriteFile(path, []byte(tc.seed), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := InjectRuntimeConfig(dir, "claude", TaskContextForEnv{}); err != nil {
				t.Fatal(err)
			}
			injected, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(tc.format(string(injected))), 0o644); err != nil {
				t.Fatal(err)
			}
			// Re-inject after formatting: metadata must survive the replace path.
			if _, err := InjectRuntimeConfig(dir, "claude", TaskContextForEnv{}); err != nil {
				t.Fatal(err)
			}
			if err := CleanupRuntimeConfig(dir, "claude"); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("file must survive cleanup: %v", err)
			}
			if string(got) != tc.want {
				t.Fatalf("cleanup changed user content after formatting: got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCleanupRuntimeConfigPreservesEditsAfterFormatting(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, seed, prefix, suffix, want string
	}{
		{"edited body", "rules\n", "updated rules\n\n", "", "updated rules\n"},
		{"added suffix", "rules\n", "rules\n\n", "\nnew section\n", "rules\n\nnew section\n"},
		{"edited boundary", "rules\n", "rules\n\n\n\n", "", "rules\n\n"},
		// An empty prefix only means "blank original" when the metadata says
		// so. Here the agent deleted the original body (and may have written
		// a replacement after the block); the old trailing newline must not
		// come back in front of the new content.
		{"body replaced after block", "# Old\n", "", "# New\n", "# New\n"},
		{"body deleted", "# Old\n", "", "", ""},
		{"blank file gains content after block", "", "", "# New\n", "# New\n"},
		// Newline-only originals: the formatter dropped the leading blank
		// lines and the agent wrote a body after the block. The recorded
		// newlines must not be restored in front of the new body.
		{"newline-only file gains content after block", "\n", "", "# New\n", "# New\n"},
		{"crlf-only file gains content after block", "\r\n", "", "# New\r\n", "# New\r\n"},
		{"newline-only file left blank", "\n", "", "", "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			path := filepath.Join(dir, "CLAUDE.md")
			if err := os.WriteFile(path, []byte(tc.seed), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := writeRuntimeConfigFile(path, "brief"); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			start, end, found := locateMarkerBlock(string(data))
			if !found {
				t.Fatal("missing block")
			}
			if err := os.WriteFile(path, []byte(tc.prefix+string(data[start:end])+tc.suffix), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := CleanupRuntimeConfig(dir, "claude"); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("pre-existing file must survive cleanup: %v", err)
			}
			if string(got) != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestParseRuntimeBoundaryMeta(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		metadata string
		ok       bool
		want     runtimeBoundaryMeta
	}{
		{`"\n" -->` + "\n", true, runtimeBoundaryMeta{boundary: "\n"}},
		{`"\r\n\r\n" -->` + "\n", true, runtimeBoundaryMeta{boundary: "\r\n\r\n"}},
		{`"" blank -->` + "\n", true, runtimeBoundaryMeta{boundary: "", blank: true}},
		{`"\n" blank -->` + "\r\n", true, runtimeBoundaryMeta{boundary: "\n", blank: true}},
		{`"text" -->`, false, runtimeBoundaryMeta{}},
		{`"\n"`, false, runtimeBoundaryMeta{}},
		{`"\n" bogus -->`, false, runtimeBoundaryMeta{}},
		{`invalid -->`, false, runtimeBoundaryMeta{}},
	} {
		block := runtimeMarkerBegin + "\n" + runtimeBoundaryPrefix + tc.metadata
		got, ok := parseRuntimeBoundaryMeta(block)
		if ok != tc.ok || got != tc.want {
			t.Errorf("metadata %q: got (%+v, %v), want (%+v, %v)", tc.metadata, got, ok, tc.want, tc.ok)
		}
	}
}

// TestBriefByteIdenticalAcrossRuns: the brief is the first message of every
// session, so one changed byte throws away the prompt cache of the whole
// history when a later run resumes it (MUL-5377). Every field varied here is
// state of one run.
//
// If this test fails, do not relax it. Move the value into the per-turn user
// message (daemon.BuildPrompt).
func TestBriefByteIdenticalAcrossRuns(t *testing.T) {
	t.Parallel()
	runs := map[string]func(c *TaskContextForEnv){
		"another comment": func(c *TaskContextForEnv) {
			c.TriggerCommentID, c.TriggerThreadID = "comment-2", "thread-2"
		},
		"comments in two threads": func(c *TaskContextForEnv) {
			c.TriggerCommentID = "comment-3"
			c.CommentReplyTargets = []ThreadReplyTarget{{ThreadID: "t1", ParentID: "p1"}, {ThreadID: "t2", ParentID: "p2"}}
		},
		"resumed": func(c *TaskContextForEnv) {
			c.PriorSessionResumed = true
			c.NewCommentCount, c.NewCommentsSince = 7, "2026-05-28T11:00:00Z"
		},
		"resume unavailable": func(c *TaskContextForEnv) { c.PriorSessionResumeUnavailable = true },
		"member initiator": func(c *TaskContextForEnv) {
			c.InitiatorType, c.InitiatorID, c.InitiatorName, c.InitiatorEmail = "member", "user-1", "Ann", "ann@example.com"
		},
		"agent initiator": func(c *TaskContextForEnv) {
			c.InitiatorType, c.InitiatorID, c.InitiatorName = "agent", "agent-9", "Helper"
		},
		"connected apps": func(c *TaskContextForEnv) {
			c.ConnectedApps = []runtimeapps.ConnectedApp{{Provider: "composio", ServerName: "composio", ToolkitSlug: "notion"}}
		},
		// Object storage or a server upgrade flips this under a running session.
		"file delivery": func(c *TaskContextForEnv) { c.ChatChannelDeliversFiles = !c.ChatChannelDeliversFiles },
		// Only one of these IDs is set per surface, and the brief must not even
		// differ between two issues, chats, or autopilots.
		"another subject": func(c *TaskContextForEnv) {
			for _, id := range []*string{&c.IssueID, &c.ChatSessionID, &c.AutopilotRunID, &c.AutopilotID, &c.DocID, &c.QuickCreatePrompt} {
				if *id != "" {
					*id = "other"
				}
			}
		},
		"autopilot trigger": func(c *TaskContextForEnv) {
			c.AutopilotTitle, c.AutopilotSource = "Nightly sweep", "webhook"
			c.AutopilotDescription, c.AutopilotTriggerPayload = "Report packages.", `{"action":"opened"}`
		},
	}
	for name, base := range briefSurfaces() {
		for _, provider := range []string{"claude", "codex"} {
			t.Run(name+"/"+provider, func(t *testing.T) {
				t.Parallel()
				base := base
				base.DocsEnabled, base.AgentQuestionsEnabled, base.ReplyActionsEnabled = true, true, true
				want := buildMetaSkillContent(provider, base)
				for run, mutate := range runs {
					ctx := base
					mutate(&ctx)
					if got := buildMetaSkillContent(provider, ctx); got != want {
						t.Errorf("%s changed the brief.\n%s", run, firstBriefDiff(want, got))
					}
				}
			})
		}
	}
}

// firstBriefDiff reports the first differing byte with surrounding context so a
// failure names the offending section instead of dumping two whole briefs.
func firstBriefDiff(want, got string) string {
	n := len(want)
	if len(got) < n {
		n = len(got)
	}
	i := 0
	for i < n && want[i] == got[i] {
		i++
	}
	lo := i - 120
	if lo < 0 {
		lo = 0
	}
	hiW, hiG := i+120, i+120
	if hiW > len(want) {
		hiW = len(want)
	}
	if hiG > len(got) {
		hiG = len(got)
	}
	return "first difference at byte " + strconv.Itoa(i) +
		"\n--- baseline ---\n" + want[lo:hiW] +
		"\n--- variant ---\n" + got[lo:hiG]
}

// TestLeaderBriefFollowsTheTaskRole: a squad role comes from the claim. An
// agent whose own instructions quote the protocol heading is not a leader.
func TestLeaderBriefFollowsTheTaskRole(t *testing.T) {
	t.Parallel()
	const instructions = "I write docs.\n\n## Squad Operating Protocol\n\nHow leaders dispatch work..."
	ctx := TaskContextForEnv{IssueID: "issue-1", AgentName: "Writer", AgentInstructions: instructions}
	leaderOnly := []string{"### Squad maintenance", "`no_action`", "Squad leader:"}
	assertBrief(t, buildMetaSkillContent("claude", ctx), []string{instructions}, leaderOnly)
	ctx.IsSquadLeader = true
	assertBrief(t, buildMetaSkillContent("claude", ctx), append(leaderOnly, instructions), nil)
}

// TestWorkspaceContextPlacement: the owner's shared prompt frames what follows
// it, and blank settings leave no empty heading.
func TestWorkspaceContextPlacement(t *testing.T) {
	t.Parallel()
	ctx := TaskContextForEnv{IssueID: "issue-1", WorkspaceContext: "Write in English."}
	out := buildMetaSkillContent("claude", ctx)
	if got := briefSection(t, out, "## Workspace Context"); !strings.Contains(got, ctx.WorkspaceContext) {
		t.Errorf("Workspace Context = %q, want the workspace's text", got)
	}
	if strings.Index(out, "## Workspace Context") > strings.Index(out, "## Available Commands") {
		t.Error("Workspace Context must come before Available Commands")
	}
	for _, blank := range []string{"", "   \n\t  \r\n"} {
		ctx.WorkspaceContext = blank
		assertBrief(t, buildMetaSkillContent("claude", ctx), nil, []string{"## Workspace Context"})
	}
}

// TestConnectedAppsBlock pins the whole block per app state: how the agent
// reaches each app, and that an app it cannot reach never shows a command or a
// server as ready.
func TestConnectedAppsBlock(t *testing.T) {
	t.Parallel()
	app := runtimeapps.ConnectedApp{Provider: "multica", ServerName: "multica_apps", ToolkitSlug: "gmail", ToolkitName: "Gmail", AccountScope: "team", Level: "confirm_writes", AccountStatus: "connected"}
	remote := runtimeapps.ConnectedApp{Provider: "multica_remote", ServerName: "mobbin", ToolkitSlug: "mobbin", ToolkitName: "Mobbin", AccountScope: "personal", Level: "read", AccountStatus: "connected"}
	plain := runtimeapps.ConnectedApp{Provider: "composio", ServerName: "composio", ToolkitSlug: "notion", ToolkitName: "Notion"}
	cli := runtimeapps.ConnectedApp{Provider: "multica_cli", ServerName: "lark-cli", ToolkitSlug: "feishu", ToolkitName: "Feishu / Lark", AccountScope: "personal", Level: "write", AccountStatus: "connected"}
	with := func(a runtimeapps.ConnectedApp, set func(*runtimeapps.ConnectedApp)) runtimeapps.ConnectedApp {
		set(&a)
		return a
	}
	off := func(a *runtimeapps.ConnectedApp) { a.AccountStatus = "not_connected" }
	noMCP := func(a *runtimeapps.ConnectedApp) { a.MCPUnavailable = true }
	const connect = "call `apps_request_connection` on `multica_apps` and end your turn"

	for _, tc := range []struct {
		name string
		apps []runtimeapps.ConnectedApp
		want []string
		deny []string
	}{
		{"every channel", []runtimeapps.ConnectedApp{app, remote, plain, cli}, []string{
			"Gmail (`gmail`, team, write, MCP `multica_apps`)",
			"Mobbin (`mobbin`, personal, read-only, MCP `mobbin`)",
			"Notion (`notion`, MCP `composio`)",
			"Feishu / Lark (`feishu`, personal, write, CLI `multica app feishu`)",
		}, []string{connect}},
		{"name falls back to the slug", []runtimeapps.ConnectedApp{with(plain, func(a *runtimeapps.ConnectedApp) { a.ToolkitName = "" })},
			[]string{"(`notion`, MCP `composio`)"}, nil},
		{"gateway app not connected", []runtimeapps.ConnectedApp{with(app, off)},
			[]string{"Gmail (`gmail`, team, write, not connected, MCP `multica_apps`)", connect}, nil},
		{"remote app not connected", []runtimeapps.ConnectedApp{with(remote, off)},
			[]string{"Mobbin (`mobbin`, personal, read-only, not connected, MCP `mobbin`)", connect}, nil},
		{"CLI app not connected", []runtimeapps.ConnectedApp{with(cli, off)},
			[]string{"Feishu / Lark (`feishu`, personal, write, not connected)", connect}, []string{"multica app feishu"}},
		{"CLI proxy unavailable", []runtimeapps.ConnectedApp{with(cli, func(a *runtimeapps.ConnectedApp) { a.CLIProxyUnavailable = true })},
			[]string{"CLI proxy unavailable", "do not run raw `lark-cli`"}, []string{"multica app feishu", connect}},
		{"CLI binary missing", []runtimeapps.ConnectedApp{with(cli, func(a *runtimeapps.ConnectedApp) { a.CLIBinaryMissing = true })},
			[]string{"multica daemon ensure-lark-cli", "MULTICA_LARK_CLI_PATH", "do not run raw `lark-cli`"}, []string{"multica app feishu", connect}},
		// Without managed MCP the gateway itself is gone, so nothing may point at it.
		{"no managed MCP", []runtimeapps.ConnectedApp{with(app, noMCP), with(remote, noMCP), with(cli, noMCP)}, []string{
			"Gmail (`gmail`, unavailable: no managed MCP)",
			"Mobbin (`mobbin`, unavailable: no managed MCP)",
			"CLI `multica app feishu`",
		}, []string{"multica_apps", "MCP `"}},
		{"no managed MCP and CLI not connected", []runtimeapps.ConnectedApp{with(with(cli, noMCP), off)},
			[]string{"not connected", "end your turn"}, []string{"multica_apps", "multica app feishu"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertBrief(t, BuildConnectedAppsBlock(tc.apps), append(tc.want, "## Connected Apps\n"), tc.deny)
		})
	}
	if got := BuildConnectedAppsBlock(nil); got != "" {
		t.Errorf("no apps must render nothing, got %q", got)
	}
}

// TestConnectedAppsDeltaBlock: a resumed session gets only what changed.
func TestConnectedAppsDeltaBlock(t *testing.T) {
	t.Parallel()
	discord := runtimeapps.ConnectedApp{Provider: "multica", ServerName: "multica_apps", ToolkitSlug: "discord", ToolkitName: "Discord", AccountStatus: "connected"}
	on := runtimeapps.ConnectedApp{Provider: "multica_cli", ServerName: "lark-cli", ToolkitSlug: "feishu", ToolkitName: "Feishu", AccountStatus: "connected"}
	off := on
	off.AccountStatus = "not_connected"
	apps := func(a ...runtimeapps.ConnectedApp) []runtimeapps.ConnectedApp { return a }

	for _, tc := range []struct {
		name       string
		prev, cur  []runtimeapps.ConnectedApp
		want, deny []string // both empty when nothing renders
	}{
		{"unchanged", apps(discord, on), apps(discord, on), nil, nil},
		{"none before or after", nil, nil, nil, nil},
		{"first apps", nil, apps(on), []string{"Feishu (`feishu`, CLI `multica app feishu`)"}, nil},
		{"connected", apps(discord, off), apps(discord, on), []string{"Feishu (`feishu`, CLI `multica app feishu`)"}, []string{"iscord", "not connected", "removed"}},
		{"disconnected", apps(discord, on), apps(discord, off), []string{"Feishu (`feishu`, not connected)", "`apps_request_connection`"}, []string{"iscord", "multica app feishu", "removed"}},
		{"removed", apps(discord, on), apps(discord), []string{"removed `feishu`"}, []string{"iscord", "multica app feishu"}},
		// The session still remembers the old apps, so silence is not enough.
		{"all removed", apps(discord, on), nil, []string{"no external apps"}, []string{"iscord", "multica_apps", "eishu"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := BuildConnectedAppsDeltaBlock(tc.prev, tc.cur)
			if tc.want == nil {
				if got != "" {
					t.Errorf("nothing changed, got %q", got)
				}
				return
			}
			assertBrief(t, got, append(tc.want, "## Connected Apps\n"), tc.deny)
		})
	}
}

// TestBriefSkillsListIsNamesOnly: a runtime that discovers skills itself gets
// their names without descriptions, and the install directory when it loads
// them from the work directory. TRAE's file-loading index has separate
// coverage.
func TestBriefSkillsListIsNamesOnly(t *testing.T) {
	t.Parallel()

	ctx := TaskContextForEnv{
		IssueID:   "issue-1",
		AgentName: "Eve",
		AgentID:   "eve-1",
		AgentSkills: []SkillContextForEnv{
			{
				Name:        "PR Review",
				Description: "Use when reviewing a pull request for the Multica project.",
				Content:     "---\nname: pr-review\n---\n\nbody",
			},
		},
	}

	for provider, skillsDir := range map[string]string{
		"claude":                ".claude/skills",
		"codebuddy":             ".codebuddy/skills",
		"cursor":                ".cursor/skills",
		"opencode":              ".opencode/skills",
		"openclaw":              "skills",
		"kimi":                  ".kimi/skills",
		"qwen":                  ".qwen/skills",
		"grok":                  ".grok/skills",
		"omp":                   ".omp/skills",
		"kiro":                  ".kiro/skills",
		"qoder":                 ".qoder/skills",
		"some-unknown-provider": ".agent_context/skills",
		// These load skills from a private per-task home, not the work directory.
		"codex":   "",
		"hermes":  "",
		"qwenpaw": "",
	} {
		t.Run(provider, func(t *testing.T) {
			t.Parallel()
			out := buildMetaSkillContent(provider, ctx)

			want, deny := []string{"- **pr-review**\n"}, []string{"Use when reviewing"}
			if skillsDir != "" {
				want = append(want, "`"+skillsDir+"/<listed name>/`")
			} else {
				deny = append(deny, "<listed name>")
			}
			assertBrief(t, briefSection(t, out, "## Skills"), want, deny)
		})
	}
}
