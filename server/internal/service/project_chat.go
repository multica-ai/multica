package service

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// ProjectChat is a project as one person has it (MUL-12129): the lead, chat
// and check-in fields of Project are that person's own, whatever row they are
// stored on. The original chat of a project keeps its state on the project row;
// every other member's is on project_member_chat. Code that reads the fields
// works on Project and never needs to know which; writes go through the methods
// below, which reach the right row.
type ProjectChat struct {
	Project db.Project
	// member is the project_member_chat row that holds the state. Its UserID is
	// unset while the project row does, and it has no chat before the member's
	// first pick.
	member db.ProjectMemberChat
}

// withMemberChat replaces the personal fields of p with those of m. A zero m
// leaves a project its reader has not opened a chat in.
func withMemberChat(p db.Project, m db.ProjectMemberChat) db.Project {
	p.LeadAgentID = m.LeadAgentID
	p.ChatSessionID = m.ChatSessionID
	p.CheckinEnabled = m.CheckinEnabled
	p.CheckinIntervalSeconds = m.CheckinIntervalSeconds
	p.CheckinPausedReason = m.CheckinPausedReason
	p.CheckinLastCheckedAt = m.CheckinLastCheckedAt
	p.CheckinLastOutcome = m.CheckinLastOutcome
	p.CheckinLastNote = m.CheckinLastNote
	p.CheckinLastTaskID = m.CheckinLastTaskID
	p.CheckinLastSilentTaskID = m.CheckinLastSilentTaskID
	p.CheckinNextAt = m.CheckinNextAt
	p.CheckinLastActivityAt = m.CheckinLastActivityAt
	p.CheckinLastOverviewHash = m.CheckinLastOverviewHash
	p.CheckinLastResourcesHash = m.CheckinLastResourcesHash
	p.CheckinQuietHours = m.CheckinQuietHours
	p.CheckinInstructions = m.CheckinInstructions
	p.CheckinDailyTime = m.CheckinDailyTime
	// Marks a schedule on the project row that belongs to a withdrawn group
	// discussion; it says nothing about a member's own.
	p.ChannelCheckinUserID = pgtype.UUID{}
	return p
}

// WithoutProjectChat is p as somebody without a chat in it sees it.
func WithoutProjectChat(p db.Project) db.Project {
	return withMemberChat(p, db.ProjectMemberChat{})
}

// ProjectChatForUser resolves whose state p carries for userID. The project
// row serves the person who owns its chat, and whoever opens the first chat of
// a project that never had one. Hold the project row lock when writing.
func ProjectChatForUser(ctx context.Context, q *db.Queries, p db.Project, userID pgtype.UUID) (ProjectChat, error) {
	if !p.ChatSessionID.Valid {
		return ProjectChat{Project: p}, nil
	}
	session, err := q.GetChatSession(ctx, p.ChatSessionID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return ProjectChat{}, err
	}
	if err == nil && session.CreatorID == userID {
		return ProjectChat{Project: p}, nil
	}
	row, err := q.GetProjectMemberChat(ctx, db.GetProjectMemberChatParams{
		ProjectID: p.ID, UserID: userID, WorkspaceID: p.WorkspaceID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		row = db.ProjectMemberChat{UserID: userID}
	} else if err != nil {
		return ProjectChat{}, err
	}
	return ProjectChat{Project: withMemberChat(p, row), member: row}, nil
}

// ProjectChatForSession is p as the owner of session has it. For a session that
// is nobody's current chat in p, the fields simply do not match the session,
// which every caller already rejects.
func ProjectChatForSession(ctx context.Context, q *db.Queries, p db.Project, sessionID pgtype.UUID) (ProjectChat, error) {
	if p.ChatSessionID.Valid && p.ChatSessionID == sessionID {
		return ProjectChat{Project: p}, nil
	}
	row, err := q.GetProjectMemberChatBySession(ctx, db.GetProjectMemberChatBySessionParams{
		ChatSessionID: sessionID, WorkspaceID: p.WorkspaceID,
	})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && row.ProjectID != p.ID) {
		return ProjectChat{Project: p}, nil
	}
	if err != nil {
		return ProjectChat{}, err
	}
	return ProjectChat{Project: withMemberChat(p, row), member: row}, nil
}

