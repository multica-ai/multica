package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/qoderruntime"
	skillpkg "github.com/multica-ai/multica/server/internal/skill"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// PushSkillRequest is the optional body of POST /api/skills/{id}/push.
type PushSkillRequest struct {
	// SourceURL links the skill to a GitHub directory and pushes there. Empty
	// pushes to the GitHub source the skill already has.
	SourceURL string `json:"source_url"`
}

// PushSkillResponse reports what a push did.
type PushSkillResponse struct {
	// Status is "created" (new pull request), "updated" (new commit on the
	// open one) or "up_to_date" (GitHub already has this content).
	Status            string `json:"status"`
	SourceURL         string `json:"source_url"`
	PullRequestURL    string `json:"pull_request_url,omitempty"`
	PullRequestNumber int    `json:"pull_request_number,omitempty"`
}

const (
	skillPushCreated  = "created"
	skillPushUpdated  = "updated"
	skillPushUpToDate = "up_to_date"
)

// skillPushTarget is the GitHub directory a skill is linked to.
type skillPushTarget struct {
	Owner string `json:"owner"`
	Repo  string `json:"repo"`
	Ref   string `json:"ref"`
	Path  string `json:"path"`
}

func (t skillPushTarget) sourceURL() string {
	u := fmt.Sprintf("https://github.com/%s/%s/tree/%s", url.PathEscape(t.Owner), url.PathEscape(t.Repo), escapeRefPath(t.Ref))
	if t.Path != "" {
		u += "/" + escapeRefPath(t.Path)
	}
	return u
}

func (t skillPushTarget) same(o skillPushTarget) bool {
	return strings.EqualFold(t.Owner, o.Owner) && strings.EqualFold(t.Repo, o.Repo) && t.Ref == o.Ref && t.Path == o.Path
}

// skillPushRecord remembers the last pull request, so the next push adds to it
// while it is open and recognizes its content once it is merged.
type skillPushRecord struct {
	PullRequestNumber int    `json:"pull_request_number"`
	PullRequestURL    string `json:"pull_request_url"`
	Branch            string `json:"branch"`
	CommitSHA         string `json:"commit_sha"`
	// BaseSHA is the upstream commit the pushed content was applied to.
	BaseSHA string `json:"base_sha"`
	// TreeSHA is the git tree of the skill directory in the pushed commit.
	TreeSHA string `json:"tree_sha"`
}

// skillGitHubOrigin is config.origin of a skill linked to GitHub.
type skillGitHubOrigin struct {
	Type      string `json:"type"`
	SourceURL string `json:"source_url"`
	skillPushTarget
	// CommitSHA is the upstream commit the workspace copy was last in step
	// with. Empty for skills imported before it was recorded.
	CommitSHA string           `json:"commit_sha,omitempty"`
	Push      *skillPushRecord `json:"push,omitempty"`
}

// parseSkillGitHubOrigin decodes config.origin; ok is false when the skill is
// not linked to GitHub.
func parseSkillGitHubOrigin(config []byte) (skillGitHubOrigin, bool) {
	var decoded struct {
		Origin skillGitHubOrigin `json:"origin"`
	}
	if len(config) == 0 || json.Unmarshal(config, &decoded) != nil || decoded.Origin.Type != "github" {
		return skillGitHubOrigin{}, false
	}
	return decoded.Origin, true
}

// keepSkillPush carries the open pull request over to the origin a refresh is
// about to store, as long as both name the same GitHub directory.
func keepSkillPush(config []byte, origin map[string]any) map[string]any {
	previous, ok := parseSkillGitHubOrigin(config)
	if !ok || previous.Push == nil || origin["type"] != "github" {
		return origin
	}
	var next skillPushTarget
	next.Owner, _ = origin["owner"].(string)
	next.Repo, _ = origin["repo"].(string)
	next.Ref, _ = origin["ref"].(string)
	next.Path, _ = origin["path"].(string)
	if previous.same(next) {
		origin["push"] = previous.Push
	}
	return origin
}

// skillPushFiles renders a skill as the files of its directory.
func skillPushFiles(skill db.Skill, rows []db.SkillFile) map[string]string {
	files := make(map[string]string, len(rows)+1)
	for _, f := range rows {
		files[f.Path] = f.Content
	}
	files[skillpkg.ContentFilename] = skillpkg.SyncFrontmatter(skill.Content, skill.Name, skill.Description)
	return files
}

