package service

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/dispatch"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// TestDispatchFailReasonCode is the regression for Elon must-fix 2, case 1: a
// dispatch that fails fail-closed on attribution must be classified
// attribution_blocked, not internal_error — decided by a TYPED errors.Is check,
// not by substring-matching an English message.
func TestDispatchFailReasonCode(t *testing.T) {
	if got := dispatchFailReasonCode(ErrAttributionFailClosed); got != dispatch.ReasonAttributionBlocked {
		t.Errorf("bare fail-closed: got %q, want attribution_blocked", got)
	}
	// The real dispatch path wraps the sentinel (create_issue enqueue → %w);
	// errors.Is must still see through the wrap.
	wrapped := fmt.Errorf("dispatch create_issue: enqueue task for issue: %w", ErrAttributionFailClosed)
	if got := dispatchFailReasonCode(wrapped); got != dispatch.ReasonAttributionBlocked {
		t.Errorf("wrapped fail-closed: got %q, want attribution_blocked", got)
	}
	if got := dispatchFailReasonCode(errors.New("some other failure")); got != dispatch.ReasonInternalError {
		t.Errorf("generic error: got %q, want internal_error", got)
	}
}

// TestAgentReadinessVerdict is the regression for Elon must-fix 2, case 2: a
// runtime-availability failure must be classified from the agent's and
// runtime's own state, not from the reason text. The three runtime failures are
// deliberately distinct — an agent with NO runtime needs to be bound to one
// (agent_runtime_required); a bound-but-offline runtime needs the machine back
// (runtime_offline); a runtime whose CLI cannot be executed needs a reinstall
// on a machine that is already connected (runtime_unusable, MUL-6164).
// Collapsing any pair sends the user to fix the wrong thing.
func TestAgentReadinessVerdict(t *testing.T) {
	validRuntime := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	archivedAt := pgtype.Timestamptz{Valid: true}

	// The agent-only half needs no runtime row, so AgentReadiness answers before
	// it queries one.
	if got, _ := AgentReadiness(t.Context(), RuntimeLookup{}, db.Agent{}); got.Reason != dispatch.ReasonAgentRuntimeRequired || !got.Blocked() {
		t.Errorf("no runtime bound: got %+v, want blocked/agent_runtime_required", got)
	}
	if got, _ := AgentReadiness(t.Context(), RuntimeLookup{}, db.Agent{ArchivedAt: archivedAt, RuntimeID: validRuntime}); got.Reason != dispatch.ReasonTargetUnavailable || !got.Blocked() {
		t.Errorf("archived agent: got %+v, want blocked/target_unavailable", got)
	}

	// The runtime half. A private runtime with an owner admits only an agent
	// owned by that same member; ownerless agents are blocked for new work.
	ownerA := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	ownerB := pgtype.UUID{Bytes: [16]byte{3}, Valid: true}
	if got := runtimeVerdict(db.AgentRuntime{Status: "online"}, db.Agent{OwnerID: ownerA}); !got.Ready() {
		t.Errorf("online runtime: got %+v, want ready", got)
	}
	for name, tc := range map[string]struct {
		runtime db.AgentRuntime
		agent   db.Agent
		blocked bool
		reason  dispatch.ReasonCode
	}{
		"private mismatch": {
			runtime: db.AgentRuntime{Status: "online", Visibility: "private", OwnerID: ownerA},
			agent:   db.Agent{OwnerID: ownerB},
			blocked: true,
			reason:  dispatch.ReasonRuntimeAccessDenied,
		},
		"private ownerless agent": {
			runtime: db.AgentRuntime{Status: "online", Visibility: "private", OwnerID: ownerA},
			agent:   db.Agent{},
			blocked: true,
			reason:  dispatch.ReasonRuntimeAccessDenied,
		},
		"private same owner": {
			runtime: db.AgentRuntime{Status: "online", Visibility: "private", OwnerID: ownerA},
			agent:   db.Agent{OwnerID: ownerA},
		},
		"public mismatch": {
			runtime: db.AgentRuntime{Status: "online", Visibility: "public", OwnerID: ownerA},
			agent:   db.Agent{OwnerID: ownerB},
		},
		"ownerless runtime": {
			runtime: db.AgentRuntime{Status: "online", Visibility: "private"},
			agent:   db.Agent{OwnerID: ownerB},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := runtimeVerdict(tc.runtime, tc.agent)
			if got.Blocked() != tc.blocked || (tc.blocked && got.Reason != tc.reason) {
				t.Fatalf("got %+v, want blocked=%v reason=%q", got, tc.blocked, tc.reason)
			}
		})
	}
	// Offline with no explanation is the sleeping-laptop case: work waits for it,
	// so this must NOT be blocked.
	offline := runtimeVerdict(db.AgentRuntime{Status: "offline"}, db.Agent{OwnerID: ownerA})
	if offline.Blocked() || offline.Reason != dispatch.ReasonRuntimeOffline {
		t.Errorf("plain offline runtime: got %+v, want waitable/runtime_offline", offline)
	}
	// Offline because the CLI cannot be executed: waiting is futile, and the
	// repair the daemon reported has to survive to the caller — it is the only
	// thing that tells the user what to actually do.
	unusable := runtimeVerdict(db.AgentRuntime{
		Status:   "offline",
		Metadata: []byte(`{"offline_reason":{"code":"not_executable","detail":"agent CLI is not executable","repair":{"package":"@anthropic-ai/claude-code","command":"cd '/pkg' && node install.cjs"}}}`),
	}, db.Agent{OwnerID: ownerA})
	if !unusable.Blocked() || unusable.Reason != dispatch.ReasonRuntimeUnusable {
		t.Fatalf("unusable runtime: got %+v, want blocked/runtime_unusable", unusable)
	}
	if unusable.Repair == nil || unusable.Repair.Command != "cd '/pkg' && node install.cjs" {
		t.Errorf("unusable runtime lost the repair command: got %+v", unusable.Repair)
	}
	// Offline because the DSH runtime profile is missing is blocked for the same
	// reason — the machine is reachable, its CLI cannot serve work, and no
	// amount of waiting installs a bundle nobody configured — but under its OWN
	// code. Collapsing it into runtime_unusable is what made every client tell
	// the user to reinstall a CLI that runs perfectly.
	profile := runtimeVerdict(db.AgentRuntime{
		Status:   "offline",
		Metadata: []byte(`{"offline_reason":{"code":"dsh_profile","detail":"the Multica runtime profile is not installed","repair":{"package":"DeepSeek Harness runtime profile"}}}`),
	}, db.Agent{OwnerID: ownerA})
	if !profile.Blocked() || profile.Reason != dispatch.ReasonRuntimeProfileMissing {
		t.Fatalf("missing DSH profile: got %+v, want blocked/runtime_profile_missing", profile)
	}
	if !RuntimeBlockedNeedsNotice(profile.Reason) {
		t.Error("missing DSH profile would leave no durable trace on the issue")
	}
	// The notice must describe the profile, not a broken CLI, and must not hand
	// the user a command with a placeholder in it to paste.
	notice := RuntimeUnusableNotice("Kit", profile)
	if !strings.Contains(notice, "runtime profile") {
		t.Errorf("notice does not name the missing profile: %q", notice)
	}
	for _, wrong := range []string{"cannot be executed", "postinstall", "<bundle>", "```"} {
		if strings.Contains(notice, wrong) {
			t.Errorf("notice contains %q, which belongs to the unrunnable-CLI repair: %q", wrong, notice)
		}
	}
	// The unrunnable-CLI notice keeps its own text and its fenced command.
	if unusableNotice := RuntimeUnusableNotice("Kit", unusable); !strings.Contains(unusableNotice, "node install.cjs") {
		t.Errorf("unusable-CLI notice lost its repair command: %q", unusableNotice)
	}
	// The installing claim is bounded, not trusted. A withdraw cannot be
	// guaranteed — the verdict is built before the runtime ids it needs are
	// known, the corrective Deregister is best-effort and runs on a cancelled
	// context during shutdown, and a daemon restarted mid-install does not track
	// the row at all — so a claim older than the install it describes must stop
	// buying a queue, or it recreates the failure it was added to prevent.
	installingRow := func(updatedAt time.Time) db.AgentRuntime {
		return db.AgentRuntime{
			Status:    "offline",
			Metadata:  []byte(`{"offline_reason":{"code":"dsh_profile","installing":true,"detail":"installing the configured bundle now"}}`),
			UpdatedAt: pgtype.Timestamptz{Time: updatedAt, Valid: true},
		}
	}
	// The one exception is an install the daemon is running right now: that wait
	// DOES end by itself, so the work queues instead of being refused.
	fresh := runtimeVerdict(installingRow(time.Now()), db.Agent{OwnerID: ownerA})
	if fresh.Blocked() {
		t.Errorf("install in flight: got %+v, want the waitable verdict", fresh)
	}
	if fresh.Reason != dispatch.ReasonRuntimeOffline {
		t.Errorf("install in flight: reason = %q, want %q", fresh.Reason, dispatch.ReasonRuntimeOffline)
	}
	stale := runtimeVerdict(installingRow(time.Now().Add(-runtimeInstallClaimWindow-time.Minute)), db.Agent{OwnerID: ownerA})
	if !stale.Blocked() || stale.Reason != dispatch.ReasonRuntimeProfileMissing {
		t.Fatalf("stale install claim: got %+v, want blocked/runtime_profile_missing", stale)
	}
	// No timestamp to bound it with: refuse rather than queue behind something
	// that cannot be shown to be running.
	unbounded := runtimeVerdict(db.AgentRuntime{
		Status:   "offline",
		Metadata: []byte(`{"offline_reason":{"code":"dsh_profile","installing":true}}`),
	}, db.Agent{OwnerID: ownerA})
	if !unbounded.Blocked() {
		t.Errorf("install claim with no updated_at: got %+v, want blocked", unbounded)
	}

	// An unrecognised or malformed reason must not invent a verdict: unknown
	// causes stay in the waitable bucket they are in today.
	for name, metadata := range map[string]string{
		"unknown code": `{"offline_reason":{"code":"who_knows"}}`,
		"malformed":    `{"offline_reason":`,
		"empty":        ``,
	} {
		got := runtimeVerdict(db.AgentRuntime{Status: "offline", Metadata: []byte(metadata)}, db.Agent{OwnerID: ownerA})
		if got.Blocked() {
			t.Errorf("%s: got %+v, want the plain offline verdict", name, got)
		}
	}
}

