package channel

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

// WorkspaceLinkInfo is what a reference's web address needs from the reply's
// workspace. The adapter loads it and confirms it is the reply's workspace.
type WorkspaceLinkInfo struct {
	Slug        string
	IssuePrefix string
}

// LinkWorkspaceReferences points the Multica references in an outbound reply
// at the workspace's web pages.
func LinkWorkspaceReferences(content, appURL string, workspace func() (WorkspaceLinkInfo, error)) string {
	return ApplyReferenceLinks(content, 0, WorkspaceReferenceLinks(content, appURL, workspace))
}

// WorkspaceReferenceLinks returns the replacements LinkWorkspaceReferences
// makes. workspace runs at most once, and only for a reply that has a
// reference to link. Target existence is handled by the destination pages.
func WorkspaceReferenceLinks(content, appURL string, workspace func() (WorkspaceLinkInfo, error)) []ReferenceLink {
	parsed, err := url.Parse(appURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || workspace == nil {
		return nil
	}
	var ws WorkspaceLinkInfo
	var workspaceErr error
	loaded := false
	return ReferenceLinks(content, func(kind, reference string) string {
		switch kind {
		case "issue", "project", "agent", "squad", "member":
		default:
			return ""
		}
		prefix := ""
		if id, ok := parseReferenceUUID(reference); ok {
			reference = id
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
			ws, workspaceErr = workspace()
		}
		if workspaceErr != nil || ws.Slug == "" || (prefix != "" && prefix != ws.IssuePrefix) {
			return ""
		}
		return ReferenceWebLink(appURL, ws.Slug, kind, reference)
	})
}

// parseReferenceUUID accepts the hyphenated and bare hex forms and returns the
// canonical lower-case hyphenated one.
func parseReferenceUUID(s string) (string, bool) {
	if len(s) != 32 && len(s) != 36 {
		return "", false
	}
	id, err := uuid.Parse(s)
	if err != nil {
		return "", false
	}
	return id.String(), true
}
