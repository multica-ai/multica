package handler

import (
	"context"
	"log/slog"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// enqueuePRSnapshotRefresh is the issue-linked gate for the outbound PR
// snapshot pipeline. Only PRs linked to at least one issue render a snapshot
// card, so refreshing an unlinked PR is pure installation quota spend in orgs
// with hundreds of PRs nothing in Multica displays. Webhook and CI event
// triggers go through this gate; the page-visit trigger in
// ListPullRequestsForIssue does not (its rows are already issue-scoped by the
// query that produced them), and the TTL sweep applies the same gate in SQL.
//
// On a gate-query failure the refresh is dropped, not enqueued: the sweep
// re-arms linked PRs on its next pass, so one flaky read cannot turn into
// unbounded fetch pressure.
func (h *Handler) enqueuePRSnapshotRefresh(ctx context.Context, installationID int64, owner, repo string, number int32) {
	if !h.PRRefresh.Enabled() {
		return
	}
	linked, err := h.Queries.CountIssueLinkedGitHubPRs(ctx, db.CountIssueLinkedGitHubPRsParams{
		InstallationID: installationID,
		RepoOwner:      owner,
		RepoName:       repo,
		PrNumber:       number,
	})
	if err != nil {
		slog.Warn("github: issue-link gate query failed; dropping snapshot refresh", "err", err.Error())
		return
	}
	if linked == 0 {
		return
	}
	h.PRRefresh.Enqueue(installationID, owner, repo, number)
}
