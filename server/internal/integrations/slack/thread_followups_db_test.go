package slack

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/slack-go/slack/slackevents"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Exercise the Socket Mode dispatcher, identity and permission checks, durable
// chat route and task queue. No outbound Slack client or runtime is connected.
func TestSlackThreadFollowUps(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("requires migrated PostgreSQL")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	f := testutil.New(pool, "", "")
	tag := uuid.NewString()[:10]
	f.UserID = f.User(t, "Owner", tag+"@example.com")
	f.WorkspaceID = f.Workspace(t, "Thread replies", "thread-"+tag)
	f.Member(t, f.WorkspaceID, f.UserID, "owner")
	agent := f.Agent(t, "bot", f.Runtime(t, "local"))
	app := "A" + tag
	inst := f.Insert(t, "channel_installation", testutil.Cols{
		"workspace_id": f.WorkspaceID, "agent_id": agent, "installer_user_id": f.UserID,
		"channel_type": "slack", "status": "active", "installed_at": time.Now().Add(-time.Hour),
		"config": fmt.Sprintf(`{"team_id":"T1","app_id":%q,"bot_user_id":"UBOT","thread_follow_ups":true}`, app),
	})
	f.Insert(t, "channel_user_binding", testutil.Cols{
		"workspace_id": f.WorkspaceID, "installation_id": inst, "multica_user_id": f.UserID,
		"channel_type": "slack", "channel_user_id": "UALICE", "bound_at": time.Now().Add(-time.Hour),
	})
	queries := db.New(pool)
	connect := func(afterLookup func()) *slackChannel {
		tasks := &service.TaskService{Queries: queries, TxStarter: pool, Bus: events.New()}
		router := engine.NewRouter(nil, tasks, queries, engine.RouterConfig{})
		set := NewSlackResolverSet(queries, pool, nil, nil, nil)
		if afterLookup != nil {
			resolve := set.GroupFollowUp
			set.GroupFollowUp = func(ctx context.Context, inst engine.ResolvedInstallation, msg channel.InboundMessage) (pgtype.UUID, error) {
				id, err := resolve(ctx, inst, msg)
				if id.Valid {
					afterLookup()
				}
				return id, err
			}
		}
		router.Register(TypeSlack, set)
		return &slackChannel{appID: app, botUserID: "UBOT", handler: router.Handle}
	}
	socket := connect(nil)
	send := func(inner any) error {
		e := eventsAPI(inner)
		e.APIAppID = app
		return socket.dispatchEventsAPI(ctx, e, compileMentionRe("UBOT"))
	}
	prefix := time.Now().Unix() - 10
	ts := func(n int) string { return fmt.Sprintf("%d.%06d", prefix, n) }
	reply := func(n int, text string) *slackevents.MessageEvent {
		return &slackevents.MessageEvent{User: "UALICE", Channel: "C1", ChannelType: "channel", ThreadTimeStamp: ts(1), TimeStamp: ts(n), Text: text}
	}
	check := func(t *testing.T, want int) {
		t.Helper()
		var messages, chats int
		f.QueryRow(t, `SELECT count(*),count(DISTINCT s.id) FROM chat_session s
            JOIN chat_message m ON m.chat_session_id=s.id WHERE s.agent_id=$1 AND m.role='user'`, agent).Scan(&messages, &chats)
		if messages != want || chats != 1 {
			t.Fatalf("got %d messages in %d chats, want %d messages in the original chat", messages, chats, want)
		}
	}
	mustSend := func(t *testing.T, inner any) {
		t.Helper()
		if err := send(inner); err != nil {
			t.Fatal(err)
		}
	}
	// The app_mention and message pair share a single claim. A reconnect
	// reconstructs both the adapter and the router from scratch.
	mustSend(t, &slackevents.AppMentionEvent{User: "UALICE", Channel: "C1", Text: "<@UBOT> first", TimeStamp: ts(1)})
	mustSend(t, reply(1, "<@UBOT> first"))
	check(t, 1)
	socket = connect(nil)
	mustSend(t, reply(2, "second"))
	check(t, 2)
	if got := f.Count(t, `SELECT count(*) FROM channel_task_delivery
        WHERE installation_id=$1 AND channel_thread_id=$2 AND channel_message_id=$3`, inst, ts(1), ts(2)); got != 1 {
		t.Fatalf("follow-up task deliveries to the original thread = %d", got)
	}

	t.Run("duplicate deliveries race", func(t *testing.T) {
		results := make(chan error, 4)
		for range cap(results) {
			go func() { results <- send(reply(3, "third")) }()
		}
		for range cap(results) {
			if err := <-results; err != nil {
				t.Error(err)
			}
		}
		check(t, 3)
	})

	for i, tc := range []struct {
		name   string
		mutate func(*slackevents.MessageEvent)
	}{
		{"parent", func(m *slackevents.MessageEvent) { m.ThreadTimeStamp = "" }},
		{"other thread", func(m *slackevents.MessageEvent) { m.ThreadTimeStamp = ts(2) }},
		{"other channel", func(m *slackevents.MessageEvent) { m.Channel = "C2" }},
		{"multi-party DM", func(m *slackevents.MessageEvent) { m.ChannelType = "mpim" }},
		{"other bot", func(m *slackevents.MessageEvent) { m.BotID = "B2" }},
		{"workflow", func(m *slackevents.MessageEvent) { m.WorkflowID = "W1" }},
		{"edit", func(m *slackevents.MessageEvent) { m.SubType = "message_changed" }},
		{"delete", func(m *slackevents.MessageEvent) { m.SubType = "message_deleted" }},
		{"Slack Connect sender", func(m *slackevents.MessageEvent) { m.UserTeam = "T2" }},
		{"empty event", func(m *slackevents.MessageEvent) { m.Text = " " }},
		{"missing sender binding", func(m *slackevents.MessageEvent) { m.User = "UUNKNOWN" }},
		{"malformed timestamp", func(m *slackevents.MessageEvent) { m.TimeStamp = "NaN" }},
		{"future timestamp", func(m *slackevents.MessageEvent) { m.TimeStamp = fmt.Sprintf("%d.000001", prefix+3600) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := reply(i+10, "ignored")
			tc.mutate(m)
			mustSend(t, m)
			check(t, 3)
		})
	}
	for i, command := range []string{"/issue title", "/new", "/clear", "/help"} {
		mustSend(t, reply(30+i, command))
		check(t, 3)
	}
	if got := f.Count(t, `SELECT count(*) FROM channel_chat_session_binding WHERE installation_id=$1`, inst); got != 1 {
		t.Fatalf("unaddressed events created extra bindings, got %d", got)
	}
	e := eventsAPI(reply(40, "foreign team"))
	e.APIAppID, e.TeamID = app, "T2"
	if err := socket.dispatchEventsAPI(ctx, e, compileMentionRe("UBOT")); err != nil {
		t.Fatal(err)
	}
	check(t, 3)

	t.Run("foreign workspace with identical channel and thread IDs", func(t *testing.T) {
		foreign := testutil.New(pool, "", f.UserID)
		foreign.WorkspaceID = foreign.Workspace(t, "Foreign", "foreign-"+tag)
		foreign.Member(t, foreign.WorkspaceID, f.UserID, "owner")
		other := foreign.Agent(t, "other", foreign.Runtime(t, "other"))
		appID := "B" + tag
		otherInst := foreign.Insert(t, "channel_installation", testutil.Cols{
			"workspace_id": foreign.WorkspaceID, "installer_user_id": f.UserID, "agent_id": other,
			"channel_type": "slack", "status": "active", "installed_at": time.Now().Add(-time.Hour),
			"config": fmt.Sprintf(`{"team_id":"T1","app_id":%q,"bot_user_id":"UOTHER","thread_follow_ups":true}`, appID),
		})
		foreign.Insert(t, "channel_user_binding", testutil.Cols{
			"workspace_id": foreign.WorkspaceID, "installation_id": otherInst, "multica_user_id": f.UserID,
			"channel_type": "slack", "channel_user_id": "UALICE", "bound_at": time.Now().Add(-time.Hour),
		})
		otherSocket := connect(nil)
		otherSocket.appID, otherSocket.botUserID = appID, "UOTHER"
		e := eventsAPI(reply(39, "no mention of the other bot"))
		e.APIAppID = appID
		if err := otherSocket.dispatchEventsAPI(ctx, e, compileMentionRe("UOTHER")); err != nil {
			t.Fatal(err)
		}
		if got := f.Count(t, `SELECT count(*) FROM chat_session WHERE agent_id=$1`, other); got != 0 {
			t.Fatal("opened a foreign Chat")
		}
		check(t, 3)
	})

	// A disabled bot, an archived Chat and a missing member must all fail closed.
	socket = connect(func() {
		f.Exec(t, `UPDATE channel_installation SET config=config-'thread_follow_ups' WHERE id=$1`, inst)
	})
	mustSend(t, reply(41, "disabled during lookup"))
	socket = connect(nil)
	mustSend(t, reply(42, "disabled"))
	check(t, 3)
	f.Exec(t, `UPDATE channel_installation SET config=config || '{"thread_follow_ups":true}' WHERE id=$1`, inst)
	f.Exec(t, `UPDATE chat_session SET status='archived' WHERE agent_id=$1`, agent)
	mustSend(t, reply(43, "archived"))
	check(t, 3)
	f.Exec(t, `UPDATE chat_session SET status='active' WHERE agent_id=$1`, agent)
	bob := f.User(t, "Bob", tag+"-bob@example.com")
	member := f.Member(t, f.WorkspaceID, bob, "member")
	f.Insert(t, "channel_user_binding", testutil.Cols{
		"workspace_id": f.WorkspaceID, "installation_id": inst, "multica_user_id": bob,
		"channel_type": "slack", "channel_user_id": "UBOB", "bound_at": time.Now().Add(-time.Hour),
	})
	m := reply(44, "private agent")
	m.User = "UBOB"
	mustSend(t, m)
	check(t, 3)
	f.Exec(t, `UPDATE agent SET visibility='workspace',permission_mode='public_to' WHERE id=$1`, agent)
	f.Insert(t, "agent_invocation_target", testutil.Cols{"agent_id": agent, "target_type": "workspace", "target_id": f.WorkspaceID})
	m.TimeStamp = ts(45)
	mustSend(t, m)
	check(t, 4)
	f.Exec(t, `DELETE FROM member WHERE id=$1`, member)
	m.TimeStamp = ts(46)
	mustSend(t, m)
	check(t, 4)

	// A successful /clear without a body leaves no trigger in the new
	// generation. A real mention inside the thread can establish one again.
	mustSend(t, reply(47, "<@UBOT> /clear"))
	mustSend(t, reply(48, "no new trigger"))
	check(t, 4)
	mustSend(t, reply(50, "<@UBOT> start again"))
	mustSend(t, reply(49, "delayed before mention"))
	mustSend(t, reply(51, "continue"))
	check(t, 6)
	// A bare /new does record a reply target, but no user turn.
	empty := reply(52, "<@UBOT> /new")
	empty.ThreadTimeStamp = ""
	mustSend(t, empty)
	follow := reply(53, "no saved turn")
	follow.ThreadTimeStamp = ts(52)
	mustSend(t, follow)
	var hasTarget, hasInitiator bool
	f.QueryRow(t, `SELECT g.last_message_id IS NOT NULL,g.initiator_user_id IS NOT NULL
        FROM channel_chat_session_binding b JOIN channel_chat_context_generation g
        ON g.chat_session_id=b.chat_session_id AND g.revision=b.context_revision
        WHERE b.installation_id=$1 AND b.channel_chat_id=$2`, inst, "C1:"+ts(52)).Scan(&hasTarget, &hasInitiator)
	if !hasTarget || hasInitiator {
		t.Fatal("empty /new admitted a reply before a saved turn")
	}
	check(t, 6)

	// A recent reply to an old thread is valid. A replay from the same
	// thread outside the event window cannot become a new turn.
	old := fmt.Sprintf("%d.000001", prefix-600)
	mustSend(t, &slackevents.AppMentionEvent{User: "UALICE", Channel: "C2", Text: "<@UBOT> older", TimeStamp: old})
	private := reply(55, "recent private reply")
	private.Channel, private.ChannelType, private.ThreadTimeStamp = "C2", "group", old
	expired := *private
	expired.TimeStamp = fmt.Sprintf("%d.000002", prefix-600)
	mustSend(t, &expired)
	mustSend(t, private)
	if got := f.Count(t, `SELECT count(*) FROM chat_message m JOIN channel_chat_session_binding b ON b.chat_session_id=m.chat_session_id
        WHERE b.installation_id=$1 AND b.channel_chat_id=$2 AND m.role='user'`, inst, "C2:"+old); got != 2 {
		t.Fatalf("old thread has %d messages", got)
	}

	// Changing the Slack identity after an event was sent cannot authorize it.
	f.Exec(t, `UPDATE channel_user_binding SET bound_at=now() WHERE installation_id=$1 AND channel_user_id='UALICE'`, inst)
	mustSend(t, reply(54, "before account link"))
	f.Exec(t, `UPDATE channel_user_binding SET bound_at=now()-interval '1 hour' WHERE installation_id=$1 AND channel_user_id='UALICE'`, inst)
	f.Exec(t, `UPDATE channel_installation SET installed_at=now() WHERE id=$1`, inst)
	mustSend(t, reply(56, "reinstalled"))
	f.Exec(t, `UPDATE channel_installation SET installed_at=now()-interval '1 hour' WHERE id=$1`, inst)
	socket = connect(func() {
		f.Exec(t, `UPDATE channel_chat_session_binding SET retired_at=now() WHERE installation_id=$1`, inst)
	})
	mustSend(t, reply(57, "removed between lookup and append"))
	mustSend(t, reply(58, "no binding"))
	if got := f.Count(t, `SELECT count(*) FROM chat_message m JOIN chat_session s ON m.chat_session_id=s.id
        WHERE s.agent_id=$1 AND m.role='user'`, agent); got != 8 {
		t.Fatalf("got %d user messages after rebind, want 8", got)
	}
	if got := f.Count(t, `SELECT count(*) FROM channel_chat_session_binding WHERE installation_id=$1 AND retired_at IS NULL`, inst); got != 0 {
		t.Fatal("a follow-up recreated a retired route")
	}
}
