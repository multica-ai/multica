package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/internal/fieldlimit"
	"github.com/multica-ai/multica/server/internal/replyaction"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// resolveTextFlag picks between a `--<name>` inline value, a `--<name>-stdin`
// flag, and a `--<name>-file <path>` flag, mirroring the existing `--content`
// / `--content-stdin` pattern. It returns the resolved string and an error
// when more than one source is set, or when stdin/file is requested but
// produces no body. Inline values are preserved exactly as received from the
// shell. Stdin and file bodies retain their content except for one trailing LF.
//
// The `-file` source exists for Windows agents: piping HEREDOC content to
// `--<name>-stdin` from Windows PowerShell silently drops non-ASCII bytes
// (PowerShell 5.1's `$OutputEncoding` defaults to ASCIIEncoding when piping
// to a native command), so Chinese / Cyrillic / any non-ASCII content
// arrives as `?`. Reading a UTF-8 file directly bypasses the shell's pipe
// re-encoding entirely. See issues #2198 / #2236 / #2376.
func resolveTextFlag(cmd *cobra.Command, flagName string) (string, bool, error) {
	stdinFlag := flagName + "-stdin"
	fileFlag := flagName + "-file"
	useStdin, _ := cmd.Flags().GetBool(stdinFlag)
	inline, _ := cmd.Flags().GetString(flagName)
	filePath, _ := cmd.Flags().GetString(fileFlag)

	sources := 0
	if useStdin {
		sources++
	}
	if inline != "" {
		sources++
	}
	if filePath != "" {
		sources++
	}
	if sources > 1 {
		return "", false, fmt.Errorf("--%s, --%s, and --%s are mutually exclusive", flagName, stdinFlag, fileFlag)
	}

	if useStdin {
		data, err := io.ReadAll(os.Stdin)
		if err != nil {
			return "", false, fmt.Errorf("read stdin for --%s: %w", stdinFlag, err)
		}
		body := strings.TrimSuffix(string(data), "\n")
		if body == "" {
			return "", false, fmt.Errorf("stdin content for --%s is empty", stdinFlag)
		}
		return body, true, nil
	}
	if filePath != "" {
		if err := ensureFileFlagWithinWorkdir(cmd, fileFlag, flagName, filePath); err != nil {
			return "", false, err
		}
		data, err := os.ReadFile(filePath)
		if err != nil {
			return "", false, fmt.Errorf("read file for --%s: %w", fileFlag, err)
		}
		body := strings.TrimSuffix(string(data), "\n")
		if body == "" {
			return "", false, fmt.Errorf("file content for --%s is empty", fileFlag)
		}
		return body, true, nil
	}
	if inline == "" {
		return "", false, nil
	}
	return inline, true, nil
}

// ensureFileFlagWithinWorkdir fails closed when a --<name>-file path resolves
// outside the current working directory, unless --allow-external-file is set.
//
// Agent task workdirs are isolated per profile and per task; machine-shared
// scratch paths like /tmp are not. MUL-4252 traced a cross-environment context
// leak to exactly this gap: a quick-create run wrote its description to a fixed
// /tmp/desc.md, the write silently failed because a *different* environment's
// run had left a stale file there minutes earlier, and --description-file then
// fed that stale content into the new issue. Requiring the file to live under
// the workdir turns "silently read another run's file" into a loud command
// failure — an "incorrect content" bug becomes a "command errored" bug.
func ensureFileFlagWithinWorkdir(cmd *cobra.Command, fileFlag, flagName, filePath string) error {
	if allow, _ := cmd.Flags().GetBool("allow-external-file"); allow {
		return nil
	}
	within, err := fileWithinWorkingDir(filePath)
	if err != nil {
		return fmt.Errorf("resolve --%s path %q: %w", fileFlag, filePath, err)
	}
	if !within {
		if !pathExists(filePath) {
			return fmt.Errorf(
				"--%s path %q does not exist; it also resolves outside the current working directory, "+
					"so --allow-external-file would not make this read succeed. Write the file inside the "+
					"task workdir (e.g. ./%s.md) and pass that path.",
				fileFlag, filePath, flagName)
		}
		return fmt.Errorf(
			"--%s path %q resolves outside the current working directory; "+
				"write agent temp files inside the run workdir (e.g. ./%s.md) rather than machine-shared "+
				"paths like /tmp, where another run's stale file can be read by mistake. "+
				"Pass --allow-external-file to override.",
			fileFlag, filePath, flagName)
	}
	return nil
}

// pathExists reports whether filePath names something on disk. It exists to
// separate the two facts the containment guard used to merge: a rejected path
// that is ALSO missing has no stale file behind it for anyone to read by
// mistake, so leading with --allow-external-file sends the caller to disable
// the guard and hit an unrelated not-found error on the retry. Any stat error
// other than "not exists" (a permission wall, a broken mount) is treated as
// "exists" so the guard keeps its own wording and stays fail-closed.
func pathExists(filePath string) bool {
	_, err := os.Stat(filePath)
	return !errors.Is(err, os.ErrNotExist)
}

// fileWithinWorkingDir reports whether filePath resolves to a location inside
// the process working directory. Both sides are canonicalized the same way, so
// aliased roots (e.g. macOS /tmp -> /private/tmp), symlinks planted inside the
// workdir, and directory junctions pointing out of it all fail closed. A path
// that does not exist yet is resolved as far as it exists, so the caller's
// os.ReadFile still surfaces the real not-found error afterwards.
//
// Windows relative paths are handed over for what they are, not for what they
// look like: `\tmp\desc.md` resolves against the workdir's volume ROOT and
// `C:tmp\desc.md` against the current directory on C:, so prefixing the
// workdir onto either would judge a shadow file while os.ReadFile opens the
// real one. util.ResolveSymlinksBestEffort preserves those kinds, for link
// targets as well as for the input itself.
func fileWithinWorkingDir(filePath string) (bool, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return false, err
	}
	base, err := util.ResolveSymlinksBestEffort(cwd)
	if err != nil {
		// The workdir's own resolution cannot be determined (an unobservable
		// drive, a reparse point no query can name). Comparing a candidate
		// against a root that cannot be named judges whatever string the
		// resolver would have guessed, so fail closed.
		return false, nil
	}
	// Canonicalize the candidate exactly the way the base was, and hand it over
	// as typed: util.ResolveSymlinksBestEffort makes it absolute itself, because
	// pre-joining it here would clean the string first and collapse a ".."
	// across a symlink — judging a different path than the one os.ReadFile then
	// opens.
	//
	// os.Getwd() returns the LOGICAL working directory when $PWD names it (a
	// shell's `cd`, and the PWD the daemon exports to agent processes, both
	// carry unresolved symlinks), so the two sides only agree once both are
	// resolved. Resolving best-effort is what makes that possible for a
	// candidate that does not exist yet — a typo, or an artifact a build step
	// never produced — and every cheaper approximation gets one direction wrong:
	//
	//   - Leaving the candidate unresolved (filepath.Clean) reads a path inside
	//     the workdir as outside it, which reports a missing file as a
	//     guardrail violation and points the caller at --allow-external-file
	//     instead of at the real error.
	//   - Resolving only one level up (filepath.Dir) still breaks once an
	//     intermediate directory is missing, and worse: with an already-
	//     canonical cwd it reads `escape/sub/x.md` — under a symlink pointing
	//     out of the workdir — as INSIDE it, because the unresolvable tail
	//     falls back to a lexical clean that never sees the symlink.
	abs, err := util.ResolveSymlinksBestEffort(filePath)
	if err != nil {
		// ErrUnresolvablePath: the kernel may open this path somewhere this
		// process cannot name — a reparse point that redirects but survives
		// both os.Readlink and a handle query, or a drive-relative path on a
		// drive whose current directory is unobservable. The string the input
		// spells is not evidence of where the kernel would read, so fail
		// closed; the caller's own os.ReadFile would surface a plain error
		// for the same path.
		return false, nil
	}
	rel, err := filepath.Rel(base, abs)
	if err != nil {
		// Two absolute paths that filepath.Rel cannot relate are on different
		// volumes, which is as far outside the workdir as a path can get. Only
		// Windows produces this: with a workdir on C:, `--content-file
		// Z:\report.md` used to surface `Rel: can't make Z:\report.md relative
		// to C:\...` as an internal resolve failure instead of the guardrail's
		// own explanation — the same misleading-diagnosis shape this guard is
		// being fixed for. Measured on 10.0.19045 / go1.26.6. There is no Unix
		// input that reaches this branch, so the windows-tagged test in this
		// package is the only thing that covers it.
		return false, nil
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false, nil
	}
	return true, nil
}

var issueCmd = &cobra.Command{
	Use:   "issue",
	Short: "Work with issues",
}

var issueListCmd = &cobra.Command{
	Use:   "list",
	Short: "List issues in the workspace",
	Long: "List issues in the workspace.\n\n" +
		"Cancelled issues (and custom statuses in the closed category) are hidden\n" +
		"unless you pass --include-closed or name them with --status. Done issues\n" +
		"are listed. To find issues about a topic, use `multica issue search`.\n\n" +
		"--property filters by a custom property, one member per flag. \"Name=Value\" is\n" +
		"equality; the value is an option name or id (select, multi_select), true or\n" +
		"false (checkbox), a member name, email or id (actor types), one list entry\n" +
		"(multi_text, multi_url), or the stored value itself (text, url, number, date as\n" +
		"YYYY-MM-DD). Comparisons use the same flag:\n" +
		"  number    \"Score>3\"  \"Score>=3\"  \"Score<3\"  \"Score<=3\"\n" +
		"  date      \"Ship Date>2026-01-01\" (after)  \"Ship Date<2026-01-01\" (before)\n" +
		"  text/url  \"Notes~=review\" (contains, case-insensitive; the needle is sent as typed)\n" +
		"A comparison on any other type is rejected, as is != (the server has no not-equal\n" +
		"filter) and >= or <= on a date (the error names the strict form to use instead).\n" +
		"Repeating a property matches ANY of its members, so \"Score>1\" plus \"Score<10\"\n" +
		"is not a range.",
	RunE: runIssueList,
}

var issueGetCmd = &cobra.Command{
	Use:   "get <id>",
	Short: "Get issue details",
	Args:  exactArgs(1),
	RunE:  runIssueGet,
}

var issuePullRequestsCmd = &cobra.Command{
	Use:     "pull-requests <id>",
	Aliases: []string{"prs"},
	Short:   "List pull requests linked to an issue",
	Args:    exactArgs(1),
	RunE:    runIssuePullRequests,
}

var issuePullRequestsLinkCmd = &cobra.Command{
	Use:   "link <issue> <pr-url>",
	Short: "Link a pull request to an issue",
	Long: `Link a pull request to an issue by its URL, for a PR whose title or branch
does not mention the issue key. The PR must already be synced from a connected
repository. Linking also undoes an earlier unlink of the same PR.`,
	Args: exactArgs(2),
	RunE: runIssuePullRequestsLink,
}

var issuePullRequestsUnlinkCmd = &cobra.Command{
	Use:   "unlink <issue> <pr>",
	Short: "Unlink a pull request from an issue",
	Long: `Remove a pull request from an issue. <pr> is the PR's URL, its number (42 or #42),
or its id from "multica issue pull-requests <issue> --output json". The choice is
remembered, so later activity on the PR does not link it again; "link" restores it.`,
	Args: exactArgs(2),
	RunE: runIssuePullRequestsUnlink,
}

var issueChildrenCmd = &cobra.Command{
	Use:     "children <id>",
	Aliases: []string{"subissues"},
	Short:   "List an issue's sub-issues grouped by stage",
	Args:    exactArgs(1),
	RunE:    runIssueChildren,
}

var issueCreateCmd = &cobra.Command{
	Use:   "create",
	Short: "Create a new issue",
	Long: `Create a new issue. Use --property "Name=Value" to set a custom property
atomically with creation (repeatable, one distinct property per flag).
For multi_text / multi_url, use a JSON array of strings when entries contain
commas or the value starts with "["; simple entries can use comma-separated values:
  multica issue create --title "Review specs" --property 'Aliases=["Smith, John","[draft] spec"]'
  multica issue create --title "Read docs" --property 'Related links=["https://en.wikipedia.org/wiki/Washington,_D.C."]'`,
	RunE: runIssueCreate,
}

var issueUpdateCmd = &cobra.Command{
	Use:   "update <id>",
	Short: "Update an issue",
	Args:  exactArgs(1),
	RunE:  runIssueUpdate,
}

var issueEditDescriptionCmd = &cobra.Command{
	Use:   "edit-description <id>",
	Short: "Replace exact text in an issue's description",
	Long: "Replace text in an issue's description without rewriting the rest of it.\n\n" +
		"--old (or --old-file) must match the current description exactly once (copy it from `multica issue get`, " +
		"with enough surrounding text to be unique), or at least once with --replace-all. " +
		"The edit lands wherever that text is, even while people are editing the description live; " +
		"it fails, with nothing written, only when the quoted text is gone or, without --replace-all, appears more than once. " +
		"Prefer this over `issue update --description*` for changing part of a description.",
	Example: `  multica issue edit-description MUL-123 --old "Status: draft" --new "Status: ready"
  multica issue edit-description MUL-123 --old-file old.md --new-file new.md`,
	Args: exactArgs(1),
	RunE: runIssueEditDescription,
}

var issueAssignCmd = &cobra.Command{
	Use:   "assign <id>",
	Short: "Assign an issue to a member, agent, or squad",
	Args:  exactArgs(1),
	RunE:  runIssueAssign,
}

var issueStatusCmd = &cobra.Command{
	Use:   "status <id> <status>",
	Short: "Change issue status",
	Long: "Change an issue's status. The argument is a status KEY, not its display name.\n" +
		"Built-in keys: backlog, todo, in_progress, in_review, done, blocked, cancelled.\n" +
		"A workspace may define custom statuses on top of these; their keys are shown in\n" +
		"Workspace Settings > Issue Statuses, and an unknown value errors with the full list.\n\n" +
		"To cancel an issue because it duplicates another, mark it instead of only cancelling:\n" +
		"  multica issue status <id> cancelled --duplicate-of <original>\n" +
		"The original then lists it as a duplicate. Moving the issue to any status other\n" +
		"than cancelled later removes the mark.",
	Args: exactArgs(2),
	RunE: runIssueStatus,
}

var issueReorderCmd = &cobra.Command{
	Use:   "reorder <id>",
	Short: "Move an issue within its status column",
	Long: "Reposition an issue inside its current status column by computing a new\n" +
		"ordering position, the same value the board's drag-and-drop sets.\n\n" +
		"Pick exactly one target:\n" +
		"  --before <id>  place it directly above another issue in the same column\n" +
		"  --after  <id>  place it directly below another issue in the same column\n" +
		"  --top          move it to the top of its column\n" +
		"  --bottom       move it to the bottom of its column\n\n" +
		"Reorder stays inside the issue's current column. To move an issue to a\n" +
		"different column, change its status first with `multica issue status`,\n" +
		"which lands it at the top of the destination column — no follow-up\n" +
		"reorder needed.",
	Args: exactArgs(1),
	RunE: runIssueReorder,
}

// Comment subcommands.

var issueCommentCmd = &cobra.Command{
	Use:   "comment",
	Short: "Work with issue comments",
}

var issueCommentListCmd = &cobra.Command{
	Use:   "list <issue-id>",
	Short: "List comments on an issue",
	Args:  exactArgs(1),
	RunE:  runIssueCommentList,
}

var issueCommentAddCmd = &cobra.Command{
	Use:   "add <issue-id>",
	Short: "Add a comment to an issue",
	Long: "Add a comment to an issue.\n\n" +
		"A comment holds at most 65,536 characters; put longer text, such as a log, in a file and pass it with --attachment.\n\n" +
		"A plain comment reaches a busy agent only after its current run ends. To add the message to a run " +
		"that is in progress instead, pass --steer <run-id> (repeatable; from `multica issue runs <issue-id> --active`) " +
		"or --steer-active for every running agent on the issue you may steer. You may steer an agent's run " +
		"exactly when your comment could start that agent; an agent never steers its own run, and one agent can " +
		"add at most 3 messages to a run (10 from all agents). The steered agents are mentioned in the comment. " +
		"Only a run that accepts additional messages can be steered (`can_supplement: true` in " +
		"`multica issue runs <issue-id> --active --output json`). A run that cannot take the message gets the " +
		"normal trigger; the command reports per run whether it was steered or queued, coalesced, deferred or " +
		"blocked. If a steered run ends before reading an agent's message, the message is handled in a follow-up " +
		"run.",
	Args: exactArgs(1),
	RunE: runIssueCommentAdd,
}

var issueCommentUpdateCmd = &cobra.Command{
	Use:   "update <comment-id>",
	Short: "Update a comment",
	Long: "Update a comment you authored. Only the author can edit a comment.\n\n" +
		"Pass the revision returned by `multica issue comment list <issue-id> --thread <comment-id> --full --output json`, " +
		"which reads the current state. Other list modes can lag a recent edit. The update is rejected if another " +
		"editor changed the comment first. On that rejection, read the latest body the same way and merge your " +
		"change into it before retrying. Do not just resend with the newer revision: that overwrites the other edit.\n\n" +
		"Changing the content is a new trigger, not a silent fix: the server cancels runs this " +
		"comment triggered that are still in flight and re-enqueues every agent the new body " +
		"mentions. Attachments are left as they are.",
	Args: exactArgs(1),
	RunE: runIssueCommentUpdate,
}

var issueCommentDeleteCmd = &cobra.Command{
	Use:   "delete <comment-id>",
	Short: "Delete a comment",
	Long: "Delete a single comment. Its replies are kept: a comment that has replies stays in the thread " +
		"as an empty placeholder (deleted_at set) so they keep their place.",
	Args: exactArgs(1),
	RunE: runIssueCommentDelete,
}

var issueCommentResolveCmd = &cobra.Command{
	Use:   "resolve <comment-id>",
	Short: "Resolve a comment thread",
	Args:  exactArgs(1),
	RunE:  runIssueCommentResolve,
}

var issueCommentUnresolveCmd = &cobra.Command{
	Use:   "unresolve <comment-id>",
	Short: "Unresolve a comment thread",
	Args:  exactArgs(1),
	RunE:  runIssueCommentUnresolve,
}

var issueCommentPinCmd = &cobra.Command{
	Use:   "pin <comment-id>",
	Short: "Pin a comment to the top of its issue",
	Long: "Pin a comment so it is listed above the issue's activity and returned as pinned_comments " +
		"by `issue get`. Use it for comments that hold important conclusions or decisions.",
	Args: exactArgs(1),
	RunE: runIssueCommentPin,
}

var issueCommentUnpinCmd = &cobra.Command{
	Use:   "unpin <comment-id>",
	Short: "Unpin a comment",
	Args:  exactArgs(1),
	RunE:  runIssueCommentUnpin,
}

// Subscriber subcommands.

var issueSubscriberCmd = &cobra.Command{
	Use:   "subscriber",
	Short: "Work with issue subscribers",
}

var issueSubscriberListCmd = &cobra.Command{
	Use:   "list <issue-id>",
	Short: "List subscribers of an issue",
	Args:  exactArgs(1),
	RunE:  runIssueSubscriberList,
}

var issueSubscriberAddCmd = &cobra.Command{
	Use:   "add <issue-id>",
	Short: "Subscribe a user or agent to an issue (defaults to the caller)",
	Args:  exactArgs(1),
	RunE:  runIssueSubscriberAdd,
}

var issueSubscriberRemoveCmd = &cobra.Command{
	Use:   "remove <issue-id>",
	Short: "Unsubscribe a user or agent from an issue (defaults to the caller)",
	Args:  exactArgs(1),
	RunE:  runIssueSubscriberRemove,
}

// Execution history subcommands.

// headerActiveRunsTruncated mirrors handler.HeaderActiveRunsTruncated. Declared
// as a literal rather than imported because the CLI does not depend on the
// handler package (same convention as headerTimelineTruncated in
// `issue timeline`).
const headerActiveRunsTruncated = "X-Active-Runs-Truncated"

var issueRunsCmd = &cobra.Command{
	Use:   "runs <issue-id>",
	Short: "List execution history for an issue",
	Long: "List agent runs for an issue.\n\n" +
		"Defaults to this issue's full execution history, newest first. Narrow it to " +
		"work in flight with --active, or widen it across the sub-issue family with " +
		"--siblings when you need to know whether another agent is already working " +
		"next to you.",
	Args: exactArgs(1),
	RunE: runIssueRuns,
}

var issueRunMessagesCmd = &cobra.Command{
	Use:   "run-messages <run-id>",
	Short: "List messages for an execution",
	Args:  exactArgs(1),
	RunE:  runIssueRunMessages,
}

var issueUsageCmd = &cobra.Command{
	Use:   "usage <issue-id>",
	Short: "Show aggregated token usage for an issue",
	Long: "Show aggregated token usage for an issue.\n\n" +
		"In table output, RUNS counts terminal runs. Token totals prefixed with >= " +
		"are lower bounds because one or more terminal runs did not report usage.",
	Args: exactArgs(1),
	RunE: runIssueUsage,
}

var issueRerunCmd = &cobra.Command{
	Use:        "rerun <id>",
	Short:      "Re-enqueue an issue's current agent assignment as a fresh run",
	Deprecated: "use `multica issue rerun-task <run-id>` instead; find run IDs with `multica issue runs <issue-id> --full-id`",
	Hidden:     true,
	Args:       exactArgs(1),
	RunE:       runIssueRerun,
}

var issueRerunTaskCmd = &cobra.Command{
	Use:   "rerun-task <run-id>",
	Short: "Repeat a specific run using its original agent and trigger context",
	Long: "Repeat a specific run, even if the issue has since been reassigned. " +
		"Pass a full run UUID, or a short prefix with --issue <issue-id>. " +
		"By default, reuse the source working directory and resume its session when safe. " +
		"Use --fresh to start with a new session and working directory.",
	Args: exactArgs(1),
	RunE: runIssueRerunTask,
}

var issueCancelTaskCmd = &cobra.Command{
	Use:   "cancel-task <run-id>",
	Short: "Cancel an in-progress or queued run (interrupts in-flight agent)",
	Long: "Cancel a single run by its ID. Accepts the short ID prefix shown by `issue runs`. " +
		"Use --issue to scope short-ID resolution to a specific issue when ambiguous. " +
		"Triggers daemon-side interrupt of any in-flight agent so it stops emitting tool calls promptly.",
	Args: exactArgs(1),
	RunE: runIssueCancelTask,
}

var issueSearchCmd = &cobra.Command{
	Use:   "search <query>",
	Short: "Search issues by title, description, or comments",
	Long: "Search issues in the current workspace. The query matches issue titles,\n" +
		"descriptions, and comment bodies, so a conclusion that only lives in a\n" +
		"comment thread is still findable.\n\n" +
		"Done and cancelled issues are left out unless you pass --include-closed;\n" +
		"with it, cancelled issues rank below live ones unless the query is their\n" +
		"exact title or identifier.\n\n" +
		"A bare number or an identifier-shaped query (\"412\", \"AGE-412\") matches\n" +
		"the issue with that number. The prefix is not validated, and number\n" +
		"matches rank first, so pasting an identifier from another tracker can\n" +
		"put an unrelated local issue at the top of the results.\n\n" +
		"The MATCH column (match_source in --output json) reports the strongest\n" +
		"field that matched — title, description, or comment — and falls back to\n" +
		"\"comment\" for a number-only hit (\"title\" when the comments were not\n" +
		"fully searched). Treat it as a display hint, not a filter.\n\n" +
		"If the comments cannot all be searched in time, the command still\n" +
		"succeeds with the title and description matches. A note on stderr says\n" +
		"so, and --output json carries \"comments_incomplete\": true. An issue that\n" +
		"matches only in a comment may then be missing; narrow the search with\n" +
		"--project, or try again later.",
	Args: cobra.ExactArgs(1),
	RunE: runIssueSearch,
}

// validIssueStatuses are the 7 BUILT-IN status keys, present in every
// workspace. Since MUL-6243 a workspace may define additional custom statuses,
// so this is the list shown in help text and error messages, not the set of
// accepted values — see validateIssueStatus.
var validIssueStatuses = []string{
	"backlog", "todo", "in_progress", "in_review", "done", "blocked", "cancelled",
}

