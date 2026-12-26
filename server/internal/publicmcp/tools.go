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
	wsProp := strProp("Workspace slug or UUID. Optional when connected to /w/{slug}/mcp, using a workspace-scoped token, or when you belong to a single workspace.")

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
				"description": "Search across Multica issues, docs, and projects in one call. Returns compact matches with web deep links. comments_incomplete=true means issue comments were not fully searched in time: issues then lists title and description matches only, so one that matches in a comment may be missing.",
				"annotations": readAnnotations,
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"workspace":      wsProp,
						"query":          strProp("Search keywords, phrase, or issue identifier (e.g. MUL-123)."),
						"types":          strArrayProp("Optional subset of entity types to search: issues, docs, projects. Defaults to all three."),
						"include_closed": boolProp("Include done/cancelled issues in search results (default false)."),
						"limit":          intProp("Max results per entity type (default 10, max 25)."),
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
				"description": "Fetch an aggregated snapshot of a Multica project: project details, resources, linked docs, and active issues summary.",
				"annotations": readAnnotations,
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"workspace":             wsProp,
						"project":               strProp("Project UUID or name (case-insensitive match)."),
						"include_closed_issues": boolProp("Include completed/cancelled issues (default false)."),
						"max_issues":            intProp("Maximum number of project issues to return (default 25, max 50)."),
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
				"description": "List issues in a workspace with optional filters by project, status, priority, or assignee.",
				"annotations": readAnnotations,
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"workspace":   wsProp,
						"project_id":  strProp("Filter by project UUID."),
						"status":      strProp("Comma-separated status keys (e.g. todo,in_progress,in_review)."),
						"priority":    strProp("Comma-separated priorities (urgent,high,medium,low,none)."),
						"assignee_id": strProp("Filter by assignee UUID. For members, use user_id from list_members; for agents or squads, use id from list_agents_and_squads."),
						"open_only":   boolProp("Only return non-closed issues (default false)."),
						"limit":       intProp("Page size (default 25, max 50)."),
						"offset":      intProp("Pagination offset (default 0)."),
					},
				},
			},
		},
		{
			name:  toolGetIssue,
			write: false,
			definition: map[string]any{
				"name":        toolGetIssue,
				"description": "Read a Multica issue by identifier (e.g. MUL-123) or UUID, including pinned comments and comment thread summaries or an expanded thread. A long discussion comes back in pages, newest first: when next_cursor is present, call again with it as cursor (and the same thread_id) for older threads or replies; when pinned_next_cursor is present, call with it as cursor for older pinned comments. Pages after the first carry only the list they continue. A text cut to fit has a <field>_next_offset (description_next_offset, content_next_offset), and issue fields too large to include are named in omitted_issue_fields: call with content_of (\"description\", the field name, or the comment id) and offset for the text. If the revision changes between parts, the text was edited: read it again from offset 0. A field read also returns a digest: pass it as digest with every later part; the call fails if the field changed, and then read it again from offset 0.",
				"annotations": readAnnotations,
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"workspace":        wsProp,
						"issue":            strProp("Issue identifier (e.g. MUL-123) or UUID."),
						"include_comments": boolProp("Include comment summaries or expanded thread (default true)."),
						"thread_id":        strProp("Optional root comment UUID to expand that specific thread instead of root summaries."),
						"comment_limit":    intProp("Replies read per page when expanding a thread (default 20, max 50)."),
						"cursor":           strProp("next_cursor or pinned_next_cursor from a previous get_issue call, to read older threads, replies, or pinned comments."),
						"content_of":       strProp("Read one text in parts instead of the issue: \"description\", a field named in omitted_issue_fields, or a comment id."),
						"offset":           intProp("Byte offset to read content_of from: a <field>_next_offset or next_offset from a previous call (default 0)."),
						"digest":           strProp("digest from the first part of a field read, required with an offset when content_of names an issue field."),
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
				"description": "List workspace and personal docs and folders. A long list comes back in pages: when next_offset is present, call again with it as offset and the same scope for the rest; docs added or removed in between can be skipped or repeated.",
				"annotations": readAnnotations,
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"workspace": wsProp,
						"scope":     strProp("Visibility filter: all (default), workspace, or private."),
						"offset":    intProp("next_offset from a previous list_docs call, to list the rest of the docs."),
					},
				},
			},
		},
		{
			name:  toolGetDoc,
			write: false,
			definition: map[string]any{
				"name":        toolGetDoc,
				"description": "Read a Multica doc's Markdown content, metadata, and current revision. A long doc comes back in parts: when next_offset is present, call again with it as offset for the rest. If the revision changes between parts, the doc was edited: discard the parts and read again from the start.",
				"annotations": readAnnotations,
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"workspace": wsProp,
						"doc_id":    strProp("Doc UUID."),
						"offset":    intProp("next_offset from a previous get_doc call, to read the rest of a long doc."),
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
				"description": "List visible workspace members and identify the current user. Use a member's user_id to assign issues (assignee_type: member with assignee_id), filter list_issues (assignee_id), or mention people in comments ([@Name](mention://member/<user_id>)).",
				"annotations": readAnnotations,
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"workspace": wsProp,
						"query":     strProp("Optional case-insensitive substring match against a member's name or email."),
						"limit":     intProp("Maximum number of members to return (default 50, max 100)."),
					},
				},
			},
		},
		{
			name:  toolCreateIssue,
			write: true,
			definition: map[string]any{
				"name":        toolCreateIssue,
				"description": "Create a new Multica issue. Assigning an agent or squad (with an active status such as todo) dispatches work to Multica.",
				"annotations": writeAnnotations(false),
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"workspace":       wsProp,
						"title":           strProp("Issue title."),
						"description":     strProp("Markdown issue description."),
						"status":          strProp("Status key (e.g. backlog, todo, in_progress). Defaults to workspace default."),
						"priority":        strProp("Priority: urgent, high, medium, low, or none."),
						"project_id":      strProp("Optional project UUID."),
						"parent_issue_id": strProp("Optional parent issue UUID."),
						"stage":           intProp("Optional stage (1 or higher) under the parent issue. Later stages wait for all earlier ones."),
						"blocked_by":      strArrayProp("Optional UUIDs of issues that must finish before this one starts."),
						"assignee_type":   strProp("Assignee kind: member, agent, or squad (required when assignee_id is set)."),
						"assignee_id":     strProp("Assignee UUID: user_id from list_members for members, or id from list_agents_and_squads for agents and squads."),
						"start_date":      strProp("Optional start date in YYYY-MM-DD format."),
						"due_date":        strProp("Optional due date in YYYY-MM-DD format."),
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
				"description": "Update an existing issue's fields (status, assignee, title, priority, project, stage, blockers, start date, due date, description) or apply targeted find-and-replace description_edits.",
				"annotations": writeAnnotations(true),
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"workspace":                 wsProp,
						"issue":                     strProp("Issue identifier (e.g. MUL-123) or UUID."),
						"title":                     strProp("New issue title."),
						"status":                    strProp("New status key."),
						"priority":                  strProp("New priority (urgent, high, medium, low, none)."),
						"project_id":                strProp("Project UUID (pass empty string to clear)."),
						"parent_issue_id":           strProp("Parent issue UUID (pass empty string to clear)."),
						"stage":                     map[string]any{"type": []string{"integer", "null"}, "description": "Stage (1 or higher) under the parent issue; later stages wait for all earlier ones (pass null to clear)."},
						"blocked_by":                strArrayProp("UUIDs of issues to add as blockers; existing blockers are kept."),
						"remove_blocked_by":         strArrayProp("UUIDs of blockers to remove. Waits that come from stages follow stage and parent_issue_id instead."),
						"assignee_type":             strProp("Assignee kind: member, agent, or squad (pass empty string to unassign)."),
						"assignee_id":               strProp("Assignee UUID: user_id from list_members for members, or id from list_agents_and_squads for agents and squads. Pass empty string to unassign."),
						"due_date":                  map[string]any{"type": []string{"string", "null"}, "description": "Due date in YYYY-MM-DD format (pass empty string or null to clear)."},
						"start_date":                map[string]any{"type": []string{"string", "null"}, "description": "Start date in YYYY-MM-DD format (pass empty string or null to clear)."},
						"description":               strProp("Full replacement Markdown description (prefer description_edits for partial edits)."),
						"description_base_revision": intProp("description_revision read from get_issue when replacing description."),
						"description_edits":         textEditsProp("Targeted find-and-replace edits to apply to the description safely during concurrent editing."),
						"expected_revision":         intProp("Optional optimistic-lock revision from get_issue."),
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
				"description": "Post a comment to a Multica issue (top-level or replying in a thread via parent_comment_id). Mentions like [@Name](mention://agent/<id>) trigger agents, and [@Name](mention://member/<user_id>) notify workspace members.",
				"annotations": writeAnnotations(false),
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"workspace":         wsProp,
						"issue":             strProp("Issue identifier (e.g. MUL-123) or UUID."),
						"content":           strProp("Markdown comment body."),
						"parent_comment_id": strProp("Optional parent comment UUID to reply inside an existing thread."),
						"idempotency_key":   strProp("Optional unique key to make retries safe without posting duplicate comments."),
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
				"description": "Create a new Multica doc in the workspace knowledge base.",
				"annotations": writeAnnotations(false),
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"workspace":  wsProp,
						"title":      strProp("Doc title."),
						"content":    strProp("Markdown content."),
						"folder_id":  strProp("Optional destination folder UUID."),
						"visibility": strProp("Visibility: workspace (default) or private."),
						"message":    strProp("Optional version history commit message."),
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
				"description": "Safely edit an existing Multica doc using either find-and-replace edits (preferred during live collaboration) or a base_revision-checked full update.",
				"annotations": writeAnnotations(true),
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"workspace":     wsProp,
						"doc_id":        strProp("Doc UUID."),
						"edits":         textEditsProp("Find-and-replace edits to apply safely to the current doc content."),
						"title":         strProp("Updated title (used with base_revision; cannot be combined with edits)."),
						"content":       strProp("Full replacement Markdown content (requires base_revision from get_doc; cannot be combined with edits)."),
						"base_revision": intProp("Current revision from get_doc; required when updating title/content without edits."),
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
