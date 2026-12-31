package ghsnapshot

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func testDBPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		dbURL = "postgres://multica:multica@localhost:5432/multica?sslmode=disable"
	}
	pool, err := pgxpool.New(context.Background(), dbURL)
	if err != nil {
		t.Skipf("skipping DB test: %v", err)
	}
	if err := pool.Ping(context.Background()); err != nil {
		pool.Close()
		t.Skipf("skipping DB test: database not reachable: %v", err)
	}
	// Close via t.Cleanup, registered FIRST, so it runs LAST — after every
	// row-deleting cleanup the test registers later, and after the context
	// cancel that stops the manager's workers. The previous shape, a `defer
	// pool.Close()` at each call site, ran BEFORE any t.Cleanup: the row
	// deletions then executed against a closed pool and failed silently, so
	// every run leaked its PR rows into the shared database. The refresh
	// worker looks rows up by ADDRESS (installation/owner/repo/number), which
	// every test here shares — once enough leaked rows accumulate, a sweep
	// applies a snapshot to a leaked row first, the onApplied signal fires for
	// THAT row, and the test asserts on its own row before the worker reaches
	// it. That is the "trailing refresh did not replace old snapshot" failure,
	// and the "closed pool" WARN spam was the same ordering bug seen from the
	// worker's side.
	t.Cleanup(pool.Close)
	return pool
}

// seedWorkspace inserts a minimal workspace and registers its cleanup.
// github_pull_request carries a workspace_id foreign key (it predates the
// no-FK convention), so the row must reference a real workspace.
func seedWorkspace(t *testing.T, pool *pgxpool.Pool) pgtype.UUID {
	t.Helper()
	slug := "ghsnap-" + randHex(t)
	var wsID pgtype.UUID
	if err := pool.QueryRow(context.Background(),
		`INSERT INTO workspace (name, slug, description, issue_prefix) VALUES ($1,$2,$3,$4) RETURNING id`,
		"ghsnap test", slug, "ghsnap test workspace", "GHS").Scan(&wsID); err != nil {
		t.Fatalf("seed workspace: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), testutil.DeleteWorkspaceByID, wsID)
	})
	return wsID
}

func randHex(t *testing.T) string {
	t.Helper()
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatal(err)
	}
	const hexdigits = "0123456789abcdef"
	out := make([]byte, 16)
	for i, v := range b {
		out[i*2] = hexdigits[v>>4]
		out[i*2+1] = hexdigits[v&0x0f]
	}
	return string(out)
}

func seedPR(t *testing.T, pool *pgxpool.Pool, q *db.Queries, headSHA string) db.GithubPullRequest {
	return seedPRAt(t, pool, q, 987654, "r", 4242, headSHA)
}

func seedPRAt(t *testing.T, pool *pgxpool.Pool, q *db.Queries, installationID int64, repoName string, prNumber int32, headSHA string) db.GithubPullRequest {
	t.Helper()
	ts := pgtype.Timestamptz{Time: time.Unix(1_700_000_000, 0), Valid: true}
	pr, err := q.UpsertGitHubPullRequest(context.Background(), db.UpsertGitHubPullRequestParams{
		WorkspaceID:    seedWorkspace(t, pool),
		InstallationID: installationID,
		RepoOwner:      "o",
		RepoName:       repoName,
		PrNumber:       prNumber,
		Title:          "t",
		State:          "open",
		HtmlUrl:        "http://x",
		HeadSha:        headSHA,
		PrCreatedAt:    ts,
		PrUpdatedAt:    ts,
	})
	if err != nil {
		t.Fatalf("seed PR: %v", err)
	}
	return pr
}