var validIssuePriorities = []string{
	"urgent", "high", "medium", "low", "none",
}

// issueListMaxPageSize mirrors the page clamp in the server's ListIssues
// handler; the two must move together.
const issueListMaxPageSize = 100

// issueListDefaultStatusCategories is every lifecycle category except closed:
// cancelled work is abandoned, so an unfiltered list should not present it
// next to live and finished work.
const issueListDefaultStatusCategories = "unstarted,started,done"

// validIssueSortColumns are the sort keys `issue list --sort` accepts. They
// mirror the server's ListIssues handler. "position" is the default and is
// always sorted ascending (the board's manual drag order), so --direction is
// only meaningful for the other columns.
var validIssueSortColumns = []string{
	"position", "title", "created_at", "start_date", "due_date", "priority",
}

// validIssueFields are the top-level keys /api/issues actually emits for
// `issue list` — i.e. the JSON tags of handler.IssueResponse
// (server/internal/handler/issue.go), minus reactions/attachments/
// source_context, which are omitempty and never set by the list endpoint
// (detail-only). TestValidIssueFieldsMatchListEndpointShape guards this
// against drifting from that struct. There is no plain "assignee" field —
// it is split into assignee_type/assignee_id — so that name is rejected
// rather than silently ignored.
var validIssueFields = []string{
	"id", "workspace_id", "number", "identifier", "title", "description",
	"status", "status_category", "status_name", "priority", "assignee_type",
	"assignee_id", "creator_type", "creator_id", "requester_id", "parent_issue_id",
	"duplicate_of", "blocked_by", "blocked_count", "project_id", "position", "stage", "start_date", "due_date", "created_at",
	"updated_at", "revision", "last_activity_at", "metadata", "properties",
	"labels",
}

// validIssueListFields are the --fields values `issue list` accepts:
// validIssueFields without description, which the list does not return
// (`issue get` does).
var validIssueListFields = slices.DeleteFunc(slices.Clone(validIssueFields), func(f string) bool {
	return f == "description"
})

// validIssueDetailFields are the top-level keys `multica issue get --fields`
// accepts: the issue-list fields plus the detail-only sections GetIssue can
// populate. `run_outcome` is intentionally absent: only the update response
// emits it, never GetIssue.
var validIssueDetailFields = append(append([]string{}, validIssueFields...),
	"description_revision", "blocking", "reactions", "attachments",
	"source_context", "autopilot_origin", "pinned_comments", "sub_issue_layout",
)

// directionalIssueSortColumns are the sort keys for which --direction is
// meaningful: every valid column except "position". Derived from
// validIssueSortColumns so the two stay in sync.
var directionalIssueSortColumns = func() []string {
	cols := make([]string, 0, len(validIssueSortColumns)-1)
	for _, c := range validIssueSortColumns {
		if c != "position" {
			cols = append(cols, c)
		}
	}
	return cols
}()

// validateIssueStatus checks the shape of a status key, not its membership.
//
// Since MUL-6243 a workspace can define custom statuses, so the CLI cannot know
// the valid set without a round trip. It validates the format locally — that
// still catches the common typo classes instantly and offline — and lets the
// server reject an unknown key, which it does with a 400 listing that
// workspace's actual statuses. Keeping a hard-coded list here would reject the
// custom statuses the feature exists to enable.
func validateIssueStatus(status string) error {
	trimmed := strings.ToLower(strings.TrimSpace(status))
	if trimmed == "" {
		return fmt.Errorf("invalid status %q; valid values: %s",
			status, strings.Join(validIssueStatuses, ", "))
	}
	if !issueStatusKeyPattern.MatchString(trimmed) {
		return fmt.Errorf(
			"invalid status %q; a status key is 1-32 characters of lowercase letters, digits or underscore. Built-in values: %s",
			status, strings.Join(validIssueStatuses, ", "))
	}
	return nil
}

