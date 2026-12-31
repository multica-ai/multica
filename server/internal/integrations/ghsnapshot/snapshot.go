package ghsnapshot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// CheckContext is one normalized check for a PR head. Both check runs and commit
// statuses are flattened into this shape, so
// downstream storage and aggregation are uniform.
type CheckContext struct {
	Name string
	// Status is the normalized lifecycle: "queued", "in_progress", or
	// "completed".
	Status string
	// Conclusion is the normalized result: "success", "failure", "neutral",
	// "cancelled", "skipped", "timed_out", "action_required", "startup_failure",
	// "stale", or "error"; empty while the check is still running.
	Conclusion      string
	DetailsURL      string
	IsStatusContext bool
}

// PRSnapshot is the atomic unit written per fetch. It mirrors exactly what the
// API returned — no incremental inference from webhook events.
type PRSnapshot struct {
	HeadSHA          string
	Mergeable        string // MERGEABLE / CONFLICTING / UNKNOWN (raw enum)
	MergeStateStatus string // CLEAN / DIRTY / BLOCKED / BEHIND / UNSTABLE / ... (raw enum)
	// RollupState aggregates the current head's check runs and commit statuses.
	// Empty ONLY when HasChecks is false.
	RollupState string
	// HasChecks is false when both API collections are empty. This must NEVER be rendered
	// as passed (acceptance criterion 5).
	HasChecks bool
	Contexts  []CheckContext
}

// Decided reports whether the snapshot has settled: no check is still running
// and mergeability is known. An undecided snapshot on an open PR drives the
// bounded chase-window re-fetch (refresh.go).
func (s *PRSnapshot) Decided() bool {
	if s.Mergeable == "UNKNOWN" || s.Mergeable == "" {
		return false
	}
	if s.HasChecks {
		switch s.RollupState {
		case "PENDING", "EXPECTED", "":
			return false
		}
	}
	for _, c := range s.Contexts {
		if c.Status != "completed" {
			return false
		}
	}
	return true
}

const (
	maxSnapshotContextPages = 100
	snapshotPageSize        = 100
)

type restPullRequest struct {
	Number int32 `json:"number"`
	Head   struct {
		SHA string `json:"sha"`
		Ref string `json:"ref"`
		// Label is "owner:branch", which the pulls list filters by.
		Label string         `json:"label"`
		Repo  restRepository `json:"repo"`
	} `json:"head"`
	Mergeable      *bool  `json:"mergeable"`
	MergeableState string `json:"mergeable_state"`
}

type restRepository struct {
	ID int64 `json:"id"`
}