func checkRunCount(t *testing.T, pool *pgxpool.Pool, prID pgtype.UUID) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM github_pull_request_check_run WHERE pr_id=$1`, prID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// linkPRToIssue creates a minimal issue in the PR's workspace and links the PR
// to it, so the sweep source and the event gate treat the PR as issue-linked.
func linkPRToIssue(t *testing.T, pool *pgxpool.Pool, pr db.GithubPullRequest) {
	t.Helper()
	var issueID pgtype.UUID
	if err := pool.QueryRow(context.Background(),
		`INSERT INTO issue (workspace_id, title, creator_type, creator_id)
		 VALUES ($1, 'ghsnap test', 'agent', gen_random_uuid()) RETURNING id`,
		pr.WorkspaceID).Scan(&issueID); err != nil {
		t.Fatalf("seed issue: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), testutil.DeleteIssueByID, issueID)
	})
	if _, err := pool.Exec(context.Background(),
		`INSERT INTO issue_pull_request (issue_id, pull_request_id) VALUES ($1, $2)`,
		issueID, pr.ID); err != nil {
		t.Fatalf("link PR to issue: %v", err)
	}
}

func TestListStaleUndecidedGitHubPRsExcludesDecidedAndRotatesCursor(t *testing.T) {
	pool := testDBPool(t)
	q := db.New(pool)
	ctx := context.Background()
	now := time.Unix(1_700_010_000, 0)
	// Go runs DB-backed packages concurrently against one database. Keep this
	// cursor test at the top of the BIGINT address space so ordinary fixtures
	// from another package sort only after this test's bounded page wraps.
	const (
		firstInstallationID  int64 = 1<<63 - 2
		secondInstallationID int64 = 1<<63 - 1
		beforeFixtures       int64 = firstInstallationID - 1
	)

	settled := seedPRAt(t, pool, q, firstInstallationID, "settled", 1, "S")
	oldest := seedPRAt(t, pool, q, firstInstallationID, "oldest", 2, "O")
	running := seedPRAt(t, pool, q, secondInstallationID, "running", 3, "R")
	newer := seedPRAt(t, pool, q, secondInstallationID, "newer", 4, "N")
	unlinked := seedPRAt(t, pool, q, secondInstallationID, "unlinked", 5, "U")
	prs := []db.GithubPullRequest{settled, oldest, running, newer, unlinked}
	t.Cleanup(func() {
		for _, pr := range prs {
			_, _ = pool.Exec(context.Background(), `DELETE FROM github_pull_request_check_run WHERE pr_id=$1`, pr.ID)
			_, _ = pool.Exec(context.Background(), `DELETE FROM github_pull_request WHERE id=$1`, pr.ID)
		}
	})
	// The sweep refreshes only issue-linked PRs: unlinked open PRs never show
	// a snapshot card, so feeding them to the sweep is quota spend for nothing.
	for _, pr := range []db.GithubPullRequest{settled, oldest, running, newer} {
		linkPRToIssue(t, pool, pr)
	}

	setSnapshot := func(pr db.GithubPullRequest, fetchedAt time.Time, mergeable, rollup string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `
			UPDATE github_pull_request
			SET snapshot_head_sha=head_sha, snapshot_fetched_at=$2,
			    api_mergeable=$3, checks_rollup_state=$4
			WHERE id=$1`,
			pr.ID, fetchedAt, mergeable, rollup); err != nil {
			t.Fatal(err)
		}
	}
	setSnapshot(settled, now.Add(-time.Hour), "MERGEABLE", "SUCCESS")
	setSnapshot(oldest, now.Add(-40*time.Minute), "UNKNOWN", "PENDING")
	setSnapshot(running, now.Add(-30*time.Minute), "MERGEABLE", "SUCCESS")
	setSnapshot(newer, now.Add(-20*time.Minute), "MERGEABLE", "PENDING")
	if _, err := pool.Exec(ctx, `
		INSERT INTO github_pull_request_check_run
		    (pr_id, head_sha, ordinal, name, status, is_status_context)
		VALUES ($1, 'R', 0, 'backend', 'in_progress', false)`,
		running.ID); err != nil {
		t.Fatal(err)
	}

	rows, err := q.ListStaleUndecidedGitHubPRs(ctx, db.ListStaleUndecidedGitHubPRsParams{
		OlderThan:           tsFromTime(now.Add(-10 * time.Minute)),
		AfterInstallationID: beforeFixtures,
		AfterRepoOwner:      "",
		AfterRepoName:       "",
		AfterPrNumber:       0,
		MaxRows:             10,
	})
	if err != nil {
		t.Fatal(err)
	}
	gotRepos := make(map[string]bool, len(rows))
	for _, row := range rows {
		gotRepos[row.RepoName] = true
	}
	if gotRepos["settled"] {
		t.Fatal("decided snapshot remained in the periodic TTL sweep")
	}
	if gotRepos["unlinked"] {
		t.Fatal("unlinked PR remained in the periodic TTL sweep")
	}
	for _, repo := range []string{"oldest", "running", "newer"} {
		if !gotRepos[repo] {
			t.Fatalf("undecided repo %q missing from TTL sweep: %+v", repo, rows)
		}
	}
	first, err := q.ListStaleUndecidedGitHubPRs(ctx, db.ListStaleUndecidedGitHubPRsParams{
		OlderThan:           tsFromTime(now.Add(-10 * time.Minute)),
		AfterInstallationID: beforeFixtures,
		AfterRepoOwner:      "",
		AfterRepoName:       "",
		AfterPrNumber:       0,
		MaxRows:             1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 1 || first[0].RepoName != "oldest" {
		t.Fatalf("first bounded sweep = %+v, want first address", first)
	}

	// Advance from the last returned address without changing its stale data.
	// Even a perpetually failing first address cannot pin the LIMIT forever.
	second, err := q.ListStaleUndecidedGitHubPRs(ctx, db.ListStaleUndecidedGitHubPRsParams{
		OlderThan:           tsFromTime(now.Add(-10 * time.Minute)),
		AfterInstallationID: first[0].InstallationID,
		AfterRepoOwner:      first[0].RepoOwner,
		AfterRepoName:       first[0].RepoName,
		AfterPrNumber:       first[0].PrNumber,
		MaxRows:             1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(second) != 1 || second[0].RepoName != "newer" {
		t.Fatalf("second bounded sweep = %+v, want next address", second)
	}
}

// watchPR links pr to a new issue carrying a pull_request wakeup rule for
// event, as a "wake on merge conflict" rule does.
func watchPR(t *testing.T, pool *pgxpool.Pool, pr db.GithubPullRequest, event string, enabled bool) {
	t.Helper()
	ctx := context.Background()
	var issueID pgtype.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO issue (workspace_id,title,creator_type,creator_id)
		VALUES ($1,'watch','member',gen_random_uuid()) RETURNING id`, pr.WorkspaceID).Scan(&issueID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM issue_wakeup WHERE issue_id=$1`, issueID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM issue_pull_request WHERE issue_id=$1`, issueID)
		_, _ = pool.Exec(context.Background(), testutil.DeleteIssueByID, issueID)
	})
	if _, err := pool.Exec(ctx, `INSERT INTO issue_pull_request(issue_id,pull_request_id) VALUES($1,$2)`, issueID, pr.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO issue_wakeup(id,workspace_id,issue_id,instruction,kind,mode,enabled,condition)
		VALUES(gen_random_uuid(),$1,$2,'go','event','once',$3,jsonb_build_object('type','pull_request','event',$4::text))`,
		pr.WorkspaceID, issueID, enabled, event); err != nil {
		t.Fatal(err)
	}
}

// A watched address whose fetches keep failing never gets a newer snapshot.
// The bounded sweep must still move past it to the others.
func TestConflictWatchSweepRotatesPastFailingAddresses(t *testing.T) {
	pool := testDBPool(t)
	q := db.New(pool)
	ctx := context.Background()
	now := time.Now()
	const installationID int64 = 7_313_000_002
	repo := "rotate-" + randHex(t)
	for number := int32(1); number <= 2; number++ {
		pr := seedPRAt(t, pool, q, installationID, repo, number, "H")
		t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM github_pull_request WHERE id=$1`, pr.ID) })
		if _, err := pool.Exec(ctx, `UPDATE github_pull_request
			SET snapshot_head_sha=head_sha, snapshot_fetched_at=$2, api_mergeable='MERGEABLE', checks_rollup_state='SUCCESS'
			WHERE id=$1`, pr.ID, now.Add(time.Duration(number-3)*time.Hour)); err != nil {
			t.Fatal(err)
		}
		watchPR(t, pool, pr, "conflicts", true)
	}

	m := NewManager(enabledClient(t), q, pool, nil)
	m.sweepMaxRows = 1
	seen := map[int32]bool{}
	// Other packages' fixtures share this database, so allow enough passes
	// to wrap past them; fetches never run, as if every one failed.
	for sweep := 0; sweep < 50 && !(seen[1] && seen[2]); sweep++ {
		m.sweepConflictWatched(ctx)
		for len(m.queue) > 0 {
			addr := <-m.queue
			if addr.InstallationID == installationID && addr.Repo == repo {
				seen[addr.Number] = true
			}
			m.mu.Lock()
			delete(m.active, addr)
			m.mu.Unlock()
		}
	}
	if !seen[1] || !seen[2] {
		t.Fatalf("bounded sweeps visited %v; a failing address starved the rest", seen)
	}
}