// issueStatusKeyPattern mirrors the issue_status.key storage constraint.
var issueStatusKeyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_]{0,31}$`)

func validateIssuePriority(priority string) error {
	return validateIssueEnum("priority", priority, validIssuePriorities)
}

func validateIssueEnum(field, value string, allowed []string) error {
	for _, a := range allowed {
		if value == a {
			return nil
		}
	}
	return fmt.Errorf("invalid %s %q; valid values: %s", field, value, strings.Join(allowed, ", "))
}

func init() {
	issueCmd.AddCommand(issueListCmd)
	issueCmd.AddCommand(issueGetCmd)
	issueCmd.AddCommand(issuePullRequestsCmd)
	issueCmd.AddCommand(issueChildrenCmd)
	issueCmd.AddCommand(issueCreateCmd)
	issueCmd.AddCommand(issueUpdateCmd)
	issueCmd.AddCommand(issueEditDescriptionCmd)
	issueCmd.AddCommand(issueAssignCmd)
	issueCmd.AddCommand(issueStatusCmd)
	issueCmd.AddCommand(issueDeleteCmd)
	issueCmd.AddCommand(issueReorderCmd)
	issueCmd.AddCommand(issueCommentCmd)
	issueCmd.AddCommand(issueSubscriberCmd)
	issueCmd.AddCommand(issueRunsCmd)
	issueCmd.AddCommand(issueRunMessagesCmd)
	issueCmd.AddCommand(issueUsageCmd)
	issueCmd.AddCommand(issueRerunCmd)
	issueCmd.AddCommand(issueRerunTaskCmd)
	issueCmd.AddCommand(issueCancelTaskCmd)
	issueCmd.AddCommand(issueSearchCmd)

	issueCommentCmd.AddCommand(issueCommentListCmd)
	issueCommentCmd.AddCommand(issueCommentAddCmd)
	issueCommentCmd.AddCommand(issueCommentUpdateCmd)
	issueCommentCmd.AddCommand(issueCommentDeleteCmd)
	issueCommentCmd.AddCommand(issueCommentResolveCmd)
	issueCommentCmd.AddCommand(issueCommentUnresolveCmd)
	issueCommentCmd.AddCommand(issueCommentPinCmd)
	issueCommentCmd.AddCommand(issueCommentUnpinCmd)

	issueSubscriberCmd.AddCommand(issueSubscriberListCmd)
	issueSubscriberCmd.AddCommand(issueSubscriberAddCmd)
	issueSubscriberCmd.AddCommand(issueSubscriberRemoveCmd)

	// issue list
	issueListCmd.Flags().String("output", "table", "Output format: table or json")
	issueListCmd.Flags().Bool("blocked", false, "Only issues still waiting on unfinished blockers (issues added with --blocked-by, or earlier stages)")
	issueListCmd.Flags().Bool("full-id", false, "Show full UUIDs in table output")
	issueListCmd.Flags().String("status", "", "Filter by status (comma-separated keys; overrides the default that hides cancelled issues)")
	issueListCmd.Flags().Bool("include-closed", false, "Include cancelled issues (and custom closed statuses), which are hidden by default")
	issueListCmd.Flags().String("priority", "", "Filter by priority")
	issueListCmd.Flags().String("assignee", "", "Filter by assignee name (member, agent, or squad; fuzzy match)")
	issueListCmd.Flags().String("assignee-id", "", "Filter by assignee UUID — member, agent, or squad (mutually exclusive with --assignee)")
	issueListCmd.Flags().String("project", "", "Filter by project ID")
	issueListCmd.Flags().String("updated-since", "", "Include issues updated at or after this RFC3339 timestamp; requires --updated-until (keep both bounds fixed across pages)")
	issueListCmd.Flags().String("updated-until", "", "Include issues updated before this RFC3339 timestamp; requires --updated-since")
	issueListCmd.Flags().StringSlice("metadata", nil, "Filter by metadata key=value (repeatable; combined with AND). Value is JSON-parsed: 'true'/'false' → bool, numbers → number, otherwise string. Wrap as '\"42\"' to force a string when the value would otherwise sniff as a number.")
	issueListCmd.Flags().StringArray("property", nil, `Filter by custom property, written as "Name=Value" or as a comparison such as "Score>=3", "Ship Date<2026-01-01" or "Notes~=review" (repeatable, one member per flag; quote it so the shell does not read < and > as redirection). Name is a property name (case-insensitive) or its UUID; a name containing =, <, >, ! or ~ has to be given by UUID. Use __none__ to match issues where the property is unset; it works for every type, so an option or member actually named __none__ has to be given by id. Repeating a property matches ANY of its members; different properties must ALL match. The per-type value forms and comparisons are in the command description above.`)
	issueListCmd.Flags().Int("limit", 50, fmt.Sprintf("Page size, 1 to %d (the server returns at most %d issues per request; use --offset to page through more)", issueListMaxPageSize, issueListMaxPageSize))
	issueListCmd.Flags().Int("offset", 0, "Number of issues to skip (for pagination; while --output json reports has_more, advance it by the number of issues in that same response)")
	issueListCmd.Flags().String("sort", "", "Sort column: position (default, manual board order), title, created_at, start_date, due_date, priority, or property:<name-or-id> to sort by a custom property (select properties sort by option order)")
	issueListCmd.Flags().String("direction", "", "Sort direction (asc or desc); requires --sort to be a non-position column or a property sort (position is always ascending)")
	issueListCmd.Flags().String("fields", "", "JSON output only: comma-separated list of issue fields to include (e.g. id,title,status,priority). The server projects the page when it supports the fields parameter, and the CLI still filters client-side for older servers. Omit for the full issue object, in which description is null: a list does not return descriptions (read one issue's with issue get). Valid fields: "+strings.Join(validIssueListFields, ", "))
	issueListCmd.Flags().Bool("resolve-properties", false, resolvePropertiesHelp)

	// issue get
	issueGetCmd.Flags().String("output", "json", "Output format: table or json")
	issueGetCmd.Flags().Bool("resolve-properties", false, resolvePropertiesHelp)
	issueGetCmd.Flags().String("fields", "", "JSON output only: comma-separated list of issue fields to include (e.g. id,title,status,description). The server filters the response and skips reads for excluded fields; omit for the full issue object. Valid fields: "+strings.Join(validIssueDetailFields, ", "))
	issueGetCmd.Flags().Bool("compact", false, "JSON output only: drop null-valued keys and empty arrays/objects from the response to shrink the payload an agent reads.")

	// issue pull-requests
	issuePullRequestsCmd.Flags().String("output", "table", "Output format: table or json")
	issuePullRequestsCmd.AddCommand(issuePullRequestsLinkCmd)
	issuePullRequestsCmd.AddCommand(issuePullRequestsUnlinkCmd)
	issuePullRequestsLinkCmd.Flags().String("output", "table", "Output format: table or json")
	issuePullRequestsUnlinkCmd.Flags().String("output", "table", "Output format: table or json")

	issueChildrenCmd.Flags().String("output", "table", "Output format: table or json")
	issueChildrenCmd.Flags().Bool("full-id", false, "Show full UUIDs in table output")

	// issue create
	issueCreateCmd.Flags().String("title", "", "Issue title (required)")
	issueCreateCmd.Flags().String("description", "", "Issue description (preserves literal text. Use --description-stdin or --description-file for multi-line input)")
	issueCreateCmd.Flags().Bool("description-stdin", false, "Read issue description from stdin (preserves multi-line content verbatim)")
	issueCreateCmd.Flags().String("description-file", "", "Read issue description from a UTF-8 file (preserves multi-line content verbatim; use this on Windows when stdin piping mangles non-ASCII bytes). The path must be inside the current working directory unless --allow-external-file is set.")
	issueCreateCmd.Flags().Bool("allow-external-file", false, "Allow --description-file / --attachment to read a path outside the current working directory. Off by default so a stale file from another run/environment can't be picked up (MUL-4252).")
	issueCreateCmd.Flags().String("status", "", "Issue status")
	issueCreateCmd.Flags().String("priority", "", "Issue priority")
	issueCreateCmd.Flags().String("pr-auto-complete", "", "Change status when linked PRs merge: on or off (saved atomically on supported servers)")
	issueCreateCmd.Flags().String("assignee", "", "Assignee name (member, agent, or squad; fuzzy match)")
	issueCreateCmd.Flags().String("assignee-id", "", "Assignee UUID — member, agent, or squad (mutually exclusive with --assignee)")
	issueCreateCmd.Flags().Bool("assignee-picker", false, "Assign to the agent or squad selected in Quick Create (requires quick-create task context; mutually exclusive with --assignee and --assignee-id)")
	issueCreateCmd.Flags().String("parent", "", "Parent issue ID")
	issueCreateCmd.Flags().StringArray("blocked-by", nil, "Issue to wait for before starting (repeatable; UUID or identifier)")
	issueCreateCmd.Flags().Int("stage", 0, "Stage ordinal (>=1) grouping this sub-issue into an ordered barrier group under its parent; omit for unstaged. Later stages wait for all earlier stages. Use todo for automatic start; for a parent checkpoint, use a parked status or leave the child unassigned in a status with no workflow handoff.")
	issueCreateCmd.Flags().String("project", "", "Project ID")
	issueCreateCmd.Flags().String("start-date", "", "Start date (calendar day, YYYY-MM-DD)")
	issueCreateCmd.Flags().String("due-date", "", "Due date (calendar day, YYYY-MM-DD)")
	issueCreateCmd.Flags().Bool("allow-duplicate", false, "Allow creating an issue even when an active duplicate exists")
	issueCreateCmd.Flags().Bool("no-start", false, "Suppress starting an agent or squad run for this create write only (does not park the issue or stop later stage/blocker unblocks)")
	issueCreateCmd.Flags().String("output", "json", "Output format: table or json")
	issueCreateCmd.Flags().StringArray("attachment", nil, "File path to attach (one literal path per flag; repeat --attachment for multiple files). Each file is uploaded and its markdown reference is appended to the description, which is what makes it render on the issue page. To place it inline instead, reference the same path in the description (e.g. ![shot](./a.png)); that link is rewritten to the uploaded file")
	issueCreateCmd.Flags().StringSlice("attachment-id", nil, "Existing attachment UUID(s) to bind to the created issue; one the description does not reference is appended to it (can be specified multiple times)")
	issueCreateCmd.Flags().StringArray("property", nil, `Set a custom property atomically with creation as "Name=Value" (repeatable, one distinct property per flag). Multi-value properties use comma-separated values; multi_text/multi_url also accept JSON arrays (required for commas in entries or values starting with "["). Property and option/member names are case-insensitive; UUIDs are accepted. Filter-only __none__, >=, <=, and != forms are rejected.`)

	// issue update
	issueUpdateCmd.Flags().String("title", "", "New title")
	issueUpdateCmd.Flags().String("description", "", "New description (preserves literal text. Use --description-stdin or --description-file for multi-line input)")
	issueUpdateCmd.Flags().Bool("description-stdin", false, "Read new description from stdin (preserves multi-line content verbatim)")
	issueUpdateCmd.Flags().String("description-file", "", "Read new description from a UTF-8 file (preserves multi-line content verbatim; use this on Windows when stdin piping mangles non-ASCII bytes). The path must be inside the current working directory unless --allow-external-file is set.")
	issueUpdateCmd.Flags().Int64("description-base-revision", 0, "The description_revision `N` from multica issue get that your new description was written from. Changes made since then are merged in when live description editing is on and the update changes nothing else (no other field flags or --attachment), and the update is refused only where both changed the same paragraphs; otherwise the update is refused if the description changed at all. Without it the description is replaced as given.")
	issueUpdateCmd.Flags().Bool("allow-external-file", false, "Allow --description-file / --attachment to read a path outside the current working directory. Off by default so a stale temp file from another run/environment can't be picked up (MUL-4252).")
	issueUpdateCmd.Flags().StringArray("attachment", nil, "Local file path to attach (one literal path per flag; repeat --attachment for multiple files); references are appended to the end of the description, except where the description already links the same path (e.g. ![shot](./a.png)), which is rewritten to the uploaded file in place")
	issueUpdateCmd.Flags().String("status", "", "New status")
	issueUpdateCmd.Flags().String("priority", "", "New priority")
	issueUpdateCmd.Flags().String("pr-auto-complete", "", "Change status when linked PRs merge: on or off (on takes effect at the next PR event)")
	issueUpdateCmd.Flags().String("assignee", "", "New assignee name (member, agent, or squad; fuzzy match)")
	issueUpdateCmd.Flags().String("assignee-id", "", "New assignee UUID — member, agent, or squad (mutually exclusive with --assignee)")
	issueUpdateCmd.Flags().String("project", "", "Project ID")
	issueUpdateCmd.Flags().String("start-date", "", "New start date (calendar day, YYYY-MM-DD; pass empty string to clear)")
	issueUpdateCmd.Flags().String("due-date", "", "New due date (calendar day, YYYY-MM-DD)")
	issueUpdateCmd.Flags().String("parent", "", "Parent issue ID (use --parent \"\" to clear)")
	issueUpdateCmd.Flags().StringArray("blocked-by", nil, "Add an issue to wait for (repeatable; UUID or identifier)")
	issueUpdateCmd.Flags().StringArray("remove-blocked-by", nil, "Remove a manual blocker (repeatable; stage waits follow stage/parent)")
	issueUpdateCmd.Flags().Int("stage", 0, "Stage ordinal (>=1) for this sub-issue; see issue create --stage")
	issueUpdateCmd.Flags().Float64("position", 0, "Ordering position within the board column (lower sorts first); prefer issue reorder for relative moves")
	issueUpdateCmd.Flags().Bool("no-start", false, "Apply the update without starting an agent run")
	issueUpdateCmd.Flags().String("duplicate-of", "", "Mark the issue as a duplicate of this original issue (key like MUL-123, or full UUID) and cancel it; --status, if given, must be cancelled, and description/attachment changes must go in a separate update")
	issueUpdateCmd.Flags().String("output", "json", "Output format: table or json")

	// issue edit-description
	issueEditDescriptionCmd.Flags().String("old", "", "Exact text to replace (this or --old-file is required)")
	issueEditDescriptionCmd.Flags().String("old-file", "", "Read the text to replace from a UTF-8 file")
	issueEditDescriptionCmd.Flags().String("new", "", "Replacement text; \"\" deletes it (this or --new-file is required)")
	issueEditDescriptionCmd.Flags().String("new-file", "", "Read the replacement from a UTF-8 file")
	issueEditDescriptionCmd.Flags().Bool("replace-all", false, "Replace every occurrence of --old")
	issueEditDescriptionCmd.Flags().String("output", "json", "Output format: table or json")

	// issue status
	issueStatusCmd.Flags().Bool("no-start", false, "Change status without starting an agent run")
	issueStatusCmd.Flags().String("duplicate-of", "", "Mark the issue as a duplicate of this original issue (key like MUL-123, or full UUID); the status must be cancelled")
	issueStatusCmd.Flags().String("output", "table", "Output format: table or json")

	// issue delete
	issueDeleteCmd.Flags().BoolP("yes", "y", false, "Skip the confirmation prompt")
	issueDeleteCmd.Flags().Bool("dry-run", false, "List what would be deleted without deleting")
	issueDeleteCmd.Flags().String("output", "table", "Output format: table or json")

	// issue reorder
	registerIssueReorderFlags(issueReorderCmd)

	// issue assign
	issueAssignCmd.Flags().String("to", "", "Assignee name (member, agent, or squad; fuzzy match)")
	issueAssignCmd.Flags().String("to-id", "", "Assignee UUID — member, agent, or squad (mutually exclusive with --to)")
	issueAssignCmd.Flags().Bool("unassign", false, "Remove current assignee")
	issueAssignCmd.Flags().Bool("no-start", false, "Assign ownership without starting an agent run")
	issueAssignCmd.Flags().String("output", "json", "Output format: table or json")

	// issue comment list
	issueCommentListCmd.Flags().String("output", "table", "Output format: table or json")
	issueCommentListCmd.Flags().Int("limit", 0, "Maximum comments to return on the default list (1–2000; server default is 200). Each page also includes any ancestor comments needed to keep reply chains connected, so deduplicate by id across --before pages. Cannot be combined with --since, --roots-only, --recent, or --thread.")
	issueCommentListCmd.Flags().String("since", "", "Only return comments created after this timestamp (RFC3339)")
	issueCommentListCmd.Flags().String("thread", "", "Comment UUID — return the thread containing this comment (root + every descendant). May be a root or a reply id.")
	issueCommentListCmd.Flags().Int("tail", 0, "Only valid with --thread. Cap reply count to the N most recent replies; the thread root is always included (even with --tail 0). Use --before/--before-id to scroll to older replies.")
	issueCommentListCmd.Flags().Int("recent", 0, "Return the N most recently active threads. N caps THREADS, not comments: every thread carries its root plus EVERY descendant with no per-thread cap, so on an issue with fewer than N root threads this returns the entire history (minus folded resolved threads). Prefer two bounded reads: scan with --roots-only --summary, then open selected threads with --thread <id> --tail N. Use --before/--before-id from the previous response to scroll to older threads.")
	issueCommentListCmd.Flags().Bool("roots-only", false, "Only return top-level comments (parent_id is null). Each root also carries reply_count + last_activity_at so you can triage which thread to open.")
	issueCommentListCmd.Flags().Bool("compact", false, "JSON output only: drop response fields that carry no information for a reader — the issue_id echoed from the request path, source_task_id, updated_at when identical to created_at, null-valued fields, empty arrays, and the structured copy of a question card its content already spells out (question_open, question_answered_at, question_answer_comment_id and question_dismissed still report its state). Content and identity fields pass through untouched. Recommended for agent reads; composes with any mode.")
	issueCommentListCmd.Flags().Bool("summary", false, "Clip each comment's content to a short preview (sets content_truncated) so you can scan a list without pulling full bodies. Composes with any mode.")
	issueCommentListCmd.Flags().Bool("full", false, "Do not fold resolved threads. By default the complete-thread reads (default list, --recent, --thread without --tail) are folded — a resolved thread collapses to its root + conclusion, with the dropped count reported on the root — so you do not pay tokens for settled discussion. --full only turns folding off: the default list still returns one --limit page, so read a folded discussion with --thread <id> --full. If truncated, use --tail and follow the reply cursors. No effect on --since/--tail/--roots-only reads, which are never folded.")
	issueCommentListCmd.Flags().String("before", "", "Cursor (RFC3339Nano timestamp). On the default list or --roots-only (without --since): comment cursor (created_at). With --recent: thread cursor (last_activity_at). With --thread + --tail: reply cursor (reply created_at). Read from the X-Multica-Next-Before response header, printed on stderr; must be paired with --before-id.")
	issueCommentListCmd.Flags().String("before-id", "", "Cursor UUID. On the default list or --roots-only (without --since): oldest comment UUID. With --recent: thread root UUID. With --thread + --tail: oldest reply UUID. Read from the X-Multica-Next-Before-Id response header; must be paired with --before.")

	// issue runs
	issueRunsCmd.Flags().String("output", "table", "Output format: table or json")
	issueRunsCmd.Flags().Bool("full-id", false, "Show full run UUIDs in table output")
	issueRunsCmd.Flags().Bool("active", false, "Only in-flight runs (queued, dispatched, running, waiting_local_directory) instead of the full execution history. Answers \"is an agent working on this right now\" without pulling every past run.")
	issueRunsCmd.Flags().Bool("siblings", false, "Widen to this issue's sub-issue family — its parent (or itself, when it has no parent) plus every child of that parent — so you can see whether another run is already working alongside you before starting overlapping code or PR work. Implies --active. Returns a compact per-run row (run, issue, agent, status, started) rather than the full execution-log record. Ordered running-first, newest-first within a status, and capped at 20 rows; when the cap truncates the answer the CLI says so on stderr, so a short list is never mistaken for a complete one. Advisory only: it reports work in flight, it does not reserve or serialise anything.")

	// issue usage
	issueUsageCmd.Flags().String("output", "table", "Output format: table or json")

	// issue rerun
	issueRerunCmd.Flags().String("output", "json", "Output format: table or json")
	// issue rerun-task
	issueRerunTaskCmd.Flags().String("output", "json", "Output format: table or json")
	issueRerunTaskCmd.Flags().String("issue", "", "Issue ID/key to scope short run ID prefix resolution")
	issueRerunTaskCmd.Flags().Bool("fresh", false, "Start with a new session and working directory")
	// issue cancel-task
	issueCancelTaskCmd.Flags().String("output", "json", "Output format: table or json")
	issueCancelTaskCmd.Flags().String("issue", "", "Issue ID/key to scope short run ID prefix resolution")
	// issue run-messages
	issueRunMessagesCmd.Flags().String("output", "json", "Output format: table or json")
	issueRunMessagesCmd.Flags().Int("since", 0, "Only return messages after this sequence number")
	issueRunMessagesCmd.Flags().String("issue", "", "Issue ID/key to scope short run ID prefix resolution")

	// issue comment add
	issueCommentAddCmd.Flags().String("content", "", "Comment content (preserves literal text. Use --content-stdin or --content-file for multi-line input)")
	issueCommentAddCmd.Flags().Bool("content-stdin", false, "Read comment content from stdin (preserves multi-line content verbatim)")
	issueCommentAddCmd.Flags().String("content-file", "", "Read comment content from a UTF-8 file (preserves multi-line content verbatim; use this on Windows when stdin piping mangles non-ASCII bytes). The path must be inside the current working directory unless --allow-external-file is set.")
	issueCommentAddCmd.Flags().Bool("allow-external-file", false, "Allow --content-file / --attachment to read a path outside the current working directory. Off by default so a stale file from another run/environment can't be picked up (MUL-4252).")
	issueCommentAddCmd.Flags().String("parent", "", "Parent comment ID to reply under. A comment-triggered agent run must reply under its trigger comment, or under the --parent listed for each thread when it answers several; omitting --parent to post a top-level comment is rejected")
	issueCommentAddCmd.Flags().StringArray("attachment", nil, "File path to attach (one literal path per flag; repeat --attachment for multiple files). To show an image at a specific spot, reference the same path in the content (e.g. ![shot](./a.png)); that link is rewritten to the uploaded file before posting. Non-image files, HTML included, show as file cards that open in the viewer; to render a chart inside the comment, put a fenced html or mermaid code block in the content instead")
	issueCommentAddCmd.Flags().StringArray("action", nil, "Attach a one-click built-in issue action below the comment (repeatable, up to 3; agent runs only). Formats: status=<key>, duplicate=<issue-id>, assign=<name|id|none>, priority=<urgent|high|medium|low|none>, resolve")
	issueCommentAddCmd.Flags().StringSlice("steer", nil, "Run ID (full UUID or short prefix) whose in-progress turn should receive this comment instead of a follow-up run (repeatable)")
	issueCommentAddCmd.Flags().Bool("steer-active", false, "Add this comment to the running turn of every agent on this issue you may steer, and of any other recipient that is running")
	issueCommentAddCmd.Flags().Bool("replace-pending", false, "Replace earlier unconfirmed plain replies to this parent in the current agent run")
	issueCommentAddCmd.Flags().String("idempotency-key", "", "Key that makes resending this comment safe: a retry with the same key returns the comment already posted instead of posting it again. Inside an agent run the CLI derives one from the run, issue, parent, content and attachments")
	issueCommentAddCmd.Flags().String("output", "json", "Output format: table or json")

	// issue comment update
	issueCommentUpdateCmd.Flags().String("content", "", "New comment content (preserves literal text. Use --content-stdin or --content-file for multi-line input)")
	issueCommentUpdateCmd.Flags().Bool("content-stdin", false, "Read new comment content from stdin (preserves multi-line content verbatim)")
	issueCommentUpdateCmd.Flags().String("content-file", "", "Read new comment content from a UTF-8 file (preserves multi-line content verbatim; use this on Windows when stdin piping mangles non-ASCII bytes). The path must be inside the current working directory unless --allow-external-file is set.")
	issueCommentUpdateCmd.Flags().Bool("allow-external-file", false, "Allow --content-file to read a path outside the current working directory. Off by default so a stale file from another run/environment can't be picked up (MUL-4252).")
	issueCommentUpdateCmd.Flags().Int64("expected-revision", 0, "Current positive comment revision from issue comment list <issue-id> --thread <comment-id> --full --output json (required; prevents overwriting a concurrent edit)")
	issueCommentUpdateCmd.Flags().String("output", "json", "Output format: table or json")

	// issue comment resolve/unresolve
	issueCommentResolveCmd.Flags().String("output", "json", "Output format: table or json")
	issueCommentUnresolveCmd.Flags().String("output", "json", "Output format: table or json")
	issueCommentPinCmd.Flags().String("output", "json", "Output format: table or json")
	issueCommentUnpinCmd.Flags().String("output", "json", "Output format: table or json")

	// issue search
	issueSearchCmd.Flags().Int("limit", 20, "Maximum number of results to return")
	issueSearchCmd.Flags().Bool("include-closed", false, "Include done and cancelled issues")
	issueSearchCmd.Flags().String("project", "", "Filter by project ID")
	issueSearchCmd.Flags().String("output", "table", "Output format: table or json")

	// issue subscriber list
	issueSubscriberListCmd.Flags().String("output", "table", "Output format: table or json")

	// issue subscriber add
	issueSubscriberAddCmd.Flags().String("user", "", "Member or agent name to subscribe (fuzzy match; defaults to the caller)")
	issueSubscriberAddCmd.Flags().String("user-id", "", "Member or agent UUID to subscribe (mutually exclusive with --user)")
	issueSubscriberAddCmd.Flags().String("output", "json", "Output format: table or json")

	// issue subscriber remove
	issueSubscriberRemoveCmd.Flags().String("user", "", "Member or agent name to unsubscribe (fuzzy match; defaults to the caller)")
	issueSubscriberRemoveCmd.Flags().String("user-id", "", "Member or agent UUID to unsubscribe (mutually exclusive with --user)")
	issueSubscriberRemoveCmd.Flags().String("output", "json", "Output format: table or json")
}

// Issue commands

func runIssueList(cmd *cobra.Command, _ []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	if client.WorkspaceID == "" {
		if _, err := requireWorkspaceID(cmd); err != nil {
			return err
		}
	}

	// The server clamps limit and applies its own default when the flag is
	// missing, so reject a value it cannot honour up front (before any
	// request) rather than report a page that was never returned. Same
	// reasoning as the --direction guard below.
	limit, _ := cmd.Flags().GetInt("limit")
	if limit < 1 || limit > issueListMaxPageSize {
		return fmt.Errorf("--limit must be between 1 and %d (the server returns at most %d issues per request); use --offset to page through more", issueListMaxPageSize, issueListMaxPageSize)
	}
	offset, _ := cmd.Flags().GetInt("offset")
	if offset < 0 {
		return fmt.Errorf("--offset must be zero or greater")
	}
	// Also before any request: the filters below resolve names over the API,
	// and a failure there would hide what is wrong with --fields.
	fields, err := parseIssueListFieldsFlag(cmd)
	if err != nil {
		return err
	}

	params := url.Values{}
	params.Set("workspace_id", client.WorkspaceID)
	if blocked, _ := cmd.Flags().GetBool("blocked"); blocked {
		params.Set("blocked", "true")
	}
	since, _ := cmd.Flags().GetString("updated-since")
	until, _ := cmd.Flags().GetString("updated-until")
	if cmd.Flags().Changed("updated-since") != cmd.Flags().Changed("updated-until") {
		return fmt.Errorf("--updated-since and --updated-until must be set together")
	}
	if cmd.Flags().Changed("updated-since") {
		start, err := time.Parse(time.RFC3339Nano, since)
		if err != nil {
			return fmt.Errorf("invalid --updated-since; expected an RFC3339 timestamp: %w", err)
		}
		end, err := time.Parse(time.RFC3339Nano, until)
		if err != nil {
			return fmt.Errorf("invalid --updated-until; expected an RFC3339 timestamp: %w", err)
		}
		if !start.Before(end) {
			return fmt.Errorf("--updated-since must be before --updated-until")
		}
		params.Set("date_field", "updated_at")
		params.Set("date_start", since)
		params.Set("date_end", until)
	}
	if v, _ := cmd.Flags().GetString("status"); v != "" {
		params.Set("status", v)
	} else if includeClosed, _ := cmd.Flags().GetBool("include-closed"); !includeClosed {
		// Categories rather than a status list, so the server also hides custom
		// closed-category statuses. A server that predates status_category
		// ignores it and returns every issue, as before.
		params.Set("status_category", issueListDefaultStatusCategories)
	}
	if v, _ := cmd.Flags().GetString("priority"); v != "" {
		params.Set("priority", v)
	}
	params.Set("limit", fmt.Sprintf("%d", limit))
	if offset > 0 {
		params.Set("offset", fmt.Sprintf("%d", offset))
	}
	_, aID, hasAssignee, resolveErr := pickAssigneeFromFlags(ctx, client, cmd, "assignee", "assignee-id", issueAssigneeKinds)
	if resolveErr != nil {
		return fmt.Errorf("resolve assignee: %w", resolveErr)
	}
	if hasAssignee {
		params.Set("assignee_id", aID)
	}
	if v, _ := cmd.Flags().GetString("project"); v != "" {
		project, err := resolveProjectID(ctx, client, v)
		if err != nil {
			return err
		}
		params.Set("project_id", project.ID)
	}
	if mdFlags, _ := cmd.Flags().GetStringSlice("metadata"); len(mdFlags) > 0 {
		filter, err := buildMetadataFilterQueryParam(mdFlags)
		if err != nil {
			return err
		}
		params.Set("metadata", filter)
	}
	// --property filtering and property:<ref> sorting both address definitions
	// by name or UUID, so they share a single catalog fetch. An actor filter
	// and --resolve-properties share one member request the same way.
	const propertySortPrefix = "property:"
	propertyFlags, _ := cmd.Flags().GetStringArray("property")
	sortVal, _ := cmd.Flags().GetString("sort")
	var properties []propertyDTO
	var members memberDirectory
	if len(propertyFlags) > 0 || strings.HasPrefix(sortVal, propertySortPrefix) {
		var err error
		if properties, err = fetchProperties(ctx, client); err != nil {
			return err
		}
	}
	if len(propertyFlags) > 0 {
		filter, err := buildPropertiesFilterQueryParam(ctx, client, &members, properties, propertyFlags)
		if err != nil {
			return err
		}
		params.Set("properties", filter)
	}
	if strings.HasPrefix(sortVal, propertySortPrefix) {
		property, err := resolveSortableProperty(properties, strings.TrimPrefix(sortVal, propertySortPrefix))
		if err != nil {
			return err
		}
		params.Set("sort", propertySortPrefix+property.ID)
	} else if sortVal != "" {
		valid := false
		for _, c := range validIssueSortColumns {
			if c == sortVal {
				valid = true
				break
			}
		}
		if !valid {
			return fmt.Errorf("invalid --sort %q; valid values: %s, or property:<name-or-id> for a custom property", sortVal, strings.Join(validIssueSortColumns, ", "))
		}
		params.Set("sort", sortVal)
	}
	if v, _ := cmd.Flags().GetString("direction"); v != "" {
		d := strings.ToLower(v)
		if d != "asc" && d != "desc" {
			return fmt.Errorf("invalid --direction %q; valid values: asc, desc", v)
		}
		// position (the manual board order) is always ascending, so the server
		// ignores --direction for it. Reject the combination up front rather
		// than silently dropping the flag — a passed-but-ignored flag is a
		// footgun, especially in scripts.
		if sortVal == "" || sortVal == "position" {
			return fmt.Errorf("--direction requires --sort to be one of %s, or a property:<name-or-id> sort; position (the default manual board order) is always ascending", strings.Join(directionalIssueSortColumns, ", "))
		}
		params.Set("direction", d)
	}

	if len(fields) > 0 {
		// Ask the server to project the page as well: the client-side filter
		// below still runs for older servers, but on a current server the
		// omitted fields are not transferred at all. Only in JSON mode: the
		// flag documents itself as JSON-only.
		if outputFormat, _ := cmd.Flags().GetString("output"); outputFormat == "json" {
			params.Set("fields", strings.Join(fields, ","))
		}
		outputFormat, _ := cmd.Flags().GetString("output")
		if err := checkResolvePropertiesFields(cmd, fields, outputFormat == "json"); err != nil {
			return err
		}
	}

	path := "/api/issues"
	if len(params) > 0 {
		path += "?" + params.Encode()
	}

	var result map[string]any
	if err := client.GetJSON(ctx, path, &result); err != nil {
		return fmt.Errorf("list issues: %w", err)
	}

	issuesRaw, _ := result["issues"].([]any)
	total, totalOK := result["total"].(float64)
	returned := len(issuesRaw)
	// total cannot end a walk on its own. The server answers with the row
	// count it just returned when its count query fails, and a newer backend
	// may drop the field; either one reports has_more false beside a full page
	// and truncates the walk in silence. So total is trusted only when it is
	// larger than this page, which a failed count never is; otherwise the page
	// decides. The one cost is a first page that fills exactly: it cannot tell
	// a genuine total from a failed count, so it probes onward and the next
	// request comes back empty.
	totalTrusted := totalOK && int(total) > returned
	hasMore := false
	switch {
	case returned == 0:
		// An empty page ends a walk whatever total says.
	case totalTrusted:
		hasMore = offset+returned < int(total)
	default:
		hasMore = returned == limit
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		// --fields runs first so a page that drops `properties` never pays for
		// the catalog and member requests resolving it would need. Combining
		// the two with `properties` filtered out is rejected above, so nothing
		// resolvable is deleted before it is resolved.
		if len(fields) > 0 {
			filterIssueFields(issuesRaw, fields)
		}
		if resolve, _ := cmd.Flags().GetBool("resolve-properties"); resolve {
			if err := resolveIssueProperties(ctx, client, properties, &members, issuesRaw); err != nil {
				return err
			}
		}
		wrapped := map[string]any{
			"issues":   issuesRaw,
			"total":    int(total),
			"limit":    limit,
			"offset":   offset,
			"has_more": hasMore,
		}
		return cli.PrintJSON(os.Stdout, wrapped)
	}

	fullID, _ := cmd.Flags().GetBool("full-id")
	printIssueListTable(ctx, client, issuesRaw, fullID)
	// Page footer on stderr so stdout stays a plain table. It speaks whenever
	// there is more or the page was offset, and stays silent for a short
	// first page. "of N" appears only while total is trusted, so the line
	// never claims a page is the whole list beside a pointer to the next one.
	switch {
	case returned == 0 && offset > 0:
		if totalTrusted {
			fmt.Fprintf(os.Stderr, "No issues at --offset %d (%d total).\n", offset, int(total))
		} else {
			fmt.Fprintf(os.Stderr, "No issues at --offset %d.\n", offset)
		}
	case hasMore || offset > 0:
		line := fmt.Sprintf("Showing issues %d-%d.", offset+1, offset+returned)
		if totalTrusted {
			line = fmt.Sprintf("Showing %d-%d of %d issues.", offset+1, offset+returned, int(total))
		}
		if hasMore {
			line += fmt.Sprintf(" Next page: --offset %d", offset+returned)
		}
		fmt.Fprintln(os.Stderr, line)
	}
	return nil
}

// printIssueListTable prints issue rows in the `issue list` table layout.
func printIssueListTable(ctx context.Context, client *cli.APIClient, issuesRaw []any, fullID bool) {
	headers := []string{"KEY", "TITLE", "STATUS", "PRIORITY", "ASSIGNEE", "START DATE", "DUE DATE"}
	if fullID {
		headers = []string{"KEY", "ID", "TITLE", "STATUS", "PRIORITY", "ASSIGNEE", "START DATE", "DUE DATE"}
	}
	actors := loadActorDisplayLookup(ctx, client)
	rows := make([][]string, 0, len(issuesRaw))
	for _, raw := range issuesRaw {
		issue, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		assignee := formatAssignee(issue, actors)
		startDate := strVal(issue, "start_date")
		if startDate != "" && len(startDate) >= 10 {
			startDate = startDate[:10]
		}
		dueDate := strVal(issue, "due_date")
		if dueDate != "" && len(dueDate) >= 10 {
			dueDate = dueDate[:10]
		}
		row := []string{
			issueDisplayKey(issue),
			strVal(issue, "title"),
			strVal(issue, "status"),
			strVal(issue, "priority"),
			assignee,
			startDate,
			dueDate,
		}
		if fullID {
			row = []string{
				issueDisplayKey(issue),
				strVal(issue, "id"),
				strVal(issue, "title"),
				strVal(issue, "status"),
				strVal(issue, "priority"),
				assignee,
				startDate,
				dueDate,
			}
		}
		rows = append(rows, row)
	}
	cli.PrintTable(os.Stdout, headers, rows)
}

func runIssuePullRequests(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	issueRef, err := resolveIssuePathRef(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve issue: %w", err)
	}

	var result map[string]any
	if err := client.GetJSON(ctx, issuePullRequestsPath(issueRef.ID), &result); err != nil {
		return fmt.Errorf("list issue pull requests: %w", err)
	}
	return printIssuePullRequestsResult(cmd, result)
}

func issuePullRequestsPath(issueID string) string {
	return "/api/issues/" + url.PathEscape(issueID) + "/pull-requests"
}

// printIssuePullRequestsResult prints the issue's pull request list, which is
// also what link and unlink return, so every subcommand shows the result.
func printIssuePullRequestsResult(cmd *cobra.Command, result map[string]any) error {
	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, result)
	}

	prs, _ := result["pull_requests"].([]any)
	printIssuePullRequestsTable(normalizePullRequestList(prs))
	if autoComplete, ok := result["auto_complete"].(map[string]any); ok {
		printIssuePRAutoComplete(autoComplete)
	}
	if autoLink, ok := result["auto_link"].(map[string]any); ok {
		printIssuePRAutoLink(autoLink)
	}
	return nil
}

func runIssuePullRequestsLink(cmd *cobra.Command, args []string) error {
	ref := strings.TrimSpace(args[1])
	if ref == "" {
		return fmt.Errorf("pull request URL is required")
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	issueRef, err := resolveIssueRef(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve issue: %w", err)
	}

	// The endpoint also accepts the id of a PR this workspace mirrors, which
	// is how an unlinked PR (still listed by its id) is restored.
	body := map[string]string{"url": ref}
	if uuidRegexp.MatchString(ref) {
		body = map[string]string{"pull_request_id": strings.ToLower(ref)}
	}
	var result map[string]any
	if err := client.PostJSON(ctx, issuePullRequestsPath(issueRef.ID), body, &result); err != nil {
		if isUnsyncedPullRequestError(err) {
			// The generic not-found message would send the user hunting for a
			// wrong ID; the PR is simply not mirrored here yet.
			return fmt.Errorf("pull request %s is not in this workspace yet: it can be linked once its repository is connected to Multica and the PR has synced", ref)
		}
		return fmt.Errorf("link pull request: %w", err)
	}
	return printIssuePullRequestsResult(cmd, result)
}

func runIssuePullRequestsUnlink(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	issueRef, err := resolveIssueRef(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve issue: %w", err)
	}

	// The endpoint takes the PR's id; find it among the issue's linked PRs so
	// a URL or number works too.
	var listed map[string]any
	if err := client.GetJSON(ctx, issuePullRequestsPath(issueRef.ID), &listed); err != nil {
		return fmt.Errorf("list issue pull requests: %w", err)
	}
	prs, _ := listed["pull_requests"].([]any)
	prID, err := matchLinkedPullRequest(normalizePullRequestList(prs), args[1])
	if err != nil {
		return fmt.Errorf("%w; see \"multica issue pull-requests %s\"", err, args[0])
	}

	var result map[string]any
	if err := client.DeleteJSONResponse(ctx, issuePullRequestsPath(issueRef.ID)+"/"+url.PathEscape(prID), &result); err != nil {
		return fmt.Errorf("unlink pull request: %w", err)
	}
	return printIssuePullRequestsResult(cmd, result)
}

func isUnsyncedPullRequestError(err error) bool {
	var httpErr *cli.HTTPError
	return errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusNotFound &&
		strings.Contains(httpErr.Body, "pull request not found")
}

// matchLinkedPullRequest finds the id of the linked PR that ref names: its id,
// its URL (any trailing /files, query or fragment ignored), or its number. A
// number shared by PRs from different repositories is ambiguous.
func matchLinkedPullRequest(prs []map[string]any, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", fmt.Errorf("pull request is required")
	}
	if uuidRegexp.MatchString(ref) {
		for _, pr := range prs {
			if strings.EqualFold(strVal(pr, "id"), ref) {
				return strVal(pr, "id"), nil
			}
		}
		return "", fmt.Errorf("pull request %s is not linked to this issue", ref)
	}
	if number := strings.TrimPrefix(ref, "#"); isAllDigits(number) {
		var matches []map[string]any
		for _, pr := range prs {
			if strVal(pr, "number") == number {
				matches = append(matches, pr)
			}
		}
		switch len(matches) {
		case 1:
			return strVal(matches[0], "id"), nil
		case 0:
			return "", fmt.Errorf("no linked pull request has number %s", number)
		default:
			urls := make([]string, 0, len(matches))
			for _, pr := range matches {
				urls = append(urls, pullRequestURL(pr))
			}
			return "", fmt.Errorf("pull request number %s matches %d linked PRs (%s); pass its URL instead", number, len(matches), strings.Join(urls, ", "))
		}
	}
	want := canonicalPullRequestURL(ref)
	for _, pr := range prs {
		if want != "" && canonicalPullRequestURL(pullRequestURL(pr)) == want {
			return strVal(pr, "id"), nil
		}
	}
	return "", fmt.Errorf("pull request %s is not linked to this issue", ref)
}

var pullRequestURLPathPattern = regexp.MustCompile(`^(.+?/(?:pull|pulls|merge_requests)/\d+)(?:[/?#].*)?$`)

// canonicalPullRequestURL reduces a PR URL to host and path up to the PR
// number, lowercased, so a pasted ".../pull/42/files" matches the stored URL.
func canonicalPullRequestURL(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	raw = strings.TrimPrefix(strings.TrimPrefix(raw, "https://"), "http://")
	if m := pullRequestURLPathPattern.FindStringSubmatch(raw); m != nil {
		return m[1]
	}
	return strings.TrimRight(raw, "/")
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func normalizePullRequestList(raw []any) []map[string]any {
	prs := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		pr, ok := item.(map[string]any)
		if !ok {
			continue
		}
		prs = append(prs, pr)
	}
	return prs
}

func printIssuePullRequestsTable(prs []map[string]any) {
	headers := []string{"NUMBER", "STATE", "TITLE", "URL"}
	rows := make([][]string, 0, len(prs))
	for _, pr := range prs {
		rows = append(rows, []string{
			strVal(pr, "number"),
			strVal(pr, "state"),
			strVal(pr, "title"),
			pullRequestURL(pr),
		})
	}
	cli.PrintTable(os.Stdout, headers, rows)
}

func pullRequestURL(pr map[string]any) string {
	if url := strVal(pr, "url"); url != "" {
		return url
	}
	return strVal(pr, "html_url")
}

func runIssueGet(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	// The endpoint takes the key itself, so this is the only issue GET; a key
	// is not resolved to a UUID first (that fetched the issue twice).
	issueRef, err := resolveIssuePathRef(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve issue: %w", err)
	}

	output, _ := cmd.Flags().GetString("output")
	fields, err := parseIssueDetailFieldsFlag(cmd)
	if err != nil {
		return err
	}
	compact, _ := cmd.Flags().GetBool("compact")
	// Checked before any request, the same way `issue list` does: otherwise a
	// new server would silently drop the resolution with the projection, and
	// an old one would still pay for (and could fail on) the property catalog.
	if err := checkResolvePropertiesFields(cmd, fields, output != "table"); err != nil {
		return err
	}
	// Pinned comments ride this response only when the caller wants them: by
	// default (no --fields) or when --fields names pinned_comments. A narrow
	// --fields otherwise pays for a section the projection would drop.
	wantPinned := len(fields) == 0 || slices.Contains(fields, "pinned_comments")
	path := "/api/issues/" + issueRef.ID
	if output != "table" {
		query := url.Values{}
		if wantPinned {
			// JSON output carries pinned_comments; take them from this response
			// instead of a second request (MUL-11318).
			query.Set("include", "pinned_comments")
		}
		if len(fields) > 0 {
			query.Set("fields", strings.Join(fields, ","))
		}
		// Server-side compact drops an empty pinned_comments array, which the
		// fallback below cannot tell apart from an older server that ignored
		// include=pinned_comments, so it would refetch the pins. When the pins
		// are wanted, compact only on the client (below) and keep the key.
		if compact && !wantPinned {
			query.Set("compact", "true")
		}
		if len(query) > 0 {
			path += "?" + query.Encode()
		}
	}
	var issue map[string]any
	if err := client.GetJSON(ctx, path, &issue); err != nil {
		return fmt.Errorf("get issue: %w", err)
	}
	issueID := strVal(issue, "id")
	if issueID == "" {
		issueID = issueRef.ID
	}

	if output == "table" {
		actors := loadActorDisplayLookup(ctx, client)
		assignee := formatAssignee(issue, actors)
		startDate := strVal(issue, "start_date")
		if startDate != "" && len(startDate) >= 10 {
			startDate = startDate[:10]
		}
		dueDate := strVal(issue, "due_date")
		if dueDate != "" && len(dueDate) >= 10 {
			dueDate = dueDate[:10]
		}
		headers := []string{"KEY", "TITLE", "STATUS", "PRIORITY", "ASSIGNEE", "START DATE", "DUE DATE", "DESCRIPTION"}
		rows := [][]string{{
			issueDisplayKey(issue),
			strVal(issue, "title"),
			strVal(issue, "status"),
			strVal(issue, "priority"),
			assignee,
			startDate,
			dueDate,
			strVal(issue, "description"),
		}}
		cli.PrintTable(os.Stdout, headers, rows)
		return nil
	}

	if resolve, _ := cmd.Flags().GetBool("resolve-properties"); resolve {
		if err := resolveIssueProperties(ctx, client, nil, &memberDirectory{}, []any{issue}); err != nil {
			return err
		}
	}
	if wantPinned {
		pinned, ok := issue["pinned_comments"].([]any)
		if !ok {
			// Servers older than ?include=pinned_comments ignore it, and a newer
			// one leaves the field out when loading the pins failed.
			pinned, ok = loadPinnedComments(ctx, client, issueID)
		}
		if ok {
			for _, c := range pinned {
				if m, isMap := c.(map[string]any); isMap {
					delete(m, "reactions")
				}
			}
			issue["pinned_comments"] = pinned
		}
	}
	// Client-side fallback for servers that ignore the fields/compact query
	// parameters: the output still matches the requested projection.
	if len(fields) > 0 {
		filterIssueFields([]any{issue}, fields)
	}
	if compact {
		compactIssueJSONMap(issue)
	}
	return cli.PrintJSON(os.Stdout, issue)
}

// loadPinnedComments fetches the issue's pinned comments from their own
// endpoint, for servers whose issue response does not carry them.
// A failure leaves the field out rather than failing the read: the issue is
// what was asked for, and servers older than the endpoint answer 404.
func loadPinnedComments(ctx context.Context, client *cli.APIClient, issueID string) ([]any, bool) {
	var pinned []any
	if err := client.GetJSON(ctx, "/api/issues/"+url.PathEscape(issueID)+"/pinned-comments", &pinned); err != nil {
		var httpErr *cli.HTTPError
		if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusNotFound {
			fmt.Fprintf(os.Stderr, "warning: could not load pinned comments: %v\n", err)
		}
		return nil, false
	}
	if pinned == nil {
		pinned = []any{}
	}
	return pinned, true
}

// childStage extracts the integer stage from a child issue response map.
// Returns ok=false when the child is unstaged (stage null/absent).
func childStage(m map[string]any) (int, bool) {
	v, ok := m["stage"]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			return 0, false
		}
		return int(i), true
	}
	return 0, false
}

