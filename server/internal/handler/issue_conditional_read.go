package handler

import (
	"fmt"
	"strconv"
	"strings"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Conditional issue reads (incremental read protocol):
//
// Every full issue detail response carries an ETag of the form
//
//	"i1:<issue.revision>:<title12>:<description12>"
//
// where the last two parts are the first 12 hex characters of the SHA-256
// hashes in issueStateSnapshot (the same comparison used by the claim
// IssueChangedFields delta). A client that sends the previous ETag back in
// If-None-Match gets:
//
//   - {"unchanged": true, "revision": N} when the issue revision still matches;
//   - a small delta object with `changed_fields` (title/description, reusing
//     issueStateSnapshot.changedFieldsSince) plus current state fields when
//     the revision differs.
//
// ?if_revision=N is the simpler short-circuit: equal revision returns the same
// unchanged payload; a different revision falls through to a full read.
const issueETagVersion = "i1"

func truncatedIssueStateSnapshot(issue db.Issue) issueStateSnapshot {
	snap := buildIssueStateSnapshot(issue)
	if len(snap.TitleSHA256) > 12 {
		snap.TitleSHA256 = snap.TitleSHA256[:12]
	}
	if len(snap.DescriptionSHA256) > 12 {
		snap.DescriptionSHA256 = snap.DescriptionSHA256[:12]
	}
	return snap
}

// issueETagValue is the strong ETag for an issue detail response.
func issueETagValue(issue db.Issue) string {
	snap := truncatedIssueStateSnapshot(issue)
	return fmt.Sprintf(`"%s:%d:%s:%s"`, issueETagVersion, issue.Revision, snap.TitleSHA256, snap.DescriptionSHA256)
}

// parseIssueETag parses a value produced by issueETagValue. It tolerates a
// weak prefix and unquoted input; anything else returns ok=false so the caller
// serves a full response instead of guessing.
func parseIssueETag(raw string) (int64, issueStateSnapshot, bool) {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimPrefix(raw, "W/")
	raw = strings.Trim(raw, `"`)
	parts := strings.Split(raw, ":")
	if len(parts) != 4 || parts[0] != issueETagVersion {
		return 0, issueStateSnapshot{}, false
	}
	rev, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return 0, issueStateSnapshot{}, false
	}
	if len(parts[2]) != 12 || len(parts[3]) != 12 {
		return 0, issueStateSnapshot{}, false
	}
	return rev, issueStateSnapshot{
		Version:           issueSnapshotVersion,
		TitleSHA256:       parts[2],
		DescriptionSHA256: parts[3],
	}, true
}

func issueUnchangedPayload(issue db.Issue) map[string]any {
	return map[string]any{"unchanged": true, "revision": issue.Revision}
}

// issueDeltaResponse is the changed-only response to a stale If-None-Match.
// Body fields (title/description) appear only when issueStateSnapshot reports
// them changed; the small current-state fields ride along so a caller that
// only needs the state does not have to refetch the full issue.
type issueDeltaResponse struct {
	Changed             bool     `json:"changed"`
	ID                  string   `json:"id"`
	Identifier          string   `json:"identifier"`
	Revision            int64    `json:"revision"`
	DescriptionRevision *int64   `json:"description_revision,omitempty"`
	ChangedFields       []string `json:"changed_fields"`
	Title               *string  `json:"title,omitempty"`
	Description         *string  `json:"description,omitempty"`
	Status              string   `json:"status"`
	Priority            string   `json:"priority"`
	AssigneeType        *string  `json:"assignee_type"`
	AssigneeID          *string  `json:"assignee_id"`
	ParentIssueID       *string  `json:"parent_issue_id"`
	ProjectID           *string  `json:"project_id"`
	Stage               *int32   `json:"stage"`
	UpdatedAt           string   `json:"updated_at"`
	LastActivityAt      *string  `json:"last_activity_at"`
}

func buildIssueDeltaResponse(issue db.Issue, resp IssueResponse, changed []string) issueDeltaResponse {
	if changed == nil {
		changed = []string{}
	}
	out := issueDeltaResponse{
		Changed:             true,
		ID:                  resp.ID,
		Identifier:          resp.Identifier,
		Revision:            resp.Revision,
		DescriptionRevision: resp.DescriptionRevision,
		ChangedFields:       changed,
		Status:              resp.Status,
		Priority:            resp.Priority,
		AssigneeType:        resp.AssigneeType,
		AssigneeID:          resp.AssigneeID,
		ParentIssueID:       resp.ParentIssueID,
		ProjectID:           resp.ProjectID,
		Stage:               resp.Stage,
		UpdatedAt:           resp.UpdatedAt,
		LastActivityAt:      resp.LastActivityAt,
	}
	for _, field := range changed {
		switch field {
		case issueFieldTitle:
			title := resp.Title
			out.Title = &title
		case issueFieldDescription:
			out.Description = resp.Description
		}
	}
	return out
}
