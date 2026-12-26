package main

import (
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/inbox"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// A and B both run, and the member follows A's handoff live. They send B a
// message, and A's handoff becomes its request's result after that message was
// saved. The message was not about the result, so the result stays new whichever
// comes first, clearing the member's inbox or A finishing. A later message
// deals with it.
func TestRequestReports_HandoffBecomesResultAroundAReply(t *testing.T) {
	for _, tc := range []struct {
		name, autoArchive string
		during            bool
	}{
		{"during dispatch, notifications kept", "muted", true},
		{"during dispatch, notifications archived", "all", true},
		{"after dispatch, notifications kept", "muted", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newRequestFixture(t, nil)
			me := testUserID
			fx.f.Exec(t, `UPDATE agent_runtime SET provider = 'codex' WHERE id = $1`, fx.onlineRuntime)
			addTestSubscriber(t, fx.issueID, "member", me, "manual")
			setNotificationPref(t, me, inbox.SquadHandoffsPref, "all")
			setNotificationPref(t, me, inbox.AutoArchiveAgentTriggerPref, tc.autoArchive)
			ask, runs := fx.ask(t, me, "", fx.workerA)
			_, others := fx.ask(t, me, "", fx.workerB)
			report := fx.say(t, fx.workerA, runs[0], ask, "finished")
			fx.f.Exec(t, `INSERT INTO task_supplement_capability (task_id, workspace_id, issue_id, capability) VALUES ($1, $2, $3, $4)`,
				others[0], testWorkspaceID, fx.issueID, protocol.DaemonCapabilityTaskSupplementV1)
			fx.f.Cleanup(t, `DELETE FROM task_supplement_capability WHERE task_id = $1`, others[0])
			fx.f.Cleanup(t, `DELETE FROM task_supplement WHERE task_id = $1`, others[0])

			// The comment is committed before this event, and the member's inbox
			// is cleared after it.
			var finished atomic.Bool
			finish := func() {
				if finished.CompareAndSwap(false, true) {
					fx.complete(t, fx.workerA, runs[0])
				}
			}
			if tc.during {
				fx.bus.Subscribe(protocol.EventCommentCreated, func(e events.Event) {
					if e.ActorID == me {
						finish()
					}
				})
			}
			h := handler.New(db.New(testPool), testPool, nil, fx.bus, nil, nil, nil, nil, handler.Config{})
			reply := func() {
				t.Helper()
				r := testutil.WithURLParams(testutil.JSONRequest(http.MethodPost, "/supplements", map[string]any{
					"client_request_id": uuid.NewString(), "content": "please continue",
				}), "id", fx.issueID, "taskId", others[0])
				r.Header.Set("X-User-ID", me)
				r.Header.Set("X-Workspace-ID", testWorkspaceID)
				testutil.Call(t, h.CreateTaskSupplement, r).Want(http.StatusCreated)
			}
			state := func() (isResult, read, archived, settled bool) {
				t.Helper()
				if err := testPool.QueryRow(t.Context(), `
					SELECT COALESCE(details->>'squad_result' = 'true', false), read, archived, settled_at IS NOT NULL
					FROM inbox_item WHERE recipient_id = $1 AND issue_id = $2 AND details->>'comment_id' = $3`,
					me, fx.issueID, report).Scan(&isResult, &read, &archived, &settled); err != nil {
					t.Fatalf("read the report's row: %v", err)
				}
				return
			}

			reply()
			finish()
			if isResult, read, archived, settled := state(); !isResult || read || archived || settled {
				t.Fatalf("result=%v read=%v archived=%v settled=%v, want an unread result that is neither", isResult, read, archived, settled)
			}

			reply()
			_, _, archived, settled := state()
			if wantArchived := tc.autoArchive == "all"; archived != wantArchived || settled == wantArchived {
				t.Fatalf("after a later reply archived=%v settled=%v, want archived=%v", archived, settled, wantArchived)
			}
		})
	}
}