func runIssueChildren(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	issueRef, err := resolveIssuePathRef(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve issue: %w", err)
	}

	var resp struct {
		Issues []map[string]any `json:"issues"`
	}
	if err := client.GetJSON(ctx, "/api/issues/"+issueRef.ID+"/children", &resp); err != nil {
		return fmt.Errorf("list child issues: %w", err)
	}
	children := resp.Issues

	// Order by stage ascending (unstaged last), preserving the API's
	// within-stage order (position, then created_at desc).
	sort.SliceStable(children, func(i, j int) bool {
		si, oki := childStage(children[i])
		sj, okj := childStage(children[j])
		if oki != okj {
			return oki // staged before unstaged
		}
		return si < sj
	})

	output, _ := cmd.Flags().GetString("output")
	if output == "table" {
		actors := loadActorDisplayLookup(ctx, client)
		headers := []string{"STAGE", "KEY", "TITLE", "STATUS", "PRIORITY", "ASSIGNEE"}
		rows := make([][]string, 0, len(children))
		for _, c := range children {
			stageCell := "-"
			if s, ok := childStage(c); ok {
				stageCell = strconv.Itoa(s)
			}
			rows = append(rows, []string{
				stageCell,
				issueDisplayKey(c),
				strVal(c, "title"),
				strVal(c, "status"),
				strVal(c, "priority"),
				formatAssignee(c, actors),
			})
		}
		cli.PrintTable(os.Stdout, headers, rows)
		return nil
	}

	// JSON: group by stage so an agent can see, at a glance, how many
	// sub-issues there are and which stage each belongs to.
	type stageGroup struct {
		Stage  int              `json:"stage"`
		Total  int              `json:"total"`
		Done   int              `json:"done"`
		Issues []map[string]any `json:"issues"`
	}
	stages := []stageGroup{}
	unstaged := []map[string]any{}
	idxByStage := map[int]int{}
	for _, c := range children {
		s, ok := childStage(c)
		if !ok {
			unstaged = append(unstaged, c)
			continue
		}
		gi, seen := idxByStage[s]
		if !seen {
			stages = append(stages, stageGroup{Stage: s})
			gi = len(stages) - 1
			idxByStage[s] = gi
		}
		stages[gi].Issues = append(stages[gi].Issues, c)
		stages[gi].Total++
		if isTerminalChildIssue(c) {
			stages[gi].Done++
		}
	}
	return cli.PrintJSON(os.Stdout, map[string]any{
		"total":    len(children),
		"stages":   stages,
		"unstaged": unstaged,
	})
}

// isTerminalChildIssue reports whether a child issue counts as finished for
// stage progress.
//
// Prefers `status_category`, which the server resolves for custom statuses: a
// workspace can define its own statuses, and one in the `done` category must
// count as done here or an agent reads the wrong progress. Falls back to the
// raw status when the field is absent, so an older backend still reports the
// built-in statuses correctly. (MUL-6243)
func isTerminalChildIssue(c map[string]any) bool {
	status := strVal(c, "status_category")
	if status == "" {
		status = strVal(c, "status")
	}
	return status == "done" || status == "cancelled"
}

// isHTTPURL reports whether path is an http:// or https:// URL.
// Used to skip URL-shaped values passed to --attachment, which only
// accepts local file paths. Trims surrounding whitespace because
// agent-generated commands sometimes copy URLs with stray spaces.
func isHTTPURL(path string) bool {
	p := strings.TrimSpace(path)
	return strings.HasPrefix(p, "http://") || strings.HasPrefix(p, "https://")
}

// ensureAttachmentWithinWorkdir applies the same workdir containment guard as
// --description-file / --content-file (MUL-4252) to a local --attachment path.
// An agent that writes a chart/report to a machine-shared path like /tmp and
// then attaches it could otherwise pick up another run's — possibly another
// workspace's — stale file (the image version of the /tmp/desc.md leak). URL
// values are filtered by the caller and never reach here. --allow-external-file
// overrides, mirroring the text-flag escape hatch.
func ensureAttachmentWithinWorkdir(cmd *cobra.Command, filePath string) error {
	if allow, _ := cmd.Flags().GetBool("allow-external-file"); allow {
		return nil
	}
	within, err := fileWithinWorkingDir(filePath)
	if err != nil {
		return fmt.Errorf("resolve --attachment path %q: %w", filePath, err)
	}
	if !within {
		if !pathExists(filePath) {
			return fmt.Errorf(
				"--attachment path %q does not exist; it also resolves outside the current working "+
					"directory, so --allow-external-file would not make this upload succeed. Generate the "+
					"file inside the task workdir and attach that path.",
				filePath)
		}
		return fmt.Errorf(
			"--attachment path %q resolves outside the current working directory; "+
				"attach files generated inside the run workdir rather than machine-shared "+
				"paths like /tmp, where another run's stale file can be attached by mistake. "+
				"Pass --allow-external-file to override.",
			filePath)
	}
	return nil
}

// pendingAttachment is a local --attachment file that passed URL filtering and
// the workdir guard and has been read into memory, ready to upload.
type pendingAttachment struct {
	path string
	data []byte
}

// collectLocalAttachments validates and reads ALL local --attachment paths up
// front, before any upload. URL-shaped values are warned and skipped (the API
// only accepts local paths). Each remaining path is run through the MUL-4252
// workdir guard and read into memory; the first invalid or unreadable path
// returns an error with nothing uploaded. Both `issue create` and
// `comment add` share this so an invalid attachment can never leave an earlier
// one uploaded as an orphaned issue attachment while the issue/comment is never
// created (which would duplicate on retry). `issue update` also uses this
// preflight so an invalid later path cannot leave earlier files uploaded.
func collectLocalAttachments(cmd *cobra.Command, attachments []string) ([]pendingAttachment, error) {
	pending := make([]pendingAttachment, 0, len(attachments))
	for _, filePath := range attachments {
		if isHTTPURL(filePath) {
			fmt.Fprintf(os.Stderr, "Skipping --attachment %q: URLs are not supported here, only local file paths.\n", filePath)
			continue
		}
		if err := ensureAttachmentWithinWorkdir(cmd, filePath); err != nil {
			return nil, err
		}
		data, readErr := os.ReadFile(filePath)
		if readErr != nil {
			return nil, fmt.Errorf("read attachment %s: %w", filePath, readErr)
		}
		pending = append(pending, pendingAttachment{path: filePath, data: data})
	}
	return pending, nil
}

// issueAttachmentPaths returns the --attachment values. When there are any, it
// also makes the process survive a closed output pipe, so every caller must
// read them before it prints anything.
func issueAttachmentPaths(cmd *cobra.Command) ([]string, error) {
	flag := cmd.Flags().Lookup("attachment")
	if flag == nil {
		return nil, errors.New("--attachment flag is not registered")
	}
	paths, ok := flag.Value.(pflag.SliceValue)
	if !ok {
		return nil, errors.New("--attachment flag does not contain a path array")
	}
	// GetStringArray round-trips through CSV and loses a single empty string.
	// Read the stored values so an explicit empty path reaches file validation.
	attachments := paths.GetSlice()
	if len(attachments) > 0 {
		ignoreClosedOutputPipe()
	}
	return attachments, nil
}

// ignoreClosedOutputPipe ignores SIGPIPE for the rest of the process. Commands
// with attachments print warnings and upload progress before they send the
// issue or comment. With `2>&1 | head`, the reader can be gone by then, and
// SIGPIPE would end the command with nothing posted.
func ignoreClosedOutputPipe() {
	signal.Ignore(syscall.SIGPIPE)
}

// appendAttachmentReferences appends the markdown snippet of every uploaded
// attachment to an issue description, so the file renders on the issue page
// instead of only existing as a stored row. Each snippet goes in its own
// paragraph because file cards are block-level. An attachment the description
// already references is skipped — a caller may have composed the markdown
// itself (quick-create keeps the user's pasted image inline), and appending it
// again would render the same file twice.
func appendAttachmentReferences(description string, attachments []cli.AttachmentResponse) string {
	snippets := make([]string, 0, len(attachments))
	for _, att := range attachments {
		if descriptionReferencesAttachment(description, att) {
			continue
		}
		snippets = append(snippets, attachmentMarkdown(filepath.Base(att.Filename), att.ContentType, attachmentBodyURL(att)))
	}
	if len(snippets) == 0 {
		return description
	}
	appended := strings.Join(snippets, "\n\n")
	if strings.TrimSpace(description) == "" {
		return appended
	}
	return strings.TrimRight(description, "\n") + "\n\n" + appended
}

// descriptionReferencesAttachment reports whether a description body already
// points at this attachment, by the rule the server uses to decide which files
// are on an issue.
func descriptionReferencesAttachment(description string, att cli.AttachmentResponse) bool {
	return util.ContentReferencesAttachment(description, att.ID, att.MarkdownURL, att.URL)
}

// loadUnreferencedAttachments fetches the existing attachments a new issue's
// description does not reference by id, so their references can be appended. An
// attachment the server does not have (deleted, or not visible to the caller)
// is skipped with a warning: a quick-create run gets its ids from the
// environment and could never get past an error here.
func loadUnreferencedAttachments(ctx context.Context, client *cli.APIClient, description string, ids []string) ([]cli.AttachmentResponse, error) {
	var out []cli.AttachmentResponse
	for _, id := range ids {
		if util.ContentReferencesAttachment(description, id) {
			continue
		}
		var att cli.AttachmentResponse
		if err := client.GetJSON(ctx, "/api/attachments/"+url.PathEscape(id), &att); err != nil {
			var httpErr *cli.HTTPError
			if errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusNotFound {
				fmt.Fprintf(os.Stderr, "Attachment %s was not found; the issue is created without it.\n", id)
				continue
			}
			return nil, fmt.Errorf("load attachment %s (no issue created): %w", id, err)
		}
		out = append(out, att)
	}
	return out, nil
}