// mayUseGitHubApp reports whether the caller may reach repositories through the
// workspace's GitHub App. Its installation can cover private repositories a
// regular member has no access to, and a skill's source URL is free text, so
// this is limited to owners and admins acting for themselves.
func (h *Handler) mayUseGitHubApp(r *http.Request, workspaceID string) bool {
	userID := requestUserID(r)
	member, err := h.getWorkspaceMember(r.Context(), userID, workspaceID)
	return err == nil && roleAllowed(member.Role, "owner", "admin") && h.requestIsUser(r, member.UserID)
}

// withSkillRepositoryToken lets an import or refresh read a private repository
// the workspace connected through the GitHub App. Whenever the App does not
// apply it returns ctx unchanged, which keeps the anonymous/GITHUB_TOKEN path.
func (h *Handler) withSkillRepositoryToken(ctx context.Context, r *http.Request, workspaceID, sourceURL string) context.Context {
	spec, err := parseGitHubURL(sourceURL)
	if err != nil || !h.mayUseGitHubApp(r, workspaceID) {
		return ctx
	}
	ws, err := h.Queries.GetWorkspace(ctx, parseUUID(workspaceID))
	if err != nil || !githubFeaturesEnabled(ws) {
		return ctx
	}
	token, err := h.issueRepositoryReadToken(ctx, workspaceID, spec.owner, spec.repo)
	if err != nil {
		if !errors.Is(err, qoderruntime.ErrGitHubAppNotCovered) {
			slog.WarnContext(ctx, "skill source: GitHub App token unavailable", "error", err)
		}
		return ctx
	}
	return withGitHubRepositoryToken(ctx, token)
}

// PushSkill proposes the workspace copy of a skill to its GitHub repository as
// a pull request. It never writes to the target branch itself. The commit
// starts from the version the workspace copy was last in step with, so changes
// made on GitHub since then are merged by Git, and overlapping ones show up as
// a conflict on the pull request instead of being overwritten.
func (h *Handler) PushSkill(w http.ResponseWriter, r *http.Request) {
	skill, ok := h.loadSkillForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	workspaceID := uuidToString(skill.WorkspaceID)
	if !h.mayUseGitHubApp(r, workspaceID) {
		writeError(w, http.StatusForbidden, "only a workspace owner or admin can push a skill to GitHub")
		return
	}
	if !isVersionedSkill(skill) {
		writeError(w, http.StatusUnprocessableEntity, "plugin skills are managed by their plugin and cannot be pushed")
		return
	}
	var req PushSkillRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	origin, _ := parseSkillGitHubOrigin(skill.Config)
	sourceURL := strings.TrimSpace(req.SourceURL)
	if sourceURL == "" {
		sourceURL = origin.SourceURL
	}
	if sourceURL == "" {
		writeErrorCode(w, http.StatusUnprocessableEntity, "skill_not_linked",
			"this skill is not linked to a GitHub repository; provide the repository URL to push to")
		return
	}
	source, normalized, err := detectImportSource(sourceURL)
	if err != nil || source != sourceGitHub {
		writeError(w, http.StatusUnprocessableEntity, "a skill can only be pushed to a github.com repository")
		return
	}
	spec, err := parseGitHubURL(normalized)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}

	ws, err := h.Queries.GetWorkspace(r.Context(), skill.WorkspaceID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load workspace")
		return
	}
	if !githubFeaturesEnabled(ws) {
		writeFeatureDisabled(w, "github_paused", "GitHub features are paused in this workspace")
		return
	}
	rows, err := h.Queries.ListSkillFiles(r.Context(), skill.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list skill files")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), importFetchTimeout)
	defer cancel()
	token, _, err := h.issueRepositoryToken(ctx, workspaceID, spec.owner, spec.repo, nil)
	if err != nil {
		switch {
		case errors.Is(err, qoderruntime.ErrGitHubAppNotCovered):
			writeErrorCode(w, http.StatusUnprocessableEntity, "github_app_not_connected",
				fmt.Sprintf("the workspace's GitHub connection does not cover %s/%s; connect it under Settings → Code", spec.owner, spec.repo))
		case errors.Is(err, qoderruntime.ErrGitHubAppPermissions):
			writeErrorCode(w, http.StatusUnprocessableEntity, "github_app_permissions",
				"the GitHub App needs write access to contents and pull requests; update its permissions under Settings → Code")
		default:
			slog.Warn("skill push: repository token failed", append(logger.RequestAttrs(r), "error", err)...)
			writeError(w, http.StatusBadGateway, "could not get access to the repository from GitHub")
		}
		return
	}

	repo := newGitHubRepoClient(token, spec.owner, spec.repo)
	files := skillPushFiles(skill, rows)
	target, err := repo.resolveSkillTarget(ctx, spec, skill.Name)
	if err != nil {
		writeSkillPushError(w, r, err)
		return
	}
	if !origin.same(target) {
		// A different directory: what is known about the old one says nothing
		// about this one.
		origin = skillGitHubOrigin{Type: "github", SourceURL: target.sourceURL(), skillPushTarget: target}
	}
	result, err := repo.pushSkill(ctx, skillPushInput{
		Name: skill.Name, Files: files, Target: target, SyncedCommit: origin.CommitSHA, Previous: origin.Push,
	})
	if err != nil {
		writeSkillPushError(w, r, err)
		return
	}

	origin.CommitSHA = result.SyncedCommit
	origin.Push = result.Record
	// The pull request exists at this point, so failing to remember it must
	// not be reported as a failed push.
	if updated, err := h.saveSkillGitHubOrigin(context.WithoutCancel(r.Context()), skill.ID, origin); err != nil {
		slog.Warn("skill push: record source failed", append(logger.RequestAttrs(r), "error", err)...)
	} else {
		actorType, actorID := h.resolveActor(r, userID, workspaceID)
		h.publishSkillChanged(protocol.EventSkillUpdated, workspaceID, actorType, actorID, skillToResponse(updated))
	}

	resp := PushSkillResponse{Status: result.Status, SourceURL: origin.SourceURL}
	if result.PullRequestOpen {
		resp.PullRequestURL = result.Record.PullRequestURL
		resp.PullRequestNumber = result.Record.PullRequestNumber
	}
	writeJSON(w, http.StatusOK, resp)
}

