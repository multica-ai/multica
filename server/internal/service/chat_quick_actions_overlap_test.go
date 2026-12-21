package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Both turns are complete. Only their detached suggestion passes are running.
type quickActionsOverlapDB struct {
	noRowsDBTX
	latest    db.AgentTaskQueue
	messageID pgtype.UUID
}

func (d quickActionsOverlapDB) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return &sliceRows{}, nil
}

func (d quickActionsOverlapDB) QueryRow(_ context.Context, query string, args ...any) pgx.Row {
	switch {
	case strings.Contains(query, "GetChatMessageByTaskAssistant"):
		if args[0] != d.latest.ID {
			return quickActionsTarget{testUUID(4), args[0].(pgtype.UUID)}
		}
		return quickActionsTarget{d.messageID, d.latest.ID}
	case strings.Contains(query, "GetLatestAssistantChatMessageForSession"):
		return quickActionsTarget{d.messageID, d.latest.ID}
	case strings.Contains(query, "HasActiveChatTaskForSession"):
		return inactiveChatTask{}
	case strings.Contains(query, "GetAgentTask"):
		return &mockRow{task: &d.latest}
	default:
		return noRow{}
	}
}

type quickActionsTarget struct{ messageID, taskID pgtype.UUID }

func (row quickActionsTarget) Scan(dest ...any) error {
	*dest[0].(*pgtype.UUID) = row.messageID
	*dest[3].(*string) = "Assistant reply"
	*dest[4].(*pgtype.UUID) = row.taskID
	*dest[8].(*string) = protocol.ChatMessageKindMessage
	return nil
}

type inactiveChatTask struct{}

func (inactiveChatTask) Scan(dest ...any) error {
	*dest[0].(*bool) = false
	return nil
}

type heldQuickActionsLLM struct {
	calls   atomic.Int32
	release [2]chan struct{}
}

func (*heldQuickActionsLLM) Enabled() bool { return true }

func (m *heldQuickActionsLLM) GenerateJSON(_ context.Context, _, _, _ string, _ float64, _ int64) (string, error) {
	if i := m.calls.Add(1) - 1; i < 2 {
		<-m.release[i]
	}
	return `{"actions":[]}`, nil
}

func TestChatQuickActionsRefreshWaitsForAllSessionPasses(t *testing.T) {
	for _, tc := range []struct {
		name           string
		finishFirst    int
		duplicateOlder bool
	}{
		{"older finishes first", 0, false},
		{"newer finishes first", 1, false},
		{"duplicate older trigger while newer is running", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				session := db.ChatSession{ID: testUUID(1)}
				older := db.AgentTaskQueue{ID: testUUID(2), ChatSessionID: session.ID}
				newer := db.AgentTaskQueue{ID: testUUID(3), ChatSessionID: session.ID}
				store := quickActionsOverlapDB{latest: newer, messageID: testUUID(5)}
				model := &heldQuickActionsLLM{release: [2]chan struct{}{make(chan struct{}), make(chan struct{})}}
				service := &TaskService{Queries: db.New(store), QuickActions: model}
				finish := [2]func(){
					sync.OnceFunc(func() { close(model.release[0]) }),
					sync.OnceFunc(func() { close(model.release[1]) }),
				}
				defer finish[0]()
				defer finish[1]()

				service.GenerateChatQuickActionsAsync(older, ChatQuickActionsAutomatic)
				synctest.Wait()
				service.GenerateChatQuickActionsAsync(newer, ChatQuickActionsAutomatic)
				if tc.duplicateOlder {
					service.GenerateChatQuickActionsAsync(older, ChatQuickActionsAutomatic)
				}
				synctest.Wait()
				if got := model.calls.Load(); got != 2 {
					t.Fatalf("got %d model calls, want one per turn", got)
				}

				finish[tc.finishFirst]()
				synctest.Wait()
				_, _, err := service.RegenerateChatQuickActions(t.Context(), session, store.messageID)
				if !errors.Is(err, ErrChatQuickActionsBusy) {
					t.Errorf("refresh with one pass still running returned %v, want ErrChatQuickActionsBusy", err)
				}

				finish[1-tc.finishFirst]()
				synctest.Wait()
				id, task, err := service.RegenerateChatQuickActions(t.Context(), session, store.messageID)
				if err != nil || id != store.messageID || task.ID != newer.ID {
					t.Fatalf("refresh after both passes finished: message %v, task %v, error %v", id, task.ID, err)
				}
			})
		})
	}
}