func appendUniqueStrings(dst []string, values ...string) []string {
	seen := make(map[string]struct{}, len(dst)+len(values))
	out := make([]string, 0, len(dst)+len(values))
	for _, v := range append(dst, values...) {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

func quickCreateAttachmentIDsFromEnv() ([]string, error) {
	raw := strings.TrimSpace(os.Getenv("MULTICA_QUICK_CREATE_ATTACHMENT_IDS"))
	if raw == "" {
		return nil, nil
	}
	var ids []string
	if err := json.Unmarshal([]byte(raw), &ids); err != nil {
		return nil, fmt.Errorf("parse MULTICA_QUICK_CREATE_ATTACHMENT_IDS: %w", err)
	}
	return appendUniqueStrings(nil, ids...), nil
}

func pickIssueCreateAssignee(ctx context.Context, client *cli.APIClient, cmd *cobra.Command) (string, string, bool, error) {
	if cmd.Flags().Changed("assignee-picker") && (cmd.Flags().Changed("assignee") || cmd.Flags().Changed("assignee-id")) {
		return "", "", false, errors.New("--assignee-picker, --assignee, and --assignee-id are mutually exclusive")
	}
	picker, _ := cmd.Flags().GetBool("assignee-picker")
	if !picker {
		return pickAssigneeFromFlags(ctx, client, cmd, "assignee", "assignee-id", issueAssigneeKinds)
	}
	if strings.TrimSpace(os.Getenv("MULTICA_QUICK_CREATE_TASK_ID")) == "" {
		return "", "", false, errors.New("--assignee-picker requires a quick-create task context")
	}
	aType := os.Getenv("MULTICA_QUICK_CREATE_DEFAULT_ASSIGNEE_TYPE")
	if aType != "agent" && aType != "squad" {
		return "", "", false, errors.New("invalid picker assignee type: MULTICA_QUICK_CREATE_DEFAULT_ASSIGNEE_TYPE must be agent or squad")
	}
	aID := strings.TrimSpace(os.Getenv("MULTICA_QUICK_CREATE_DEFAULT_ASSIGNEE_ID"))
	if !uuidRegexp.MatchString(aID) {
		return "", "", false, errors.New("MULTICA_QUICK_CREATE_DEFAULT_ASSIGNEE_ID must contain a canonical UUID")
	}
	// The server validates workspace membership, archive state and invocation
	// permissions for this typed pair, just as it does for explicit assignees.
	return aType, aID, true, nil
}

func runIssueCreate(cmd *cobra.Command, _ []string) error {
	prAutoCompleteDisabled, err := issuePRAutoCompleteFlag(cmd)
	if err != nil {
		return err
	}
	title, _ := cmd.Flags().GetString("title")
	if title == "" {
		return fmt.Errorf("--title is required")
	}
	statusFlag, _ := cmd.Flags().GetString("status")
	if statusFlag != "" {
		if err := validateIssueStatus(statusFlag); err != nil {
			return err
		}
	}
	priorityFlag, _ := cmd.Flags().GetString("priority")
	if priorityFlag != "" {
		if err := validateIssuePriority(priorityFlag); err != nil {
			return err
		}
	}

	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	// Use a longer timeout when attachments are present (file uploads can be slow).
	timeout := cli.APITimeout()
	attachments, err := issueAttachmentPaths(cmd)
	if err != nil {
		return err
	}
	if len(attachments) > 0 {
		timeout = cli.AtLeastAPITimeout(60 * time.Second)
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	body := map[string]any{"title": title}
	noStart, _ := cmd.Flags().GetBool("no-start")
	if noStart {
		body["suppress_run"] = true
	}
	if prAutoCompleteDisabled != nil {
		body["pr_auto_complete_disabled"] = *prAutoCompleteDisabled
	}
	propertyFlags, _ := cmd.Flags().GetStringArray("property")
	var createProperties map[string]json.RawMessage
	if len(propertyFlags) > 0 {
		var config struct {
			IssueCreatePropertiesSupported bool   `json:"issue_create_properties_supported"`
			ServerVersion                  string `json:"server_version"`
		}
		if err := client.GetJSON(ctx, "/api/config", &config); err != nil {
			return fmt.Errorf("check issue-create property support: %w", err)
		}
		if !config.IssueCreatePropertiesSupported {
			return fmt.Errorf("this server version does not support atomic custom properties on issue creation%s; update the server before using --property",
				cli.ServerVersionDetail(config.ServerVersion, cli.ClientVersion))
		}
		createProperties, err = buildIssueCreateProperties(ctx, client, propertyFlags)
		if err != nil {
			return err
		}
		body["properties"] = createProperties
	}
	desc, hasDesc, err := resolveTextFlag(cmd, "description")
	if err != nil {
		return err
	}
	if hasDesc {
		if err := guardLocalPathLinks(previewAttachmentLinks(desc, attachments), "issue description",
			"Deliver the file itself with `multica issue create --attachment <path>` (repeatable); a link or image whose target is that same path is rewritten to the uploaded file and renders in place. Otherwise drop the link."); err != nil {
			return err
		}
	}
	if statusFlag != "" {
		body["status"] = statusFlag
	}
	if priorityFlag != "" {
		body["priority"] = priorityFlag
	}
	if v, _ := cmd.Flags().GetString("parent"); v != "" {
		parent, err := resolveIssueRef(ctx, client, v)
		if err != nil {
			return fmt.Errorf("resolve parent issue: %w", err)
		}
		body["parent_issue_id"] = parent.ID
	}
	if v, _ := cmd.Flags().GetString("project"); v != "" {
		resolveProject := resolveProjectIDForNewWork
		if _, ok := body["parent_issue_id"]; ok {
			// A sub-issue may stay in its parent's archived project; the server checks that.
			resolveProject = resolveProjectID
		}
		project, err := resolveProject(ctx, client, v)
		if err != nil {
			return fmt.Errorf("resolve project: %w", err)
		}
		body["project_id"] = project.ID
	}
	if err := applyIssueBlockerFlags(ctx, client, cmd, body); err != nil {
		return err
	}
	if cmd.Flags().Changed("stage") {
		stage, _ := cmd.Flags().GetInt("stage")
		if stage < 1 {
			return fmt.Errorf("--stage must be >= 1")
		}
		body["stage"] = stage
	}
	if v, _ := cmd.Flags().GetString("start-date"); v != "" {
		body["start_date"] = v
	}
	if v, _ := cmd.Flags().GetString("due-date"); v != "" {
		body["due_date"] = v
	}
	if v, _ := cmd.Flags().GetBool("allow-duplicate"); v {
		body["allow_duplicate"] = true
	}
	aType, aID, hasAssignee, resolveErr := pickIssueCreateAssignee(ctx, client, cmd)
	if resolveErr != nil {
		return fmt.Errorf("resolve assignee: %w", resolveErr)
	}
	if hasAssignee {
		body["assignee_type"] = aType
		body["assignee_id"] = aID
	}

	// Quick-create stamp: when the daemon sets MULTICA_QUICK_CREATE_TASK_ID
	// before invoking the agent, the agent's `multica issue create` call
	// inherits the env var and tags the new issue with origin_type=
	// quick_create + origin_id=<task_id>. The completion handler then
	// locates the issue deterministically by origin instead of "most
	// recent issue by this agent", which is racy when max_concurrent_tasks
	// > 1 and the agent is creating other issues in parallel.
	if taskID := os.Getenv("MULTICA_QUICK_CREATE_TASK_ID"); taskID != "" {
		body["origin_type"] = "quick_create"
		body["origin_id"] = taskID
	}
	attachmentIDs, _ := cmd.Flags().GetStringSlice("attachment-id")
	envAttachmentIDs, err := quickCreateAttachmentIDsFromEnv()
	if err != nil {
		return err
	}
	attachmentIDs = appendUniqueStrings(attachmentIDs, envAttachmentIDs...)

	// Pre-validate attachments BEFORE creating the issue so a bad path can
	// never produce a half-created issue (which would otherwise trigger
	// callers — especially the agent doing quick-create — to retry the whole
	// `issue create` and end up with duplicates). URLs are warned+skipped, the
	// workdir guard is applied, and every local path is read upfront; a failure
	// here surfaces pre-create so the issue never lands.
	pending, err := collectLocalAttachments(cmd, attachments)
	if err != nil {
		return err
	}

	// Loaded before the uploads so a failure leaves nothing uploaded.
	referenced, err := loadUnreferencedAttachments(ctx, client, desc, attachmentIDs)
	if err != nil {
		return err
	}

	// Upload BEFORE creating the issue, and append each file's markdown to the
	// description. A file is visible on an issue only when the description
	// references it — every other writer honors that (the web create dialog and
	// the description editor bind exactly what the body references). Uploading
	// after the create, as this used to, stored the file with an `issue_id` and
	// left the description untouched, so it rendered nowhere on web, desktop or
	// mobile (MUL-7600 / #8692). Uploading first also removes the old
	// partial-success state: a failure here means no issue was created, so the
	// retry is safe and cannot duplicate.
	uploaded := make([]cli.AttachmentResponse, 0, len(pending))
	for _, att := range pending {
		result, uploadErr := client.UploadIssueAttachment(ctx, att.data, att.path, "")
		if uploadErr != nil {
			return fmt.Errorf("upload attachment %s (no issue created): %w", att.path, uploadErr)
		}
		uploaded = append(uploaded, result)
		attachmentIDs = appendUniqueStrings(attachmentIDs, result.ID)
		fmt.Fprintf(os.Stderr, "Uploaded %s\n", att.path)
	}
	desc = applyAttachmentLinks(os.Stderr, desc, "issue description", pending, uploaded)
	referenced = append(referenced, uploaded...)
	desc = appendAttachmentReferences(desc, referenced)
	if hasDesc || len(referenced) > 0 {
		body["description"] = desc
	}
	if len(attachmentIDs) > 0 {
		body["attachment_ids"] = attachmentIDs
	}

	var result map[string]any
	if err := client.PostJSON(ctx, "/api/issues", body, &result); err != nil {
		if msg, ok := activeDuplicateIssueCreateMessage(err); ok {
			return errors.New(msg)
		}
		return fmt.Errorf("create issue: %w", err)
	}
	if prAutoCompleteDisabled != nil {
		if err := confirmCreatedIssuePRAutoComplete(ctx, client, result, *prAutoCompleteDisabled); err != nil {
			return err
		}
	}
	if err := verifyIssueCreateProperties(createProperties, result); err != nil {
		return fmt.Errorf("issue %s was created, but the server did not confirm its custom properties; review it before retrying: %w", issueDisplayKey(result), err)
	}
	reportIssueRunOutcome(os.Stderr, result, noStart)

	output, _ := cmd.Flags().GetString("output")
	if output == "table" {
		headers := []string{"KEY", "TITLE", "STATUS", "PRIORITY"}
		rows := [][]string{{
			issueDisplayKey(result),
			strVal(result, "title"),
			strVal(result, "status"),
			strVal(result, "priority"),
		}}
		cli.PrintTable(os.Stdout, headers, rows)
		return nil
	}

	return cli.PrintJSON(os.Stdout, result)
}

func verifyIssueCreateProperties(expected map[string]json.RawMessage, issue map[string]any) error {
	if len(expected) == 0 {
		return nil
	}
	bag, ok := issue["properties"].(map[string]any)
	if !ok {
		return errors.New("response omitted the properties snapshot")
	}
	for propertyID, encoded := range expected {
		actual, exists := bag[propertyID]
		if !exists {
			return fmt.Errorf("response omitted property %s", propertyID)
		}
		var want any
		if err := json.Unmarshal(encoded, &want); err != nil {
			return fmt.Errorf("decode expected property %s: %w", propertyID, err)
		}
		if !reflect.DeepEqual(actual, want) {
			return fmt.Errorf("response property %s does not match the canonical value", propertyID)
		}
	}
	return nil
}

func activeDuplicateIssueCreateMessage(err error) (string, bool) {
	var httpErr *cli.HTTPError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusConflict {
		return "", false
	}
	var payload struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	if json.Unmarshal([]byte(httpErr.Body), &payload) != nil {
		return "", false
	}
	if payload.Code != "active_duplicate_issue" || payload.Error == "" {
		return "", false
	}
	return payload.Error, true
}

func runIssueUpdate(cmd *cobra.Command, args []string) error {
	prAutoCompleteDisabled, err := issuePRAutoCompleteFlag(cmd)
	if err != nil {
		return err
	}
	attachmentPaths, err := issueAttachmentPaths(cmd)
	if err != nil {
		return err
	}
	noStart, _ := cmd.Flags().GetBool("no-start")
	statusChanged := cmd.Flags().Changed("status")
	statusFlag, _ := cmd.Flags().GetString("status")
	if statusChanged {
		if err := validateIssueStatus(statusFlag); err != nil {
			return err
		}
	}
	priorityChanged := cmd.Flags().Changed("priority")
	priorityFlag, _ := cmd.Flags().GetString("priority")
	if priorityChanged {
		if err := validateIssuePriority(priorityFlag); err != nil {
			return err
		}
	}
	duplicateOf, err := duplicateOfFlag(cmd, statusFlag, statusChanged)
	if err != nil {
		return err
	}
	// The server rejects a mark alongside description or attachment writes,
	// and attachments upload before the update, so refuse the combination
	// before anything is uploaded and left unbound.
	if duplicateOf != "" && (len(attachmentPaths) > 0 || cmd.Flags().Changed("description") ||
		cmd.Flags().Changed("description-stdin") || cmd.Flags().Changed("description-file")) {
		return fmt.Errorf("--duplicate-of cannot be combined with --description, --description-stdin, --description-file or --attachment; mark the duplicate first, then change the description in a separate update")
	}

	if descStdin, _ := cmd.Flags().GetBool("description-stdin"); cmd.Flags().Changed("description-base-revision") &&
		!cmd.Flags().Changed("description") && !descStdin && !cmd.Flags().Changed("description-file") {
		return fmt.Errorf("--description-base-revision needs a new description: pass --description, --description-stdin or --description-file")
	}

	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	timeout := cli.APITimeout()
	if len(attachmentPaths) > 0 {
		timeout = cli.AtLeastAPITimeout(60 * time.Second)
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	issueRef, err := resolveIssueRef(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve issue: %w", err)
	}

	body := map[string]any{}
	if cmd.Flags().Changed("title") {
		v, _ := cmd.Flags().GetString("title")
		body["title"] = v
	}
	useDescriptionStdin, _ := cmd.Flags().GetBool("description-stdin")
	if cmd.Flags().Changed("description") || useDescriptionStdin || cmd.Flags().Changed("description-file") {
		desc, _, err := resolveTextFlag(cmd, "description")
		if err != nil {
			return err
		}
		if err := guardLocalPathLinks(previewAttachmentLinks(desc, attachmentPaths), "issue description",
			"Attach the file with `multica issue update <issue-id> --attachment <path>`; a link or image whose target is that same path is rewritten to the uploaded file and renders in place. Otherwise drop the local-path link."); err != nil {
			return err
		}
		body["description"] = desc
		if cmd.Flags().Changed("description-base-revision") {
			base, _ := cmd.Flags().GetInt64("description-base-revision")
			body["description_base_revision"] = base
		}
	}
	if statusChanged {
		body["status"] = statusFlag
	}
	if priorityChanged {
		body["priority"] = priorityFlag
	}
	if cmd.Flags().Changed("project") {
		v, _ := cmd.Flags().GetString("project")
		if v == "" {
			body["project_id"] = nil
		} else {
			// Naming the issue's current archived project is an ordinary edit;
			// the server refuses only a move into one (409 project_archived).
			project, err := resolveProjectID(ctx, client, v)
			if err != nil {
				return fmt.Errorf("resolve project: %w", err)
			}
			body["project_id"] = project.ID
		}
	}
	if cmd.Flags().Changed("start-date") {
		v, _ := cmd.Flags().GetString("start-date")
		body["start_date"] = v
	}
	if cmd.Flags().Changed("due-date") {
		v, _ := cmd.Flags().GetString("due-date")
		body["due_date"] = v
	}
	if cmd.Flags().Changed("assignee") || cmd.Flags().Changed("assignee-id") {
		aType, aID, hasAssignee, resolveErr := pickAssigneeFromFlags(ctx, client, cmd, "assignee", "assignee-id", issueAssigneeKinds)
		if resolveErr != nil {
			return fmt.Errorf("resolve assignee: %w", resolveErr)
		}
		if hasAssignee {
			body["assignee_type"] = aType
			body["assignee_id"] = aID
		}
	}
	if cmd.Flags().Changed("parent") {
		v, _ := cmd.Flags().GetString("parent")
		if v == "" {
			body["parent_issue_id"] = nil
		} else {
			parent, err := resolveIssueRef(ctx, client, v)
			if err != nil {
				return fmt.Errorf("resolve parent issue: %w", err)
			}
			body["parent_issue_id"] = parent.ID
		}
	}
	if duplicateOf != "" {
		original, err := resolveIssueRef(ctx, client, duplicateOf)
		if err != nil {
			return fmt.Errorf("resolve --duplicate-of issue: %w", err)
		}
		body["duplicate_of_issue_id"] = original.ID
	}
	if err := applyIssueBlockerFlags(ctx, client, cmd, body); err != nil {
		return err
	}
	if cmd.Flags().Changed("stage") {
		stage, _ := cmd.Flags().GetInt("stage")
		if stage < 1 {
			return fmt.Errorf("--stage must be >= 1")
		}
		body["stage"] = stage
	}
	if cmd.Flags().Changed("position") {
		v, _ := cmd.Flags().GetFloat64("position")
		body["position"] = v
	}

	if len(body) == 0 && len(attachmentPaths) == 0 && prAutoCompleteDisabled == nil {
		return fmt.Errorf("no fields to update; use flags like --title, --status, --priority, --assignee, etc.")
	}
	// Validate every path before any upload so an invalid later path cannot
	// leave earlier files uploaded and unbound.
	pending, err := collectLocalAttachments(cmd, attachmentPaths)
	if err != nil {
		return err
	}
	if len(body) == 0 && len(pending) == 0 && prAutoCompleteDisabled == nil {
		return fmt.Errorf("no local attachments to update; --attachment accepts file paths, not URLs")
	}
	desc, changed := body["description"].(string)
	var descRevision *int64
	if len(pending) > 0 && !changed {
		if desc, descRevision, err = fetchIssueDescription(ctx, client, issueRef.ID); err != nil {
			return fmt.Errorf("get issue description before binding attachments: %w", err)
		}
	}
	attachmentIDs := make([]string, 0, len(pending))
	attachmentRefs := make([]cli.AttachmentResponse, 0, len(pending))
	for _, att := range pending {
		uploaded, uploadErr := client.UploadIssueAttachment(ctx, att.data, att.path, "")
		if uploadErr != nil {
			return fmt.Errorf("upload attachment %s: %w; already uploaded IDs: %v", att.path, uploadErr, attachmentIDs)
		}
		attachmentIDs = append(attachmentIDs, uploaded.ID)
		attachmentRefs = append(attachmentRefs, uploaded)
		fmt.Fprintf(os.Stderr, "Uploaded %s\n", att.path)
	}
	// setDescription adds the uploaded files to current. A revision makes the
	// server refuse the write if the description changed after it was read.
	setDescription := func(current string, revision *int64) {
		current = applyAttachmentLinks(os.Stderr, current, "issue description", pending, attachmentRefs)
		body["description"] = appendAttachmentReferences(current, attachmentRefs)
		if revision != nil {
			body["description_base_revision"] = *revision
		}
	}
	if len(attachmentRefs) > 0 {
		setDescription(desc, descRevision)
		body["attachment_ids"] = attachmentIDs
	}
	if noStart && len(body) > 0 {
		body["suppress_run"] = true
	}

	var result map[string]any
	if len(body) > 0 {
		err := client.PutJSON(ctx, "/api/issues/"+issueRef.ID, body, &result)
		// Someone edited the description during the upload: add the files to
		// the new text instead of writing the old text over it.
		for retry := 0; retry < 3 && descRevision != nil && isIssueDescriptionConflict(err); retry++ {
			if desc, descRevision, err = fetchIssueDescription(ctx, client, issueRef.ID); err != nil {
				break
			}
			setDescription(desc, descRevision)
			err = client.PutJSON(ctx, "/api/issues/"+issueRef.ID, body, &result)
		}
		if err != nil {
			if len(attachmentIDs) > 0 {
				return fmt.Errorf("update issue (uploaded IDs: %v): %w", attachmentIDs, err)
			}
			return issueDescriptionWriteError("update issue", err)
		}
	} else {
		// Keep issue update's response shape without issuing an empty update.
		result, err = fetchIssue(ctx, client, issueRef.ID)
		if err != nil {
			return err
		}
	}
	if duplicateOf != "" {
		if _, err := recordedDuplicateOf(result, duplicateOf); err != nil {
			return err
		}
	}
	if prAutoCompleteDisabled != nil {
		if err := setIssuePRAutoComplete(ctx, client, issueRef.ID, *prAutoCompleteDisabled); err != nil {
			if len(body) > 0 {
				return fmt.Errorf("issue %s fields were updated, but PR auto-complete was not confirmed; retry with issue update %s --pr-auto-complete %s: %w", issueRef.ID, issueRef.ID, prAutoCompleteValue(*prAutoCompleteDisabled), err)
			}
			return err
		}
		result["pr_auto_complete_disabled"] = *prAutoCompleteDisabled
	}
	reportIssueRunOutcome(os.Stderr, result, noStart)

	output, _ := cmd.Flags().GetString("output")
	if output == "table" {
		headers := []string{"KEY", "TITLE", "STATUS", "PRIORITY"}
		rows := [][]string{{
			issueDisplayKey(result),
			strVal(result, "title"),
			strVal(result, "status"),
			strVal(result, "priority"),
		}}
		cli.PrintTable(os.Stdout, headers, rows)
		return nil
	}

	return cli.PrintJSON(os.Stdout, result)
}

// fetchIssueDescription reads an issue's description and its revision. The
// revision is nil when the server does not report one.
func fetchIssueDescription(ctx context.Context, client *cli.APIClient, issueID string) (string, *int64, error) {
	var issue struct {
		Description *string `json:"description"`
		Revision    *int64  `json:"description_revision"`
	}
	if err := client.GetJSON(ctx, "/api/issues/"+url.PathEscape(issueID), &issue); err != nil {
		return "", nil, err
	}
	if issue.Description == nil {
		return "", issue.Revision, nil
	}
	return *issue.Description, issue.Revision, nil
}

// isIssueDescriptionConflict reports whether an update was refused because the
// description changed after it was read.
func isIssueDescriptionConflict(err error) bool {
	var httpErr *cli.HTTPError
	return errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusConflict && strings.Contains(httpErr.Body, "issue_description")
}

// issueDescriptionWriteError explains a refused description write and how to
// redo it; other errors pass through.
func issueDescriptionWriteError(action string, err error) error {
	var httpErr *cli.HTTPError
	if errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusConflict {
		switch {
		case strings.Contains(httpErr.Body, "issue_description_merge_conflict"):
			return fmt.Errorf("%s: someone changed the same paragraphs of the description since your base revision, so nothing was written. "+
				"The conflicts list both versions; apply your change with `multica issue edit-description`, "+
				"or run `multica issue get` and retry from the new description_revision (%s)", action, httpErr.Body)
		case strings.Contains(httpErr.Body, "issue_description_edit_failed"):
			return fmt.Errorf("%s: nothing was written because --old does not match the description exactly once. "+
				"Run `multica issue get`, quote the current text (with more context if it repeats), and retry (%s)",
				action, httpErr.Body)
		case strings.Contains(httpErr.Body, "issue_description"):
			return fmt.Errorf("%s: the description changed since --description-base-revision and could not be merged, so nothing was written. "+
				"Run `multica issue get` for the latest description and description_revision, or change part of it with `multica issue edit-description` (%s)",
				action, httpErr.Body)
		}
	}
	return fmt.Errorf("%s: %w", action, err)
}

func runIssueEditDescription(cmd *cobra.Command, args []string) error {
	oldText, hasOld, err := readEditText(cmd, "old")
	if err != nil {
		return err
	}
	if !hasOld || oldText == "" {
		return fmt.Errorf("--old (or --old-file) is required: the exact text to replace")
	}
	newText, hasNew, err := readEditText(cmd, "new")
	if err != nil {
		return err
	}
	if !hasNew {
		return fmt.Errorf("--new (or --new-file) is required; pass --new \"\" to delete the text")
	}
	if err := guardLocalPathLinks(newText, "issue description",
		"Attach the file with `multica issue update <issue-id> --attachment <path>` instead."); err != nil {
		return err
	}
	replaceAll, _ := cmd.Flags().GetBool("replace-all")

	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	issueRef, err := resolveIssueRef(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve issue: %w", err)
	}
	body := map[string]any{
		"edits": []map[string]any{{"old_text": oldText, "new_text": newText, "replace_all": replaceAll}},
	}
	var result map[string]any
	if err := client.PostJSON(ctx, "/api/issues/"+url.PathEscape(issueRef.ID)+"/description/edits", body, &result); err != nil {
		return issueDescriptionWriteError("edit issue description", err)
	}
	output, _ := cmd.Flags().GetString("output")
	if output == "table" {
		cli.PrintTable(os.Stdout, []string{"KEY", "TITLE", "DESCRIPTION REVISION"}, [][]string{{
			issueDisplayKey(result), strVal(result, "title"), strVal(result, "description_revision"),
		}})
		return nil
	}
	delete(result, "description")
	return cli.PrintJSON(os.Stdout, result)
}

func runIssueAssign(cmd *cobra.Command, args []string) error {
	toName, _ := cmd.Flags().GetString("to")
	unassign, _ := cmd.Flags().GetBool("unassign")
	noStart, _ := cmd.Flags().GetBool("no-start")
	toNameSet := cmd.Flags().Changed("to")
	toIDSet := cmd.Flags().Changed("to-id")

	if !toNameSet && !toIDSet && !unassign {
		return fmt.Errorf("provide --to <name>, --to-id <uuid>, or --unassign")
	}
	if (toNameSet || toIDSet) && unassign {
		return fmt.Errorf("--to/--to-id and --unassign are mutually exclusive")
	}
	if noStart && unassign {
		return fmt.Errorf("--no-start cannot be used with --unassign")
	}

	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	issueRef, err := resolveIssueRef(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve issue: %w", err)
	}

	body := map[string]any{}
	displayTarget := toName
	if unassign {
		body["assignee_type"] = nil
		body["assignee_id"] = nil
	} else {
		aType, aID, _, resolveErr := pickAssigneeFromFlags(ctx, client, cmd, "to", "to-id", issueAssigneeKinds)
		if resolveErr != nil {
			return fmt.Errorf("resolve assignee: %w", resolveErr)
		}
		body["assignee_type"] = aType
		body["assignee_id"] = aID
		if displayTarget == "" {
			displayTarget = loadActorDisplayLookup(ctx, client).actor(aType, aID)
		}
		if noStart {
			body["suppress_run"] = true
		}
	}

	var result map[string]any
	if err := client.PutJSON(ctx, "/api/issues/"+issueRef.ID, body, &result); err != nil {
		return fmt.Errorf("assign issue: %w", err)
	}

	if unassign {
		fmt.Fprintf(os.Stderr, "Issue %s unassigned.\n", issueDisplayKey(result))
	} else {
		fmt.Fprintf(os.Stderr, "Issue %s assigned to %s.\n", issueDisplayKey(result), displayTarget)
	}
	reportIssueRunOutcome(os.Stderr, result, noStart)

	output, _ := cmd.Flags().GetString("output")
	if output == "table" {
		return nil
	}
	return cli.PrintJSON(os.Stdout, result)
}

func runIssueStatus(cmd *cobra.Command, args []string) error {
	id := args[0]
	status := args[1]
	noStart, _ := cmd.Flags().GetBool("no-start")

	if err := validateIssueStatus(status); err != nil {
		return err
	}
	duplicateOf, err := duplicateOfFlag(cmd, status, true)
	if err != nil {
		return err
	}

	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	issueRef, err := resolveIssueRef(ctx, client, id)
	if err != nil {
		return fmt.Errorf("resolve issue: %w", err)
	}

	body := map[string]any{"status": status}
	if duplicateOf != "" {
		original, err := resolveIssueRef(ctx, client, duplicateOf)
		if err != nil {
			return fmt.Errorf("resolve --duplicate-of issue: %w", err)
		}
		body["duplicate_of_issue_id"] = original.ID
	}
	if noStart {
		body["suppress_run"] = true
	}
	var result map[string]any
	if err := client.PutJSON(ctx, "/api/issues/"+issueRef.ID, body, &result); err != nil {
		return fmt.Errorf("update status: %w", err)
	}

	if duplicateOf != "" {
		original, err := recordedDuplicateOf(result, duplicateOf)
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "Issue %s status changed to %s as a duplicate of %s.\n", issueDisplayKey(result), status, original)
	} else {
		fmt.Fprintf(os.Stderr, "Issue %s status changed to %s.\n", issueDisplayKey(result), status)
	}
	reportIssueRunOutcome(os.Stderr, result, noStart)

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, result)
	}
	return nil
}

// duplicateOfFlag returns the --duplicate-of reference, or "" when the flag is
// unset. A duplicate is a cancelled issue that remembers its original
// (MUL-7349): the server cancels the issue along with the mark and rejects
// any other status, so that combination fails here before any request.
func duplicateOfFlag(cmd *cobra.Command, status string, statusSet bool) (string, error) {
	if !cmd.Flags().Changed("duplicate-of") {
		return "", nil
	}
	ref, _ := cmd.Flags().GetString("duplicate-of")
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", fmt.Errorf("--duplicate-of requires the original issue's key (e.g. MUL-123) or full UUID")
	}
	if statusSet && status != "cancelled" {
		return "", fmt.Errorf("--duplicate-of cancels the issue, so the status must be cancelled, not %q", status)
	}
	return ref, nil
}

// recordedDuplicateOf returns the original an update response names, failing
// when the server applied the update without the mark. Servers before v0.5.2
// ignore duplicate_of_issue_id and have no duplicate_of field, so the key's
// absence is the signal; a null value only means the original could not be
// read back, so the caller's own reference names it instead.
func recordedDuplicateOf(result map[string]any, ref string) (string, error) {
	raw, ok := result["duplicate_of"]
	if !ok {
		return "", fmt.Errorf("issue %s was updated, but the server did not record the duplicate mark; marking duplicates needs server v0.5.2 or later", issueDisplayKey(result))
	}
	if original, ok := raw.(map[string]any); ok {
		if key := strVal(original, "identifier"); key != "" {
			return key, nil
		}
	}
	return ref, nil
}

// Reorder command

// registerIssueReorderFlags wires the reorder command's flags and declares its
// target selector as a cobra flag group: mutually exclusive so at most one of
// --before/--after/--top/--bottom is accepted, and one-required so at least one
// must be given. Declaring the rule (instead of counting the flags by hand in
// runIssueReorder) lets cobra reject zero-target and multi-target invocations
// before RunE with a canonical message, and makes shell completion group-aware
// — it hides the sibling target flags once one of them is set. It is shared with
// the command's tests so they exercise the exact flag-group wiring that ships.
func registerIssueReorderFlags(cmd *cobra.Command) {
	cmd.Flags().String("before", "", "Place the issue directly above this issue (same column)")
	cmd.Flags().String("after", "", "Place the issue directly below this issue (same column)")
	cmd.Flags().Bool("top", false, "Move the issue to the top of its status column")
	cmd.Flags().Bool("bottom", false, "Move the issue to the bottom of its status column")
	cmd.Flags().String("output", "json", "Output format: table or json")
	cmd.MarkFlagsMutuallyExclusive("before", "after", "top", "bottom")
	cmd.MarkFlagsOneRequired("before", "after", "top", "bottom")
}

// runIssueReorder repositions an issue inside its current status column. The
// new position is computed client-side by computeReorderPosition, which mirrors
// the board/list drag-and-drop math (computePosition in
// packages/views/issues/utils/drag-utils.ts) so the CLI and UI agree on where
// an issue lands. Only the issue's own position changes; its column membership
// (status) is left untouched, so cross-column moves still go through
// `issue status`.
func runIssueReorder(cmd *cobra.Command, args []string) error {
	before, _ := cmd.Flags().GetString("before")
	after, _ := cmd.Flags().GetString("after")
	top, _ := cmd.Flags().GetBool("top")
	bottom, _ := cmd.Flags().GetBool("bottom")

	// "Exactly one of --before/--after/--top/--bottom" is enforced declaratively
	// by the command's mutually-exclusive, one-required flag group (see
	// registerIssueReorderFlags), so cobra rejects zero-target and multi-target
	// invocations before RunE runs. Cobra keys off flag *presence* (Changed),
	// not value, so guard the cases it cannot see: a --before/--after passed
	// empty (e.g. an unset shell variable), or a --top/--bottom explicitly set
	// to false (e.g. `--top=false` from a generated command). Each counts as
	// "set" for the group yet selects no real target, and would otherwise fall
	// through to a confusing "not found in column" error.
	if cmd.Flags().Changed("before") && before == "" {
		return fmt.Errorf("--before requires an issue ID or key")
	}
	if cmd.Flags().Changed("after") && after == "" {
		return fmt.Errorf("--after requires an issue ID or key")
	}
	if cmd.Flags().Changed("top") && !top {
		return fmt.Errorf("--top cannot be set to false; pass it on its own to move the issue to the top of its column")
	}
	if cmd.Flags().Changed("bottom") && !bottom {
		return fmt.Errorf("--bottom cannot be set to false; pass it on its own to move the issue to the bottom of its column")
	}

	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	wsID := client.WorkspaceID
	if wsID == "" {
		wsID, err = requireWorkspaceID(cmd)
		if err != nil {
			return err
		}
	}

	issueRef, err := resolveIssueRef(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve issue: %w", err)
	}
	target, err := fetchIssue(ctx, client, issueRef.ID)
	if err != nil {
		return fmt.Errorf("get issue: %w", err)
	}
	targetDisplay := issueDisplayKey(target)
	status := strVal(target, "status")
	if status == "" {
		return fmt.Errorf("issue %s has no status, cannot determine its column", targetDisplay)
	}

	// Resolve the relative target up front, before any no-op shortcut, so a bad
	// --before/--after value (typo, self-reference) always errors instead of
	// being swallowed by the single-issue-column fast path below.
	relative := before != "" || after != ""
	var otherRef resolvedID
	if relative {
		otherInput := before
		if after != "" {
			otherInput = after
		}
		otherRef, err = resolveIssueRef(ctx, client, otherInput)
		if err != nil {
			return fmt.Errorf("resolve target issue: %w", err)
		}
		if otherRef.ID == issueRef.ID {
			return fmt.Errorf("cannot reorder issue %s relative to itself", targetDisplay)
		}
	}

	// Scope the column to the issue's own project (when it has one) so the
	// computed position lands relative to the project board the issue lives on,
	// not a blend of every project's issues in this status.
	projectID := strVal(target, "project_id")
	column, err := fetchIssueColumn(ctx, client, wsID, projectID, status)
	if err != nil {
		return fmt.Errorf("list %s column: %w", status, err)
	}

	// Build the column order with the target removed, plus a lookup of every
	// position in the column (the target's own included, for the no-op check).
	positions := make(map[string]float64, len(column))
	ordered := make([]string, 0, len(column))
	for _, raw := range column {
		id := strVal(raw, "id")
		if id == "" {
			continue
		}
		positions[id] = floatVal(raw, "position")
		if id != issueRef.ID {
			ordered = append(ordered, id)
		}
	}
	if len(ordered) == 0 {
		// The active issue is alone in its column. A relative move cannot
		// succeed here (its target is necessarily in another column), so report
		// that rather than a misleading "nothing to reorder".
		if relative {
			return reorderTargetNotInColumnError(ctx, client, otherRef, targetDisplay, status)
		}
		fmt.Fprintf(os.Stderr, "Issue %s is the only issue in the %s column; nothing to reorder.\n", targetDisplay, status)
		return issueReorderOutput(cmd, target)
	}

	insertIdx := 0
	switch {
	case top:
		insertIdx = 0
	case bottom:
		insertIdx = len(ordered)
	default:
		idx := indexOfString(ordered, otherRef.ID)
		if idx == -1 {
			return reorderTargetNotInColumnError(ctx, client, otherRef, targetDisplay, status)
		}
		if before != "" {
			insertIdx = idx
		} else {
			insertIdx = idx + 1
		}
	}

	reordered := make([]string, 0, len(ordered)+1)
	reordered = append(reordered, ordered[:insertIdx]...)
	reordered = append(reordered, issueRef.ID)
	reordered = append(reordered, ordered[insertIdx:]...)

	currentPos := positions[issueRef.ID]
	newPos := computeReorderPosition(reordered, issueRef.ID, positions, currentPos)
	if newPos == currentPos {
		fmt.Fprintf(os.Stderr, "Issue %s is already in that position.\n", targetDisplay)
		return issueReorderOutput(cmd, target)
	}

	var result map[string]any
	if err := client.PutJSON(ctx, "/api/issues/"+url.PathEscape(issueRef.ID), map[string]any{"position": newPos}, &result); err != nil {
		return fmt.Errorf("reorder issue: %w", err)
	}
	fmt.Fprintf(os.Stderr, "Issue %s reordered.\n", issueDisplayKey(result))
	return issueReorderOutput(cmd, result)
}