// ProjectChatsForUser is ProjectChatForUser for a list. creators maps the chat
// session on each project row to its owner.
func ProjectChatsForUser(ctx context.Context, q *db.Queries, workspaceID, userID pgtype.UUID, projects []db.Project, creators map[pgtype.UUID]pgtype.UUID) ([]db.Project, error) {
	out := make([]db.Project, len(projects))
	var others []pgtype.UUID
	for i, p := range projects {
		out[i] = p
		if p.ChatSessionID.Valid && (!userID.Valid || creators[p.ChatSessionID] != userID) {
			out[i] = WithoutProjectChat(p)
			others = append(others, p.ID)
		}
	}
	if len(others) == 0 || !userID.Valid {
		return out, nil
	}
	rows, err := q.ListProjectMemberChatsForUser(ctx, db.ListProjectMemberChatsForUserParams{
		ProjectIds: others, UserID: userID, WorkspaceID: workspaceID,
	})
	if err != nil {
		return nil, err
	}
	byProject := make(map[pgtype.UUID]db.ProjectMemberChat, len(rows))
	for _, row := range rows {
		byProject[row.ProjectID] = row
	}
	for i, p := range projects {
		if row, ok := byProject[p.ID]; ok {
			out[i] = withMemberChat(p, row)
		}
	}
	return out, nil
}

// ProjectChatSessionIDs lists every member's current chat in p, in the order
// callers lock them.
func ProjectChatSessionIDs(ctx context.Context, q *db.Queries, p db.Project) ([]pgtype.UUID, error) {
	var ids []pgtype.UUID
	if p.ChatSessionID.Valid {
		ids = append(ids, p.ChatSessionID)
	}
	rows, err := q.ListProjectMemberChatsByProject(ctx, db.ListProjectMemberChatsByProjectParams{
		ProjectID: p.ID, WorkspaceID: p.WorkspaceID,
	})
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		ids = append(ids, row.ChatSessionID)
	}
	return ids, nil
}

// IsOriginal reports whether the state is the project's original chat rather
// than one a further member opened.
func (c *ProjectChat) IsOriginal() bool { return !c.member.UserID.Valid }

// Rebase puts the personal state on a project row that was written since.
func (c *ProjectChat) Rebase(p db.Project) {
	if !c.IsOriginal() {
		p = withMemberChat(p, c.member)
	}
	c.Project = p
}

func (c *ProjectChat) store(p db.Project, err error) error {
	if err == nil {
		c.Project = p
	}
	return err
}

func (c *ProjectChat) storeMember(row db.ProjectMemberChat, err error) error {
	if err == nil {
		c.member = row
		c.Rebase(c.Project)
	}
	return err
}

// SetLead binds the lead and chat. Both unset ends the chat and keeps its
// history for the next pick.
func (c *ProjectChat) SetLead(ctx context.Context, q *db.Queries, leadAgentID, chatSessionID pgtype.UUID) error {
	if c.IsOriginal() {
		return c.store(q.SetProjectLeadAgentAndChatSession(ctx, db.SetProjectLeadAgentAndChatSessionParams{
			ID: c.Project.ID, WorkspaceID: c.Project.WorkspaceID, LeadAgentID: leadAgentID, ChatSessionID: chatSessionID,
		}))
	}
	if chatSessionID.Valid {
		return c.storeMember(q.SaveProjectMemberChat(ctx, db.SaveProjectMemberChatParams{
			ProjectID: c.Project.ID, UserID: c.member.UserID, WorkspaceID: c.Project.WorkspaceID,
			LeadAgentID: leadAgentID, ChatSessionID: chatSessionID,
		}))
	}
	if !c.Project.ChatSessionID.Valid {
		return nil
	}
	return c.storeMember(q.ClearProjectMemberChatLead(ctx, db.ClearProjectMemberChatLeadParams{
		ProjectID: c.Project.ID, UserID: c.member.UserID,
	}))
}