// saveSkillGitHubOrigin replaces config.origin on the current row, keeping
// config keys written while the push was talking to GitHub.
func (h *Handler) saveSkillGitHubOrigin(ctx context.Context, skillID pgtype.UUID, origin skillGitHubOrigin) (db.Skill, error) {
	encoded, err := json.Marshal(origin)
	if err != nil {
		return db.Skill{}, err
	}
	var originMap map[string]any
	if err := json.Unmarshal(encoded, &originMap); err != nil {
		return db.Skill{}, err
	}
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return db.Skill{}, err
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)
	current, err := qtx.LockSkillForVersioning(ctx, skillID)
	if err != nil {
		return db.Skill{}, err
	}
	config, err := json.Marshal(mergeSkillConfigOrigin(current.Config, originMap))
	if err != nil {
		return db.Skill{}, err
	}
	updated, err := qtx.SetSkillConfig(ctx, db.SetSkillConfigParams{ID: skillID, Config: config})
	if err != nil {
		return db.Skill{}, err
	}
	return updated, tx.Commit(ctx)
}

// skillPushRefusal is a push failure the user can act on.
type skillPushRefusal struct {
	status int
	code   string
	msg    string
}

func (e *skillPushRefusal) Error() string { return e.msg }

func writeSkillPushError(w http.ResponseWriter, r *http.Request, err error) {
	var refusal *skillPushRefusal
	var apiErr *githubRepoError
	switch {
	case errors.As(err, &refusal):
		writeErrorCode(w, refusal.status, refusal.code, refusal.msg)
	case errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusGatewayTimeout, "GitHub took too long to answer; try again")
	case errors.Is(err, errGitHubAPIBlocked):
		writeError(w, http.StatusServiceUnavailable, "GitHub is refusing requests right now (rate limit or access); try again later")
	case isImportInputError(err):
		writeError(w, http.StatusUnprocessableEntity, err.Error())
	case errors.As(err, &apiErr) && apiErr.status >= 400 && apiErr.status < 500 && apiErr.status != http.StatusTooManyRequests:
		writeErrorCode(w, http.StatusUnprocessableEntity, "github_refused", "GitHub refused the change: "+apiErr.message)
	default:
		slog.Warn("skill push failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusBadGateway, "failed to push the skill to GitHub")
	}
}

var skillPathUnsafe = regexp.MustCompile(`[^a-z0-9._-]+`)

// skillDirName turns a skill name into a directory (and branch) name.
func skillDirName(name string) string {
	dir := strings.Trim(skillPathUnsafe.ReplaceAllString(strings.ToLower(name), "-"), "-.")
	for strings.Contains(dir, "..") {
		dir = strings.ReplaceAll(dir, "..", ".")
	}
	if dir == "" {
		return "skill"
	}
	return dir
}
