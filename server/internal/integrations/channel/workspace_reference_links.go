package channel

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// LinkWorkspaceReferences points the Multica references in an outbound reply
// at the workspace's web pages. getWorkspace runs at most once, and only for a
// reply that has a reference to link. Target existence is handled by the
// destination pages.
func LinkWorkspaceReferences(content, appURL string, workspaceID pgtype.UUID, getWorkspace func() (db.Workspace, error)) string {
	parsed, err := url.Parse(appURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || !workspaceID.Valid {
		return content
	}
	var ws db.Workspace
	var workspaceErr error
	loaded := false
	return LinkReferences(content, func(kind, reference string) string {
		switch kind {
		case "issue", "project", "agent", "squad", "member":
		default:
			return ""
		}
		prefix := ""
		if id, err := util.ParseUUID(reference); err == nil {
			reference = util.UUIDToString(id)
		} else {
			if kind != "issue" {
				return ""
			}
			var numberText string
			prefix, numberText, _ = strings.Cut(reference, "-")
			number, err := strconv.ParseInt(numberText, 10, 32)
			if prefix == "" || err != nil || number <= 0 || fmt.Sprintf("%s-%d", prefix, number) != reference {
				return ""
			}
		}
		if !loaded {
			loaded = true
			ws, workspaceErr = getWorkspace()
		}
		if workspaceErr != nil || ws.ID != workspaceID || ws.Slug == "" || (prefix != "" && prefix != ws.IssuePrefix) {
			return ""
		}
		return ReferenceWebLink(appURL, ws.Slug, kind, reference)
	})
}
