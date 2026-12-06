// Package fieldlimit holds the size limits on text fields the server stores.
// Every path that writes a field checks the same limit here, so HTTP, CLI,
// plugin, IM channel and collaboration writes cannot disagree on it.
package fieldlimit

import (
	"fmt"
	"unicode/utf8"
)

// IssueDescriptionMaxChars is GitHub's issue body limit. It is counted in
// Unicode code points, so CJK and Latin text get the same allowance and a
// description is bounded at IssueDescriptionMaxBytes of storage.
const IssueDescriptionMaxChars = 65536

// IssueDescriptionMaxBytes is the most storage a description within
// IssueDescriptionMaxChars can take: four bytes per code point.
const IssueDescriptionMaxBytes = 4 * IssueDescriptionMaxChars

// AutopilotPromptMaxChars caps an autopilot's prompt (its description). In
// create_issue mode the prompt becomes the issue description, so it shares
// that limit.
const AutopilotPromptMaxChars = IssueDescriptionMaxChars

// CommentContentMaxChars caps a comment body. It is the description limit and
// also GitHub's comment limit, counted the same way.
const CommentContentMaxChars = IssueDescriptionMaxChars

// CommentContentMaxBytes is the most storage a comment within
// CommentContentMaxChars can take: four bytes per code point.
const CommentContentMaxBytes = 4 * CommentContentMaxChars

// DocContentMaxChars caps a workspace doc's Markdown. It is the description
// limit, counted the same way. Every change to a live doc is computed in the
// collaboration service, which works through one change at a time, so this
// also bounds how long one change can hold up every other live doc.
const DocContentMaxChars = IssueDescriptionMaxChars

// commentTruncatedMarker ends a system-written comment that was cut down to
// CommentContentMaxChars.
const commentTruncatedMarker = "\n\n… (truncated)"

// TooLongError reports a field over its limit. Actual is 0 when the size of
// the rejected value is not known, e.g. when an edit was refused before it
// was applied.
type TooLongError struct {
	Field  string
	Max    int
	Actual int
}

func (e *TooLongError) Error() string {
	if e.Actual > 0 {
		return fmt.Sprintf("%s must be at most %d characters (got %d); put long content in an attachment", e.Field, e.Max, e.Actual)
	}
	return fmt.Sprintf("%s must be at most %d characters; put long content in an attachment", e.Field, e.Max)
}

// CheckIssueDescription returns a *TooLongError when next is over
// IssueDescriptionMaxChars. A description stored before the limit existed may
// be over it; a write that does not make it longer is still accepted, so such
// an issue stays editable while it is being cut down. Pass "" as current for
// a new issue.
func CheckIssueDescription(next, current string) error {
	return checkGrandfathered("description", IssueDescriptionMaxChars, next, current)
}

// CheckAutopilotPrompt is CheckIssueDescription for an autopilot's prompt,
// whose API field is also named description.
func CheckAutopilotPrompt(next, current string) error {
	return checkGrandfathered("description", AutopilotPromptMaxChars, next, current)
}

// CheckCommentContent is CheckIssueDescription for a comment body. Pass "" as
// current for a new comment.
func CheckCommentContent(next, current string) error {
	return checkGrandfathered("content", CommentContentMaxChars, next, current)
}

// CheckDocContent is CheckIssueDescription for a doc's content. Pass "" as
// current for a new doc.
func CheckDocContent(next, current string) error {
	return checkGrandfathered("content", DocContentMaxChars, next, current)
}

// DocContentOverLimit reports whether stored doc content is longer than
// DocContentMaxChars, which only a doc saved before the limit can be. Such a
// doc is edited without the collaboration service: its writes go straight to
// the database.
func DocContentOverLimit(content string) bool {
	return len(content) > DocContentMaxChars && utf8.RuneCountInString(content) > DocContentMaxChars
}

// DocEditMaxBytes bounds the text find-and-replace edits may build from a
// doc's current content before the result is measured: the most UTF-8 any
// content that could still be saved over it takes, four bytes for each
// character allowed. A doc from before the limit may be longer than
// DocContentMaxChars and keep its length in wider characters.
func DocEditMaxBytes(current string) int {
	return 4 * max(DocContentMaxChars, utf8.RuneCountInString(current))
}

// TruncateCommentContent cuts a comment the system writes on its own, such as
// an agent's reported error, down to CommentContentMaxChars and marks the cut.
// Those comments are notices nobody can resubmit, so they are shortened rather
// than refused.
func TruncateCommentContent(content string) string {
	if len(content) <= CommentContentMaxChars || utf8.RuneCountInString(content) <= CommentContentMaxChars {
		return content
	}
	keep := CommentContentMaxChars - utf8.RuneCountInString(commentTruncatedMarker)
	n := 0
	for i := range content {
		if n == keep {
			return content[:i] + commentTruncatedMarker
		}
		n++
	}
	return content
}

func checkGrandfathered(field string, max int, next, current string) error {
	// A string has at least one byte per code point, so this skips the count
	// for nearly every write.
	if len(next) <= max {
		return nil
	}
	n := utf8.RuneCountInString(next)
	if n <= max {
		return nil
	}
	if len(current) > max && utf8.RuneCountInString(current) >= n {
		return nil
	}
	return &TooLongError{Field: field, Max: max, Actual: n}
}
