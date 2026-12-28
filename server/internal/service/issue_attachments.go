package service

import (
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// AttachmentsOnIssue keeps the attachments that are on an issue as people see
// it: those that belong to a comment, and those its description references. A
// row can carry the issue's id without being either: a file uploaded for a
// comment that was never sent, or one edited out of the description or a
// comment. Such a file is kept in storage and counts again once the
// description references it.
func AttachmentsOnIssue(description string, attachments []db.Attachment) []db.Attachment {
	kept := make([]db.Attachment, 0, len(attachments))
	for _, a := range attachments {
		if a.CommentID.Valid || util.ContentReferencesAttachment(description, util.UUIDToString(a.ID), a.Url) {
			kept = append(kept, a)
		}
	}
	return kept
}
