package slack

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/slack-go/slack"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// reactionBoard is what the people in one Slack channel see: which messages carry
// the bot's reaction. Every replica talks to the same one.
type reactionBoard struct {
	reacted map[string]bool // message ts
	// removals counts the calls; refuse makes the next ones fail.
	removals, refuse int
	// onAdd runs once Slack has the reaction and before the caller hears so.
	onAdd func()
}

func (c *reactionBoard) AddReactionContext(_ context.Context, _ string, item slack.ItemRef) error {
	if item.Channel != typingTestChannel {
		return slack.SlackErrorResponse{Err: "channel_not_found"}
	}
	c.reacted[item.Timestamp] = true
	if c.onAdd != nil {
		c.onAdd()
	}
	return nil
}

func (c *reactionBoard) RemoveReactionContext(_ context.Context, _ string, item slack.ItemRef) error {
	c.removals++
	if c.refuse > 0 {
		c.refuse--
		return errors.New("ratelimited")
	}
	if item.Channel != typingTestChannel {
		return slack.SlackErrorResponse{Err: "channel_not_found"}
	}
	if !c.reacted[item.Timestamp] {
		return slack.SlackErrorResponse{Err: "no_reaction"}
	}
	delete(c.reacted, item.Timestamp)
	return nil
}

func (c *reactionBoard) want(t *testing.T, when string, ts ...string) {
	t.Helper()
	ok := len(c.reacted) == len(ts)
	for _, s := range ts {
		ok = ok && c.reacted[s]
	}
	if !ok {
		t.Fatalf("%s: reactions on %v, want them on %v", when, c.reacted, ts)
	}
}

type typingReplicasFixture struct {
	*testutil.Fixture
	q                                        *db.Queries
	channel                                  *reactionBoard
	inst                                     db.ChannelInstallation
	agentID, runtimeID, sessionID, bindingID string
	messages                                 int
}

const typingTestChannel = "C_REPLICAS_TEST"