func TestConflictWatchedGitHubPRQueries(t *testing.T) {
	pool := testDBPool(t)
	q := db.New(pool)
	ctx := context.Background()
	now := time.Now()
	const installationID int64 = 7_313_000_001
	repo := "watch-" + randHex(t)

	seed := func(number int32, state string, fetchedAt time.Time) db.GithubPullRequest {
		t.Helper()
		pr := seedPRAt(t, pool, q, installationID, repo, number, fmt.Sprintf("H%d", number))
		if _, err := pool.Exec(ctx, `UPDATE github_pull_request
			SET state=$2, snapshot_head_sha=head_sha, snapshot_fetched_at=$3, api_mergeable='MERGEABLE', checks_rollup_state='SUCCESS'
			WHERE id=$1`, pr.ID, state, fetchedAt); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM github_pull_request WHERE id=$1`, pr.ID) })
		return pr
	}
	watch := func(pr db.GithubPullRequest, event string, enabled bool) {
		t.Helper()
		watchPR(t, pool, pr, event, enabled)
	}

	stale := now.Add(-time.Hour)
	watched := seed(1, "open", stale)
	watch(watched, "conflicts", true)
	draft := seed(2, "draft", stale)
	watch(draft, "conflicts", true)
	fresh := seed(3, "open", now)
	watch(fresh, "conflicts", true)
	checksOnly := seed(4, "open", stale)
	watch(checksOnly, "checks_finished", true)
	disabled := seed(5, "open", stale)
	watch(disabled, "conflicts", false)
	closed := seed(6, "closed", stale)
	watch(closed, "conflicts", true)
	seed(7, "open", stale)

	rows, err := q.ListStaleConflictWatchedGitHubPRs(ctx, db.ListStaleConflictWatchedGitHubPRsParams{
		OlderThan: tsFromTime(now.Add(-5 * time.Minute)),
		MaxRows:   1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	var swept []int32
	for _, r := range rows {
		if r.InstallationID == installationID && r.RepoName == repo {
			swept = append(swept, r.PrNumber)
		}
	}
	// Decided snapshots stay in this sweep; only stale, open, watched PRs.
	if fmt.Sprint(swept) != "[1 2]" && fmt.Sprint(swept) != "[2 1]" {
		t.Fatalf("watched sweep = %v, want PRs 1 and 2", swept)
	}

	numbers, err := q.ListConflictWatchedGitHubPRNumbersInRepo(ctx, db.ListConflictWatchedGitHubPRNumbersInRepoParams{
		InstallationID: installationID, RepoOwner: "o", RepoName: repo, PrNumber: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	// After PR 2 merges: every other open watched PR, fresh or not.
	if fmt.Sprint(numbers) != "[1 3]" {
		t.Fatalf("watched PRs after a merge = %v, want [1 3]", numbers)
	}
	other, err := q.ListConflictWatchedGitHubPRNumbersInRepo(ctx, db.ListConflictWatchedGitHubPRNumbersInRepoParams{
		InstallationID: installationID, RepoOwner: "o", RepoName: repo + "-other", PrNumber: 0,
	})
	if err != nil || len(other) != 0 {
		t.Fatalf("another repository's merge must not reach these PRs: %v %v", other, err)
	}

	// Workers are not started, so the queue shows what each trigger enqueued.
	m := NewManager(enabledClient(t), q, pool, nil)
	m.mergeDelays = []time.Duration{time.Millisecond, 2 * time.Millisecond}
	queued := func() []int32 {
		t.Helper()
		var got []int32
		for {
			select {
			case addr := <-m.queue:
				if addr.InstallationID == installationID && addr.Repo == repo {
					got = append(got, addr.Number)
				}
			default:
				m.mu.Lock()
				m.active = map[address]bool{}
				m.mu.Unlock()
				return got
			}
		}
	}
	m.RefreshConflictWatchers(ctx, installationID, "o", repo, 2)
	time.Sleep(50 * time.Millisecond)
	if got := queued(); fmt.Sprint(got) != "[1 3]" && fmt.Sprint(got) != "[3 1]" {
		t.Fatalf("merge refreshed %v, want PRs 1 and 3 once each", got)
	}
	m.sweepOnce(ctx)
	got := queued()
	wantSwept := map[int32]bool{1: true, 2: true, 4: true}
	if len(got) != len(wantSwept) {
		t.Fatalf("sweep refreshed %v, want stale watched PRs 1, 2 (conflicts) and 4 (checks)", got)
	}
	for _, n := range got {
		if !wantSwept[n] {
			t.Fatalf("sweep refreshed unexpected PR %d in %v", n, got)
		}
	}
}

func TestListStaleUndecidedGitHubPRsIncludesHeadMismatch(t *testing.T) {
	pool := testDBPool(t)
	q := db.New(pool)
	ctx := context.Background()
	now := time.Unix(1_700_020_000, 0)
	const installationID int64 = 7_313_000_003
	repo := "head-mismatch-" + randHex(t)

	// Open PR whose previous head had a settled snapshot fetched 30s ago, then
	// pull_request.synchronize advanced head_sha to a new commit.
	advanced := seedPRAt(t, pool, q, installationID, repo, 1, "new-head")
	settled := seedPRAt(t, pool, q, installationID, repo, 2, "same-head")
	closed := seedPRAt(t, pool, q, installationID, repo, 3, "new-closed")
	prs := []db.GithubPullRequest{advanced, settled, closed}
	t.Cleanup(func() {
		for _, pr := range prs {
			_, _ = pool.Exec(context.Background(), `DELETE FROM github_pull_request_check_run WHERE pr_id=$1`, pr.ID)
			_, _ = pool.Exec(context.Background(), `DELETE FROM github_pull_request WHERE id=$1`, pr.ID)
		}
	})
	// The sweep source selects only issue-linked PRs, so the PR the test
	// expects swept needs a link; the unlinked exclusion is covered by the
	// cursor test's unlinked fixture.
	linkPRToIssue(t, pool, advanced)

	for _, tc := range []struct {
		pr           db.GithubPullRequest
		state        string
		snapshotHead string
		fetchedAt    time.Time
	}{
		{advanced, "open", "old-head", now.Add(-30 * time.Second)},
		{settled, "open", "same-head", now.Add(-time.Hour)},
		{closed, "closed", "old-head", now.Add(-time.Hour)},
	} {
		if _, err := pool.Exec(ctx, `
			UPDATE github_pull_request
			SET state=$2, snapshot_head_sha=$3, snapshot_fetched_at=$4,
			    api_mergeable='MERGEABLE', checks_rollup_state='FAILURE'
			WHERE id=$1`,
			tc.pr.ID, tc.state, tc.snapshotHead, tc.fetchedAt); err != nil {
			t.Fatal(err)
		}
	}

	rows, err := q.ListStaleUndecidedGitHubPRs(ctx, db.ListStaleUndecidedGitHubPRsParams{
		OlderThan: tsFromTime(now.Add(-10 * time.Minute)),
		MaxRows:   1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	var got []int32
	for _, r := range rows {
		if r.InstallationID == installationID && r.RepoName == repo {
			got = append(got, r.PrNumber)
		}
	}
	if fmt.Sprint(got) != "[1]" {
		t.Fatalf("stale undecided sweep = %v, want [1] (head_sha != snapshot_head_sha)", got)
	}

	// Once the snapshot catches up to head_sha with a decided verdict, it leaves the sweep.
	if _, err := pool.Exec(ctx, `
		UPDATE github_pull_request
		SET snapshot_head_sha=head_sha, snapshot_fetched_at=$2,
		    api_mergeable='MERGEABLE', checks_rollup_state='SUCCESS'
		WHERE id=$1`, advanced.ID, now); err != nil {
		t.Fatal(err)
	}
	rows, err = q.ListStaleUndecidedGitHubPRs(ctx, db.ListStaleUndecidedGitHubPRsParams{
		OlderThan: tsFromTime(now.Add(-10 * time.Minute)),
		MaxRows:   1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.InstallationID == installationID && r.RepoName == repo {
			t.Fatalf("caught-up decided PR remained in sweep: %+v", r)
		}
	}
}

func watchPRInChat(t *testing.T, pool *pgxpool.Pool, pr db.GithubPullRequest, repoOverride, event, status string) {
	t.Helper()
	ctx := context.Background()
	repo := pr.RepoOwner + "/" + pr.RepoName
	if repoOverride != "" {
		repo = repoOverride
	}
	var id pgtype.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO chat_wakeup(
		id, workspace_id, chat_session_id, agent_id, requester_id,
		title, instruction, kind, condition, next_eval_at, expires_at, status
	) VALUES (
		gen_random_uuid(), $1, gen_random_uuid(), gen_random_uuid(), gen_random_uuid(),
		'watch checks', 'go', 'condition',
		jsonb_build_object('type','pull_request','repo',$2::text,'number',$3::int,'event',$4::text),
		now(), now() + interval '1 hour', $5
	) RETURNING id`, pr.WorkspaceID, repo, pr.PrNumber, event, status).Scan(&id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM chat_wakeup WHERE id=$1`, id)
	})
}

func TestChecksWatchedGitHubPRQueriesAndRotation(t *testing.T) {
	pool := testDBPool(t)
	q := db.New(pool)
	ctx := context.Background()
	now := time.Now()
	const installationID int64 = 7_313_000_004
	repo := "checks-watch-" + randHex(t)

	seed := func(number int32, state, head, snapshotHead string, fetchedAt time.Time) db.GithubPullRequest {
		t.Helper()
		pr := seedPRAt(t, pool, q, installationID, repo, number, head)
		if _, err := pool.Exec(ctx, `UPDATE github_pull_request
			SET state=$2, snapshot_head_sha=$3, snapshot_fetched_at=$4,
			    api_mergeable='MERGEABLE', checks_rollup_state='FAILURE'
			WHERE id=$1`, pr.ID, state, snapshotHead, fetchedAt); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM github_pull_request WHERE id=$1`, pr.ID) })
		return pr
	}

	stale := now.Add(-5 * time.Minute)
	openIssue := seed(1, "open", "h1", "h1", stale)
	watchPR(t, pool, openIssue, "checks_finished", true)
	draftIssue := seed(2, "draft", "h2", "h2", stale)
	watchPR(t, pool, draftIssue, "checks_finished", true)
	freshSameHead := seed(3, "open", "h3", "h3", now)
	watchPR(t, pool, freshSameHead, "checks_finished", true)
	freshMismatchedHead := seed(4, "open", "h4-new", "h4-old", now)
	watchPR(t, pool, freshMismatchedHead, "checks_finished", true)
	activeChat := seed(5, "open", "h5", "h5", stale)
	watchPRInChat(t, pool, activeChat, "O/"+repo, "checks_finished", "active")
	endedChat := seed(6, "open", "h6", "h6", stale)
	watchPRInChat(t, pool, endedChat, "", "checks_finished", "fired")
	disabledIssue := seed(7, "open", "h7", "h7", stale)
	watchPR(t, pool, disabledIssue, "checks_finished", false)
	conflictsOnly := seed(8, "open", "h8", "h8", stale)
	watchPR(t, pool, conflictsOnly, "conflicts", true)
	closedWatched := seed(9, "closed", "h9", "h9", stale)
	watchPR(t, pool, closedWatched, "checks_finished", true)
	// Watched from both sources: still one address.
	issueAndChat := seed(10, "open", "h10", "h10", stale)
	watchPR(t, pool, issueAndChat, "checks_finished", true)
	watchPRInChat(t, pool, issueAndChat, "", "checks_finished", "active")
	// Local-gh synced PRs (installation_id = 0) are refreshed by the owner's
	// daemon poller, never by the GitHub App snapshot sweep.
	localWatched := seedPRAt(t, pool, q, 0, repo, 11, "h11")
	if _, err := pool.Exec(ctx, `UPDATE github_pull_request
		SET state='open', snapshot_head_sha='h11', snapshot_fetched_at=$2,
		    api_mergeable='MERGEABLE', checks_rollup_state='FAILURE'
		WHERE id=$1`, localWatched.ID, stale); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM github_pull_request WHERE id=$1`, localWatched.ID)
	})
	watchPR(t, pool, localWatched, "checks_finished", true)
	watchPRInChat(t, pool, localWatched, "", "checks_finished", "active")

	rows, err := q.ListStaleChecksWatchedGitHubPRs(ctx, db.ListStaleChecksWatchedGitHubPRsParams{
		OlderThan: tsFromTime(now.Add(-2 * time.Minute)),
		MaxRows:   1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	got := map[int32]int{}
	for _, r := range rows {
		if r.RepoName != repo {
			continue
		}
		if r.InstallationID == 0 {
			t.Fatalf("checks-watched sweep returned local-gh PR %s#%d (installation_id=0)", r.RepoName, r.PrNumber)
		}
		if r.InstallationID == installationID {
			got[r.PrNumber]++
		}
	}
	want := map[int32]bool{1: true, 2: true, 4: true, 5: true, 10: true}
	if len(got) != len(want) {
		t.Fatalf("checks-watched sweep = %v, want %v", got, want)
	}
	for n := range want {
		if got[n] != 1 {
			t.Fatalf("checks-watched sweep returned PR %d %d times, want once: got %v", n, got[n], got)
		}
	}

	// Cursor rotation: even when fetches never succeed, bounded sweeps still
	// visit every watched address instead of pinning the first page.
	m := NewManager(enabledClient(t), q, pool, nil)
	m.sweepMaxRows = 1
	seen := map[int32]bool{}
	for sweep := 0; sweep < 50 && len(seen) < len(want); sweep++ {
		m.sweepChecksWatched(ctx)
		for len(m.queue) > 0 {
			addr := <-m.queue
			if addr.InstallationID == installationID && addr.Repo == repo {
				seen[addr.Number] = true
			}
			m.mu.Lock()
			delete(m.active, addr)
			m.mu.Unlock()
		}
	}
	for n := range want {
		if !seen[n] {
			t.Fatalf("bounded checks-watch sweeps visited %v, missing PR %d", seen, n)
		}
	}
}

// TestEnqueueIfConsumedGatesEventTriggers covers the event-trigger gate: a PR
// is refreshed only when something reads its snapshot — an issue link (in any
// workspace mirroring the address) or an active chat "checks finished"
// wakeup. Unlinked PRs, and PRs whose only chat wakeup has ended or watches
// another event, are skipped.
func TestEnqueueIfConsumedGatesEventTriggers(t *testing.T) {
	pool := testDBPool(t)
	q := db.New(pool)
	ctx := context.Background()
	const installationID int64 = 7_313_000_005
	repo := "gate-" + randHex(t)

	seed := func(number int32) db.GithubPullRequest {
		t.Helper()
		pr := seedPRAt(t, pool, q, installationID, repo, number, fmt.Sprintf("h%d", number))
		t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM github_pull_request WHERE id=$1`, pr.ID) })
		return pr
	}

	linked := seed(1)
	linkPRToIssue(t, pool, linked)
	chatWatched := seed(2)
	// Mixed case: chat wakeups match the repo case-insensitively.
	watchPRInChat(t, pool, chatWatched, "O/"+repo, "checks_finished", "active")
	_ = seed(3) // unlinked, unwatched
	endedChat := seed(4)
	watchPRInChat(t, pool, endedChat, "", "checks_finished", "fired")
	otherEvent := seed(5)
	watchPRInChat(t, pool, otherEvent, "", "merged", "active")
	// Same address mirrored into two workspaces; only the second row is linked.
	_ = seed(6)
	linkPRToIssue(t, pool, seed(6))

	want := map[int32]bool{1: true, 2: true, 3: false, 4: false, 5: false, 6: true}
	for number, wantConsumed := range want {
		got, err := q.HasGitHubPRSnapshotConsumer(ctx, db.HasGitHubPRSnapshotConsumerParams{
			InstallationID: installationID, RepoOwner: "o", RepoName: repo, PrNumber: number,
		})
		if err != nil {
			t.Fatal(err)
		}
		if got != wantConsumed {
			t.Fatalf("HasGitHubPRSnapshotConsumer(PR %d) = %v, want %v", number, got, wantConsumed)
		}
	}

	m := NewManager(enabledClient(t), q, pool, nil)
	for number := range want {
		m.EnqueueIfConsumed(ctx, installationID, "o", repo, number)
	}
	enqueued := map[int32]bool{}
	for len(m.queue) > 0 {
		addr := <-m.queue
		enqueued[addr.Number] = true
	}
	for number, wantConsumed := range want {
		if enqueued[number] != wantConsumed {
			t.Fatalf("EnqueueIfConsumed(PR %d) enqueued = %v, want %v (got %v)", number, enqueued[number], wantConsumed, enqueued)
		}
	}
}

