package daemon

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/internal/runtimeapps"
)

const (
	defaultSessionContextLedgerTTL = 24 * time.Hour
	defaultSessionContextLedgerMax = 512
)

type sessionContextLedgerKey struct {
	provider  string
	sessionID string
}

// sessionContextSnapshot captures the per-turn dynamic context blocks already
// delivered to a resumed provider session so unchanged follow-up turns omit
// them (0 bytes) while changes emit only the updated/delta block.
type sessionContextSnapshot struct {
	OnBehalfOfHash    string
	GitIdentityHash   string
	ConnectedAppsHash string
	ConnectedApps     []runtimeapps.ConnectedApp
	// The remaining hashes cover per-turn blocks that can stay identical across
	// runs of one session (worktree facts, project workflow, parent issue).
	// Unchanged follow-up turns omit them; a changed value re-emits the new
	// block (MUL-5377).
	SharedLocalDirectoryHash   string
	WorktreeReplayConflictHash string
	WorktreeBranchHash         string
	ProjectWorkflowHash        string
	ParentIssueHash            string
	UpdatedAt                  time.Time
}

func hashNonEmptyContext(s string) string {
	if strings.TrimSpace(s) == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func canonicalConnectedAppsHash(apps []runtimeapps.ConnectedApp) string {
	if len(apps) == 0 {
		return ""
	}
	sorted := slices.Clone(apps)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].ToolkitSlug != sorted[j].ToolkitSlug {
			return sorted[i].ToolkitSlug < sorted[j].ToolkitSlug
		}
		if sorted[i].ServerName != sorted[j].ServerName {
			return sorted[i].ServerName < sorted[j].ServerName
		}
		return sorted[i].Provider < sorted[j].Provider
	})
	h := sha256.New()
	write := func(s string) {
		_, _ = h.Write([]byte(s))
		_, _ = h.Write([]byte{0})
	}
	for _, app := range sorted {
		write(app.Provider)
		write(app.ServerName)
		write(app.ToolkitSlug)
		write(app.ToolkitName)
		write(app.AccountScope)
		write(app.Level)
		write(app.AccountStatus)
		write(app.PolicyDigest)
		if len(app.CLIDomains) > 0 {
			domains := slices.Clone(app.CLIDomains)
			sort.Strings(domains)
			write(strings.Join(domains, ","))
		} else {
			write("")
		}
		if app.MCPUnavailable {
			write("mcp_unavailable")
		} else {
			write("mcp_ok")
		}
		if app.CLIProxyUnavailable {
			write("cli_proxy_down")
		} else {
			write("cli_proxy_ok")
		}
		if app.CLIBinaryMissing {
			write("cli_bin_missing")
		} else {
			write("cli_bin_ok")
		}
		_, _ = h.Write([]byte{1})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func buildSessionContextSnapshot(task Task, ghAuthMode ...execenv.GitHubCLIAuthMode) sessionContextSnapshot {
	var opts promptOpts
	if len(ghAuthMode) > 0 {
		opts.gitHubCLIAuthMode = ghAuthMode[0]
	}
	return buildSessionContextSnapshotWithOpts(task, opts)
}

func buildSessionContextSnapshotWithOpts(task Task, opts promptOpts) sessionContextSnapshot {
	onBehalfOf := execenv.BuildOnBehalfOfBlock(task.InitiatorName, task.InitiatorEmail)
	agentName := ""
	if task.Agent != nil {
		agentName = task.Agent.Name
	}
	gitIdentity := execenv.BuildGitIdentityBlockWithAuth(
		task.AgentGitIdentityMode,
		agentName,
		task.InitiatorName,
		task.InitiatorGitHubLogin,
		task.IssueIdentifier,
		task.AutopilotTitle,
		opts.gitHubCLIAuthMode,
	)
	return sessionContextSnapshot{
		OnBehalfOfHash:             hashNonEmptyContext(onBehalfOf),
		GitIdentityHash:            hashNonEmptyContext(gitIdentity),
		ConnectedAppsHash:          canonicalConnectedAppsHash(task.ConnectedApps),
		ConnectedApps:              slices.Clone(task.ConnectedApps),
		SharedLocalDirectoryHash:   hashNonEmptyContext(buildSharedLocalDirectoryBlock(opts.sharedLocalDirectory)),
		WorktreeReplayConflictHash: hashNonEmptyContext(buildWorktreeReplayConflictBlock(opts.worktreeReplayConflicts)),
		WorktreeBranchHash:         hashNonEmptyContext(buildWorktreeBranchBlock(opts.worktreeBranch, opts.worktreeBase, opts.worktreeCommitsAllLeftovers)),
		ProjectWorkflowHash:        hashNonEmptyContext(buildProjectWorkflowBlock(task)),
		ParentIssueHash:            hashNonEmptyContext(buildParentIssueBlock(task)),
	}
}

// sessionContextLedger tracks the last delivered per-turn context snapshot per
// (provider, sessionID) in daemon memory with bounded size and TTL.
//
// Entries are recorded ONLY after a turn completes with a valid session ID. A
// ledger miss (e.g. after a daemon restart) safely falls back to emitting the
// compact first-turn baseline.
type sessionContextLedger struct {
	mu      sync.Mutex
	ttl     time.Duration
	maxSize int
	entries map[sessionContextLedgerKey]sessionContextSnapshot
	now     func() time.Time
}

func newSessionContextLedger(ttl time.Duration, maxSize int) *sessionContextLedger {
	if ttl <= 0 {
		ttl = defaultSessionContextLedgerTTL
	}
	if maxSize <= 0 {
		maxSize = defaultSessionContextLedgerMax
	}
	return &sessionContextLedger{
		ttl:     ttl,
		maxSize: maxSize,
		entries: make(map[sessionContextLedgerKey]sessionContextSnapshot),
		now:     time.Now,
	}
}

func (l *sessionContextLedger) Get(provider, sessionID string) (sessionContextSnapshot, bool) {
	if l == nil || provider == "" || sessionID == "" {
		return sessionContextSnapshot{}, false
	}
	key := sessionContextLedgerKey{provider: provider, sessionID: sessionID}
	l.mu.Lock()
	defer l.mu.Unlock()
	snap, ok := l.entries[key]
	if !ok {
		return sessionContextSnapshot{}, false
	}
	if l.now().Sub(snap.UpdatedAt) > l.ttl {
		delete(l.entries, key)
		return sessionContextSnapshot{}, false
	}
	snap.ConnectedApps = slices.Clone(snap.ConnectedApps)
	return snap, true
}

func (l *sessionContextLedger) Record(provider, sessionID string, snap sessionContextSnapshot) {
	if l == nil || provider == "" || sessionID == "" {
		return
	}
	key := sessionContextLedgerKey{provider: provider, sessionID: sessionID}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if _, exists := l.entries[key]; !exists && len(l.entries) >= l.maxSize {
		var oldestKey sessionContextLedgerKey
		var oldestTime time.Time
		for k, e := range l.entries {
			if now.Sub(e.UpdatedAt) > l.ttl {
				delete(l.entries, k)
				continue
			}
			if oldestKey.sessionID == "" || e.UpdatedAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = e.UpdatedAt
			}
		}
		if len(l.entries) >= l.maxSize && oldestKey.sessionID != "" {
			delete(l.entries, oldestKey)
		}
	}
	snap.ConnectedApps = slices.Clone(snap.ConnectedApps)
	snap.UpdatedAt = now
	l.entries[key] = snap
}

func (l *sessionContextLedger) Delete(provider, sessionID string) {
	if l == nil || provider == "" || sessionID == "" {
		return
	}
	key := sessionContextLedgerKey{provider: provider, sessionID: sessionID}
	l.mu.Lock()
	delete(l.entries, key)
	l.mu.Unlock()
}

func (d *Daemon) contextLedger() *sessionContextLedger {
	d.sessionContextLedgerMu.Lock()
	defer d.sessionContextLedgerMu.Unlock()
	if d.sessionContextLedger == nil {
		d.sessionContextLedger = newSessionContextLedger(defaultSessionContextLedgerTTL, defaultSessionContextLedgerMax)
	}
	return d.sessionContextLedger
}