func newTypingReplicasFixture(t *testing.T) *typingReplicasFixture {
	t.Helper()
	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		t.Skip("DATABASE_URL not set")
	}
	pool, err := pgxpool.New(context.Background(), databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	f := &typingReplicasFixture{
		Fixture: testutil.New(pool, "", ""), q: db.New(pool),
		channel: &reactionBoard{reacted: map[string]bool{}},
	}
	suffix := fmt.Sprint(time.Now().UnixNano())
	f.UserID = f.User(t, "Reaction replicas test", "reaction-replicas-"+suffix+"@example.test")
	f.WorkspaceID = f.Workspace(t, "Reaction replicas test", "reaction-replicas-"+suffix)
	f.Member(t, f.WorkspaceID, f.UserID, "owner")
	f.runtimeID = f.Runtime(t, "Reaction replicas test")
	f.agentID = f.Agent(t, "Reaction replicas test", f.runtimeID)
	f.sessionID = f.ChatSession(t, f.agentID)
	installationID := f.Insert(t, "channel_installation", testutil.Cols{
		"workspace_id": f.WorkspaceID, "agent_id": f.agentID, "channel_type": "slack",
		"installer_user_id": f.UserID, "config": slackInstallConfigJSON(), "status": "active",
	})
	f.bindingID = f.Insert(t, "channel_chat_session_binding", testutil.Cols{
		"chat_session_id": f.sessionID, "installation_id": installationID, "channel_type": "slack",
		"channel_chat_id": typingTestChannel, "chat_type": "group",
	})
	f.inst, err = f.q.GetChannelInstallation(context.Background(), db.GetChannelInstallationParams{
		ID: util.MustParseUUID(installationID), ChannelType: "slack",
	})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// replica is one server process: its own event bus and its own memory.
func (f *typingReplicasFixture) replica() (*TypingIndicatorManager, *events.Bus) {
	m := NewTypingIndicatorManager(f.q, nil, nil)
	m.newAPI = func(credentials) reactionAPI { return f.channel }
	bus := events.New()
	m.Register(bus)
	return m, bus
}

// input stores a message from Slack and returns its row id and Slack ts.
func (f *typingReplicasFixture) input(t *testing.T, over ...testutil.Cols) (pgtype.UUID, string) {
	t.Helper()
	cols := testutil.Cols{"chat_session_id": f.sessionID, "role": "user", "content": "hi", "channel_ingested": true}
	for _, o := range over {
		for k, v := range o {
			cols[k] = v
		}
	}
	f.messages++
	return util.MustParseUUID(f.Insert(t, "chat_message", cols)), fmt.Sprintf("%d.%06d", time.Now().Unix(), f.messages)
}

// run stores a run of the session that works on the given inputs, and answers
// the message at triggerTS.
func (f *typingReplicasFixture) run(t *testing.T, triggerTS string, inputs ...pgtype.UUID) string {
	t.Helper()
	taskID := f.Task(t, f.agentID, testutil.Cols{
		"chat_session_id": f.sessionID, "status": "running", "runtime_id": f.runtimeID,
	})
	f.InsertNoID(t, "channel_task_delivery", testutil.Cols{
		"task_id": taskID, "binding_id": f.bindingID, "installation_id": f.inst.ID, "channel_type": "slack",
		// A channel conversation is keyed by thread; the real channel is in the config.
		"channel_chat_id": typingTestChannel + ":" + triggerTS, "config": `{"channel_id":"` + typingTestChannel + `"}`,
		"chat_type": "group", "channel_message_id": triggerTS, "route_revision": 1,
	}, "task_id=$1", taskID)
	for _, id := range inputs {
		f.Exec(t, "UPDATE chat_message SET task_id=$1 WHERE id=$2", taskID, id)
	}
	return taskID
}

// end finishes the run and reports it on one replica's bus, as the replica that
// took the daemon's request does.
func (f *typingReplicasFixture) end(t *testing.T, bus *events.Bus, taskID, status, event string) {
	t.Helper()
	f.Exec(t, "UPDATE agent_task_queue SET status=$1 WHERE id=$2", status, taskID)
	bus.Publish(events.Event{
		Type: event, TaskID: taskID, ChatSessionID: f.sessionID,
		Payload: map[string]any{"task_id": taskID, "chat_session_id": f.sessionID, "status": status},
	})
}

// The daemon's reports go to any replica, so the one that ends the run is often
// not the one that added the reaction.
func TestTypingIndicator_RunEndsOnAnotherReplica(t *testing.T) {
	for event, status := range map[string]string{
		protocol.EventChatDone:      "completed",
		protocol.EventTaskFailed:    "failed",
		protocol.EventTaskCancelled: "cancelled",
	} {
		t.Run(event, func(t *testing.T) {
			f, ctx := newTypingReplicasFixture(t), context.Background()
			a, _ := f.replica()
			_, busB := f.replica()
			first, firstTS := f.input(t)
			last, lastTS := f.input(t)
			a.Add(ctx, f.inst, util.MustParseUUID(f.sessionID), first, typingTestChannel, firstTS)
			a.Add(ctx, f.inst, util.MustParseUUID(f.sessionID), last, typingTestChannel, lastTS)
			taskID := f.run(t, lastTS, first, last)

			a.reconcile(ctx)
			f.channel.want(t, "while the run works", firstTS, lastTS)

			f.end(t, busB, taskID, status, event)
			f.channel.want(t, "when the other replica hears the end", firstTS)

			a.reconcile(ctx)
			f.channel.want(t, "after the adding replica's next look")
			calls := f.channel.removals
			a.reconcile(ctx)
			if f.channel.removals != calls {
				t.Fatal("a removed reaction is still being removed")
			}
		})
	}
}

func TestTypingIndicator_RunEndsAfterRestart(t *testing.T) {
	f, ctx := newTypingReplicasFixture(t), context.Background()
	before, _ := f.replica()
	input, ts := f.input(t)
	before.Add(ctx, f.inst, util.MustParseUUID(f.sessionID), input, typingTestChannel, ts)
	taskID := f.run(t, ts, input)

	_, bus := f.replica()
	f.end(t, bus, taskID, "completed", protocol.EventChatDone)
	f.channel.want(t, "after the end")
}

// The Router adds on a goroutine of its own, so a short run can end before Slack
// has answered the add.
func TestTypingIndicator_RunEndsWhileTheReactionIsBeingAdded(t *testing.T) {
	f, ctx := newTypingReplicasFixture(t), context.Background()
	m, bus := f.replica()
	first, firstTS := f.input(t)
	_, lastTS := f.input(t)
	taskID := f.run(t, lastTS, first)
	f.channel.onAdd = func() { f.end(t, bus, taskID, "completed", protocol.EventChatDone) }
	m.Add(ctx, f.inst, util.MustParseUUID(f.sessionID), first, typingTestChannel, firstTS)
	f.channel.want(t, "when the add returns", firstTS)

	m.reconcile(ctx)
	f.channel.want(t, "after the next look")
}

func TestTypingIndicator_RefusedRemovalIsTriedAgain(t *testing.T) {
	for _, tc := range []struct {
		name          string
		refuse, calls int
		left          bool
	}{
		{"Slack recovers", 1, 2, false},
		{"Slack never does", 100, typingRemoveAttempts, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, ctx := newTypingReplicasFixture(t), context.Background()
			m, bus := f.replica()
			input, ts := f.input(t)
			m.Add(ctx, f.inst, util.MustParseUUID(f.sessionID), input, typingTestChannel, ts)
			taskID := f.run(t, ts, input)
			f.channel.refuse = tc.refuse
			f.end(t, bus, taskID, "completed", protocol.EventChatDone)
			for range typingRemoveAttempts + 3 {
				m.reconcile(ctx)
			}
			if f.channel.removals != tc.calls {
				t.Fatalf("asked Slack %d times, want %d", f.channel.removals, tc.calls)
			}
			if f.channel.reacted[ts] != tc.left {
				t.Fatalf("reaction left = %v, want %v", f.channel.reacted[ts], tc.left)
			}
		})
	}
}

