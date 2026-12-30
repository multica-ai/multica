package service

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/featureflag"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// A daemon can poll as soon as Commit returns, even if the client disconnects
// before the server gets to publish the issue or wake the runtime.
func TestCreateIssueCommitsInitialAssignment(t *testing.T) {
	for _, kind := range []string{"agent", "squad"} {
		t.Run(kind, func(t *testing.T) {
			ctx := t.Context()
			pool := newResolveOriginatorPool(t)
			q := db.New(pool)
			ws, user, agent, _ := seedAttributionFixture(t, pool)
			fx := testutil.New(pool, ws, user)
			target := agent
			if kind == "squad" {
				target = fx.Squad(t, "First run", agent)
			}
			file := fx.Insert(t, "attachment", testutil.Cols{
				"workspace_id": ws, "uploader_type": "member", "uploader_id": user, "filename": "input.txt",
				"url": "local://input.txt", "content_type": "text/plain", "size_bytes": 5,
			})
			bus := events.New()
			wakeup := &stubWakeup{}
			tasks := NewTaskService(q, pool, nil, bus, wakeup)
			var eventsSeen []string
			bus.SubscribeAll(func(e events.Event) { eventsSeen = append(eventsSeen, e.Type) })
			request, cancel := context.WithCancel(ctx)
			defer cancel()
			var taskID pgtype.UUID
			starter := &afterCommitTxStarter{pool: pool, afterCommit: func() {
				cancel()
				if len(eventsSeen) != 0 || len(wakeup.calls) != 0 {
					t.Fatalf("effects before commit returned: %v %v", eventsSeen, wakeup.calls)
				}
				var linked bool
				if err := pool.QueryRow(ctx, `
					SELECT q.id, a.issue_id IS NOT NULL
					FROM issue i
					LEFT JOIN agent_task_queue q ON q.issue_id = i.id AND q.agent_id = $2 AND q.status = 'queued'
					LEFT JOIN attachment a ON a.issue_id = i.id AND a.id = $3
					WHERE i.workspace_id = $1 AND i.title = 'Start on create'`, ws, agent, file).Scan(&taskID, &linked); err != nil {
					t.Fatal(err)
				}
				if !taskID.Valid || !linked {
					t.Fatalf("issue committed with queued task %v and linked input %t", taskID, linked)
				}
			}}
			issues := NewIssueService(q, starter, bus, nil, tasks)
			result, err := issues.Create(request, IssueCreateParams{
				WorkspaceID:   util.MustParseUUID(ws),
				Title:         "Start on create",
				Status:        "todo",
				Priority:      "medium",
				CreatorType:   "member",
				CreatorID:     util.MustParseUUID(user),
				AssigneeType:  pgtype.Text{String: kind, Valid: true},
				AssigneeID:    util.MustParseUUID(target),
				AttachmentIDs: []pgtype.UUID{util.MustParseUUID(file)},
			}, IssueCreateOpts{})
			if err != nil {
				t.Fatal(err)
			}
			if !taskID.Valid || result.AssignedTaskID != taskID {
				t.Fatalf("returned task %v, want committed task %v", result.AssignedTaskID, taskID)
			}
			if len(eventsSeen) != 2 || eventsSeen[0] != protocol.EventIssueCreated || eventsSeen[1] != protocol.EventTaskQueued {
				t.Fatalf("events = %v, want issue:created then task:queued", eventsSeen)
			}
			if len(wakeup.calls) != 1 || wakeup.calls[0].taskID != util.UUIDToString(taskID) {
				t.Fatalf("wakeups = %v, want one for %s", wakeup.calls, taskID)
			}
		})
	}
}

