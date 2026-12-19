package publicmcp

import "github.com/multica-ai/multica/server/internal/auth"

// Public MCP tool names (14 semantic tools).
const (
	toolListWorkspaces      = "list_workspaces"
	toolSearch              = "search"
	toolGetProjectContext   = "get_project_context"
	toolListIssues          = "list_issues"
	toolGetIssue            = "get_issue"
	toolListDocs            = "list_docs"
	toolGetDoc              = "get_doc"
	toolListAgentsAndSquads = "list_agents_and_squads"
	toolListMembers         = "list_members"
	toolCreateIssue         = "create_issue"
	toolUpdateIssue         = "update_issue"
	toolAddComment          = "add_comment"
	toolCreateDoc           = "create_doc"
	toolEditDoc             = "edit_doc"
)

type toolSpec struct {
	name       string
	write      bool
	definition map[string]any
}

var (
	allToolSpecs []toolSpec
	toolIndex    map[string]toolSpec
)

func init() {
	strProp := func(desc string) map[string]any {
		return map[string]any{"type": "string", "description": desc}
	}
	intProp := func(desc string) map[string]any {
		return map[string]any{"type": "integer", "description": desc}
	}
	boolProp := func(desc string) map[string]any {
		return map[string]any{"type": "boolean", "description": desc}
	}
	strArrayProp := func(desc string) map[string]any {
		return map[string]any{
			"type":        "array",
			"description": desc,
			"items":       map[string]any{"type": "string"},
		}
	}
	textEditsProp := func(desc string) map[string]any {
		return map[string]any{
			"type":        "array",
			"description": desc,
			"items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"old_text": map[string]any{"type": "string", "description": "Exact text to find."},
					"new_text": map[string]any{"type": "string", "description": "Replacement text."},
				},
				"required": []string{"old_text", "new_text"},
			},
		}
	}
	wsProp := strProp("Workspace slug or UUID (optional when the connection or token pins one).")

	readAnnotations := map[string]any{
		"readOnlyHint":    true,
		"destructiveHint": false,
		"idempotentHint":  true,
		"openWorldHint":   false,
	}
	writeAnnotations := func(idempotent bool) map[string]any {
		return map[string]any{
			"readOnlyHint":    false,
			"destructiveHint": false,
			"idempotentHint":  idempotent,
			"openWorldHint":   false,
		}
	}

	allToolSpecs = []toolSpec{
		{
			name:  toolListWorkspaces,
			write: false,
			definition: map[string]any{
				"name":        toolListWorkspaces,
				"description": "List the Multica workspaces accessible with the current token.",
				"annotations": readAnnotations,
				"inputSchema": map[string]any{
					"type":       "object",
					"properties": map[string]any{},
				},
			},
		},
		{
			name:  toolSearch,
			write: false,
			definition: map[string]any{
				"name":        toolSearch,
				"description": "Search issues, docs, and projects; returns compact matches with web links.",
				"annotations": readAnnotations,
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"workspace":      wsProp,
						"query":          strProp("Keywords, phrase, or issue identifier (e.g. MUL-123)."),
						"types":          strArrayProp("Entity types: issues, docs, projects (default all)."),
						"include_closed": boolProp("Include done/cancelled issues (default false)."),
						"limit":          intProp("Max results per type (default 10, max 25)."),
					},
					"required": []string{"query"},
				},
			},
		},
		{
			name:  toolGetProjectContext,
			write: false,
			definition: map[string]any{
				"name":        toolGetProjectContext,
				"description": "Get a project snapshot: details, resources, linked docs, and active issues.",
				"annotations": readAnnotations,
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"workspace":             wsProp,
						"project":               strProp("Project UUID or name."),
						"include_closed_issues": boolProp("Include completed/cancelled issues (default false)."),
						"max_issues":            intProp("Max project issues (default 25, max 50)."),
					},
					"required": []string{"project"},
				},
			},
		},
		{
			name:  toolListIssues,
			write: false,
			definition: map[string]any{
				"name":        toolListIssues,
				"description": "List issues with optional project/status/priority/assignee filters.",
				"annotations": readAnnotations,
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"workspace":   wsProp,
						"project_id":  strProp("Project UUID."),
						"status":      strProp("Comma-separated status keys."),
						"priority":    strProp("Comma-separated priorities."),
						"assignee_id": strProp("Assignee UUID (members: user_id; agents/squads: id)."),
						"open_only":   boolProp("Non-closed issues only."),
						"limit":       intProp("Page size (default 25, max 50)."),
						"offset":      intProp("Offset (default 0)."),
					},
				},
			},
		},
		{
			name:  toolGetIssue,
			write: false,
			definition: map[string]any{
				"name":        toolGetIssue,
				"description": "Read an issue by identifier (e.g. MUL-123) or UUID with pinned comments and thread summaries/replies. Long results page newest-first: pass next_cursor/pinned_next_cursor as cursor (same thread_id) for older pages. Cut text can be read via content_of + offset; field reads return digest to pass on later parts. If revision changes, reread from offset 0.",
				"annotations": readAnnotations,
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"workspace":        wsProp,
						"issue":            strProp("Issue identifier or UUID."),
						"include_comments": boolProp("Include comments (default true)."),
						"thread_id":        strProp("Root comment UUID to expand instead of summaries."),
						"comment_limit":    intProp("Replies per page (default 20, max 50)."),
						"cursor":           strProp("next_cursor/pinned_next_cursor from a previous call."),
						"content_of":       strProp("Text to read in parts: \"description\", omitted field name, or comment id."),
						"offset":           intProp("Byte offset for content_of (default 0)."),
						"digest":           strProp("Digest from first part; required with offset for issue fields."),
					},
					"required": []string{"issue"},
				},
			},
		},
		{
			name:  toolListDocs,
			write: false,
			definition: map[string]any{
				"name":        toolListDocs,
				"description": "List workspace and personal docs and folders; long lists page via offset from next_offset with the same scope.",
				"annotations": readAnnotations,
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"workspace": wsProp,
						"scope":     strProp("all (default), workspace, or private."),
						"offset":    intProp("next_offset from a previous call."),
					},
				},
			},
		},
		{
			name:  toolGetDoc,
			write: false,
			definition: map[string]any{
				"name":        toolGetDoc,
				"description": "Read a doc's Markdown, metadata and revision; long docs page via offset from next_offset. If revision changes, reread from the start.",
				"annotations": readAnnotations,
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"workspace": wsProp,
						"doc_id":    strProp("Doc UUID."),
						"offset":    intProp("next_offset from a previous call."),
					},
					"required": []string{"doc_id"},
				},
			},
		},
		{
			name:  toolListAgentsAndSquads,
			write: false,
			definition: map[string]any{
				"name":        toolListAgentsAndSquads,
				"description": "List agents and squads you are allowed to view or assign work to in this workspace.",
				"annotations": readAnnotations,
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"workspace": wsProp,
					},
				},
			},
		},
		{
			name:  toolListMembers,
			write: false,
			definition: map[string]any{
				"name":        toolListMembers,
				"description": "List visible workspace members and identify the current user. Use user_id for assignee_id (assignee_type: member) or mentions [@Name](mention://member/<user_id>).",
				"annotations": readAnnotations,
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"workspace": wsProp,
						"query":     strProp("Name/email substring."),
						"limit":     intProp("Max members (default 50, max 100)."),
					},
				},
			},
		},
		{
			name:  toolCreateIssue,
			write: true,
			definition: map[string]any{
				"name":        toolCreateIssue,
				"description": "Create a Multica issue; assigning an agent/squad with an active status dispatches work.",
				"annotations": writeAnnotations(false),
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"workspace":       wsProp,
						"title":           strProp("Title."),
						"description":     strProp("Markdown description."),
						"status":          strProp("Status key (default workspace default)."),
						"priority":        strProp("urgent/high/medium/low/none."),
						"project_id":      strProp("Project UUID."),
						"parent_issue_id": strProp("Parent issue UUID."),
						"assignee_type":   strProp("member, agent, or squad (required with assignee_id)."),
						"assignee_id":     strProp("Assignee UUID (members: user_id; agents/squads: id)."),
						"start_date":      strProp("Start date YYYY-MM-DD."),
						"due_date":        strProp("Due date YYYY-MM-DD."),
					},
					"required": []string{"title"},
				},
			},
		},
		{
			name:  toolUpdateIssue,
			write: true,
			definition: map[string]any{
				"name":        toolUpdateIssue,
				"description": "Update issue fields (status, assignee, title, priority, project, dates, description) or apply description_edits.",
				"annotations": writeAnnotations(true),
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"workspace":                 wsProp,
						"issue":                     strProp("Issue identifier (e.g. MUL-123) or UUID."),
						"title":                     strProp("New issue title."),
						"status":                    strProp("New status key."),
						"priority":                  strProp("Priority (urgent/high/medium/low/none)."),
						"project_id":                strProp("Project UUID (empty clears)."),
						"parent_issue_id":           strProp("Parent issue UUID (empty clears)."),
						"assignee_type":             strProp("member, agent, or squad (empty unassigns)."),
						"assignee_id":               strProp("Assignee UUID (members: user_id; agents/squads: id; empty unassigns)."),
						"due_date":                  map[string]any{"type": []string{"string", "null"}, "description": "Due date YYYY-MM-DD (empty/null clears)."},
						"start_date":                map[string]any{"type": []string{"string", "null"}, "description": "Start date YYYY-MM-DD (empty/null clears)."},
						"description":               strProp("Full replacement Markdown (prefer description_edits)."),
						"description_base_revision": intProp("description_revision read from get_issue when replacing description."),
						"description_edits":         textEditsProp("Find-and-replace edits (safe for concurrent edits)."),
						"expected_revision":         intProp("Optimistic-lock revision from get_issue."),
					},
					"required": []string{"issue"},
				},
			},
		},
		{
			name:  toolAddComment,
			write: true,
			definition: map[string]any{
				"name":        toolAddComment,
				"description": "Post an issue comment (top-level or thread reply). [@Name](mention://agent/<id>) triggers agents; mention://member notifies members.",
				"annotations": writeAnnotations(false),
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"workspace":         wsProp,
						"issue":             strProp("Issue identifier (e.g. MUL-123) or UUID."),
						"content":           strProp("Markdown body."),
						"parent_comment_id": strProp("Parent comment UUID for a thread reply."),
						"idempotency_key":   strProp("Idempotency key for safe retries."),
					},
					"required": []string{"issue", "content"},
				},
			},
		},
		{
			name:  toolCreateDoc,
			write: true,
			definition: map[string]any{
				"name":        toolCreateDoc,
				"description": "Create a workspace knowledge-base doc.",
				"annotations": writeAnnotations(false),
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"workspace":  wsProp,
						"title":      strProp("Title."),
						"content":    strProp("Markdown content."),
						"folder_id":  strProp("Folder UUID."),
						"visibility": strProp("workspace (default) or private."),
						"message":    strProp("Version history message."),
					},
					"required": []string{"title"},
				},
			},
		},
		{
			name:  toolEditDoc,
			write: true,
			definition: map[string]any{
				"name":        toolEditDoc,
				"description": "Edit a doc via find-and-replace edits (preferred during live collaboration) or a base_revision-checked full update.",
				"annotations": writeAnnotations(true),
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"workspace":     wsProp,
						"doc_id":        strProp("Doc UUID."),
						"edits":         textEditsProp("Find-and-replace edits."),
						"title":         strProp("Title (with base_revision; not with edits)."),
						"content":       strProp("Full Markdown (requires base_revision; not with edits)."),
						"base_revision": intProp("Revision from get_doc; required for title/content."),
						"message":       strProp("Optional version history message explaining the edit."),
					},
					"required": []string{"doc_id"},
				},
			},
		},
	}

	toolIndex = make(map[string]toolSpec, len(allToolSpecs))
	for _, spec := range allToolSpecs {
		toolIndex[spec.name] = spec
	}
}

func lookupTool(name string) (toolSpec, bool) {
	spec, ok := toolIndex[name]
	return spec, ok
}

func toolsForScopes(scopes []string) []map[string]any {
	allowWrite := auth.PATAllowsMCPWrite(scopes)
	out := make([]map[string]any, 0, len(allToolSpecs))
	for _, spec := range allToolSpecs {
		if spec.write && !allowWrite {
			continue
		}
		out = append(out, spec.definition)
	}
	return out
}
