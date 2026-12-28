package handler

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	skillpkg "github.com/multica-ai/multica/server/internal/skill"
)

// githubRepoResponseLimit bounds one API response; directory listings of a
// large monorepo are the biggest.
const githubRepoResponseLimit = 16 << 20

// githubRepoClient calls the Git database and pull request APIs of one
// repository with a token scoped to it.
type githubRepoClient struct {
	http  *http.Client
	token string
	owner string
	repo  string
}

func newGitHubRepoClient(token, owner, repo string) *githubRepoClient {
	return &githubRepoClient{http: &http.Client{Timeout: 30 * time.Second}, token: token, owner: owner, repo: repo}
}

// githubRepoError is a non-2xx answer from GitHub.
type githubRepoError struct {
	status  int
	message string
}

func (e *githubRepoError) Error() string {
	return fmt.Sprintf("github status %d: %s", e.status, e.message)
}

func isGitHubStatus(err error, statuses ...int) bool {
	var apiErr *githubRepoError
	return errors.As(err, &apiErr) && slices.Contains(statuses, apiErr.status)
}

func (c *githubRepoClient) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		encoded, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(encoded)
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s%s", strings.TrimRight(githubAPIBase, "/"),
		url.PathEscape(c.owner), url.PathEscape(c.repo), path)
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return err
	}
	setGitHubAPIHeaders(req, c.token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	limited := io.LimitReader(resp.Body, githubRepoResponseLimit)
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var refusal struct {
			Message string `json:"message"`
			Errors  []struct {
				Message string `json:"message"`
			} `json:"errors"`
		}
		_ = json.NewDecoder(limited).Decode(&refusal)
		msg := refusal.Message
		for _, e := range refusal.Errors {
			if e.Message != "" {
				msg += ": " + e.Message
			}
		}
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		return &githubRepoError{status: resp.StatusCode, message: msg}
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(limited).Decode(out)
}

type gitObjectRef struct {
	SHA string `json:"sha"`
}

// branchHead returns the commit a branch points at.
func (c *githubRepoClient) branchHead(ctx context.Context, branch string) (string, error) {
	var ref struct {
		Object gitObjectRef `json:"object"`
	}
	if err := c.call(ctx, http.MethodGet, "/git/ref/heads/"+escapeRefPath(branch), nil, &ref); err != nil {
		if isGitHubStatus(err, http.StatusNotFound) {
			return "", &skillPushRefusal{http.StatusUnprocessableEntity, "github_branch_not_found",
				fmt.Sprintf("%s is not a branch of %s/%s; a skill can only be pushed to a branch, not to a tag or commit", branch, c.owner, c.repo)}
		}
		return "", err
	}
	return ref.Object.SHA, nil
}

func (c *githubRepoClient) tree(ctx context.Context, sha string, recursive bool) ([]githubTreeEntry, error) {
	path := "/git/trees/" + sha
	if recursive {
		path += "?recursive=1"
	}
	var tree githubTreeResponse
	if err := c.call(ctx, http.MethodGet, path, nil, &tree); err != nil {
		return nil, err
	}
	if tree.Truncated {
		return nil, &skillPushRefusal{http.StatusUnprocessableEntity, "github_tree_too_large",
			"the target directory has too many files to push to"}
	}
	return tree.Tree, nil
}

// skillSnapshot is a skill directory at one commit.
type skillSnapshot struct {
	commit   string
	rootTree string
	// dirTree is "" when the directory does not exist at this commit.
	dirTree string
}

// snapshot locates dir at commit. It walks down one directory level at a time,
// so a monorepo whose recursive tree GitHub would truncate still works.
func (c *githubRepoClient) snapshot(ctx context.Context, commit, dir string) (skillSnapshot, error) {
	var info struct {
		Tree gitObjectRef `json:"tree"`
	}
	if err := c.call(ctx, http.MethodGet, "/git/commits/"+commit, nil, &info); err != nil {
		return skillSnapshot{}, err
	}
	snap := skillSnapshot{commit: commit, rootTree: info.Tree.SHA, dirTree: info.Tree.SHA}
	if dir == "" {
		return snap, nil
	}
	for _, segment := range strings.Split(dir, "/") {
		entries, err := c.tree(ctx, snap.dirTree, false)
		if err != nil {
			return skillSnapshot{}, err
		}
		i := slices.IndexFunc(entries, func(e githubTreeEntry) bool { return e.Path == segment })
		if i < 0 {
			snap.dirTree = ""
			return snap, nil
		}
		if entries[i].Type != "tree" {
			return skillSnapshot{}, &skillPushRefusal{http.StatusUnprocessableEntity, "github_path_not_directory",
				fmt.Sprintf("%s in %s/%s is not a directory", dir, c.owner, c.repo)}
		}
		snap.dirTree = entries[i].SHA
	}
	return snap, nil
}