// TestProcessHeadMismatchSchedulesBoundedChase covers the synchronize race
// where GitHub's REST API transiently returns the previous head SHA after the
// webhook already updated head_sha in DB (so no trailing edge exists).
func TestProcessHeadMismatchSchedulesBoundedChase(t *testing.T) {
	pool := testDBPool(t)
	q := db.New(pool)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	pr := seedPRAt(t, pool, q, 7_313_000_005, "mismatch-chase-"+randHex(t), 11, "B")
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM github_pull_request_check_run WHERE pr_id=$1`, pr.ID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM github_pull_request WHERE id=$1`, pr.ID)
	})

	applied := make(chan struct{}, 1)
	var calls atomic.Int32
	m := NewManager(enabledClient(t), q, pool, func(context.Context, pgtype.UUID) {
		select {
		case applied <- struct{}{}:
		default:
		}
	})
	m.concurrency = 1
	m.sweepInterval = time.Hour
	m.watchInterval = time.Hour
	m.chaseBackoff = []time.Duration{5 * time.Millisecond}
	m.jitter = func() time.Duration { return 0 }
	m.fetch = func(context.Context, *Client, int64, string, string, int32) (*PRSnapshot, error) {
		if calls.Add(1) == 1 {
			// GitHub API transiently lags behind the synchronize webhook.
			return &PRSnapshot{HeadSHA: "A", Mergeable: "MERGEABLE", MergeStateStatus: "CLEAN", HasChecks: true, RollupState: "FAILURE"}, nil
		}
		return &PRSnapshot{HeadSHA: "B", Mergeable: "MERGEABLE", MergeStateStatus: "CLEAN", HasChecks: true, RollupState: "SUCCESS"}, nil
	}

	m.Start(ctx)
	m.Enqueue(pr.InstallationID, pr.RepoOwner, pr.RepoName, pr.PrNumber)

	select {
	case <-applied:
	case <-time.After(2 * time.Second):
		t.Fatalf("head-mismatch chase did not retry and apply new head (fetch calls=%d)", calls.Load())
	}
	got, err := q.GetGitHubPullRequestByID(ctx, pr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.SnapshotHeadSha != "B" || got.ChecksRollupState.String != "SUCCESS" {
		t.Fatalf("snapshot after head-mismatch chase = %+v, want head B / SUCCESS", got)
	}
}