// The daemon must see the parent run's attribution, usage squad and request
// evidence together on the child, even if it wins the race with notification.
func TestCreateIssueCommitsDelegatedAssignmentEvidence(t *testing.T) {
	ctx := t.Context()
	pool := newResolveOriginatorPool(t)
	q := db.New(pool)
	ws, user, agent, _ := seedAttributionFixture(t, pool)
	fx := testutil.New(pool, ws, user)
	runtime := fx.Runtime(t, "delegate")
	first := fx.Agent(t, "first agent", runtime)
	squad := fx.Squad(t, "team", first)
	uid := util.MustParseUUID(user)
	provider := featureflag.NewStaticProvider()
	provider.Set(featureflags.TwoFactorRuns, featureflag.Rule{Default: true})
	bus := events.New()
	tasks := NewTaskService(q, pool, nil, bus)
	tasks.FeatureFlags = featureflag.NewService(provider)
	issues := NewIssueService(q, pool, bus, nil, tasks)
	session := middleware.WithPrincipal(ctx, middleware.Principal{
		CredentialType: middleware.CredentialSessionCookie, UserID: user, Client: auth.SessionClientLogin,
	})
	parent, err := issues.Create(session, IssueCreateParams{
		WorkspaceID: util.MustParseUUID(ws), Title: "Delegate to a team", Status: "todo", Priority: "medium",
		CreatorType: "member", CreatorID: uid,
		AssigneeType: pgtype.Text{String: "squad", Valid: true}, AssigneeID: util.MustParseUUID(squad),
	}, IssueCreateOpts{})
	if err != nil {
		t.Fatal(err)
	}
	origin := parent.AssignedTaskID

	starter := &afterCommitTxStarter{pool: pool, afterCommit: func() {
		var id pgtype.UUID
		if err := pool.QueryRow(ctx, `
			SELECT id FROM agent_task_queue
			WHERE agent_id = $1 AND delegated_from_task_id = $2 AND usage_squad_id = $3
			  AND originator_user_id = $4 AND originator_source = 'delegation'`, agent, origin, squad, uid).Scan(&id); err != nil {
			t.Fatal(err)
		}
		asked, err := q.RunWasRequestedBy(ctx, db.RunWasRequestedByParams{TaskID: id, UserID: uid})
		if err != nil || !asked {
			t.Fatalf("delegated task has request marker at commit = %v, %v", asked, err)
		}
	}}
	issues.TxStarter = starter
	_, err = issues.Create(ctx, IssueCreateParams{
		WorkspaceID: util.MustParseUUID(ws), Title: "Delegate at create", Status: "todo", Priority: "medium",
		ParentIssueID: parent.Issue.ID,
		CreatorType:   "agent", CreatorID: util.MustParseUUID(first),
		OriginType: pgtype.Text{String: "agent_create", Valid: true}, OriginID: origin,
		AssigneeType: pgtype.Text{String: "agent", Valid: true}, AssigneeID: util.MustParseUUID(agent),
	}, IssueCreateOpts{})
	if err != nil {
		t.Fatal(err)
	}
}

// A leader rotation or agent archive must happen before we choose the route
// or after the initial run commits. Try both writes from a second connection.
func TestCreateIssueKeepsSquadRouteThroughCommit(t *testing.T) {
	ctx := t.Context()
	pool := newResolveOriginatorPool(t)
	q := db.New(pool)
	ws, user, agent, _ := seedAttributionFixture(t, pool)
	fx := testutil.New(pool, ws, user)
	squad := fx.Squad(t, "Team", agent)
	next := fx.Agent(t, "Next", fx.Runtime(t, "Another runtime"))

	bus := events.New()
	hold := heldCommit{pool, make(chan uint32), make(chan struct{})}
	issues := NewIssueService(q, hold, bus, nil, NewTaskService(q, pool, nil, bus))
	done := make(chan error, 1)
	go func() {
		_, err := issues.Create(ctx, IssueCreateParams{
			WorkspaceID: util.MustParseUUID(ws), Title: "Hold the route", Status: "todo", Priority: "medium",
			CreatorType: "member", CreatorID: util.MustParseUUID(user),
			AssigneeType: pgtype.Text{String: "squad", Valid: true}, AssigneeID: util.MustParseUUID(squad),
		}, IssueCreateOpts{})
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("create did not reach commit: %v", err)
	case <-hold.ready:
	}
	rotated, rotateErr := pool.Exec(ctx, `
		UPDATE squad SET leader_id = $2
		WHERE id IN (SELECT id FROM squad WHERE id = $1 FOR NO KEY UPDATE SKIP LOCKED)`, squad, next)
	archived, archiveErr := pool.Exec(ctx, `
		UPDATE agent SET archived_at = now()
		WHERE id IN (SELECT id FROM agent WHERE id = $1 FOR NO KEY UPDATE SKIP LOCKED)`, agent)
	close(hold.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if rotateErr != nil || archiveErr != nil || rotated.RowsAffected() != 0 || archived.RowsAffected() != 0 {
		t.Fatalf("assignment changed before commit: rotation %v (%v), archive %v (%v)", rotated, rotateErr, archived, archiveErr)
	}
}
