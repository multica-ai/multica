// Package jira is the first-class Jira Cloud integration: workspace-scoped
// API-token auth and a minimal REST client used for credential validation and
// pull-based Sync now. Unlike the vcs package there is no multi-provider
// registry — Jira is a single provider — so the package exports the pieces
// directly.
//
// This slice is inbound pull-sync only. Inbound webhooks, outbound status
// sync, and OAuth are out of scope (see multica-ai/multica#1634).
//
// Secrets (the API token) are stored encrypted with MULTICA_JIRA_SECRET_KEY,
// mirroring MULTICA_VCS_SECRET_KEY.
package jira

import (
	"encoding/json"
	"strings"
)

// IssueEvent is the normalized shape used by the sync path (pulled via
// SearchIssues, or enriched via GetIssue). Description is flattened to plain
// text (Jira Cloud may deliver ADF).
type IssueEvent struct {
	IssueID     string // Jira's numeric issue id, e.g. "10042"
	IssueKey    string // e.g. "PROJ-7"
	Summary     string
	Description string
	Status      string // raw Jira status name, e.g. "In Progress"
	Priority    string // raw Jira priority name, e.g. "High"
}

// DescriptionText flattens a Jira description field to plain text. Jira
// Server/DC (REST v2) sends a plain string; Jira Cloud (REST v3) sends an
// Atlassian Document Format tree. Anything unparseable yields "".
func DescriptionText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var node adfNode
	if err := json.Unmarshal(raw, &node); err != nil {
		return ""
	}
	var b strings.Builder
	node.writeText(&b)
	return strings.TrimSpace(b.String())
}

type adfNode struct {
	Type    string    `json:"type"`
	Text    string    `json:"text"`
	Content []adfNode `json:"content"`
}

func (n adfNode) writeText(b *strings.Builder) {
	if n.Type == "text" && n.Text != "" {
		b.WriteString(n.Text)
	}
	for i, c := range n.Content {
		if i > 0 && c.isBlock() {
			b.WriteString("\n")
		}
		c.writeText(b)
	}
}

func (n adfNode) isBlock() bool {
	switch n.Type {
	case "paragraph", "heading", "bulletList", "orderedList", "listItem",
		"blockquote", "codeBlock", "rule", "table", "tableRow", "tableCell":
		return true
	}
	return false
}

// NormalizeBaseURL trims whitespace and any trailing slash so stored base
// URLs are stable regardless of input. Mirrors vcs.NormalizeInstanceURL.
func NormalizeBaseURL(raw string) string {
	return strings.TrimRight(strings.TrimSpace(raw), "/")
}

// BrowseURL builds the human-facing issue URL for a Cloud/DC site.
func BrowseURL(baseURL, issueKey string) string {
	base := NormalizeBaseURL(baseURL)
	if base == "" || issueKey == "" {
		return ""
	}
	return base + "/browse/" + issueKey
}