// resolveSkillTarget turns a parsed GitHub URL into the directory to push to.
// A bare repository URL means the repository root when the repository is itself
// a skill, and skills/<name> otherwise.
func (c *githubRepoClient) resolveSkillTarget(ctx context.Context, spec githubSpec, skillName string) (skillPushTarget, error) {
	if len(spec.refSegments) > 0 {
		if err := resolveGitHubRefAndPath(withGitHubRepositoryToken(ctx, c.token), c.http, &spec); err != nil {
			return skillPushTarget{}, err
		}
		return skillPushTarget{Owner: spec.owner, Repo: spec.repo, Ref: spec.ref, Path: strings.Trim(spec.skillDir, "/")}, nil
	}
	var info githubRepoInfo
	if err := c.call(ctx, http.MethodGet, "", nil, &info); err != nil {
		return skillPushTarget{}, err
	}
	target := skillPushTarget{Owner: spec.owner, Repo: spec.repo, Ref: info.DefaultBranch}
	head, err := c.branchHead(ctx, target.Ref)
	if err != nil {
		return skillPushTarget{}, err
	}
	root, err := c.snapshot(ctx, head, "")
	if err != nil {
		return skillPushTarget{}, err
	}
	entries, err := c.tree(ctx, root.rootTree, false)
	if err != nil {
		return skillPushTarget{}, err
	}
	if !slices.ContainsFunc(entries, func(e githubTreeEntry) bool { return e.Path == skillpkg.ContentFilename }) {
		target.Path = "skills/" + skillDirName(skillName)
	}
	return target, nil
}

type githubTreeChange struct {
	Path    string  `json:"path"`
	Mode    string  `json:"mode"`
	Type    string  `json:"type"`
	Content *string `json:"content,omitempty"`
	SHA     *string `json:"sha,omitempty"`
	// Delete removes the path. GitHub spells that as an explicit null sha.
	Delete bool `json:"-"`
}

func (c githubTreeChange) MarshalJSON() ([]byte, error) {
	type plain githubTreeChange
	if !c.Delete {
		return json.Marshal(plain(c))
	}
	return json.Marshal(map[string]any{"path": c.Path, "mode": c.Mode, "type": c.Type, "sha": nil})
}

func gitBlobSHA(content string) string {
	sum := sha1.Sum([]byte(fmt.Sprintf("blob %d\x00%s", len(content), content)))
	return hex.EncodeToString(sum[:])
}

// planSkillTree lists the changes that turn the remote skill directory into
// files. upstreamOnly names remote files the workspace copy lacks; they are
// deleted only when prune is set, i.e. when the workspace copy is known to have
// had them. Files an import skips (binaries, licenses) are never touched.
func planSkillTree(files map[string]string, remote []githubTreeEntry, prune bool) (changes []githubTreeChange, upstreamOnly []string) {
	existing := make(map[string]githubTreeEntry, len(remote))
	for _, entry := range remote {
		if entry.Type != "blob" {
			continue
		}
		existing[entry.Path] = entry
		if _, kept := files[entry.Path]; kept || !isImportableSupportingFile(entry.Path) || !validateFilePath(entry.Path) {
			continue
		}
		upstreamOnly = append(upstreamOnly, entry.Path)
		if prune {
			changes = append(changes, githubTreeChange{Path: entry.Path, Mode: entry.Mode, Type: "blob", Delete: true})
		}
	}
	for path, content := range files {
		entry, exists := existing[path]
		if exists && entry.SHA == gitBlobSHA(content) {
			continue
		}
		mode := "100644"
		if exists && entry.Mode == "100755" {
			mode = entry.Mode
		}
		changes = append(changes, githubTreeChange{Path: path, Mode: mode, Type: "blob", Content: &content})
	}
	slices.SortFunc(changes, func(a, b githubTreeChange) int { return strings.Compare(a.Path, b.Path) })
	return changes, upstreamOnly
}

