package email

import (
	"fmt"
	"html"
	"net/url"
	"strings"
)

// RenderInput is the structured input to email rendering.
type RenderInput struct {
	NotifType  string // matches notif_type written by notification_listeners.go
	IssueTitle string
	IssueID    string
	// DocID and DocThreadID locate a doc notification, which has no issue.
	DocID         string
	DocThreadID   string
	WorkspaceSlug string
}

// RenderOutput is the rendered email pair.
type RenderOutput struct {
	Subject string
	Text    string
	HTML    string
}

// Renderer turns inbox notification metadata into a sendable email.
// It does not localize: emails are English-only in phase 1 because i18n
// would require knowing the recipient's locale (which we don't propagate on
// EventInboxNew today). Future work: read the recipient's user.locale.
type Renderer struct {
	baseURL string // FRONTEND_ORIGIN, trimmed of trailing slash; "" → no deep link
}

func NewRenderer(baseURL string) *Renderer {
	return &Renderer{baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/")}
}

func (r *Renderer) Render(in RenderInput) RenderOutput {
	verb := actionVerb(in.NotifType)
	link, linkLabel := r.issueURL(in.WorkspaceSlug, in.IssueID), "View issue"
	if in.IssueID == "" && in.DocID != "" {
		link, linkLabel = r.docURL(in.WorkspaceSlug, in.DocID, in.DocThreadID), "View doc"
	}
	titleSafe := html.EscapeString(in.IssueTitle)

	subject := fmt.Sprintf("[Multica] %s: %s", verb, in.IssueTitle)

	text := fmt.Sprintf("%s on \"%s\".", verb, in.IssueTitle)
	if link != "" {
		text += "\n\n" + linkLabel + ": " + link
	}
	text += "\n\n— Multica\n(You're receiving this because email notifications are enabled in your workspace settings.)\n"

	htmlBody := fmt.Sprintf(`<!doctype html>
<html><body style="font-family:-apple-system,Segoe UI,sans-serif;color:#111">
<p>%s on &ldquo;%s&rdquo;.</p>`, html.EscapeString(verb), titleSafe)
	if link != "" {
		htmlBody += fmt.Sprintf(`<p><a href="%s">%s</a></p>`, html.EscapeString(link), linkLabel)
	}
	htmlBody += `<hr style="border:none;border-top:1px solid #eee;margin:24px 0">
<p style="font-size:12px;color:#666">You're receiving this because email notifications are enabled in your workspace settings.</p>
</body></html>`

	return RenderOutput{Subject: subject, Text: text, HTML: htmlBody}
}

func (r *Renderer) issueURL(slug, issueID string) string {
	if r.baseURL == "" || slug == "" || issueID == "" {
		return ""
	}
	return r.baseURL + "/" + slug + "/issues/" + issueID
}

// docURL matches the inbox's "Open doc" link: the doc, scrolled to the
// discussion when there is one.
func (r *Renderer) docURL(slug, docID, threadID string) string {
	if r.baseURL == "" || slug == "" || docID == "" {
		return ""
	}
	u := r.baseURL + "/" + slug + "/docs/" + url.PathEscape(docID)
	if threadID != "" {
		u += "?thread=" + url.QueryEscape(threadID)
	}
	return u
}

func actionVerb(notifType string) string {
	switch notifType {
	case "issue_created":
		return "New issue"
	case "issue_assigned":
		return "You were assigned"
	case "unassigned":
		return "You were unassigned"
	case "assignee_changed":
		return "Assignee changed"
	case "status_changed":
		return "Status changed"
	case "new_comment":
		return "New comment"
	case "mentioned":
		return "You were mentioned"
	case "priority_changed":
		return "Priority changed"
	case "start_date_changed":
		return "Start date changed"
	case "due_date_changed":
		return "Due date changed"
	case "task_completed":
		return "Agent task completed"
	case "task_failed":
		return "Agent task failed"
	case "agent_blocked":
		return "Agent blocked"
	case "agent_completed":
		return "Agent completed"
	case "agent_question":
		return "Agent asked a question"
	case "question_follow_up":
		return "Question to follow up"
	case "issue_subscribed":
		return "Subscribed"
	case "review_requested":
		return "Review requested"
	case "reaction_added":
		return "Reacted"
	case "quick_create_done":
		return "Created with agent"
	case "quick_create_failed":
		return "Create with agent failed"
	case "quick_create_unconfirmed":
		return "Create with agent unconfirmed"
	case "autopilot_paused":
		return "Autopilot paused"
	case "autopilot_quota_exceeded":
		return "Autopilot run limit reached"
	case "storage_quota_exceeded":
		return "Attachment storage limit reached"
	case "children_done":
		return "Sub-issues finished"
	case "app_action_requested":
		return "Needs your confirmation"
	case "app_action_reminder":
		return "Confirmation expiring soon"
	case "app_connect_requested":
		return "Connect an app"
	case "run_verification_required":
		return "Two-step verification needed"
	case "run_verification_expired":
		return "Run cancelled: not verified in time"
	case "instruction_change_requested":
		return "Confirm new instructions"
	case "app_action_result":
		return "App action result"
	case "project_owner_joined":
		return "Owner joined project"
	case "app_tool_calls_quota_exceeded":
		return "App call limit reached"
	case "issue_snoozed":
		return "Snooze reminder"
	case "doc_comment":
		return "New comment on a doc"
	case "doc_mentioned":
		return "Mentioned in a doc"
	case "blockers_done":
		return "Waiting tasks ended"
	default:
		return "Update"
	}
}