// UpdateCheckinConfig saves the schedule. The project named by arg is ignored.
func (c *ProjectChat) UpdateCheckinConfig(ctx context.Context, q *db.Queries, arg db.UpdateProjectCheckinConfigParams) error {
	if c.IsOriginal() {
		arg.ID, arg.WorkspaceID = c.Project.ID, c.Project.WorkspaceID
		return c.store(q.UpdateProjectCheckinConfig(ctx, arg))
	}
	return c.storeMember(q.UpdateProjectMemberChatCheckinConfig(ctx, db.UpdateProjectMemberChatCheckinConfigParams{
		ProjectID: c.Project.ID, UserID: c.member.UserID,
		CheckinEnabled: arg.CheckinEnabled, CheckinIntervalSeconds: arg.CheckinIntervalSeconds,
		CheckinQuietHoursClear: arg.CheckinQuietHoursClear, CheckinQuietHours: arg.CheckinQuietHours,
		CheckinDailyTime: arg.CheckinDailyTime, CheckinPausedReason: arg.CheckinPausedReason,
		CheckinNextAt: arg.CheckinNextAt, CheckinLastActivityAt: arg.CheckinLastActivityAt,
	}))
}

func (c *ProjectChat) UpdateCheckinInstructions(ctx context.Context, q *db.Queries, text pgtype.Text) error {
	if c.IsOriginal() {
		return c.store(q.UpdateProjectCheckinInstructions(ctx, db.UpdateProjectCheckinInstructionsParams{
			ID: c.Project.ID, WorkspaceID: c.Project.WorkspaceID, CheckinInstructions: text,
		}))
	}
	return c.storeMember(q.UpdateProjectMemberChatCheckinInstructions(ctx, db.UpdateProjectMemberChatCheckinInstructionsParams{
		ProjectID: c.Project.ID, UserID: c.member.UserID, CheckinInstructions: text,
	}))
}

func (c *ProjectChat) recordCheckinResult(ctx context.Context, q *db.Queries, arg db.RecordProjectCheckinResultParams) error {
	if c.IsOriginal() {
		return c.store(q.RecordProjectCheckinResult(ctx, arg))
	}
	return c.storeMember(q.RecordProjectMemberChatCheckinResult(ctx, db.RecordProjectMemberChatCheckinResultParams{
		ProjectID: c.Project.ID, UserID: c.member.UserID,
		CheckinEnabled: arg.CheckinEnabled, CheckinPausedReason: arg.CheckinPausedReason,
		CheckinLastCheckedAt: arg.CheckinLastCheckedAt, CheckinLastOutcome: arg.CheckinLastOutcome,
		CheckinLastNote: arg.CheckinLastNote, CheckinLastTaskID: arg.CheckinLastTaskID, CheckinNextAt: arg.CheckinNextAt,
		CheckinLastOverviewHash: arg.CheckinLastOverviewHash, CheckinLastResourcesHash: arg.CheckinLastResourcesHash,
	}))
}

func (c *ProjectChat) recordCheckinSilent(ctx context.Context, q *db.Queries, note string, taskID pgtype.UUID) error {
	text := pgtype.Text{String: note, Valid: true}
	if c.IsOriginal() {
		return c.store(q.RecordProjectCheckinSilent(ctx, db.RecordProjectCheckinSilentParams{
			ID: c.Project.ID, WorkspaceID: c.Project.WorkspaceID, CheckinLastNote: text, CheckinLastSilentTaskID: taskID,
		}))
	}
	return c.storeMember(q.RecordProjectMemberChatCheckinSilent(ctx, db.RecordProjectMemberChatCheckinSilentParams{
		ProjectID: c.Project.ID, UserID: c.member.UserID, CheckinLastNote: text, CheckinLastSilentTaskID: taskID,
	}))
}

// TouchCheckinActivity refreshes the idle clock that pauses the check-in.
func (c *ProjectChat) TouchCheckinActivity(ctx context.Context, q *db.Queries) error {
	if c.IsOriginal() {
		return c.store(q.TouchProjectCheckinActivityByChatSession(ctx, db.TouchProjectCheckinActivityByChatSessionParams{
			WorkspaceID: c.Project.WorkspaceID, ChatSessionID: c.Project.ChatSessionID,
		}))
	}
	return c.storeMember(q.TouchProjectMemberChatCheckinActivity(ctx, db.TouchProjectMemberChatCheckinActivityParams{
		ChatSessionID: c.Project.ChatSessionID, WorkspaceID: c.Project.WorkspaceID,
	}))
}