func (c *githubRepoClient) createTree(ctx context.Context, baseTree string, changes []githubTreeChange) (string, error) {
	in := map[string]any{"tree": changes}
	if baseTree != "" {
		in["base_tree"] = baseTree
	}
	var out gitObjectRef
	err := c.call(ctx, http.MethodPost, "/git/trees", in, &out)
	return out.SHA, err
}

type skillPushInput struct {
	Name         string
	Files        map[string]string
	Target       skillPushTarget
	SyncedCommit string
	Previous     *skillPushRecord
}

type skillPushResult struct {
	Status string
	// SyncedCommit is the upstream commit to start the next push from, or ""
	// when it is still unknown which upstream version the skill came from.
	SyncedCommit    string
	Record          *skillPushRecord
	PullRequestOpen bool
}

type githubPull struct {
	Number  int    `json:"number"`
	HTMLURL string `json:"html_url"`
	State   string `json:"state"`
	Head    struct {
		SHA string `json:"sha"`
	} `json:"head"`
}

// pushSkill commits the skill on top of the upstream version it was last in
// step with and proposes the result as a pull request.
func (c *githubRepoClient) pushSkill(ctx context.Context, in skillPushInput) (skillPushResult, error) {
	headSHA, err := c.branchHead(ctx, in.Target.Ref)
	if err != nil {
		return skillPushResult{}, err
	}
	head, err := c.snapshot(ctx, headSHA, in.Target.Path)
	if err != nil {
		return skillPushResult{}, err
	}

	open := false
	if in.Previous != nil {
		var pull githubPull
		err := c.call(ctx, http.MethodGet, fmt.Sprintf("/pulls/%d", in.Previous.PullRequestNumber), nil, &pull)
		if err != nil && !isGitHubStatus(err, http.StatusNotFound) {
			return skillPushResult{}, err
		}
		open = err == nil && pull.State == "open"
		if open && pull.Head.SHA != in.Previous.CommitSHA {
			return skillPushResult{}, pullRequestMoved(in.Previous.PullRequestURL)
		}
	}

	base, known, err := c.pushBase(ctx, in, head)
	if err != nil {
		return skillPushResult{}, err
	}
	var remote []githubTreeEntry
	if base.dirTree != "" {
		if remote, err = c.tree(ctx, base.dirTree, true); err != nil {
			return skillPushResult{}, err
		}
	}

	result := skillPushResult{Status: skillPushUpToDate, Record: in.Previous}
	changes, upstreamOnly := planSkillTree(in.Files, remote, known)
	if known || (len(changes) == 0 && len(upstreamOnly) == 0) {
		result.SyncedCommit = base.commit
	}
	if len(changes) == 0 {
		return result, nil
	}

	dirTree, err := c.createTree(ctx, base.dirTree, changes)
	if err != nil {
		return skillPushResult{}, err
	}
	if open && dirTree == in.Previous.TreeSHA {
		result.PullRequestOpen = true
		return result, nil
	}
	rootTree := dirTree
	if in.Target.Path != "" {
		rootTree, err = c.createTree(ctx, base.rootTree, []githubTreeChange{
			{Path: in.Target.Path, Mode: "040000", Type: "tree", SHA: &dirTree},
		})
		if err != nil {
			return skillPushResult{}, err
		}
	}

	parents := []string{base.commit}
	if open {
		parents = []string{in.Previous.CommitSHA}
		if base.commit != in.Previous.BaseSHA {
			parents = append(parents, base.commit)
		}
	}
	verb := "Update"
	if base.dirTree == "" {
		verb = "Add"
	}
	title := fmt.Sprintf("%s %s skill", verb, strings.Join(strings.Fields(in.Name), " "))
	var commit gitObjectRef
	if err := c.call(ctx, http.MethodPost, "/git/commits", map[string]any{
		"message": title, "tree": rootTree, "parents": parents,
	}, &commit); err != nil {
		return skillPushResult{}, err
	}
	record := skillPushRecord{CommitSHA: commit.SHA, BaseSHA: base.commit, TreeSHA: dirTree}

	if open {
		record.Branch = in.Previous.Branch
		record.PullRequestNumber = in.Previous.PullRequestNumber
		record.PullRequestURL = in.Previous.PullRequestURL
		err := c.call(ctx, http.MethodPatch, "/git/refs/heads/"+escapeRefPath(record.Branch), map[string]any{"sha": commit.SHA, "force": false}, nil)
		if isGitHubStatus(err, http.StatusUnprocessableEntity) {
			return skillPushResult{}, pullRequestMoved(record.PullRequestURL)
		}
		if err != nil {
			return skillPushResult{}, err
		}
		result.Status, result.Record, result.PullRequestOpen = skillPushUpdated, &record, true
		return result, nil
	}

	record.Branch = fmt.Sprintf("multica/skill-%s-%s", skillDirName(in.Name), commit.SHA[:min(8, len(commit.SHA))])
	if err := c.call(ctx, http.MethodPost, "/git/refs", map[string]any{"ref": "refs/heads/" + record.Branch, "sha": commit.SHA}, nil); err != nil {
		return skillPushResult{}, err
	}
	var pull githubPull
	if err := c.call(ctx, http.MethodPost, "/pulls", map[string]any{
		"title": title, "head": record.Branch, "base": in.Target.Ref, "body": skillPushBody(in.Name, known, upstreamOnly),
	}, &pull); err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if derr := c.call(cleanupCtx, http.MethodDelete, "/git/refs/heads/"+escapeRefPath(record.Branch), nil, nil); derr != nil {
			slog.WarnContext(ctx, "skill push: remove branch without a pull request failed", "branch", record.Branch, "error", derr)
		}
		return skillPushResult{}, err
	}
	record.PullRequestNumber, record.PullRequestURL = pull.Number, pull.HTMLURL
	result.Status, result.Record, result.PullRequestOpen = skillPushCreated, &record, true
	return result, nil
}