// A run started from Multica in a chat that began in Slack has no message there.
func TestTypingIndicator_RunWithoutASlackMessage(t *testing.T) {
	f := newTypingReplicasFixture(t)
	_, bus := f.replica()
	taskID := f.Task(t, f.agentID, testutil.Cols{
		"chat_session_id": f.sessionID, "status": "running", "runtime_id": f.runtimeID,
	})
	f.end(t, bus, taskID, "completed", protocol.EventChatDone)
	if f.channel.removals != 0 {
		t.Fatalf("asked Slack %d times, want none", f.channel.removals)
	}
}

func TestListEndedChannelInputs(t *testing.T) {
	f, ctx := newTypingReplicasFixture(t), context.Background()
	task := func(status string, over ...testutil.Cols) testutil.Cols {
		cols := testutil.Cols{"chat_session_id": f.sessionID, "status": status, "runtime_id": f.runtimeID}
		for _, o := range over {
			for k, v := range o {
				cols[k] = v
			}
		}
		return testutil.Cols{"task_id": f.Task(t, f.agentID, cols)}
	}
	retried := task("failed")
	task("queued", testutil.Cols{"chat_input_task_id": retried["task_id"]})
	retriedOut := task("failed")
	task("failed", testutil.Cols{"chat_input_task_id": retriedOut["task_id"]})
	archived := f.ChatSession(t, f.agentID, testutil.Cols{"status": "archived"})
	old := time.Now().Add(-3 * time.Minute)

	for _, tc := range []struct {
		name  string
		input testutil.Cols
		ended bool
	}{
		{"no run yet", nil, false},
		{"no run after two minutes", testutil.Cols{"created_at": old}, true},
		{"settled without a run", testutil.Cols{"channel_typing_settled": true}, true},
		{"queued", task("queued"), false},
		{"dispatched", task("dispatched"), false},
		{"running", task("running"), false},
		{"waiting for its directory", task("waiting_local_directory"), false},
		{"deferred", task("deferred"), false},
		{"completed", task("completed"), true},
		{"failed", task("failed"), true},
		{"cancelled", task("cancelled"), true},
		{"failed and queued again", retried, false},
		{"failed twice", retriedOut, true},
		{"session archived", testutil.Cols{"chat_session_id": archived}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id, _ := f.input(t, tc.input)
			ended, err := f.q.ListEndedChannelInputs(ctx, []pgtype.UUID{id})
			if err != nil {
				t.Fatal(err)
			}
			if (len(ended) == 1) != tc.ended {
				t.Fatalf("ended = %v, want %v", len(ended) == 1, tc.ended)
			}
		})
	}
	if ended, err := f.q.ListEndedChannelInputs(ctx, []pgtype.UUID{uid(8)}); err != nil || len(ended) != 1 {
		t.Fatalf("a deleted message must count as ended: %v, %v", ended, err)
	}
}