// issueReorderOutput prints an issue map as a table or JSON, matching the
// update command's output contract.
func issueReorderOutput(cmd *cobra.Command, issue map[string]any) error {
	output, _ := cmd.Flags().GetString("output")
	if output == "table" {
		headers := []string{"KEY", "TITLE", "STATUS", "PRIORITY"}
		rows := [][]string{{
			issueDisplayKey(issue),
			strVal(issue, "title"),
			strVal(issue, "status"),
			strVal(issue, "priority"),
		}}
		cli.PrintTable(os.Stdout, headers, rows)
		return nil
	}
	return cli.PrintJSON(os.Stdout, issue)
}

// reorderTargetNotInColumnError explains why a --before/--after target could
// not be used. It fetches the target only to report its actual column in the
// message, so the common mistake (target lives in a different column) gets a
// precise, actionable error instead of a bare "not found".
func reorderTargetNotInColumnError(ctx context.Context, client *cli.APIClient, otherRef resolvedID, issueDisplay, status string) error {
	otherDisplay := otherRef.Display
	if other, err := fetchIssue(ctx, client, otherRef.ID); err == nil {
		otherDisplay = issueDisplayKey(other)
		if otherStatus := strVal(other, "status"); otherStatus != "" && otherStatus != status {
			return fmt.Errorf("issue %s is in the %q column but %s is in %q; move one with `multica issue status` first, or pick a target in the same column", otherDisplay, otherStatus, issueDisplay, status)
		}
	}
	return fmt.Errorf("issue %s was not found in the %q column", otherDisplay, status)
}

// fetchIssue retrieves a single issue by canonical ID.
func fetchIssue(ctx context.Context, client *cli.APIClient, id string) (map[string]any, error) {
	var issue map[string]any
	if err := client.GetJSON(ctx, "/api/issues/"+url.PathEscape(id), &issue); err != nil {
		return nil, err
	}
	return issue, nil
}

// fetchIssueColumn returns every issue in a status column ordered by position
// ascending, paginating through the list endpoint so columns larger than one
// page (the server caps a page at issueListMaxPageSize) still produce a
// complete, correctly ordered set. A non-empty projectID scopes the column to
// that project, matching a project board; an empty projectID lists the whole
// workspace column.
func fetchIssueColumn(ctx context.Context, client *cli.APIClient, workspaceID, projectID, status string) ([]map[string]any, error) {
	var all []map[string]any
	seen := make(map[string]struct{})
	offset := 0
	for {
		params := url.Values{}
		params.Set("workspace_id", workspaceID)
		params.Set("status", status)
		if projectID != "" {
			params.Set("project_id", projectID)
		}
		params.Set("sort", "position")
		params.Set("limit", fmt.Sprintf("%d", issueListMaxPageSize))
		params.Set("offset", fmt.Sprintf("%d", offset))

		var result map[string]any
		if err := client.GetJSON(ctx, "/api/issues?"+params.Encode(), &result); err != nil {
			return nil, err
		}
		page, ok := result["issues"].([]any)
		if !ok {
			return nil, fmt.Errorf("invalid issue column response: expected an issues array")
		}
		for _, raw := range page {
			m, ok := raw.(map[string]any)
			if !ok || strVal(m, "id") == "" {
				return nil, fmt.Errorf("invalid issue in column response")
			}
			id := strVal(m, "id")
			if _, exists := seen[id]; exists {
				return nil, fmt.Errorf("issue column returned duplicate issue %s; retry the reorder", id)
			}
			seen[id] = struct{}{}
			all = append(all, m)
		}
		total, totalOK := result["total"].(float64)
		offset += len(page)
		// Older servers substitute the page length when COUNT fails. Such a
		// total cannot prove the column is complete. Without a usable count,
		// read through the empty page, including when the server uses smaller
		// pages; a short page does not establish its applied limit. Duplicate
		// IDs above reject a repeated page before any position is written.
		totalTrusted := totalOK && total > float64(len(page))
		if len(page) == 0 || (totalTrusted && float64(offset) >= total) {
			break
		}
	}
	return all, nil
}

// computeReorderPosition computes the position that places activeID at its
// index in ids. It mirrors computePosition in
// packages/views/issues/utils/drag-utils.ts: the top of a column is one less
// than the next item, the bottom is one more than the previous, and any
// interior slot is the midpoint of its neighbours. fallback is returned when
// activeID is alone in (or absent from) the column, leaving its position
// unchanged.
func computeReorderPosition(ids []string, activeID string, positions map[string]float64, fallback float64) float64 {
	idx := indexOfString(ids, activeID)
	if idx == -1 || len(ids) == 1 {
		return fallback
	}
	if idx == 0 {
		return positions[ids[1]] - 1
	}
	if idx == len(ids)-1 {
		return positions[ids[idx-1]] + 1
	}
	return (positions[ids[idx-1]] + positions[ids[idx+1]]) / 2
}

func indexOfString(s []string, target string) int {
	for i, v := range s {
		if v == target {
			return i
		}
	}
	return -1
}

func floatVal(m map[string]any, key string) float64 {
	if v, ok := m[key].(float64); ok {
		return v
	}
	return 0
}

func tableTime(raw string) string {
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return raw
	}
	return t.Format("2006-01-02T15:04Z07:00")
}

// Comment commands

func runIssueCommentList(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	issueRef, err := resolveIssuePathRef(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve issue: %w", err)
	}

	output, _ := cmd.Flags().GetString("output")
	limit, _ := cmd.Flags().GetInt("limit")
	limitSet := cmd.Flags().Changed("limit")
	since, _ := cmd.Flags().GetString("since")
	thread, _ := cmd.Flags().GetString("thread")
	recent, _ := cmd.Flags().GetInt("recent")
	tail, _ := cmd.Flags().GetInt("tail")
	rootsOnly, _ := cmd.Flags().GetBool("roots-only")
	summary, _ := cmd.Flags().GetBool("summary")
	full, _ := cmd.Flags().GetBool("full")
	// Flags().Changed distinguishes "user did not pass --recent" from
	// "user explicitly passed --recent 0" (or a negative value). The
	// GetInt zero-value collapses both cases, which would otherwise
	// cause us to silently drop an invalid value and fall back to the
	// default unparameterized list — exactly the drift Elon flagged in
	// the PR #2787 second review. --tail follows the same pattern, and
	// also keeps "--tail 0" (root-only) distinguishable from "no --tail".
	recentSet := cmd.Flags().Changed("recent")
	tailSet := cmd.Flags().Changed("tail")
	before, _ := cmd.Flags().GetString("before")
	beforeID, _ := cmd.Flags().GetString("before-id")

	// Mirror the server-side combination rules client-side so the user gets
	// a clear local error instead of a 400 round-trip. These match the
	// validation in handler.ListComments (server/internal/handler/comment.go).
	if limitSet && (limit < 1 || limit > 2000) {
		return fmt.Errorf("--limit must be between 1 and 2000")
	}
	if limitSet && (since != "" || rootsOnly || recentSet || thread != "") {
		return fmt.Errorf("--limit cannot be combined with --since, --roots-only, --recent, or --thread")
	}
	if recentSet && recent <= 0 {
		return fmt.Errorf("--recent must be a positive integer")
	}
	if tailSet && tail < 0 {
		return fmt.Errorf("--tail must be a non-negative integer (0 returns just the thread root)")
	}
	if thread != "" && recentSet {
		return fmt.Errorf("--thread and --recent are mutually exclusive")
	}
	if rootsOnly && thread != "" {
		return fmt.Errorf("--roots-only and --thread are mutually exclusive")
	}
	if rootsOnly && recentSet {
		return fmt.Errorf("--roots-only and --recent are mutually exclusive")
	}
	if rootsOnly && tailSet {
		return fmt.Errorf("--roots-only and --tail are mutually exclusive")
	}
	if rootsOnly && since != "" && before != "" {
		return fmt.Errorf("--roots-only with --since does not support --before / --before-id")
	}
	if tailSet && thread == "" {
		return fmt.Errorf("--tail requires --thread (it is a thread-scoped limit)")
	}
	if (before == "") != (beforeID == "") {
		return fmt.Errorf("--before and --before-id must be set together (composite cursor for stable pagination)")
	}
	if before != "" && thread != "" && !tailSet {
		return fmt.Errorf("--before / --before-id with --thread require --tail (reply cursor)")
	}
	if before != "" && since != "" && !rootsOnly && !recentSet && !(thread != "" && tailSet) {
		return fmt.Errorf("--since without --recent or --thread + --tail does not support --before / --before-id")
	}

	params := url.Values{}
	if limitSet {
		params.Set("limit", strconv.Itoa(limit))
	}
	if since != "" {
		params.Set("since", since)
	}
	if rootsOnly {
		params.Set("roots_only", "true")
	}
	// Table output clips content to 77 runes and prints neither question cards
	// nor attachments, so requesting the server's 200-rune summary and compact
	// projections preserves identical table output while cutting payload bytes.
	tableProjection := output != "json"
	if summary || tableProjection {
		params.Set("summary", "true")
	}
	// compactComments cannot tell an open question card from an ordinary
	// comment once the card is gone, so the server leaves it out and says which
	// state the question is in.
	compact, _ := cmd.Flags().GetBool("compact")
	if compact || tableProjection {
		params.Set("compact", "true")
	}
	// Resolve-aware folding is the default on the complete-thread reads (default
	// list, --recent, --thread without --tail): a resolved thread collapses to
	// root + conclusion so an agent does not pay tokens for settled discussion.
	// --full opts out. The partial-thread reads (--since / --tail) and
	// --roots-only cannot be folded safely (server rejects fold there), so we
	// never send fold for them and --full is a harmless no-op. Sending fold only
	// when eligible keeps every existing read command — including the prompt's
	// `--thread <id> --tail 30` cold path — working unchanged.
	foldEligible := !rootsOnly && since == "" && !tailSet
	if foldEligible && !full {
		params.Set("fold", "true")
	}
	if thread != "" {
		params.Set("thread", thread)
	}
	if tailSet {
		params.Set("tail", fmt.Sprintf("%d", tail))
	}
	if recentSet {
		params.Set("recent", fmt.Sprintf("%d", recent))
	}
	if before != "" {
		params.Set("before", before)
		params.Set("before_id", beforeID)
	}

	path := "/api/issues/" + issueRef.ID + "/comments"
	if len(params) > 0 {
		path += "?" + params.Encode()
	}

	var comments []map[string]any
	respHeaders, err := client.GetJSONWithHeaders(ctx, path, &comments)
	if err != nil {
		return fmt.Errorf("list comments: %w", err)
	}
	// The server emits the next-page cursor in headers when there is likely
	// an older page. Surface it on stderr so an operator (and the agent
	// prompt update that follows this PR) can scroll deeper without having
	// to dig into the raw HTTP response. Label depends on which paging mode
	// the caller is in — under --recent the cursor is a thread cursor;
	// under --thread + --tail it is a reply cursor inside that thread.
	nb := respHeaders.Get("X-Multica-Next-Before")
	nbid := respHeaders.Get("X-Multica-Next-Before-Id")
	if nb != "" && nbid != "" {
		label := "Next comment cursor"
		if recentSet {
			label = "Next thread cursor"
		} else if thread != "" && tailSet {
			label = "Next reply cursor"
		}
		fmt.Fprintf(os.Stderr, "%s: --before %s --before-id %s\n", label, nb, nbid)
	}
	if respHeaders.Get("X-Comments-Truncated") == "true" {
		if nb != "" && nbid != "" {
			if rootsOnly {
				fmt.Fprintln(os.Stderr, "Note: older root comments were omitted by the 2000-comment cap; use --before / --before-id to page back.")
			} else {
				fmt.Fprintln(os.Stderr, "Note: older comments were omitted by the response cap; use --before / --before-id to page back (deduplicate by id across pages), or --roots-only --summary to scan threads.")
			}
		} else if thread != "" {
			if since != "" {
				fmt.Fprintln(os.Stderr, "Note: older replies in this thread matching --since were omitted by the 2000-comment cap; re-run keeping the original --since with --tail 50, then follow --before / --before-id to page older replies (deduplicate by id).")
			} else {
				fmt.Fprintln(os.Stderr, "Note: older replies in this thread were omitted by the 2000-comment cap; re-run with --tail 50, then follow --before / --before-id to page older replies.")
			}
		} else if since != "" {
			if rootsOnly {
				fmt.Fprintln(os.Stderr, "Note: more than 2000 root comments matched --since; drop --since and page back from the newest root comments with --roots-only and --before / --before-id down to your original timestamp boundary (deduplicate by id) so tied timestamps are not skipped.")
			} else {
				fmt.Fprintln(os.Stderr, "Note: more than 2000 comments matched --since; drop --since and page back from the newest comments with --full and --before / --before-id down to your original timestamp boundary (deduplicate by id) so tied timestamps are not skipped.")
			}
		} else {
			fmt.Fprintln(os.Stderr, "Note: older comments were omitted by the response cap; add --tail 50 with --before / --before-id to page older replies.")
		}
	}
	if respHeaders.Get("X-Comments-Context-Incomplete") == "true" {
		fmt.Fprintln(os.Stderr, "Note: a deeply nested reply chain exceeded the per-page ancestor budget; older ancestors appear on earlier --before pages.")
	}

	if output == "json" {
		if compact {
			compactComments(comments)
		}
		return cli.PrintJSON(os.Stdout, comments)
	}

	actors := loadActorDisplayLookup(ctx, client)
	headers := []string{"ID", "PARENT", "AUTHOR", "TYPE", "CONTENT", "CREATED"}
	rows := make([][]string, 0, len(comments))
	for _, c := range comments {
		content := strVal(c, "content")
		if strVal(c, "deleted_at") != "" {
			// A deleted comment kept only so its replies stay attached.
			content = "(deleted)"
		}
		if utf8.RuneCountInString(content) > 80 {
			runes := []rune(content)
			content = string(runes[:77]) + "..."
		}
		created := tableTime(strVal(c, "created_at"))
		parentID := strVal(c, "parent_id")
		if parentID == "" {
			parentID = "—"
		}
		rows = append(rows, []string{
			strVal(c, "id"),
			parentID,
			actors.actor(strVal(c, "author_type"), strVal(c, "author_id")),
			strVal(c, "type"),
			content,
			created,
		})
	}
	cli.PrintTable(os.Stdout, headers, rows)
	return nil
}