// The notice is the only thing a user sees when an assignment or an
// agent-authored mention is refused, so it has to carry the repair command when
// there is one and stay actionable when there is not.
func TestRuntimeUnusableNotice(t *testing.T) {
	withRepair := RuntimeUnusableNotice("Mika", AgentVerdict{
		Repair: &RuntimeRepair{Package: "@anthropic-ai/claude-code", Command: "cd '/pkg' && node install.cjs"},
	})
	if !strings.Contains(withRepair, "Mika") || !strings.Contains(withRepair, "cd '/pkg' && node install.cjs") {
		t.Errorf("notice must name the agent and the repair command:\n%s", withRepair)
	}
	// The fence is labelled with the shell the command was written for: a
	// Windows repair shown as bash is how a user ends up pasting `cd 'C:\...'`
	// into PowerShell.
	if !strings.Contains(withRepair, "```bash") {
		t.Errorf("a bash repair must be fenced as bash:\n%s", withRepair)
	}
	windows := RuntimeUnusableNotice("Mika", AgentVerdict{
		Repair: &RuntimeRepair{Command: "Set-Location 'C:\\pkg'\nnode install.cjs", Shell: "powershell"},
	})
	if !strings.Contains(windows, "```powershell") {
		t.Errorf("a PowerShell repair must be fenced as powershell:\n%s", windows)
	}

	withoutRepair := RuntimeUnusableNotice("Mika", AgentVerdict{})
	if strings.Contains(withoutRepair, "```") {
		t.Errorf("no repair command is known, so none may be shown:\n%s", withoutRepair)
	}
	if !strings.Contains(withoutRepair, "Reinstall") {
		t.Errorf("notice must still say what to do:\n%s", withoutRepair)
	}

	accessDenied := RuntimeUnusableNotice("Mika", AgentVerdict{Reason: dispatch.ReasonRuntimeAccessDenied})
	if !strings.Contains(accessDenied, "public") || !strings.Contains(accessDenied, "rebind/copy") {
		t.Errorf("access-denied notice must include both recovery paths:\n%s", accessDenied)
	}
	// An unbound agent has no machine, so its notice must not describe one: the
	// "reinstall the CLI on that machine" text sends the reader looking for a
	// computer that does not exist.
	unbound := RuntimeUnusableNotice("Mika", AgentVerdict{Reason: dispatch.ReasonAgentRuntimeRequired})
	if !strings.Contains(unbound, "not bound to any runtime") || !strings.Contains(unbound, "Bind the agent to a runtime") {
		t.Errorf("unbound notice must name the missing binding and the repair:\n%s", unbound)
	}
	for _, wrong := range []string{"cannot be executed", "Reinstall", "postinstall", "```"} {
		if strings.Contains(unbound, wrong) {
			t.Errorf("unbound notice contains %q, which belongs to the machine-level repairs:\n%s", wrong, unbound)
		}
	}
	// The name is member-authored and lands mid-sentence in rendered markdown.
	// A name shaped like a mention link must not turn the product's own notice
	// into an address to somebody, and a name carrying block markers must not
	// reformat the paragraphs around it.
	hostile := "[@victim](mention://agent/0193b0a0-0000-7000-8000-000000000000)\n## Bind someone else"
	for _, verdict := range []AgentVerdict{
		{},
		{Reason: dispatch.ReasonAgentRuntimeRequired},
		{Reason: dispatch.ReasonRuntimeAccessDenied},
	} {
		notice := RuntimeUnusableNotice(hostile, verdict)
		if mentions := util.ParseMentions(notice); len(mentions) != 0 {
			t.Errorf("%s: notice exposes %d actionable mention(s): %+v\n%s", verdict.Reason, len(mentions), mentions, notice)
		}
		if strings.Contains(notice, "\n##") {
			t.Errorf("%s: a line break inside the name opened a heading:\n%s", verdict.Reason, notice)
		}
	}
}

