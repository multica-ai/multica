package handler

import (
	"net/http"
	"strings"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// mergedBranchLookupMax bounds one lookup. The caller asks about the branches it
// still has unmerged in a single folder, which is a handful; anything near this
// cap is not a folder's backlog and is not worth widening a query for.
const mergedBranchLookupMax = 100

// MergedPullRequestBranchResponse is one merged PR that carried a branch the
// caller asked about.
type MergedPullRequestBranchResponse struct {
	Branch    string  `json:"branch"`
	Provider  string  `json:"provider"`
	RepoOwner string  `json:"repo_owner"`
	RepoName  string  `json:"repo_name"`
	Number    int32   `json:"number"`
	Title     string  `json:"title"`
	HtmlURL   string  `json:"html_url"`
	MergedAt  *string `json:"merged_at"`
}

// ListMergedPullRequestBranches reports, for branch names the caller names, the
// merged pull request that carried each one.
//
// The branch names come from a folder on the caller's machine — a repository the
// server never sees — so the request is a lookup by name, not a project read.
// The folder uses the answer only to label a branch it has not merged yet: work
// that already landed upstream should say so instead of looking forgotten. It
// never decides whether a branch is merged locally, which stays a git question.
//
// Several merged PRs may share one branch name (reopened work, or two
// repositories). They come back newest merge first and the caller keeps the
// first per name.
func (h *Handler) ListMergedPullRequestBranches(w http.ResponseWriter, r *http.Request) {
	wsID := h.resolveWorkspaceID(r)
	wsUUID, ok := parseUUIDOrBadRequest(w, wsID, "workspace_id")
	if !ok {
		return
	}

	names := make([]string, 0, len(r.URL.Query()["branch"]))
	seen := make(map[string]bool)
	for _, raw := range r.URL.Query()["branch"] {
		name := strings.TrimSpace(raw)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		names = append(names, name)
	}
	if len(names) > mergedBranchLookupMax {
		writeError(w, http.StatusBadRequest, "too many branches to look up at once")
		return
	}
	if len(names) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"branches": []MergedPullRequestBranchResponse{}})
		return
	}

	hidden, ok := h.requestHiddenProjects(w, r, wsID)
	if !ok {
		return
	}
	rows, err := h.Queries.ListMergedPullRequestBranches(r.Context(), db.ListMergedPullRequestBranchesParams{
		WorkspaceID:      wsUUID,
		Branches:         names,
		HiddenProjectIds: hidden.Param(),
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to look up merged branches")
		return
	}

	out := make([]MergedPullRequestBranchResponse, 0, len(rows))
	for _, row := range rows {
		out = append(out, MergedPullRequestBranchResponse{
			Branch:    row.Branch.String,
			Provider:  row.Provider,
			RepoOwner: row.RepoOwner,
			RepoName:  row.RepoName,
			Number:    row.PrNumber,
			Title:     row.Title,
			HtmlURL:   row.HtmlUrl,
			MergedAt:  timestampToPtr(row.MergedAt),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"branches": out})
}