// TestEarlyRefreshSettlesChase is the #13173 regression: an undecided fetch
// schedules a chase retry, then an early webhook refresh stores a settled
// snapshot for the same head. When the retry's deadline passes, it must not
// fetch again. Refreshes run synchronously and the retry fires on demand, so
// the result never depends on how fast the shared database answers.
func TestEarlyRefreshSettlesChase(t *testing.T) {
	pool := testDBPool(t)
	q := db.New(pool)
	ctx := t.Context()

	pr := seedPRAt(t, pool, q, 7_313_000_006, "early-settle-"+randHex(t), 12, "A")
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM github_pull_request_check_run WHERE pr_id=$1`, pr.ID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM github_pull_request WHERE id=$1`, pr.ID)
	})
	linkPRToIssue(t, pool, pr)

	fetches := 0
	m := NewManager(enabledClient(t), q, pool, nil)
	m.jitter = func() time.Duration { return 0 }
	m.fetch = func(context.Context, *Client, int64, string, string, int32) (*PRSnapshot, error) {
		fetches++
		if fetches == 1 {
			return &PRSnapshot{HeadSHA: "A", Mergeable: "UNKNOWN"}, nil
		}
		return &PRSnapshot{HeadSHA: "A", Mergeable: "MERGEABLE", MergeStateStatus: "CLEAN"}, nil
	}
	var retries []func()
	m.afterFunc = func(_ time.Duration, f func()) *time.Timer {
		retries = append(retries, f)
		timer := time.NewTimer(time.Hour) // inert handle; the test fires f itself
		timer.Stop()
		return timer
	}
	// runQueued does what a worker does with the next queued address.
	runQueued := func(step string) {
		t.Helper()
		select {
		case addr := <-m.queue:
			beginChaseRefresh(m, addr)
			m.finish(addr, m.process(ctx, addr))
		default:
			t.Fatalf("%s: no refresh queued", step)
		}
	}
	storedMergeable := func() string {
		t.Helper()
		got, err := q.GetGitHubPullRequestByID(ctx, pr.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got.ApiMergeable.String
	}

	m.Enqueue(pr.InstallationID, pr.RepoOwner, pr.RepoName, pr.PrNumber)
	runQueued("undecided refresh")
	if got := storedMergeable(); got != "UNKNOWN" || len(retries) != 1 {
		t.Fatalf("after undecided refresh: mergeable=%q retries=%d, want UNKNOWN and one scheduled retry", got, len(retries))
	}

	// The webhook arrives before the chase retry is due.
	m.Enqueue(pr.InstallationID, pr.RepoOwner, pr.RepoName, pr.PrNumber)
	runQueued("early webhook refresh")
	if got := storedMergeable(); got != "MERGEABLE" {
		t.Fatalf("stored mergeability = %q, want MERGEABLE", got)
	}

	retries[0]() // the original deadline passes
	if len(m.queue) != 0 {
		runQueued("stale chase retry")
	}
	if fetches != 2 {
		t.Fatalf("fetch calls = %d, want 2: a stale chase retry fetched a settled PR", fetches)
	}
	if len(retries) != 1 || len(m.active)+len(m.attempts)+len(m.chaseTimers) != 0 {
		t.Fatal("settled chase retained state or scheduled another retry")
	}
}