type restCheckRun struct {
	ID         int64  `json:"id"`
	HeadSHA    string `json:"head_sha"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	DetailsURL string `json:"details_url"`
	CheckSuite struct {
		ID int64 `json:"id"`
	} `json:"check_suite"`
	App struct {
		Slug string `json:"slug"`
	} `json:"app"`
}

// restWorkflowRun is one GitHub Actions workflow run; each run owns exactly one
// check suite.
type restWorkflowRun struct {
	ID             int64          `json:"id"`
	HeadSHA        string         `json:"head_sha"`
	HeadBranch     string         `json:"head_branch"`
	HeadRepository restRepository `json:"head_repository"`
	WorkflowID     int64          `json:"workflow_id"`
	Event          string         `json:"event"`
	Status         string         `json:"status"`
	Conclusion     string         `json:"conclusion"`
	CheckSuiteID   int64          `json:"check_suite_id"`
}

type restStatusContext struct {
	Context   string `json:"context"`
	State     string `json:"state"`
	TargetURL string `json:"target_url"`
}

// FetchPRSnapshot uses only Pull requests, Checks and Commit statuses read
// permissions. Every page is pinned to one head; a final PR read detects pushes
// before the guarded atomic write in refresh.go.
func FetchPRSnapshot(ctx context.Context, c *Client, installationID int64, owner, repo string, number int32) (*PRSnapshot, error) {
	if !c.Enabled() {
		return nil, errors.New("ghsnapshot: client not configured")
	}
	base := "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repo)
	prPath := fmt.Sprintf("%s/pulls/%d", base, number)
	pr, err := fetchSnapshotPR(ctx, c, installationID, prPath)
	if err != nil {
		return nil, err
	}
	commitPath := base + "/commits/" + url.PathEscape(pr.Head.SHA)
	runs, err := fetchSnapshotPages[restCheckRun](ctx, c, installationID, commitPath+"/check-runs?filter=latest", "check_runs")
	if err != nil {
		return nil, err
	}
	statuses, err := fetchSnapshotPages[restStatusContext](ctx, c, installationID, commitPath+"/status", "statuses")
	if err != nil {
		return nil, err
	}

	snap := &PRSnapshot{HeadSHA: pr.Head.SHA}
	seenRuns := make(map[int64]struct{}, len(runs))
	for _, run := range runs {
		if run.ID <= 0 || run.Name == "" || run.HeadSHA != snap.HeadSHA {
			return nil, errors.New("ghsnapshot: invalid check run or mismatched head")
		}
		if _, seen := seenRuns[run.ID]; seen {
			return nil, errors.New("ghsnapshot: duplicate check run during pagination")
		}
		seenRuns[run.ID] = struct{}{}
	}
	replaced, rerunning, err := fetchReplacedChecks(ctx, c, installationID, base, number, pr, runs)
	if err != nil {
		return nil, err
	}
	for _, run := range runs {
		if _, drop := replaced[run.ID]; drop {
			continue
		}
		status := normalizeRunStatus(run.Status)
		conclusion := strings.ToLower(run.Conclusion)
		if status != "completed" {
			conclusion = ""
		} else if rollupConclusion(conclusion) == "PENDING" {
			// Unknown/empty conclusions must remain undecided in both the
			// refresh queue and the persisted running-check counts.
			status, conclusion = "queued", ""
		}
		snap.Contexts = append(snap.Contexts, CheckContext{Name: run.Name, Status: status, Conclusion: conclusion, DetailsURL: run.DetailsURL})
	}
	seenStatuses := make(map[string]struct{}, len(statuses))
	for _, entry := range statuses {
		if entry.Context == "" {
			return nil, errors.New("ghsnapshot: missing status context")
		}
		if _, seen := seenStatuses[entry.Context]; seen {
			return nil, errors.New("ghsnapshot: duplicate status context during pagination")
		}
		seenStatuses[entry.Context] = struct{}{}
		status, conclusion := normalizeStatusState(entry.State)
		snap.Contexts = append(snap.Contexts, CheckContext{Name: entry.Context, Status: status, Conclusion: conclusion, DetailsURL: entry.TargetURL, IsStatusContext: true})
	}

	latest, err := fetchSnapshotPR(ctx, c, installationID, prPath)
	if err != nil {
		return nil, err
	}
	if latest.Head.SHA != snap.HeadSHA {
		return nil, errors.New("ghsnapshot: pull request head changed during fetch")
	}
	snap.Mergeable = "UNKNOWN"
	if latest.Mergeable != nil {
		if *latest.Mergeable {
			snap.Mergeable = "MERGEABLE"
		} else {
			snap.Mergeable = "CONFLICTING"
		}
	}
	snap.MergeStateStatus = strings.ToUpper(latest.MergeableState)
	if latest.Mergeable == nil || snap.MergeStateStatus == "" {
		snap.MergeStateStatus = "UNKNOWN"
	}
	// Not len(snap.Contexts): every check may be waiting for a rerun.
	snap.HasChecks = len(runs)+len(statuses) > 0
	if snap.HasChecks {
		snap.RollupState = rollupContexts(snap.Contexts)
		if rerunning && snap.RollupState == "SUCCESS" {
			snap.RollupState = "PENDING"
		}
	}
	return snap, nil
}

// actionsAppSlug identifies GitHub Actions check runs; only Actions exposes
// which workflow and trigger a check suite belongs to.
const actionsAppSlug = "github-actions"

// fetchReplacedChecks returns the IDs of the check runs on this head that a
// later run of the same workflow has replaced, so they stay out of the rollup.
// `filter=latest` only drops older attempts inside one check suite; a second
// workflow run on the same head (cancel-in-progress, a re-trigger on `edited`)
// is a separate suite, and its predecessor would otherwise keep the rollup at
// FAILURE after the newer run goes green. replacedChecks has the rule itself.
//
// rerunning reports that a run involved in a replacement hasn't finished. Jobs
// it hasn't created yet are invisible here, so the rollup must not pass yet.
//
// Only the Actions API says which workflow a check suite belongs to. Without
// the optional Actions read permission nothing is dropped: no Checks-only
// signal (check name, app, suite order) proves two suites come from the same
// workflow. The lookup also runs only when a failing Actions check sits beside
// another Actions suite.
func fetchReplacedChecks(ctx context.Context, c *Client, installationID int64, base string, number int32, pr *restPullRequest, runs []restCheckRun) (replaced map[int64]struct{}, rerunning bool, err error) {
	suites := make(map[int64]suiteJobs)
	failing := false
	for _, run := range runs {
		if run.App.Slug != actionsAppSlug || run.CheckSuite.ID <= 0 {
			continue
		}
		jobs := suites[run.CheckSuite.ID]
		if jobs == nil {
			jobs = make(suiteJobs)
			suites[run.CheckSuite.ID] = jobs
		}
		jobs[run.Name] = append(jobs[run.Name], run)
		failing = failing || run.result() == "FAILURE"
	}
	if len(suites) < 2 || !failing {
		return nil, false, nil
	}
	if canRead, err := c.installationCanRead(ctx, installationID, "actions"); err != nil || !canRead {
		return nil, false, err
	}
	workflowRuns, err := fetchSnapshotPages[restWorkflowRun](ctx, c, installationID,
		base+"/actions/runs?exclude_pull_requests=true&head_sha="+url.QueryEscape(pr.Head.SHA), "workflow_runs")
	if err != nil {
		return nil, false, err
	}
	// Runs replace each other only within one workflow, event and head branch.
	type trigger struct {
		workflow, repo int64
		event, branch  string
	}
	groups := make(map[trigger][]restWorkflowRun)
	seen := make(map[int64]struct{}, len(workflowRuns))
	for _, wr := range workflowRuns {
		if wr.ID <= 0 || wr.WorkflowID <= 0 || wr.CheckSuiteID <= 0 || wr.HeadSHA != pr.Head.SHA {
			return nil, false, errors.New("ghsnapshot: invalid workflow run or mismatched head")
		}
		if _, dup := seen[wr.ID]; dup {
			return nil, false, errors.New("ghsnapshot: duplicate workflow run during pagination")
		}
		seen[wr.ID] = struct{}{}
		key := trigger{wr.WorkflowID, wr.HeadRepository.ID, wr.Event, wr.HeadBranch}
		groups[key] = append(groups[key], wr)
	}
	replaced = make(map[int64]struct{})
	var ownsHead *bool
	for key, group := range groups {
		ids, unfinished := replacedChecks(group, suites)
		if len(ids) == 0 {
			continue
		}
		if strings.HasPrefix(key.event, "pull_request") {
			// A run doesn't say which PR started it, and GitHub lists no PRs at
			// all for runs from forks. It is this PR's when the PR is the only
			// open one for the run's branch.
			if key.branch != pr.Head.Ref || key.repo != pr.Head.Repo.ID {
				continue
			}
			if ownsHead == nil {
				only, err := isOnlyOpenPRForHead(ctx, c, installationID, base, number, pr.Head.Label)
				if err != nil {
					return nil, false, err
				}
				ownsHead = &only
			}
			if !*ownsHead {
				continue
			}
		}
		for _, id := range ids {
			replaced[id] = struct{}{}
		}
		rerunning = rerunning || unfinished
	}
	return replaced, rerunning, nil
}

// suiteJobs holds one check suite's check runs by job name.
type suiteJobs map[string][]restCheckRun

// replacedChecks applies the replacement rule to runs of one workflow that
// share an event and head branch:
//
//   - While a later run is unfinished, a failure or cancellation is undecided.
//   - A failing job is replaced by a newer check of the same name in another
//     run that passed or is still running. A skipped or neutral job doesn't
//     show that the failure is gone, and a name used twice in one run is
//     ambiguous.
//   - A cancelled run is replaced as a whole by a later run with checks in this
//     snapshot. Its job names prove nothing: a matrix cancelled before it
//     expands never gets its final names.
//
// Comparing with every other run, not only the newest, keeps a cleared failure
// cleared when yet another run skips the job. Passing checks of other runs are
// never dropped: the checks wakeup tells two green results on one head apart
// by how many checks passed.
func replacedChecks(group []restWorkflowRun, suites map[int64]suiteJobs) (ids []int64, unfinished bool) {
	completed := func(wr restWorkflowRun) bool { return normalizeRunStatus(wr.Status) == "completed" }
	for _, old := range group {
		cancelled := strings.EqualFold(old.Conclusion, "cancelled")
		for _, other := range group {
			if other.ID == old.ID {
				continue
			}
			later, otherJobs := other.ID > old.ID, suites[other.CheckSuiteID]
			undecided := later && !completed(other)
			dropRun := cancelled && later && (undecided || len(otherJobs) > 0)
			before := len(ids)
			for name, checks := range suites[old.CheckSuiteID] {
				rerun := otherJobs[name]
				rerunCounts := len(checks) == 1 && len(rerun) == 1 && rerun[0].ID > checks[0].ID &&
					(rerun[0].result() == "PENDING" || strings.EqualFold(rerun[0].Conclusion, "success"))
				for _, check := range checks {
					if dropRun || check.result() == "FAILURE" && (undecided || rerunCounts) {
						ids = append(ids, check.ID)
					}
				}
			}
			if len(ids) > before && !(completed(old) && completed(other)) {
				unfinished = true
			}
		}
	}
	return ids, unfinished
}

// isOnlyOpenPRForHead reports whether no other open PR shares this PR's head
// branch. Two PRs from one branch to different bases run the same workflows on
// the same commit, and their runs can't be told apart.
func isOnlyOpenPRForHead(ctx context.Context, c *Client, installationID int64, base string, number int32, label string) (bool, error) {
	if label == "" {
		return false, nil
	}
	data, err := c.restGet(ctx, installationID, base+"/pulls?state=open&per_page=100&head="+url.QueryEscape(label))
	if err != nil {
		return false, err
	}
	var open []restPullRequest
	if json.Unmarshal(data, &open) != nil || open == nil {
		return false, errors.New("ghsnapshot: malformed pull request list")
	}
	for _, other := range open {
		if other.Number != number {
			return false, nil
		}
	}
	return true, nil
}

func fetchSnapshotPR(ctx context.Context, c *Client, installationID int64, path string) (*restPullRequest, error) {
	data, err := c.restGet(ctx, installationID, path)
	if err != nil {
		return nil, err
	}
	var pr restPullRequest
	if json.Unmarshal(data, &pr) != nil || pr.Head.SHA == "" {
		return nil, errors.New("ghsnapshot: malformed pull request data")
	}
	return &pr, nil
}

// Counts must stay consistent across pages. Never commit a truncated collection
// or follow a pagination URL carrying the installation token to another host.
func fetchSnapshotPages[T any](ctx context.Context, c *Client, installationID int64, path, collection string) ([]T, error) {
	var items []T
	expected := -1
	separator := "?"
	if strings.Contains(path, "?") {
		separator = "&"
	}
	for page := 1; page <= maxSnapshotContextPages; page++ {
		data, err := c.restGet(ctx, installationID, fmt.Sprintf("%s%sper_page=%d&page=%d", path, separator, snapshotPageSize, page))
		if err != nil {
			return nil, err
		}
		var envelope map[string]json.RawMessage
		if json.Unmarshal(data, &envelope) != nil {
			return nil, errors.New("ghsnapshot: malformed check page")
		}
		var count *int
		var entries []T
		if json.Unmarshal(envelope["total_count"], &count) != nil || count == nil || *count < 0 ||
			json.Unmarshal(envelope[collection], &entries) != nil || entries == nil || len(entries) > snapshotPageSize {
			return nil, errors.New("ghsnapshot: malformed check collection")
		}
		if expected == -1 {
			expected = *count
		} else if *count != expected {
			return nil, errors.New("ghsnapshot: check count changed during pagination")
		}
		items = append(items, entries...)
		if len(items) > expected {
			return nil, errors.New("ghsnapshot: check collection exceeds reported count")
		}
		if len(items) == expected {
			return items, nil
		}
		if len(entries) == 0 {
			return nil, errors.New("ghsnapshot: truncated check collection")
		}
	}
	return nil, errors.New("ghsnapshot: check-context pagination exceeds page limit")
}

func rollupContexts(contexts []CheckContext) string {
	pending := false
	for _, cc := range contexts {
		if cc.Status != "completed" {
			pending = true
			continue
		}
		switch rollupConclusion(cc.Conclusion) {
		case "FAILURE":
			return "FAILURE"
		case "PENDING":
			pending = true
		}
	}
	if pending {
		return "PENDING"
	}
	return "SUCCESS"
}

// result is what this check run contributes to the rollup.
func (r restCheckRun) result() string {
	if normalizeRunStatus(r.Status) != "completed" {
		return "PENDING"
	}
	return rollupConclusion(strings.ToLower(r.Conclusion))
}

func rollupConclusion(conclusion string) string {
	switch conclusion {
	case "failure", "cancelled", "timed_out", "action_required", "startup_failure", "stale", "error":
		return "FAILURE"
	case "success", "neutral", "skipped":
		return "SUCCESS"
	default:
		return "PENDING"
	}
}

// normalizeRunStatus maps a check run status to our lifecycle.
// Only COMPLETED is terminal; QUEUED/IN_PROGRESS/WAITING/PENDING/REQUESTED are
// all still running.
func normalizeRunStatus(s string) string {
	switch strings.ToUpper(s) {
	case "COMPLETED":
		return "completed"
	case "IN_PROGRESS":
		return "in_progress"
	default:
		return "queued"
	}
}

// normalizeStatusState maps a legacy StatusContext.state onto (status,
// conclusion). Empty conclusion means still running.
func normalizeStatusState(s string) (status, conclusion string) {
	switch strings.ToUpper(s) {
	case "SUCCESS":
		return "completed", "success"
	case "FAILURE":
		return "completed", "failure"
	case "ERROR":
		return "completed", "error"
	case "PENDING":
		return "in_progress", ""
	default: // EXPECTED and any unknown state
		return "queued", ""
	}
}