// pushBase picks the upstream version the push builds on. known is false when
// it cannot be told which upstream version the workspace copy came from; the
// push then compares against the current one.
func (c *githubRepoClient) pushBase(ctx context.Context, in skillPushInput, head skillSnapshot) (base skillSnapshot, known bool, err error) {
	if in.SyncedCommit == "" {
		return head, head.dirTree == "", nil
	}
	if in.SyncedCommit == head.commit || (in.Previous != nil && head.dirTree == in.Previous.TreeSHA) {
		return head, true, nil // nothing new upstream, or only our merged push
	}
	synced, err := c.snapshot(ctx, in.SyncedCommit, in.Target.Path)
	if isGitHubStatus(err, http.StatusNotFound, http.StatusUnprocessableEntity) {
		return head, false, nil // rewritten history: the commit is gone
	}
	if err != nil {
		return skillSnapshot{}, false, err
	}
	if synced.dirTree == head.dirTree {
		return head, true, nil // other parts of the repository moved, not this skill
	}
	return synced, true, nil
}

func pullRequestMoved(prURL string) error {
	return &skillPushRefusal{http.StatusConflict, "skill_pull_request_changed",
		"the open pull request has commits that were not made here; merge or close it before pushing again: " + prURL}
}

func skillPushBody(name string, known bool, upstreamOnly []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Proposes the current version of the `%s` skill from Multica.\n", strings.ReplaceAll(name, "`", ""))
	if known {
		return b.String()
	}
	b.WriteString("\nMultica has no record of which version in this repository the skill was based on, so the diff is against the current one. Check that it does not undo a change made here.\n")
	if len(upstreamOnly) > 0 {
		b.WriteString("\nThese files exist only in this repository and were left in place:\n")
		for _, path := range upstreamOnly[:min(20, len(upstreamOnly))] {
			fmt.Fprintf(&b, "- `%s`\n", path)
		}
		if extra := len(upstreamOnly) - 20; extra > 0 {
			fmt.Fprintf(&b, "- and %d more\n", extra)
		}
	}
	return b.String()
}