// TestApplySnapshotHeadSHAGuard is the acceptance-criterion-1 regression: a slow
// response for an old head must never overwrite a newer head's snapshot.
func TestApplySnapshotHeadSHAGuard(t *testing.T) {
	pool := testDBPool(t)
	q := db.New(pool)
	ctx := context.Background()
	now := time.Unix(1_700_000_100, 0)

	pr := seedPR(t, pool, q, "B")
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM github_pull_request_check_run WHERE pr_id=$1`, pr.ID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM github_pull_request WHERE id=$1`, pr.ID)
	})

	m := &Manager{queries: q, pool: pool, now: func() time.Time { return now }}

	// 1. A response for head "A" while the row is at "B" → discarded, nothing written.
	outcome, err := m.applySnapshot(ctx, pr.ID, &PRSnapshot{HeadSHA: "A", Mergeable: "CONFLICTING", MergeStateStatus: "DIRTY"})
	if err != nil {
		t.Fatal(err)
	}
	if outcome != applyDiscarded {
		t.Fatal("mismatched-head snapshot must be discarded")
	}
	got, _ := q.GetGitHubPullRequestByID(ctx, pr.ID)
	if got.SnapshotHeadSha != "" || got.ApiMergeable.Valid {
		t.Fatalf("discarded write leaked into row: %+v", got)
	}

	// 2. Matching head "B" → applied; snapshot columns + per-check rows written.
	outcome, err = m.applySnapshot(ctx, pr.ID, &PRSnapshot{
		HeadSHA: "B", Mergeable: "MERGEABLE", MergeStateStatus: "CLEAN", HasChecks: true, RollupState: "FAILURE",
		Contexts: []CheckContext{
			{Name: "backend", Status: "completed", Conclusion: "failure"},
			{Name: "vercel", Status: "completed", Conclusion: "success", IsStatusContext: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if outcome != applyChanged {
		t.Fatal("matching-head snapshot must apply")
	}
	got, _ = q.GetGitHubPullRequestByID(ctx, pr.ID)
	if got.SnapshotHeadSha != "B" || got.ApiMergeable.String != "MERGEABLE" || got.ChecksRollupState.String != "FAILURE" {
		t.Fatalf("snapshot not written: %+v", got)
	}
	if n := checkRunCount(t, pool, pr.ID); n != 2 {
		t.Fatalf("check runs = %d, want 2", n)
	}

	// 3. Head advances to "C" (a new push mirrored by the pull_request webhook);
	//    a late in-flight response for the old head "B" must be discarded and must
	//    NOT overwrite the stored snapshot.
	if _, err := pool.Exec(ctx, `UPDATE github_pull_request SET head_sha='C' WHERE id=$1`, pr.ID); err != nil {
		t.Fatal(err)
	}
	outcome, err = m.applySnapshot(ctx, pr.ID, &PRSnapshot{HeadSHA: "B", Mergeable: "CONFLICTING", MergeStateStatus: "DIRTY"})
	if err != nil {
		t.Fatal(err)
	}
	if outcome != applyDiscarded {
		t.Fatal("late response for the old head must be discarded once head advanced")
	}
	got, _ = q.GetGitHubPullRequestByID(ctx, pr.ID)
	if got.SnapshotHeadSha != "B" || got.ApiMergeable.String != "MERGEABLE" {
		t.Fatalf("stale late write corrupted the snapshot: %+v", got)
	}
	if n := checkRunCount(t, pool, pr.ID); n != 2 {
		t.Fatalf("check runs after stale late write = %d, want 2 (unchanged)", n)
	}
}

// TestInFlightOldHeadKeepsTrailingRefresh covers the synchronize race from the
// PR review: while head A is fetching, a webhook advances the mirrored row to B
// and enqueues again. A is discarded by the head guard, but the coalesced
// trailing edge must still fetch and apply B immediately.
func TestInFlightOldHeadKeepsTrailingRefresh(t *testing.T) {
	pool := testDBPool(t)
	q := db.New(pool)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	pr := seedPR(t, pool, q, "A")
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM github_pull_request_check_run WHERE pr_id=$1`, pr.ID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM github_pull_request WHERE id=$1`, pr.ID)
	})

	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	secondFetched := make(chan struct{})
	applied := make(chan struct{}, 1)
	fetchCalls := 0

	m := NewManager(enabledClient(t), q, pool, func(context.Context, pgtype.UUID) {
		select {
		case applied <- struct{}{}:
		default:
		}
	})
	m.concurrency = 2
	m.sweepInterval = time.Hour
	m.jitter = func() time.Duration { return 0 }
	m.fetch = func(context.Context, *Client, int64, string, string, int32) (*PRSnapshot, error) {
		fetchCalls++
		if fetchCalls == 1 {
			close(firstStarted)
			<-releaseFirst
			return &PRSnapshot{
				HeadSHA: "A", Mergeable: "MERGEABLE", MergeStateStatus: "CLEAN",
				HasChecks: true, RollupState: "SUCCESS",
			}, nil
		}
		close(secondFetched)
		return &PRSnapshot{
			HeadSHA: "B", Mergeable: "CONFLICTING", MergeStateStatus: "DIRTY",
			HasChecks: true, RollupState: "FAILURE",
			Contexts: []CheckContext{{Name: "backend", Status: "completed", Conclusion: "failure"}},
		}, nil
	}

	m.Start(ctx)
	m.Enqueue(pr.InstallationID, pr.RepoOwner, pr.RepoName, pr.PrNumber)
	select {
	case <-firstStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("first head fetch did not start")
	}

	if _, err := pool.Exec(ctx, `UPDATE github_pull_request SET head_sha='B' WHERE id=$1`, pr.ID); err != nil {
		t.Fatal(err)
	}
	m.Enqueue(pr.InstallationID, pr.RepoOwner, pr.RepoName, pr.PrNumber)

	select {
	case <-secondFetched:
		t.Fatal("second fetch started concurrently; single-PR in-flight guard failed")
	case <-time.After(20 * time.Millisecond):
	}
	close(releaseFirst)

	select {
	case <-secondFetched:
	case <-time.After(2 * time.Second):
		t.Fatal("new-head trailing refresh was swallowed")
	}
	select {
	case <-applied:
	case <-time.After(2 * time.Second):
		t.Fatal("new-head snapshot was not applied")
	}

	got, err := q.GetGitHubPullRequestByID(context.Background(), pr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.SnapshotHeadSha != "B" || got.ApiMergeable.String != "CONFLICTING" {
		t.Fatalf("trailing refresh did not replace old snapshot: %+v", got)
	}
	if n := checkRunCount(t, pool, pr.ID); n != 1 {
		t.Fatalf("new-head check runs = %d, want 1", n)
	}
}

// TestApplySnapshotReplacesRuns proves each successful apply is an atomic batch
// replace, not an accumulation.
func TestApplySnapshotReplacesRuns(t *testing.T) {
	pool := testDBPool(t)
	q := db.New(pool)
	ctx := context.Background()
	now := time.Unix(1_700_000_200, 0)

	pr := seedPR(t, pool, q, "H")
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM github_pull_request_check_run WHERE pr_id=$1`, pr.ID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM github_pull_request WHERE id=$1`, pr.ID)
	})
	m := &Manager{queries: q, pool: pool, now: func() time.Time { return now }}

	three := &PRSnapshot{HeadSHA: "H", Mergeable: "MERGEABLE", MergeStateStatus: "CLEAN", HasChecks: true, RollupState: "PENDING",
		Contexts: []CheckContext{{Name: "a", Status: "in_progress"}, {Name: "b", Status: "in_progress"}, {Name: "c", Status: "in_progress"}}}
	if _, err := m.applySnapshot(ctx, pr.ID, three); err != nil {
		t.Fatal(err)
	}
	if n := checkRunCount(t, pool, pr.ID); n != 3 {
		t.Fatalf("after first apply: %d runs, want 3", n)
	}
	one := &PRSnapshot{HeadSHA: "H", Mergeable: "MERGEABLE", MergeStateStatus: "CLEAN", HasChecks: true, RollupState: "SUCCESS",
		Contexts: []CheckContext{{Name: "a", Status: "completed", Conclusion: "success"}}}
	if _, err := m.applySnapshot(ctx, pr.ID, one); err != nil {
		t.Fatal(err)
	}
	if n := checkRunCount(t, pool, pr.ID); n != 1 {
		t.Fatalf("after replace: %d runs, want 1 (old runs deleted)", n)
	}
}

