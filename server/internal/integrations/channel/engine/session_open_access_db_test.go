package engine

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func pendingOpenAccess(contexts []PendingContext, revision int64) bool {
	for _, pending := range contexts {
		if pending.Revision == revision {
			return pending.OpenAccess
		}
	}
	return false
}

// TestChatSessionPersistsOpenAccessWithContextGeneration pins the durable half
// of the group open-access flag: it is snapshotted with the context
// generation, so a debounce window re-armed after a crash still knows a
// stranger started it, and a later task on that generation - the one a chat
// wakeup created during it inherits - reports the same verdict.
func TestChatSessionPersistsOpenAccessWithContextGeneration(t *testing.T) {
	pool := sessionPersistenceTestDB(t)
	f := seedSessionPersistenceFixture(t, pool)
	q := db.New(pool)
	session := NewChatSession(q, pool, channel.TypeFeishu, SessionTitles{})
	tasks := service.NewTaskService(q, pool, nil, events.New())
	ctx := context.Background()
	chatSession := db.ChatSession{ID: f.sessionID, WorkspaceID: f.workspaceID, AgentID: f.agentID}

	appended, err := session.AppendUserMessage(ctx, AppendInput{
		SessionID: f.sessionID, Sender: f.userID, InstallationID: f.installationID,
		Body: "hello", MessageID: "om-open-1", SenderChannelID: "ou_stranger",
		OpenAccess: true,
	})
	if err != nil {
		t.Fatalf("append open-access message: %v", err)
	}
	if !pendingOpenAccess(appended.PendingContexts, appended.ContextRevision) {
		t.Fatalf("pending contexts = %+v, want open access on revision %d", appended.PendingContexts, appended.ContextRevision)
	}

	task, err := tasks.EnqueueChannelChatTask(ctx, chatSession, f.userID, false,
		appended.ContextRevision, appended.BindingID, appended.RouteRevision,
		service.ChatTaskEnqueueOptions{WithoutInitiatorApps: true})
	if err != nil {
		t.Fatalf("enqueue open-access chat task: %v", err)
	}
	if len(task.RuntimeMcpOverlay) != 0 || len(task.RuntimeConnectedApps) != 0 {
		t.Fatalf("open-access task carries connected apps: overlay=%s apps=%s", task.RuntimeMcpOverlay, task.RuntimeConnectedApps)
	}
	open, err := q.IsChannelChatTaskOpenAccess(ctx, task.ID)
	if err != nil {
		t.Fatalf("IsChannelChatTaskOpenAccess: %v", err)
	}
	if !open {
		t.Fatal("a task on an open-access generation must report open access")
	}

	// The same session's next generation belongs to a member who typed in the
	// group: their turn is an ordinary one.
	fresh, err := session.AppendUserMessage(ctx, AppendInput{
		SessionID: f.sessionID, Sender: f.userID, InstallationID: f.installationID,
		Body: "my turn", MessageID: "om-member-1", SenderChannelID: "ou_member",
		ForceFresh: true,
	})
	if err != nil {
		t.Fatalf("append member message: %v", err)
	}
	if fresh.ContextRevision == appended.ContextRevision {
		t.Fatalf("member turn stayed on revision %d, want a new generation", fresh.ContextRevision)
	}
	if pendingOpenAccess(fresh.PendingContexts, fresh.ContextRevision) {
		t.Fatalf("pending contexts = %+v, want no open access on revision %d", fresh.PendingContexts, fresh.ContextRevision)
	}
	memberTask, err := tasks.EnqueueChannelChatTask(ctx, chatSession, f.userID, false,
		fresh.ContextRevision, fresh.BindingID, fresh.RouteRevision,
		service.ChatTaskEnqueueOptions{})
	if err != nil {
		t.Fatalf("enqueue member chat task: %v", err)
	}
	open, err = q.IsChannelChatTaskOpenAccess(ctx, memberTask.ID)
	if err != nil {
		t.Fatalf("IsChannelChatTaskOpenAccess (member): %v", err)
	}
	if open {
		t.Fatal("a member's turn must not report open access")
	}

	// A task that is not a channel chat task is nobody's open-access turn.
	unknown := pgtype.UUID{Bytes: [16]byte{9, 9, 9}, Valid: true}
	if _, err := q.IsChannelChatTaskOpenAccess(ctx, unknown); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("unknown task err = %v, want pgx.ErrNoRows", err)
	}
}