func runIssueCommentAdd(cmd *cobra.Command, args []string) error {
	content, hasContent, err := resolveTextFlag(cmd, "content")
	if err != nil {
		return err
	}
	if !hasContent {
		return fmt.Errorf("--content, --content-stdin, or --content-file is required")
	}
	var tooLong *fieldlimit.TooLongError
	if errors.As(fieldlimit.CheckCommentContent(content, ""), &tooLong) {
		return fmt.Errorf("comment content is %d characters, over the %d-character limit; save the long part to a file and pass it with --attachment <path>", tooLong.Actual, tooLong.Max)
	}
	attachments, err := issueAttachmentPaths(cmd)
	if err != nil {
		return err
	}
	if err := guardLocalPathLinks(previewAttachmentLinks(content, attachments), "comment body",
		"Deliver the file itself with `multica issue comment add <issue-id> --attachment <path>` (repeatable); a link or image whose target is that same path is rewritten to the uploaded file and renders in place. Otherwise drop the link."); err != nil {
		return err
	}
	warnBareCommentMentions(os.Stderr, content)

	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	// Use a longer timeout when attachments are present (file uploads can be slow).
	timeout := cli.APITimeout()
	steerInputs, _ := cmd.Flags().GetStringSlice("steer")
	steerActive, _ := cmd.Flags().GetBool("steer-active")
	if len(attachments) > 0 {
		timeout = cli.AtLeastAPITimeout(60 * time.Second)
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	// The claim already resolved the issue this task is answering. An
	// extra GET for its short identifier would fail before a partitioned
	// CLI could even derive the key for its pending reply.
	target := strings.TrimSpace(args[0])
	taskIssueID := os.Getenv("MULTICA_TASK_ISSUE_ID")
	identifier := os.Getenv("MULTICA_TASK_ISSUE_IDENTIFIER")
	var issueRef resolvedID
	if client.TaskID != "" && target != "" && strings.EqualFold(target, identifier) && uuidRegexp.MatchString(taskIssueID) {
		issueRef = resolvedID{ID: taskIssueID, Display: identifier}
	} else {
		issueRef, err = resolveIssueRef(ctx, client, target)
		if err != nil {
			return fmt.Errorf("resolve issue: %w", err)
		}
	}
	issueID := issueRef.ID

	steerTargets, err := resolveSteerTargets(ctx, client, issueID, steerInputs, steerActive)
	if err != nil {
		return err
	}

	actionSpecs, _ := cmd.Flags().GetStringArray("action")
	replyActions, err := parseAndResolveReplyActions(ctx, client, actionSpecs)
	if err != nil {
		return err
	}

	// Validate and read ALL attachments before uploading any. URLs are skipped
	// with a warning — `--attachment` only accepts local file paths. Reading
	// everything up front means a later invalid path (external / symlink escape
	// caught by the workdir guard) aborts the call with ZERO uploads, instead
	// of leaving an earlier file uploaded as an orphaned issue attachment while
	// the comment is never posted (which would duplicate on retry — MUL-4252).
	pending, err := collectLocalAttachments(cmd, attachments)
	if err != nil {
		return err
	}
	parentID, _ := cmd.Flags().GetString("parent")
	idempotencyKey, _ := cmd.Flags().GetString("idempotency-key")
	idempotencyKey = strings.TrimSpace(idempotencyKey)
	derivedKey := idempotencyKey == "" && client.TaskID != ""
	if derivedKey {
		idempotencyKey = deriveCommentIdempotencyKey(client.TaskID, issueID, parentID, content, steerInputs, steerActive, pending, replyActions)
	}
	recoverable := derivedKey && len(pending) == 0 && len(steerInputs) == 0 && !steerActive && len(replyActions) == 0
	if idempotencyKey != "" && len(pending) > 0 {
		// Ask before uploading: on a rerun whose comment already landed, the
		// POST would replay and the fresh uploads would be bound to nothing.
		// Any answer other than a replay (no receipt yet, an older server
		// without this route, a network error) falls through to the keyed
		// POST, which is still safe.
		if saved, ok := lookupIdempotentComment(ctx, client, issueID, parentID, idempotencyKey); ok {
			confirmIssueReplyReplacement(cmd, client, issueID, parentID, "")
			return finishIssueCommentAdd(cmd, issueRef.Display, steerTargets, saved, true)
		}
	}
	content, attachmentIDs, err := uploadCommentAttachments(ctx, client, content, "comment body", pending)
	if err != nil {
		return err
	}

	body := map[string]any{"content": content}
	if len(steerTargets) > 0 {
		steerTaskIDs := make([]string, len(steerTargets))
		for i, target := range steerTargets {
			steerTaskIDs[i] = target.TaskID
		}
		body["content"] = withSteerMentions(content, steerTargets)
		body["steer_task_ids"] = steerTaskIDs
	}
	if steerActive {
		// The server also steers a recipient whose run started after the
		// listing above.
		body["steer"] = true
	}
	if parentID != "" {
		body["parent_id"] = parentID
	}
	if len(attachmentIDs) > 0 {
		body["attachment_ids"] = attachmentIDs
	}
	if len(replyActions) > 0 {
		body["reply_actions"] = replyActions
	}
	var headers map[string]string
	if idempotencyKey != "" {
		headers = map[string]string{"Idempotency-Key": idempotencyKey}
	}
	var result map[string]any
	respHeaders, err := client.PostJSONWithHeaders(ctx, "/api/issues/"+issueID+"/comments", body, headers, &result)
	if err != nil {
		uncertain := commentAddDeliveryUncertain(err)
		if idempotencyKey != "" && uncertain {
			// Without this line an agent only sees the generic transport
			// error, checks the thread, and gives up when that check times
			// out too: the comment is lost although resending was safe
			// (GH #8221).
			fmt.Fprintln(os.Stderr, commentAddRerunSafeHint(cmd))
		}
		// DNS and connection failures can prevent even the first attempt
		// from reaching the server. Recover those too, without suggesting
		// they were saved. Never replay a rejection or a certificate error.
		var networkErr *cli.NetworkError
		retryable := uncertain || (errors.As(err, &networkErr) && networkErr.Kind.IsNetwork() && networkErr.Kind != cli.KindNetworkTLS)
		if retryable && recoverable {
			replace, _ := cmd.Flags().GetBool("replace-pending")
			if updatePendingIssueReply(client, protocol.PendingIssueReply{
				IssueID: issueID, ParentID: parentID, Content: content, IdempotencyKey: idempotencyKey,
			}, replace) {
				fmt.Fprintln(os.Stderr, "The daemon accepted this reply for recovery if the run completes. Delivery is still unconfirmed. To replace earlier drafts in this thread, send your revision with --replace-pending.")
			}
		}
		return fmt.Errorf("add comment: %w", err)
	}
	replayed := respHeaders.Get("Idempotent-Replayed") == "true"
	var keepKey string
	if recoverable && replayed {
		// A replay proves the comment committed, but the original replica
		// could have stopped before dispatching its handoff.
		keepKey = idempotencyKey
	}
	confirmIssueReplyReplacement(cmd, client, issueID, parentID, keepKey)
	return finishIssueCommentAdd(cmd, issueRef.Display, steerTargets, result, replayed)
}

func confirmIssueReplyReplacement(cmd *cobra.Command, client *cli.APIClient, issueID, parentID, keepKey string) {
	if replace, _ := cmd.Flags().GetBool("replace-pending"); replace {
		updatePendingIssueReply(client, protocol.PendingIssueReply{IssueID: issueID, ParentID: parentID, IdempotencyKey: keepKey}, true)
	}
}

// updatePendingIssueReply sends a draft, or confirms a post with no body.
// The failed API call may already have exhausted its deadline. A daemon that
// predates this route leaves the original CLI error and safe retry unchanged.
func updatePendingIssueReply(client *cli.APIClient, reply protocol.PendingIssueReply, replace bool) bool {
	port, err := strconv.ParseUint(os.Getenv("MULTICA_DAEMON_PORT"), 10, 16)
	if err != nil || port == 0 || client.TaskID == "" || !strings.HasPrefix(client.Token, cli.TaskTokenPrefix) ||
		reply.IssueID != os.Getenv("MULTICA_TASK_ISSUE_ID") {
		return false
	}
	// Match the claim's canonical UUID even if --parent used another
	// spelling. Keep the key derived from the original POST unchanged.
	if reply.ParentID != "" {
		parent, err := util.ParseUUID(reply.ParentID)
		if err != nil {
			return false
		}
		reply.ParentID = util.UUIDToString(parent)
	}
	endpoint := fmt.Sprintf("http://127.0.0.1:%d/tasks/%s/pending-issue-reply", port, url.PathEscape(client.TaskID))
	body, err := json.Marshal(protocol.PendingIssueReplyUpdate{PendingIssueReply: reply, ReplacePending: replace})
	if err != nil {
		return false
	}
	local := http.Client{
		Timeout:       time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	for range 2 {
		req, err := http.NewRequest(http.MethodPut, endpoint, bytes.NewReader(body))
		if err != nil {
			return false
		}
		req.Header.Set("Authorization", "Bearer "+client.Token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := local.Do(req)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusTooManyRequests {
				fmt.Fprintln(os.Stderr, "The daemon's pending reply queue is full. This reply needs a manual retry.")
				return false
			}
			if resp.StatusCode == http.StatusNoContent {
				return true
			}
			if resp.StatusCode < 500 {
				break
			}
		}
		if reply.Content != "" {
			return false // The failed POST keeps its normal retry hint.
		}
		// A lost confirmation can leave an older draft pending.
	}
	if reply.Content == "" {
		fmt.Fprintln(os.Stderr, "Comment saved. The daemon could not confirm the replacement. Rerun this command to retire the earlier draft.")
	}
	return false
}

// uploadCommentAttachments uploads the files a new comment carries and points
// the links in body that name them at the uploads. It returns the rewritten
// body and the ids for the comment request, which is what links the files:
// they are uploaded unbound.
func uploadCommentAttachments(ctx context.Context, client *cli.APIClient, body, field string, pending []pendingAttachment) (string, []string, error) {
	var ids []string
	uploaded := make([]cli.AttachmentResponse, 0, len(pending))
	for _, att := range pending {
		result, err := client.UploadIssueAttachment(ctx, att.data, att.path, "")
		if err != nil {
			return "", nil, fmt.Errorf("upload attachment %s: %w", att.path, err)
		}
		ids = append(ids, result.ID)
		uploaded = append(uploaded, result)
		fmt.Fprintf(os.Stderr, "Uploaded %s\n", att.path)
	}
	return applyAttachmentLinks(os.Stderr, body, field, pending, uploaded), ids, nil
}

func finishIssueCommentAdd(cmd *cobra.Command, issueDisplay string, steerTargets []steerTarget, result map[string]any, replayed bool) error {
	if replayed {
		// An earlier attempt of this command already posted the comment; the
		// server returned it without posting again or re-triggering anyone.
		fmt.Fprintf(os.Stderr, "Comment was already posted to issue %s by an earlier attempt; not posted again.\n", issueDisplay)
	} else {
		fmt.Fprintf(os.Stderr, "Comment added to issue %s.\n", issueDisplay)
		reportSteerOutcomes(os.Stderr, steerTargets, result)
		implicitRefusal := reportBlockedMentions(os.Stderr, steerTargets, result)
		if result["no_agent_route"] == true && !implicitRefusal {
			fmt.Fprintln(os.Stderr, "This comment triggered no agent. If another agent should act on it and no wakeup covers that, mention the agent in a follow-up comment. Otherwise nothing is needed.")
		}
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "table" {
		return nil
	}
	return cli.PrintJSON(os.Stdout, result)
}

// lookupIdempotentComment reports the comment already saved under key, if the
// server has one and supports the lookup.
func lookupIdempotentComment(ctx context.Context, client *cli.APIClient, issueID, parentID, key string) (map[string]any, bool) {
	path := "/api/issues/" + url.PathEscape(issueID) + "/comments/idempotent"
	if parentID != "" {
		path += "?parent_id=" + url.QueryEscape(parentID)
	}
	var saved map[string]any
	headers, err := client.GetJSONWithRequestHeaders(ctx, path, map[string]string{"Idempotency-Key": key}, &saved)
	if err != nil || headers.Get("Idempotent-Replayed") != "true" {
		return nil, false
	}
	return saved, true
}

// commentAddDeliveryUncertain reports whether err leaves it unknown whether
// the server saved the comment: the request may have reached the server and
// only the response was lost. Failures that happen before the request is sent
// (DNS, refused connection, TLS) and definite rejections are excluded.
func commentAddDeliveryUncertain(err error) bool {
	var networkErr *cli.NetworkError
	if errors.As(err, &networkErr) {
		switch networkErr.Kind {
		case cli.KindNetworkTimeout, cli.KindNetworkStalled, cli.KindNetworkIncompleteResponse, cli.KindNetworkOffline:
			return true
		}
	}
	var httpErr *cli.HTTPError
	return errors.As(err, &httpErr) && httpErr.Kind() == cli.KindServerError
}

func commentAddRerunSafeHint(cmd *cobra.Command) string {
	rerun := "Rerunning this exact command"
	if explicit, _ := cmd.Flags().GetString("idempotency-key"); strings.TrimSpace(explicit) != "" {
		rerun = "Rerunning with the same --idempotency-key"
	}
	return "The comment may have been posted. " + rerun + " is safe: the server returns the comment already posted instead of posting it twice (servers that do not support Idempotency-Key ignore it)."
}

// attachmentKeyInput is how an attached file counts toward an idempotency key.
type attachmentKeyInput struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

func attachmentKeyInputs(attachments []pendingAttachment) []attachmentKeyInput {
	files := make([]attachmentKeyInput, 0, len(attachments))
	for _, att := range attachments {
		sum := sha256.Sum256(att.data)
		files = append(files, attachmentKeyInput{Path: att.path, SHA256: hex.EncodeToString(sum[:])})
	}
	return files
}

// deriveCommentIdempotencyKey names one logical comment inside one agent run.
// An agent whose comment add timed out typically reruns the same command; the
// same run, target and input produce the same key, so the server returns the
// comment it already saved instead of posting a duplicate (GH #8221).
//
// The key is built from the inputs as given, before attachments are uploaded:
// a rerun uploads the files again and rewrites the body's links to the new
// uploads, so the request body itself differs between attempts. Attachments
// count by content, so a rerun with an edited file is a different comment.
func deriveCommentIdempotencyKey(taskID, issueID, parentID, content string, steer []string, steerActive bool, attachments []pendingAttachment, replyActions ...[]replyaction.Action) string {
	steerSorted := append([]string(nil), steer...)
	sort.Strings(steerSorted)
	var actions []replyaction.Action
	if len(replyActions) > 0 && len(replyActions[0]) > 0 {
		actions = replyActions[0]
	}
	// A structured encoding keeps field boundaries unambiguous. ReplyActions
	// uses omitempty so comments without --action keep the exact same key as
	// before.
	payload, _ := json.Marshal(struct {
		TaskID       string               `json:"task_id"`
		IssueID      string               `json:"issue_id"`
		ParentID     string               `json:"parent_id"`
		Content      string               `json:"content"`
		Steer        []string             `json:"steer"`
		SteerActive  bool                 `json:"steer_active"`
		Attachments  []attachmentKeyInput `json:"attachments"`
		ReplyActions []replyaction.Action `json:"reply_actions,omitempty"`
	}{taskID, issueID, parentID, content, steerSorted, steerActive, attachmentKeyInputs(attachments), actions})
	sum := sha256.Sum256(payload)
	return protocol.TaskCommentKeyPrefix + hex.EncodeToString(sum[:])
}

func runIssueCommentUpdate(cmd *cobra.Command, args []string) error {
	expectedRevision, _ := cmd.Flags().GetInt64("expected-revision")
	if !cmd.Flags().Changed("expected-revision") || expectedRevision < 1 {
		return fmt.Errorf("--expected-revision is required and must be a positive integer; read the current revision with `multica issue comment list <issue-id> --thread <comment-id> --full --output json`")
	}

	content, hasContent, err := resolveTextFlag(cmd, "content")
	if err != nil {
		return err
	}
	if !hasContent {
		return fmt.Errorf("--content, --content-stdin, or --content-file is required")
	}
	if err := guardLocalPathLinks(content, "comment body",
		"Comment updates cannot attach files; deliver the file in a new comment with `multica issue comment add <issue-id> --attachment <path>` and drop the link."); err != nil {
		return err
	}

	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	commentID := args[0]
	var result map[string]any
	if err := client.PutJSON(ctx, "/api/comments/"+url.PathEscape(commentID), map[string]any{
		"content":           content,
		"expected_revision": expectedRevision,
	}, &result); err != nil {
		return fmt.Errorf("update comment: %w", err)
	}

	fmt.Fprintf(os.Stderr, "Comment %s updated.\n", commentID)
	output, _ := cmd.Flags().GetString("output")
	if output == "table" {
		return nil
	}
	return cli.PrintJSON(os.Stdout, result)
}

func runIssueCommentDelete(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	// The keep-replies route exists only on servers that keep a deleted
	// comment's replies. An older server does not route it — a plain-text 404,
	// unlike the JSON "comment not found" — and would delete the replies too,
	// so refuse there rather than fall back.
	err = client.DeleteJSON(ctx, "/api/comments/"+args[0]+"/keep-replies")
	var httpErr *cli.HTTPError
	if errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusNotFound && !strings.HasPrefix(httpErr.Body, "{") {
		return fmt.Errorf("delete comment: this server would delete the comment's replies too; upgrade the server first")
	}
	if err != nil {
		return fmt.Errorf("delete comment: %w", err)
	}

	fmt.Fprintf(os.Stderr, "Comment %s deleted.\n", args[0])
	return nil
}

func runIssueCommentResolve(cmd *cobra.Command, args []string) error {
	return runIssueCommentResolution(cmd, args[0], true)
}

func runIssueCommentUnresolve(cmd *cobra.Command, args []string) error {
	return runIssueCommentResolution(cmd, args[0], false)
}

func runIssueCommentResolution(cmd *cobra.Command, commentID string, resolve bool) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	path := "/api/comments/" + url.PathEscape(commentID) + "/resolve"
	var result map[string]any
	if resolve {
		if err := client.PostJSON(ctx, path, nil, &result); err != nil {
			return fmt.Errorf("resolve comment: %w", err)
		}
		fmt.Fprintf(os.Stderr, "Comment %s resolved.\n", commentID)
	} else {
		if err := client.DeleteJSONResponse(ctx, path, &result); err != nil {
			return fmt.Errorf("unresolve comment: %w", err)
		}
		fmt.Fprintf(os.Stderr, "Comment %s unresolved.\n", commentID)
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "table" {
		return nil
	}
	return cli.PrintJSON(os.Stdout, result)
}

func runIssueCommentPin(cmd *cobra.Command, args []string) error {
	return runIssueCommentPinning(cmd, args[0], true)
}

func runIssueCommentUnpin(cmd *cobra.Command, args []string) error {
	return runIssueCommentPinning(cmd, args[0], false)
}

func runIssueCommentPinning(cmd *cobra.Command, commentID string, pin bool) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	path := "/api/comments/" + url.PathEscape(commentID) + "/pin"
	var result map[string]any
	if pin {
		if err := client.PostJSON(ctx, path, nil, &result); err != nil {
			return fmt.Errorf("pin comment: %w", err)
		}
		fmt.Fprintf(os.Stderr, "Comment %s pinned.\n", commentID)
	} else {
		if err := client.DeleteJSONResponse(ctx, path, &result); err != nil {
			return fmt.Errorf("unpin comment: %w", err)
		}
		fmt.Fprintf(os.Stderr, "Comment %s unpinned.\n", commentID)
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "table" {
		return nil
	}
	return cli.PrintJSON(os.Stdout, result)
}

// Execution history commands

func runIssueRuns(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	issueRef, err := resolveIssuePathRef(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve issue: %w", err)
	}

	activeOnly, _ := cmd.Flags().GetBool("active")
	siblings, _ := cmd.Flags().GetBool("siblings")

	params := url.Values{}
	if siblings {
		// The server implies active for a family read, so --siblings alone is
		// enough; sending both keeps the request self-describing.
		params.Set("scope", "family")
		params.Set("active", "true")
	} else if activeOnly {
		params.Set("active", "true")
	}

	path := "/api/issues/" + issueRef.ID + "/task-runs"
	if len(params) > 0 {
		path += "?" + params.Encode()
	}

	var runs []map[string]any
	respHeaders, err := client.GetJSONWithHeaders(ctx, path, &runs)
	if err != nil {
		return fmt.Errorf("list runs: %w", err)
	}
	// A truncated coordination read and a complete one look identical in the
	// body, and reading the first as the second is exactly the wrong
	// conclusion: "no run on that sibling" when the answer was simply cut off.
	// Same stderr convention as the comment-list paging cursors.
	if respHeaders.Get(headerActiveRunsTruncated) == "true" {
		fmt.Fprintln(os.Stderr,
			"warning: active runs truncated by the server cap: more runs are in flight than this read returns. "+
				"\"No run on that issue\" cannot be concluded from this read.")
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, runs)
	}

	actors := loadActorDisplayLookup(ctx, client)
	fullID, _ := cmd.Flags().GetBool("full-id")

	// The family read returns a different, deliberately smaller row than the
	// execution log — no completed_at or error, because every row in it is
	// still in flight — and it spans issues, so it needs a column saying which.
	// On a single-issue read that column would repeat the argument on every
	// line, so it stays off there.
	if siblings {
		headers := []string{"RUN", "ISSUE", "AGENT", "STATUS", "STARTED"}
		rows := make([][]string, 0, len(runs))
		for _, r := range runs {
			started := tableTime(strVal(r, "started_at"))
			rows = append(rows, []string{
				displayID(strVal(r, "task_id"), fullID),
				strVal(r, "issue_identifier"),
				actors.agent(strVal(r, "agent_id")),
				strVal(r, "status"),
				started,
			})
		}
		cli.PrintTable(os.Stdout, headers, rows)
		return nil
	}

	headers := []string{"ID", "AGENT", "STATUS", "STARTED", "COMPLETED", "ERROR"}
	rows := make([][]string, 0, len(runs))
	for _, r := range runs {
		started := tableTime(strVal(r, "started_at"))
		completed := tableTime(strVal(r, "completed_at"))
		errMsg := strVal(r, "error")
		if utf8.RuneCountInString(errMsg) > 50 {
			runes := []rune(errMsg)
			errMsg = string(runes[:47]) + "..."
		}
		rows = append(rows, []string{
			displayID(strVal(r, "id"), fullID),
			actors.agent(strVal(r, "agent_id")),
			strVal(r, "status"),
			started,
			completed,
			errMsg,
		})
	}
	cli.PrintTable(os.Stdout, headers, rows)
	return nil
}

func runIssueUsage(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	issueRef, err := resolveIssuePathRef(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve issue: %w", err)
	}

	var result map[string]any
	if err := client.GetJSON(ctx, "/api/issues/"+url.PathEscape(issueRef.ID)+"/usage", &result); err != nil {
		return fmt.Errorf("get issue usage: %w", err)
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, result)
	}

	terminal, hasTerminal := result["terminal_task_count"]
	metered, hasMetered := result["metered_task_count"]
	unreported, hasUnreported := result["unreported_task_count"]
	if !hasTerminal {
		terminal = result["task_count"]
	}
	if !hasMetered {
		metered = result["task_count"]
	}
	if !hasUnreported {
		unreported = "—"
	}
	usageRows := result["task_count"]

	// JSON numbers decode to float64; formatIssueUsageTokens and
	// formatMetadataValue render them as clean integers (no scientific
	// notation for large cache-token counts).
	headers := []string{"INPUT_TOKENS", "OUTPUT_TOKENS", "CACHE_READ", "CACHE_WRITE", "RUNS", "METERED_RUNS", "UNREPORTED"}
	rows := [][]string{{
		formatIssueUsageTokens(result["total_input_tokens"], terminal, metered, usageRows, hasTerminal && hasMetered),
		formatIssueUsageTokens(result["total_output_tokens"], terminal, metered, usageRows, hasTerminal && hasMetered),
		formatIssueUsageTokens(result["total_cache_read_tokens"], terminal, metered, usageRows, hasTerminal && hasMetered),
		formatIssueUsageTokens(result["total_cache_write_tokens"], terminal, metered, usageRows, hasTerminal && hasMetered),
		formatMetadataValue(terminal),
		formatMetadataValue(metered),
		formatMetadataValue(unreported),
	}}
	cli.PrintTable(os.Stdout, headers, rows)
	return nil
}

func formatIssueUsageTokens(value, terminal, metered, usageRows any, coverageKnown bool) string {
	if !coverageKnown {
		return formatMetadataValue(value)
	}
	terminalCount, terminalOK := terminal.(float64)
	meteredCount, meteredOK := metered.(float64)
	if !terminalOK || !meteredOK || terminalCount <= meteredCount {
		return formatMetadataValue(value)
	}
	usageRowCount, usageRowsOK := usageRows.(float64)
	if meteredCount == 0 && usageRowsOK && usageRowCount == 0 {
		return "—"
	}
	return ">=" + formatMetadataValue(value)
}

func runIssueRunMessages(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	issueID := ""
	if issueInput, _ := cmd.Flags().GetString("issue"); issueInput != "" {
		issueRef, err := resolveIssueRef(ctx, client, issueInput)
		if err != nil {
			return fmt.Errorf("resolve issue: %w", err)
		}
		issueID = issueRef.ID
	}
	taskRef, err := resolveTaskRunID(ctx, client, issueID, args[0])
	if err != nil {
		return fmt.Errorf("resolve run: %w", err)
	}

	path := "/api/tasks/" + url.PathEscape(taskRef.ID) + "/messages"
	if since, _ := cmd.Flags().GetInt("since"); since > 0 {
		path += fmt.Sprintf("?since=%d", since)
	}

	var messages []map[string]any
	if err := client.GetJSON(ctx, path, &messages); err != nil {
		return fmt.Errorf("list run messages: %w", err)
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, messages)
	}

	headers := []string{"SEQ", "TYPE", "TOOL", "CONTENT"}
	rows := make([][]string, 0, len(messages))
	for _, m := range messages {
		content := strVal(m, "content")
		if content == "" {
			content = strVal(m, "output")
		}
		if utf8.RuneCountInString(content) > 80 {
			runes := []rune(content)
			content = string(runes[:77]) + "..."
		}
		seq := ""
		if v, ok := m["seq"]; ok {
			seq = fmt.Sprintf("%v", v)
		}
		rows = append(rows, []string{
			seq,
			strVal(m, "type"),
			strVal(m, "tool"),
			content,
		})
	}
	cli.PrintTable(os.Stdout, headers, rows)
	return nil
}

// Search command

func runIssueRerunTask(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	issueScope := ""
	if issueInput, _ := cmd.Flags().GetString("issue"); issueInput != "" {
		issueRef, err := resolveIssueRef(ctx, client, issueInput)
		if err != nil {
			return fmt.Errorf("resolve issue: %w", err)
		}
		issueScope = issueRef.ID
	}
	taskRef, err := resolveTaskRunID(ctx, client, issueScope, args[0])
	if err != nil {
		return fmt.Errorf("resolve run: %w", err)
	}
	fresh, _ := cmd.Flags().GetBool("fresh")
	var task map[string]any
	if err := client.PostJSON(ctx, "/api/tasks/"+url.PathEscape(taskRef.ID)+"/rerun", map[string]any{"fresh": fresh}, &task); err != nil {
		return fmt.Errorf("rerun run: %w", err)
	}
	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, task)
	}
	agent := loadActorDisplayLookup(ctx, client).agent(strVal(task, "agent_id"))
	fmt.Fprintf(os.Stdout, "Re-enqueued run %s on agent %s\n", strVal(task, "id"), agent)
	return nil
}

func runIssueRerun(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	issueRef, err := resolveIssueRef(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve issue: %w", err)
	}

	var task map[string]any
	if err := client.PostJSON(ctx, "/api/issues/"+issueRef.ID+"/rerun", map[string]any{}, &task); err != nil {
		return fmt.Errorf("rerun issue: %w", err)
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, task)
	}
	agent := loadActorDisplayLookup(ctx, client).agent(strVal(task, "agent_id"))
	fmt.Fprintf(os.Stdout, "Re-enqueued run %s on agent %s\n", strVal(task, "id"), agent)
	return nil
}

// runIssueCancelTask cancels a single task by ID. It accepts the short ID
// prefix shown by `issue runs` (resolved through resolveTaskRunID), and uses
// /api/tasks/{taskId}/cancel which both updates the DB row to status=cancelled
// and triggers the daemon-side interrupt path (#2107) so an in-flight agent
// stops emitting tool calls promptly instead of running until its own timeout.
func runIssueCancelTask(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	issueScope := ""
	if issueInput, _ := cmd.Flags().GetString("issue"); issueInput != "" {
		issueRef, err := resolveIssueRef(ctx, client, issueInput)
		if err != nil {
			return fmt.Errorf("resolve issue: %w", err)
		}
		issueScope = issueRef.ID
	}
	taskRef, err := resolveTaskRunID(ctx, client, issueScope, args[0])
	if err != nil {
		return fmt.Errorf("resolve run: %w", err)
	}

	var result map[string]any
	path := "/api/tasks/" + url.PathEscape(taskRef.ID) + "/cancel"
	if err := client.PostJSON(ctx, path, map[string]any{}, &result); err != nil {
		return fmt.Errorf("cancel run: %w", err)
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, result)
	}
	status := strVal(result, "status")
	if status == "" {
		status = "cancelled"
	}
	fmt.Fprintf(os.Stdout, "Run %s -> status=%s\n", taskRef.ID, status)
	return nil
}

func runIssueSearch(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	params := url.Values{}
	params.Set("q", args[0])
	// The notice below is what makes a partial result safe to accept.
	params.Set("allow_partial", "true")
	if v, _ := cmd.Flags().GetInt("limit"); v > 0 {
		params.Set("limit", fmt.Sprintf("%d", v))
	}
	if v, _ := cmd.Flags().GetBool("include-closed"); v {
		params.Set("include_closed", "true")
	}
	if projectInput, _ := cmd.Flags().GetString("project"); projectInput != "" {
		if client.WorkspaceID == "" {
			if _, err := requireWorkspaceID(cmd); err != nil {
				return err
			}
		}
		project, err := resolveProjectID(ctx, client, projectInput)
		if err != nil {
			return err
		}
		params.Set("project_id", project.ID)
	}

	path := "/api/issues/search?" + params.Encode()

	var result map[string]any
	if err := client.GetJSON(ctx, path, &result); err != nil {
		return fmt.Errorf("search issues: %w", err)
	}

	issuesRaw, _ := result["issues"].([]any)

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, result)
	}

	headers := []string{"KEY", "TITLE", "STATUS", "MATCH"}
	rows := make([][]string, 0, len(issuesRaw))
	for _, raw := range issuesRaw {
		issue, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		matchInfo := strVal(issue, "match_source")
		if snippet := strVal(issue, "matched_snippet"); snippet != "" {
			if utf8.RuneCountInString(snippet) > 50 {
				runes := []rune(snippet)
				snippet = string(runes[:47]) + "..."
			}
			matchInfo += ": " + snippet
		}
		rows = append(rows, []string{
			strVal(issue, "identifier"),
			strVal(issue, "title"),
			strVal(issue, "status"),
			matchInfo,
		})
	}
	cli.PrintTable(os.Stdout, headers, rows)
	if incomplete, _ := result["comments_incomplete"].(bool); incomplete {
		fmt.Fprintln(os.Stderr, "Note: comments were not fully searched before the time limit. Only title and description matches are listed, so an issue that matches in a comment may be missing. Narrow the search with --project, or try again later.")
	}
	return nil
}