func TestRESTSnapshotRefreshStoresResultsAndPreservesThemOnPermissionFailure(t *testing.T) {
	pool := testDBPool(t)
	q := db.New(pool)
	ctx := context.Background()
	pr := seedPRAt(t, pool, q, 1, "r", 5, "sha1")
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM github_pull_request_check_run WHERE pr_id=$1`, pr.ID)
		_, _ = pool.Exec(ctx, `DELETE FROM github_pull_request WHERE id=$1`, pr.ID)
	})
	var phase atomic.Int32
	srv := snapshotServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r/pulls/5":
			writeTestPR(w, "sha1", true, "clean")
		case "/repos/o/r/commits/sha1/check-runs":
			if phase.Load() == 2 {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			conclusion := "success"
			if phase.Load() == 1 {
				conclusion = "failure"
			}
			_, _ = fmt.Fprintf(w, `{"total_count":1,"check_runs":[{"id":1,"head_sha":"sha1","name":"ci","status":"completed","conclusion":%q}]}`, conclusion)
		case "/repos/o/r/commits/sha1/status":
			_, _ = w.Write([]byte(`{"total_count":0,"statuses":[]}`))
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	defer srv.Close()
	applied := 0
	m := NewManager(newTestClient(t, srv.URL), q, pool, func(context.Context, pgtype.UUID) { applied++ })
	m.jitter = func() time.Duration { return 0 }
	addr := address{InstallationID: 1, Owner: "o", Repo: "r", Number: 5}
	for i, want := range []string{"SUCCESS", "FAILURE", "FAILURE"} {
		phase.Store(int32(i))
		m.process(ctx, addr)
		got, err := q.GetGitHubPullRequestByID(ctx, pr.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.SnapshotHeadSha != "sha1" || !got.SnapshotFetchedAt.Valid || got.ChecksRollupState.String != want || checkRunCount(t, pool, pr.ID) != 1 {
			t.Fatalf("phase %d: stored snapshot=%+v, want %s", i, got, want)
		}
	}
	if applied != 2 || len(m.rateUntil) != 0 {
		t.Fatalf("permission failure must preserve snapshot without notification or installation pause: applied=%d limits=%v", applied, m.rateUntil)
	}
}

type resultRecorder struct{ results []string }

func (r *resultRecorder) RecordGitHubPRSnapshotRefresh(result string) {
	r.results = append(r.results, result)
}

// checkRunVersions returns each stored check row's inserting transaction id in
// ordinal order. A delete + insert rewrite changes them; leaving rows alone
// keeps them.
func checkRunVersions(t *testing.T, pool *pgxpool.Pool, prID pgtype.UUID) string {
	t.Helper()
	var v string
	if err := pool.QueryRow(context.Background(),
		`SELECT COALESCE(string_agg(xmin::text, ',' ORDER BY ordinal), '') FROM github_pull_request_check_run WHERE pr_id=$1`,
		prID).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// TestProcessNotifiesOnlyWhenTheCardChanges is the MUL-11316 regression: a
// refresh that fetches the snapshot a row already holds must not rewrite its
// check rows or broadcast, since every broadcast makes each open client re-read
// the PR list. It still broadcasts for a first snapshot, a changed snapshot,
// and a fresh fetch after the stored one went stale. Each row sharing the
// address is compared and notified on its own.
func TestProcessNotifiesOnlyWhenTheCardChanges(t *testing.T) {
	pool := testDBPool(t)
	q := db.New(pool)
	ctx := context.Background()

	repo := "unchanged-" + randHex(t)
	pr := seedPRAt(t, pool, q, 7_313_000_011, repo, 1, "H")
	other := seedPRAt(t, pool, q, 7_313_000_011, repo, 1, "H") // same PR bound to a second workspace
	t.Cleanup(func() {
		for _, id := range []pgtype.UUID{pr.ID, other.ID} {
			_, _ = pool.Exec(context.Background(), `DELETE FROM github_pull_request_check_run WHERE pr_id=$1`, id)
			_, _ = pool.Exec(context.Background(), `DELETE FROM github_pull_request WHERE id=$1`, id)
		}
	})

	var notified []pgtype.UUID
	rec := &resultRecorder{}
	m := NewManager(enabledClient(t), q, pool, func(_ context.Context, id pgtype.UUID) {
		notified = append(notified, id)
	})
	m.SetRecorder(rec)
	m.jitter = func() time.Duration { return 0 }
	now := time.Unix(1_700_100_000, 0)
	m.now = func() time.Time { return now }
	var snap *PRSnapshot
	m.fetch = func(context.Context, *Client, int64, string, string, int32) (*PRSnapshot, error) {
		return snap, nil
	}
	addr := address{InstallationID: pr.InstallationID, Owner: pr.RepoOwner, Repo: pr.RepoName, Number: pr.PrNumber}
	refresh := func(step string, wantNotified []pgtype.UUID, wantResults ...string) {
		t.Helper()
		notified, rec.results = nil, nil
		m.process(ctx, addr)
		if len(notified) != len(wantNotified) {
			t.Fatalf("%s: notified %d rows, want %d", step, len(notified), len(wantNotified))
		}
		for _, id := range wantNotified {
			if !slices.Contains(notified, id) {
				t.Fatalf("%s: row %v was not notified", step, id)
			}
		}
		slices.Sort(rec.results)
		slices.Sort(wantResults)
		if !slices.Equal(rec.results, wantResults) {
			t.Fatalf("%s: results = %v, want %v", step, rec.results, wantResults)
		}
	}
	fetchedAt := func(id pgtype.UUID) time.Time {
		t.Helper()
		got, err := q.GetGitHubPullRequestByID(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return got.SnapshotFetchedAt.Time
	}

	checks := func(backend string) []CheckContext {
		return []CheckContext{
			{Name: "backend", Status: "completed", Conclusion: backend, DetailsURL: "https://ci/backend"},
			{Name: "frontend", Status: "completed", Conclusion: "success"},
			{Name: "vercel", Status: "completed", Conclusion: "success", IsStatusContext: true},
		}
	}
	snap = &PRSnapshot{HeadSHA: "H", Mergeable: "MERGEABLE", MergeStateStatus: "CLEAN", HasChecks: true, RollupState: "SUCCESS", Contexts: checks("success")}

	// First snapshot for the current head: the card goes from "no snapshot" to
	// showing one.
	refresh("first snapshot", []pgtype.UUID{pr.ID, other.ID}, RefreshChanged, RefreshChanged)
	versions := checkRunVersions(t, pool, pr.ID)

	// Same snapshot, checks listed in another order: only the fetch time moves.
	now = now.Add(time.Minute)
	reordered := checks("success")
	slices.Reverse(reordered)
	snap = &PRSnapshot{HeadSHA: "H", Mergeable: "MERGEABLE", MergeStateStatus: "CLEAN", HasChecks: true, RollupState: "SUCCESS", Contexts: reordered}
	refresh("unchanged", nil, RefreshUnchanged, RefreshUnchanged)
	if got := fetchedAt(pr.ID); !got.Equal(now) {
		t.Fatalf("snapshot_fetched_at = %v, want %v", got, now)
	}
	if got := checkRunVersions(t, pool, pr.ID); got != versions {
		t.Fatalf("unchanged snapshot rewrote check rows: %s -> %s", versions, got)
	}

	// A check result changed.
	now = now.Add(time.Minute)
	snap = &PRSnapshot{HeadSHA: "H", Mergeable: "MERGEABLE", MergeStateStatus: "CLEAN", HasChecks: true, RollupState: "FAILURE", Contexts: checks("failure")}
	refresh("check changed", []pgtype.UUID{pr.ID, other.ID}, RefreshChanged, RefreshChanged)

	// Only one row differs from the fetch: only that row is rewritten and
	// notified.
	now = now.Add(time.Minute)
	if _, err := pool.Exec(ctx, `UPDATE github_pull_request SET api_merge_state_status='BLOCKED' WHERE id=$1`, other.ID); err != nil {
		t.Fatal(err)
	}
	refresh("one row differs", []pgtype.UUID{other.ID}, RefreshUnchanged, RefreshChanged)

	// Nothing changed, but the previous fetch is past the stale threshold, so a
	// card may be greyed out as stale and must learn the data is current.
	now = now.Add(StaleThreshold + time.Second)
	refresh("stale recovered", []pgtype.UUID{pr.ID, other.ID}, RefreshUnchanged, RefreshUnchanged)
	if got := fetchedAt(other.ID); !got.Equal(now) {
		t.Fatalf("snapshot_fetched_at after stale refresh = %v, want %v", got, now)
	}

	// A response for an old head is still discarded per row.
	if _, err := pool.Exec(ctx, `UPDATE github_pull_request SET head_sha='H2' WHERE id=$1`, pr.ID); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	refresh("head moved on one row", nil, RefreshHeadMismatch, RefreshUnchanged)
}

// A checks wakeup created while a check is failing (#13153) fires once when a
// rerun on the same head passes, not while the rerun is under way, and not
// again when another run merely starts.
func TestRerunWakesOncePerGreenResult(t *testing.T) {
	pool := testDBPool(t)
	q := db.New(pool)
	ctx := t.Context()
	pr := seedPRAt(t, pool, q, 1, "r", 5, "sha1")
	if err := q.SeedIssueStatusEntries(ctx, pr.WorkspaceID); err != nil {
		t.Fatal(err)
	}
	f := testutil.New(pool, util.UUIDToString(pr.WorkspaceID), "")
	f.UserID = f.User(t, "rerun owner", randHex(t)+"@multica.test")
	f.Member(t, f.WorkspaceID, f.UserID, "owner")
	agent := f.Agent(t, "rerun agent", f.Runtime(t, "rerun runtime", testutil.Cols{"owner_id": f.UserID}), testutil.Cols{"owner_id": f.UserID})
	issue := f.Issue(t, "rerun")
	f.Cleanup(t, "DELETE FROM activity_log WHERE issue_id=$1", issue)
	f.Cleanup(t, "DELETE FROM issue_wakeup WHERE issue_id=$1", issue)
	f.Cleanup(t, "DELETE FROM issue_wakeup_receipt WHERE wakeup_id IN (SELECT id FROM issue_wakeup WHERE issue_id=$1)", issue)
	f.Cleanup(t, testutil.DeleteTasksWhere("issue_id=$1"), issue)
	f.Cleanup(t, "DELETE FROM github_pull_request WHERE id=$1", pr.ID)
	f.Cleanup(t, "DELETE FROM github_pull_request_check_run WHERE pr_id=$1", pr.ID)
	f.Cleanup(t, "DELETE FROM issue_pull_request WHERE pull_request_id=$1", pr.ID)
	f.Exec(t, "INSERT INTO issue_pull_request(issue_id,pull_request_id) VALUES($1,$2)", issue, pr.ID)

	steps := rerunSteps()
	var at atomic.Int32
	srv := rerunServer(t, steps, &at)
	defer srv.Close()
	m := NewManager(newTestClient(t, srv.URL), q, pool, nil)
	addr := address{InstallationID: 1, Owner: "o", Repo: "r", Number: 5}
	wakeups := &service.IssueWakeupService{Tasks: &service.TaskService{Queries: q, TxStarter: pool, Bus: events.New(), PRSnapshotsEnabled: true}}
	for i, step := range steps {
		at.Store(int32(i))
		m.process(ctx, addr)
		if i == 0 {
			if _, err := wakeups.Create(ctx, util.MustParseUUID(issue), util.MustParseUUID(f.UserID), pgtype.UUID{}, service.WakeupInput{
				AgentID: agent, Kind: "event", Mode: "continuous", Instruction: "Look at CI",
				Condition: json.RawMessage(`{"type":"pull_request","event":"checks_finished"}`),
			}); err != nil {
				t.Fatal(err)
			}
		}
		// Each run ends before the next pass, so every firing starts its own.
		f.Exec(t, "UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE issue_id=$1", issue)
		f.Exec(t, "UPDATE issue_wakeup SET next_fire_at=now()-interval '1 second' WHERE issue_id=$1", issue)
		if err := wakeups.TickWorkspaces(ctx, pr.WorkspaceID); err != nil {
			t.Fatal(err)
		}
		if n := f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", issue); n != step.wakes {
			t.Fatalf("%s: wakeup fired %d times, want %d", step.name, n, step.wakes)
		}
	}
}
