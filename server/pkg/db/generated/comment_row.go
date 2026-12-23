package db

// Comment converts the sqlc row returned by the CTE-backed create query into
// the canonical model used by comment rendering and task side effects. The
// row's IssueRevision remains available separately for owner-cache coherence.
func (r CreateCommentRow) Comment() Comment {
	return Comment{
		ID:                      r.ID,
		IssueID:                 r.IssueID,
		AuthorType:              r.AuthorType,
		AuthorID:                r.AuthorID,
		Content:                 r.Content,
		Type:                    r.Type,
		CreatedAt:               r.CreatedAt,
		UpdatedAt:               r.UpdatedAt,
		ParentID:                r.ParentID,
		WorkspaceID:             r.WorkspaceID,
		ResolvedAt:              r.ResolvedAt,
		ResolvedByType:          r.ResolvedByType,
		ResolvedByID:            r.ResolvedByID,
		PinnedAt:                r.PinnedAt,
		PinnedByType:            r.PinnedByType,
		PinnedByID:              r.PinnedByID,
		SourceTaskID:            r.SourceTaskID,
		QuickActionID:           r.QuickActionID,
		ViaPluginID:             r.ViaPluginID,
		ActorSource:             r.ActorSource,
		ActorSourceLabel:        r.ActorSourceLabel,
		Revision:                r.Revision,
		DeletedAt:               r.DeletedAt,
		SuppressedAgentIds:      r.SuppressedAgentIds,
		Question:                r.Question,
		QuestionAnswer:          r.QuestionAnswer,
		QuestionAnsweredAt:      r.QuestionAnsweredAt,
		QuestionAnswerCommentID: r.QuestionAnswerCommentID,
		ReplyActions:            r.ReplyActions,
		FreshSession:            r.FreshSession,
	}
}

// Comment converts the sqlc row returned by the CTE-backed update query into
// the canonical model. IssueRevision is aggregate-owner metadata and remains
// available on the row for response/event cache reconciliation.
func (r UpdateCommentRow) Comment() Comment {
	return Comment{
		ID:                      r.ID,
		IssueID:                 r.IssueID,
		AuthorType:              r.AuthorType,
		AuthorID:                r.AuthorID,
		Content:                 r.Content,
		Type:                    r.Type,
		CreatedAt:               r.CreatedAt,
		UpdatedAt:               r.UpdatedAt,
		ParentID:                r.ParentID,
		WorkspaceID:             r.WorkspaceID,
		ResolvedAt:              r.ResolvedAt,
		ResolvedByType:          r.ResolvedByType,
		ResolvedByID:            r.ResolvedByID,
		PinnedAt:                r.PinnedAt,
		PinnedByType:            r.PinnedByType,
		PinnedByID:              r.PinnedByID,
		SourceTaskID:            r.SourceTaskID,
		QuickActionID:           r.QuickActionID,
		ViaPluginID:             r.ViaPluginID,
		ActorSource:             r.ActorSource,
		ActorSourceLabel:        r.ActorSourceLabel,
		Revision:                r.Revision,
		DeletedAt:               r.DeletedAt,
		Question:                r.Question,
		QuestionAnswer:          r.QuestionAnswer,
		QuestionAnsweredAt:      r.QuestionAnsweredAt,
		QuestionAnswerCommentID: r.QuestionAnswerCommentID,
		ReplyActions:            r.ReplyActions,
		FreshSession:            r.FreshSession,
	}
}

// Comment converts the sqlc row returned by RewriteComment into the canonical
// model, preserving structured question/answer fields alongside updated text.
func (r RewriteCommentRow) Comment() Comment {
	return Comment{
		ID:                      r.ID,
		IssueID:                 r.IssueID,
		AuthorType:              r.AuthorType,
		AuthorID:                r.AuthorID,
		Content:                 r.Content,
		Type:                    r.Type,
		CreatedAt:               r.CreatedAt,
		UpdatedAt:               r.UpdatedAt,
		ParentID:                r.ParentID,
		WorkspaceID:             r.WorkspaceID,
		ResolvedAt:              r.ResolvedAt,
		ResolvedByType:          r.ResolvedByType,
		ResolvedByID:            r.ResolvedByID,
		PinnedAt:                r.PinnedAt,
		PinnedByType:            r.PinnedByType,
		PinnedByID:              r.PinnedByID,
		SourceTaskID:            r.SourceTaskID,
		QuickActionID:           r.QuickActionID,
		ViaPluginID:             r.ViaPluginID,
		ActorSource:             r.ActorSource,
		ActorSourceLabel:        r.ActorSourceLabel,
		Revision:                r.Revision,
		DeletedAt:               r.DeletedAt,
		Question:                r.Question,
		QuestionAnswer:          r.QuestionAnswer,
		QuestionAnsweredAt:      r.QuestionAnsweredAt,
		QuestionAnswerCommentID: r.QuestionAnswerCommentID,
		ReplyActions:            r.ReplyActions,
		FreshSession:            r.FreshSession,
	}
}