// Subscriber commands

func runIssueSubscriberList(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	issueRef, err := resolveIssuePathRef(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve issue: %w", err)
	}

	var subscribers []map[string]any
	if err := client.GetJSON(ctx, "/api/issues/"+issueRef.ID+"/subscribers", &subscribers); err != nil {
		return fmt.Errorf("list subscribers: %w", err)
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, subscribers)
	}

	actors := loadActorDisplayLookup(ctx, client)
	headers := []string{"USER", "REASON", "CREATED"}
	rows := make([][]string, 0, len(subscribers))
	for _, s := range subscribers {
		created := tableTime(strVal(s, "created_at"))
		rows = append(rows, []string{
			actors.actor(strVal(s, "user_type"), strVal(s, "user_id")),
			strVal(s, "reason"),
			created,
		})
	}
	cli.PrintTable(os.Stdout, headers, rows)
	return nil
}

func runIssueSubscriberAdd(cmd *cobra.Command, args []string) error {
	return runIssueSubscriberMutation(cmd, args[0], "subscribe")
}

func runIssueSubscriberRemove(cmd *cobra.Command, args []string) error {
	return runIssueSubscriberMutation(cmd, args[0], "unsubscribe")
}

// runIssueSubscriberMutation shares subscribe/unsubscribe logic — both endpoints
// take the same request body and only differ in the path.
func runIssueSubscriberMutation(cmd *cobra.Command, issueID, action string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	issueRef, err := resolveIssueRef(ctx, client, issueID)
	if err != nil {
		return fmt.Errorf("resolve issue: %w", err)
	}

	body := map[string]any{}
	userName, _ := cmd.Flags().GetString("user")
	uType, uID, hasUser, resolveErr := pickAssigneeFromFlags(ctx, client, cmd, "user", "user-id", memberOrAgentKinds)
	if resolveErr != nil {
		return fmt.Errorf("resolve user: %w", resolveErr)
	}
	if hasUser {
		body["user_type"] = uType
		body["user_id"] = uID
	}

	var result map[string]any
	path := "/api/issues/" + issueRef.ID + "/" + action
	if err := client.PostJSON(ctx, path, body, &result); err != nil {
		return fmt.Errorf("%s issue: %w", action, err)
	}

	target := "caller"
	if userName != "" {
		target = userName
	} else if hasUser {
		target = loadActorDisplayLookup(ctx, client).actor(uType, uID)
	}
	if action == "subscribe" {
		fmt.Fprintf(os.Stderr, "Subscribed %s to issue %s.\n", target, issueRef.Display)
	} else {
		fmt.Fprintf(os.Stderr, "Unsubscribed %s from issue %s.\n", target, issueRef.Display)
	}

	output, _ := cmd.Flags().GetString("output")
	if output == "table" {
		return nil
	}
	return cli.PrintJSON(os.Stdout, result)
}

// Helpers

type assigneeMatch struct {
	Type string // "member", "agent", or "squad"
	ID   string // user_id for members, agent id for agents, squad id for squads
	Name string
}

// assigneeKinds is the set of entity types a given flag is allowed to resolve
// to. Issue assignees accept all three (`issueAssigneeKinds`), while
// project lead and issue subscribers are member-or-agent only
// (`memberOrAgentKinds`) — the DB CHECK on `project.lead_type` and the
// `isWorkspaceEntity` switch in the subscriber handler both reject `squad`,
// so resolving to (squad, ...) for those callers would surface as a 500 /
// 403 instead of a clean CLI-side resolution error (MUL-2165 follow-up).
type assigneeKinds struct {
	member, agent, squad bool
}

var (
	issueAssigneeKinds = assigneeKinds{member: true, agent: true, squad: true}
	memberOrAgentKinds = assigneeKinds{member: true, agent: true}
	// Actor property values are members only (MUL-6286).
	memberOnlyKinds = assigneeKinds{member: true}
	// Project Lead Agent binds to an agent only (MUL-11814).
	agentOnlyKinds = assigneeKinds{agent: true}
)

var assigneeResolveRetrySleep = func(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return true
	case <-timer.C:
		return false
	}
}

func getAssigneeJSON(ctx context.Context, client *cli.APIClient, path string, out any) error {
	delays := []time.Duration{100 * time.Millisecond, 250 * time.Millisecond}
	var err error
	for attempt := 0; attempt <= len(delays); attempt++ {
		err = client.GetJSON(ctx, path, out)
		if err == nil || !isRetryableAssigneeResolveError(err) || attempt == len(delays) {
			return err
		}
		if assigneeResolveRetrySleep(ctx, delays[attempt]) {
			return ctx.Err()
		}
	}
	return err
}

func isRetryableAssigneeResolveError(err error) bool {
	var netErr *cli.NetworkError
	return errors.As(err, &netErr)
}

func (k assigneeKinds) describe() string {
	parts := make([]string, 0, 3)
	if k.member {
		parts = append(parts, "member")
	}
	if k.agent {
		parts = append(parts, "agent")
	}
	if k.squad {
		parts = append(parts, "squad")
	}
	switch len(parts) {
	case 0:
		return "<none>"
	case 1:
		return parts[0]
	case 2:
		return parts[0] + " or " + parts[1]
	default:
		return strings.Join(parts[:len(parts)-1], ", ") + ", or " + parts[len(parts)-1]
	}
}

// assigneeCandidate is one directory entry matchAssignee ranks. aliases are
// additional unique identifiers that select a candidate outright, ranked with
// id matches rather than name matches — a member's email is as unambiguous as
// their id, and is what people actually have to hand. Without it,
// `--value bohan@example.com` fails to resolve.
type assigneeCandidate struct {
	assigneeMatch
	aliases []string
}

func (c assigneeCandidate) matchesAlias(input string) bool {
	for _, alias := range c.aliases {
		if alias != "" && strings.EqualFold(alias, input) {
			return true
		}
	}
	return false
}

func memberCandidates(members []map[string]any) []assigneeCandidate {
	candidates := make([]assigneeCandidate, 0, len(members))
	for _, m := range members {
		candidates = append(candidates, assigneeCandidate{
			assigneeMatch: assigneeMatch{Type: "member", ID: strVal(m, "user_id"), Name: strVal(m, "name")},
			aliases:       []string{strVal(m, "email")},
		})
	}
	return candidates
}

func resolveAssignee(ctx context.Context, client *cli.APIClient, name string, kinds assigneeKinds) (string, string, error) {
	if client.WorkspaceID == "" {
		return "", "", fmt.Errorf("workspace ID is required to resolve assignees; use --workspace-id or set MULTICA_WORKSPACE_ID")
	}
	if normalizeAssigneeLookupInput(name) == "" {
		return "", "", fmt.Errorf("no %s found matching %q", kinds.describe(), name)
	}

	var candidates []assigneeCandidate
	var errs []error
	var fetchAttempts int

	// Search members.
	if kinds.member {
		fetchAttempts++
		var members []map[string]any
		if err := getAssigneeJSON(ctx, client, "/api/workspaces/"+client.WorkspaceID+"/members", &members); err != nil {
			errs = append(errs, fmt.Errorf("fetch members: %w", err))
		} else {
			candidates = append(candidates, memberCandidates(members)...)
		}
	}

	// Search agents.
	if kinds.agent {
		fetchAttempts++
		var agents []map[string]any
		agentPath := "/api/agents?" + url.Values{"workspace_id": {client.WorkspaceID}}.Encode()
		if err := getAssigneeJSON(ctx, client, agentPath, &agents); err != nil {
			errs = append(errs, fmt.Errorf("fetch agents: %w", err))
		} else {
			for _, a := range agents {
				candidates = append(candidates, assigneeCandidate{assigneeMatch: assigneeMatch{Type: "agent", ID: strVal(a, "id"), Name: strVal(a, "name")}})
			}
		}
	}

	// Search squads. The platform allows issues to be assigned to a squad
	// (the leader agent then coordinates delegation), so squad names must
	// resolve here too for issue-assignee callers — otherwise a user saying
	// "assign to <SquadName>" silently falls through and the autopilot
	// prompt emits "Unrecognized assignee: <SquadName>" (MUL-2165). Callers
	// whose target schema is member-or-agent only (project lead, subscriber)
	// must opt out via `kinds.squad = false`.
	if kinds.squad {
		fetchAttempts++
		var squads []map[string]any
		if err := getAssigneeJSON(ctx, client, "/api/squads", &squads); err != nil {
			errs = append(errs, fmt.Errorf("fetch squads: %w", err))
		} else {
			for _, s := range squads {
				if strVal(s, "archived_at") != "" {
					continue
				}
				candidates = append(candidates, assigneeCandidate{assigneeMatch: assigneeMatch{Type: "squad", ID: strVal(s, "id"), Name: strVal(s, "name")}})
			}
		}
	}

	// If every fetch failed, report the errors instead of a misleading "not found".
	if fetchAttempts > 0 && len(errs) == fetchAttempts {
		msgs := make([]string, len(errs))
		for i, e := range errs {
			msgs[i] = e.Error()
		}
		return "", "", fmt.Errorf("failed to resolve assignee: %s", strings.Join(msgs, "; "))
	}

	return matchAssignee(name, kinds, candidates)
}

// matchAssignee resolves name against candidates a caller already fetched.
// Matches are collected into three priority buckets. Higher-priority buckets
// short-circuit lower-priority matching so that, e.g., an exact name match
// always wins over a substring collision with another candidate.
//  1. idMatches        — full UUID or 8-char ShortID (as shown by `truncateID`), or an alias.
//  2. exactMatches     — case-insensitive full name equality.
//  3. substringMatches — preserves the existing partial-name UX.
func matchAssignee(name string, kinds assigneeKinds, candidates []assigneeCandidate) (string, string, error) {
	input := normalizeAssigneeLookupInput(name)
	if input == "" {
		return "", "", fmt.Errorf("no %s found matching %q", kinds.describe(), name)
	}
	inputLower := strings.ToLower(input)

	var idMatches, exactMatches, substringMatches []assigneeMatch
	for _, c := range candidates {
		switch {
		case c.ID != "" && (strings.EqualFold(c.ID, input) || strings.EqualFold(truncateID(c.ID), input)):
			idMatches = append(idMatches, c.assigneeMatch)
		case c.matchesAlias(input):
			idMatches = append(idMatches, c.assigneeMatch)
		case strings.EqualFold(c.Name, input):
			exactMatches = append(exactMatches, c.assigneeMatch)
		case strings.Contains(strings.ToLower(c.Name), inputLower):
			substringMatches = append(substringMatches, c.assigneeMatch)
		}
	}

	for _, bucket := range [][]assigneeMatch{idMatches, exactMatches, substringMatches} {
		switch len(bucket) {
		case 0:
			continue
		case 1:
			return bucket[0].Type, bucket[0].ID, nil
		default:
			return "", "", ambiguousAssigneeError(input, bucket)
		}
	}
	return "", "", fmt.Errorf("no %s found matching %q", kinds.describe(), input)
}

func normalizeAssigneeLookupInput(raw string) string {
	input := strings.TrimSpace(raw)
	if m := util.MentionRe.FindStringSubmatch(input); len(m) == 4 && m[0] == input {
		switch m[2] {
		case "member", "agent", "squad":
			return m[3]
		}
	}
	input = strings.TrimLeftFunc(input, func(r rune) bool {
		return r == '@' || r == '＠'
	})
	return strings.TrimSpace(input)
}

func ambiguousAssigneeError(input string, matches []assigneeMatch) error {
	parts := make([]string, 0, len(matches))
	for _, m := range matches {
		parts = append(parts, fmt.Sprintf("  %s %q (%s)", m.Type, m.Name, truncateID(m.ID)))
	}
	return fmt.Errorf("ambiguous assignee %q; matches:\n%s", input, strings.Join(parts, "\n"))
}

// resolveAssigneeByID strictly resolves a canonical UUID to (assignee_type,
// assignee_id) by looking it up against the workspace's members, agents, and
// (when allowed) squads. It is the deterministic counterpart to
// resolveAssignee: callers that already hold a UUID (e.g. agents reading IDs
// from `multica workspace member list --output json`) should use this instead of
// round-tripping through name matching, which can be ambiguous in workspaces
// with overlapping names.
func resolveAssigneeByID(ctx context.Context, client *cli.APIClient, id string, kinds assigneeKinds) (string, string, error) {
	if client.WorkspaceID == "" {
		return "", "", fmt.Errorf("workspace ID is required to resolve assignees; use --workspace-id or set MULTICA_WORKSPACE_ID")
	}
	input := strings.TrimSpace(id)
	if !uuidRegexp.MatchString(input) {
		return "", "", fmt.Errorf("expected a canonical UUID, got %q", id)
	}

	var members []map[string]any
	var memberErr error
	if kinds.member {
		memberErr = getAssigneeJSON(ctx, client, "/api/workspaces/"+client.WorkspaceID+"/members", &members)
	}

	var agents []map[string]any
	var agentErr error
	if kinds.agent {
		agentPath := "/api/agents?" + url.Values{"workspace_id": {client.WorkspaceID}}.Encode()
		agentErr = getAssigneeJSON(ctx, client, agentPath, &agents)
	}

	var squads []map[string]any
	var squadErr error
	if kinds.squad {
		squadErr = getAssigneeJSON(ctx, client, "/api/squads", &squads)
	}

	allFailed := true
	hasFetch := false
	for _, pair := range []struct {
		enabled bool
		err     error
	}{{kinds.member, memberErr}, {kinds.agent, agentErr}, {kinds.squad, squadErr}} {
		if !pair.enabled {
			continue
		}
		hasFetch = true
		if pair.err == nil {
			allFailed = false
		}
	}
	if hasFetch && allFailed {
		return "", "", fmt.Errorf("failed to resolve assignee: %v; %v; %v", memberErr, agentErr, squadErr)
	}

	for _, m := range members {
		if strings.EqualFold(strVal(m, "user_id"), input) {
			return "member", strVal(m, "user_id"), nil
		}
	}
	for _, a := range agents {
		if strings.EqualFold(strVal(a, "id"), input) {
			return "agent", strVal(a, "id"), nil
		}
	}
	for _, s := range squads {
		if strings.EqualFold(strVal(s, "id"), input) {
			return "squad", strVal(s, "id"), nil
		}
	}

	return "", "", fmt.Errorf("no %s found with ID %q", kinds.describe(), input)
}

// pickAssigneeFromFlags reads a (name-flag, id-flag) pair off cmd and resolves
// it to (assignee_type, assignee_id), restricted to the entity types in
// kinds. The third return reports whether either flag was *explicitly set*;
// callers use it to decide whether to write `assignee_*` into the request
// body. The two flags are mutually exclusive — passing both is rejected
// up-front so a script that accidentally sets both never silently applies one
// over the other.
//
// Presence is detected via Flags().Changed (not value-emptiness): a script
// that interpolates an empty env var (`--assignee-id "$MAYBE_UUID"`) must
// fail loudly through resolveAssignee/resolveAssigneeByID rather than silently
// degrade to "no filter / unassigned / subscribe caller", which would defeat
// the strict-UUID guarantee the new flags exist for.
func pickAssigneeFromFlags(ctx context.Context, client *cli.APIClient, cmd *cobra.Command, nameFlag, idFlag string, kinds assigneeKinds) (string, string, bool, error) {
	nameSet := cmd.Flags().Changed(nameFlag)
	idSet := cmd.Flags().Changed(idFlag)
	if nameSet && idSet {
		return "", "", false, fmt.Errorf("--%s and --%s are mutually exclusive", nameFlag, idFlag)
	}
	if idSet {
		idVal, _ := cmd.Flags().GetString(idFlag)
		t, i, err := resolveAssigneeByID(ctx, client, idVal, kinds)
		if err != nil {
			return "", "", true, err
		}
		return t, i, true, nil
	}
	if nameSet {
		name, _ := cmd.Flags().GetString(nameFlag)
		t, i, err := resolveAssignee(ctx, client, name, kinds)
		if err != nil {
			return "", "", true, err
		}
		return t, i, true, nil
	}
	return "", "", false, nil
}

func formatAssignee(issue map[string]any, actors actorDisplayLookup) string {
	aType := strVal(issue, "assignee_type")
	aID := strVal(issue, "assignee_id")
	if aType == "" || aID == "" {
		return ""
	}
	return actors.actor(aType, aID)
}

// parseIssueFieldsFlag validates --fields against valid, the fields the
// command's endpoint returns; nil means the flag was not given.
func parseIssueFieldsFlag(cmd *cobra.Command, valid []string) ([]string, error) {
	v, _ := cmd.Flags().GetString("fields")
	if v == "" {
		return nil, nil
	}
	var fields []string
	for _, f := range strings.Split(v, ",") {
		f = strings.TrimSpace(f)
		if !slices.Contains(valid, f) {
			return nil, fmt.Errorf("invalid --fields value %q; valid values: %s", f, strings.Join(valid, ", "))
		}
		fields = append(fields, f)
	}
	return fields, nil
}

// parseIssueListFieldsFlag validates --fields for `issue list`. description
// is a real issue field that only the list does not return, so it is refused
// with a pointer to `issue get` rather than as an unknown value.
func parseIssueListFieldsFlag(cmd *cobra.Command) ([]string, error) {
	v, _ := cmd.Flags().GetString("fields")
	for _, f := range strings.Split(v, ",") {
		if strings.TrimSpace(f) == "description" {
			return nil, fmt.Errorf("--fields cannot include description: issue list does not return it; read one issue's with `multica issue get <id> --fields description`")
		}
	}
	return parseIssueFieldsFlag(cmd, validIssueListFields)
}

// checkResolvePropertiesFields rejects --resolve-properties combined with a
// --fields list that drops `properties`: --fields deletes the very key
// --resolve-properties rewrites, so the pair would either cost extra requests
// for output nobody sees or leave the flag silently doing nothing. A
// passed-but-ignored flag is a footgun in scripts (the same reason --fields
// rejects "assignee" instead of dropping it), so say so instead of picking one
// of those.
//
// Only in JSON mode, though: both flags document themselves as having no
// effect on --output table, so a table reader who leaves them on the command
// line must still get their table.
func checkResolvePropertiesFields(cmd *cobra.Command, fields []string, jsonOutput bool) error {
	if len(fields) == 0 || !jsonOutput || slices.Contains(fields, "properties") {
		return nil
	}
	if resolve, _ := cmd.Flags().GetBool("resolve-properties"); resolve {
		return fmt.Errorf("--resolve-properties needs the properties field, but --fields does not include it; add properties to --fields or drop --resolve-properties")
	}
	return nil
}

// parseIssueDetailFieldsFlag validates --fields against validIssueDetailFields
// for `issue get`; nil means the flag was not given.
func parseIssueDetailFieldsFlag(cmd *cobra.Command) ([]string, error) {
	v, _ := cmd.Flags().GetString("fields")
	if v == "" {
		return nil, nil
	}
	var fields []string
	for _, f := range strings.Split(v, ",") {
		f = strings.TrimSpace(f)
		if !slices.Contains(validIssueDetailFields, f) {
			return nil, fmt.Errorf("invalid --fields value %q; valid values: %s", f, strings.Join(validIssueDetailFields, ", "))
		}
		fields = append(fields, f)
	}
	return fields, nil
}

// compactIssueJSONMap drops null values and empty arrays/objects from an issue
// payload recursively. It mirrors the server's compact projection and acts as
// a client-side fallback for servers that ignore the compact query parameter.
func compactIssueJSONMap(m map[string]any) {
	for k, v := range m {
		if v == nil {
			delete(m, k)
			continue
		}
		if arr, ok := v.([]any); ok && len(arr) == 0 {
			delete(m, k)
			continue
		}
		cleaned := compactJSONValue(v)
		if obj, ok := cleaned.(map[string]any); ok && len(obj) == 0 {
			delete(m, k)
			continue
		}
		m[k] = cleaned
	}
}

func compactJSONValue(v any) any {
	switch vv := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(vv))
		for k, val := range vv {
			if val == nil {
				continue
			}
			if arr, ok := val.([]any); ok && len(arr) == 0 {
				continue
			}
			compact := compactJSONValue(val)
			if obj, ok := compact.(map[string]any); ok && len(obj) == 0 {
				continue
			}
			out[k] = compact
		}
		return out
	case []any:
		out := make([]any, len(vv))
		for i := range vv {
			out[i] = compactJSONValue(vv[i])
		}
		return out
	}
	return v
}

// filterIssueFields keeps only the requested top-level keys on each issue,
// dropping everything else — including description, which makes up most of
// a typical issue payload. Opt-in via --fields on JSON output only.
func filterIssueFields(issuesRaw []any, fields []string) {
	keep := make(map[string]bool, len(fields))
	for _, f := range fields {
		keep[f] = true
	}
	for _, raw := range issuesRaw {
		issue, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		for k := range issue {
			if !keep[k] {
				delete(issue, k)
			}
		}
	}
}

func truncateID(id string) string {
	if utf8.RuneCountInString(id) > 8 {
		runes := []rune(id)
		return string(runes[:8])
	}
	return id
}

// compactComments strips response fields that carry no information for a
// reader: the issue_id echoed from the request path, per-run bookkeeping
// (source_task_id), updated_at when identical to created_at, null-valued
// keys, and empty arrays. Everything else — content, identity, thread
// summary fields — passes through untouched. Opt-in via --compact and
// applied to JSON output only: the two bounded reads the agent workflow
// prescribes are dominated by exactly this metadata (56% of a
// --roots-only --summary scan, 21% of a --thread --tail read, measured on
// a production issue), and it compounds through the prompt-cache prefix
// (#5999 follow-up, MUL-5442).
func compactComments(comments []map[string]any) {
	for _, c := range comments {
		delete(c, "issue_id")
		delete(c, "source_task_id")
		if ua, ok := c["updated_at"]; ok && ua == c["created_at"] {
			delete(c, "updated_at")
		}
		for k, v := range c {
			switch vv := v.(type) {
			case nil:
				delete(c, k)
			case []any:
				if len(vv) == 0 {
					delete(c, k)
				}
			}
		}
	}
}

// applyIssueBlockerFlags resolves each reference before any issue mutation.
func applyIssueBlockerFlags(ctx context.Context, client *cli.APIClient, cmd *cobra.Command, body map[string]any) error {
	changed := false
	for _, flag := range []string{"blocked-by", "remove-blocked-by"} {
		if cmd.Flags().Lookup(flag) != nil && cmd.Flags().Changed(flag) {
			changed = true
		}
	}
	if !changed {
		return nil
	}
	var capabilities struct {
		IssueBlockersSupported bool   `json:"issue_blockers_supported"`
		ServerVersion          string `json:"server_version"`
	}
	if err := client.GetJSON(ctx, "/api/config", &capabilities); err != nil {
		return fmt.Errorf("check blocker support: %w", err)
	}
	if !capabilities.IssueBlockersSupported {
		return fmt.Errorf("this server does not support issue blockers%s; update the server before using --blocked-by or --remove-blocked-by",
			cli.ServerVersionDetail(capabilities.ServerVersion, cli.ClientVersion))
	}

	for _, flag := range []string{"blocked-by", "remove-blocked-by"} {
		if cmd.Flags().Lookup(flag) == nil || !cmd.Flags().Changed(flag) {
			continue
		}
		refs, _ := cmd.Flags().GetStringArray(flag)
		ids := make([]string, 0, len(refs))
		for _, ref := range refs {
			issue, err := resolveIssueRef(ctx, client, ref)
			if err != nil {
				return fmt.Errorf("resolve --%s: %w", flag, err)
			}
			ids = append(ids, issue.ID)
		}
		body[strings.ReplaceAll(flag, "-", "_")] = ids
	}
	return nil
}
