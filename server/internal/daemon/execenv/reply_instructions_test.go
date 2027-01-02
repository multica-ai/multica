package execenv

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// setHostOS makes the instructions render for another host. Callers must not
// be parallel: runtimeGOOS is a package variable.
func setHostOS(t *testing.T, goos string) {
	saved := runtimeGOOS
	t.Cleanup(func() { runtimeGOOS = saved })
	runtimeGOOS = goos
}

// TestReplyInstructionsPostFromAFile pins the command of every reply
// instruction. The body goes through a file because a shell rewrites backticks
// inline (MUL-2904), a heredoc swallows the flags after it (#4182), and a
// PowerShell pipe drops non-ASCII text (#2198). The file is deleted only after
// the post succeeded; PowerShell 5.1 has no `&&`, and a Windows agent may run
// either shell (#8627).
func TestReplyInstructionsPostFromAFile(t *testing.T) {
	builders := map[string]struct {
		post  string
		build func() string
	}{
		"comment": {"multica issue comment add issue-1 --parent comment-1", func() string {
			return BuildCommentReplyInstructions("claude", "issue-1", "comment-1", false)
		}},
		"comment, other provider": {"multica issue comment add issue-1 --parent comment-1", func() string {
			return BuildCommentReplyInstructions("codex", "issue-1", "comment-1", false)
		}},
		"top level": {"multica issue comment add issue-1", func() string { return BuildTopLevelCommentReplyInstructions("issue-1", false) }},
		"wakeup":    {"multica issue comment add issue-1 --parent comment-1", func() string { return BuildWakeupReplyInstructions("issue-1", "comment-1") }},
		"doc":       {"multica doc comment add doc-1 --parent thread-1", func() string { return BuildDocCommentReplyInstructions("doc-1", "thread-1") }},
	}
	for _, host := range []string{"linux", "darwin", "windows"} {
		for name, tc := range builders {
			t.Run(host+"/"+name, func(t *testing.T) {
				setHostOS(t, host)
				post := tc.post + " --content-file ./reply.md --output table"
				bash := "    " + post + " && rm ./reply.md"
				want := []string{bash}
				if host == "windows" {
					want = []string{
						"    " + post,
						"    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }",
						"    Remove-Item ./reply.md",
						bash,
					}
				}
				// Code blocks are the indented lines; nothing else is a command.
				var commands []string
				for line := range strings.Lines(tc.build()) {
					if strings.HasPrefix(line, "    ") {
						commands = append(commands, strings.TrimSuffix(line, "\n"))
					}
				}
				if !slices.Equal(commands, want) {
					t.Errorf("commands = %q, want %q", commands, want)
				}
			})
		}
	}
}

// TestReplyInstructionsEdgeCases: a reply needs a target, a doc run has no
// Comment Formatting section to point at, and only a squad leader may end a
// turn without a reply.
func TestReplyInstructionsEdgeCases(t *testing.T) {
	if got := BuildCommentReplyInstructions("claude", "issue-1", "", false); got != "" {
		t.Errorf("without a trigger comment: got %q, want nothing", got)
	}
	if got := BuildTopLevelCommentReplyInstructions("", false); got != "" {
		t.Errorf("without an issue: got %q, want nothing", got)
	}
	for _, host := range []string{"linux", "windows"} {
		setHostOS(t, host)
		if got := BuildDocCommentReplyInstructions("doc-1", "thread-1"); strings.Contains(got, "## Comment Formatting") {
			t.Errorf("%s: doc reply points at a section its brief does not have:\n%s", host, got)
		}
		for _, leader := range []bool{false, true} {
			for name, got := range map[string]string{
				"comment":   BuildCommentReplyInstructions("claude", "issue-1", "comment-1", leader),
				"top level": BuildTopLevelCommentReplyInstructions("issue-1", leader),
			} {
				if strings.Contains(got, "`no_action`") != leader {
					t.Errorf("%s/%s leader=%v: wrong no_action exception:\n%s", host, name, leader, got)
				}
			}
		}
	}
}

// TestBriefCommentFormatting: the brief states the same file-first rule for
// every provider, with the cleanup command of the host's shells.
func TestBriefCommentFormatting(t *testing.T) {
	for host, cleanup := range map[string][]string{
		"linux":   {"`rm ./reply.md`"},
		"darwin":  {"`rm ./reply.md`"},
		"windows": {"`rm ./reply.md`", "`Remove-Item ./reply.md`", "$OutputEncoding"},
	} {
		for _, provider := range []string{"claude", "codex", "opencode"} {
			t.Run(fmt.Sprintf("%s/%s", host, provider), func(t *testing.T) {
				setHostOS(t, host)
				brief := buildMetaSkillContent(provider, TaskContextForEnv{IssueID: "issue-1"})
				var deny []string
				if host != "windows" {
					deny = []string{"Remove-Item", "$OutputEncoding"}
				}
				assertBrief(t, briefSection(t, brief, "## Comment Formatting"), append(cleanup,
					"post it with `--content-file <path>`",
					"Never use inline `--content`",
					"never `/tmp` or shared paths",
					"`--output table`",
				), deny)
			})
		}
	}
}