// RuntimeBlockedNeedsNotice is what the assignment path asks, and
// MentionBlockedNeedsNotice is what the mention path asks. They diverge on
// exactly one code, and that divergence is a decision (MUL-6164 vs MUL-5559):
// assignment stays silent because the assignee field already shows the state,
// while a mention has no such field and must explain the empty queue.
func TestRuntimeBlockedNeedsNotice(t *testing.T) {
	for _, code := range []dispatch.ReasonCode{
		dispatch.ReasonRuntimeUnusable,
		dispatch.ReasonRuntimeProfileMissing,
		dispatch.ReasonRuntimeAccessDenied,
	} {
		if !RuntimeBlockedNeedsNotice(code) {
			t.Errorf("%s: assignment would leave no durable trace", code)
		}
		if !MentionBlockedNeedsNotice(code) {
			t.Errorf("%s: mention would leave no durable trace", code)
		}
	}
	// The divergence: an unbound agent is repaired by binding a runtime, and
	// nothing on the issue says so after an assignment — deliberately.
	if RuntimeBlockedNeedsNotice(dispatch.ReasonAgentRuntimeRequired) {
		t.Error("agent_runtime_required must stay silent on assignment; the assignee field is the record")
	}
	if !MentionBlockedNeedsNotice(dispatch.ReasonAgentRuntimeRequired) {
		t.Error("agent_runtime_required must leave a notice on a mention: the comment body still reads as a dispatch")
	}
	// A plain offline runtime resolves itself; neither path writes anything.
	for _, code := range []dispatch.ReasonCode{dispatch.ReasonRuntimeOffline, dispatch.ReasonAlreadyActive} {
		if RuntimeBlockedNeedsNotice(code) || MentionBlockedNeedsNotice(code) {
			t.Errorf("%s: must not produce a runtime notice", code)
		}
	}
}

func TestRuntimeProfileNoticeIncludesManualMigrationPath(t *testing.T) {
	verdict := runtimeVerdict(db.AgentRuntime{
		Status:   "offline",
		Metadata: []byte(`{"offline_reason":{"code":"dsh_profile","detail":"the multica DSH profile needs manual migration","installing":false}}`),
	}, db.Agent{})
	if !verdict.Blocked() || verdict.Reason != dispatch.ReasonRuntimeProfileMissing {
		t.Fatalf("migration must refuse the trigger with the existing profile reason: %+v", verdict)
	}
	notice := RuntimeUnusableNotice("Kit", verdict)
	for _, required := range []string{
		"Kit",
		"https://github.com/multica-ai/dsh-multica-runtime",
		"`dsh.profile.bundles`",
		"replace `dsh-profile-multica` with `@multica-ai/dsh-runtime`",
		"back up",
		"will not migrate",
		"core packages",
		"independent plugins",
	} {
		if !strings.Contains(notice, required) {
			t.Errorf("blocked-trigger notice lacks migration instruction %q:\n%s", required, notice)
		}
	}
}
