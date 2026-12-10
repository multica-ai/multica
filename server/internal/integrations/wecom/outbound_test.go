package wecom

// outbound_test.go — the EventChatDone reply path and the inbox:new delivery
// path, both driven through a fake outboundQueries (the interface Outbound
// depends on) and a recording wsConn, so no database is required. These are
// the paths that put an agent's words back in front of the WeCom user, and
// the "deliver via bot only when bound" contract the inbox notification rests
// on.
//
// Original inbox-delivery design and review: seacen (PR #5833).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// fakeOutboundQueries is an in-memory stand-in for the queries Outbound
// uses. A nil error field returns the row; a non-nil one is returned as-is
// (use pgx.ErrNoRows to exercise the "not a wecom session" / "no binding"
// branches).
type fakeOutboundQueries struct {
	// userBinding* / user* answer the languageLookup half of the interface:
	// which Multica user a channel userid belongs to, and what language that
	// user reads. A fake with no profile set answers "nothing", which is the
	// deployment default — the answer every test written before the copy pack
	// expects.
	userBindingID pgtype.UUID
	userBindErr   error
	// perUserBinding overrides userBindingID for one channel userid; an invalid
	// UUID means that sender is not bound, which is pgx.ErrNoRows in production.
	perUserBinding map[string]pgtype.UUID
	userLanguage   string
	userErr        error
	sessionBinding db.ChannelChatSessionBinding
	sessionErr     error
	installation   db.ChannelInstallation
	installErr     error
	memberBinding  db.ChannelUserBinding
	memberErr      error
	// agentMemberBinding / agentMemberErr answer the agent-pinned member
	// lookup, the one that makes a notification follow the bot↔agent mapping in
	// a multi-bot org. An unset binding with no error is pgx.ErrNoRows — the bot
	// this member never bound — which is what every test written before that
	// lookup expects when it does not mention one. agentBindingAsked records the
	// agent each lookup was made for, so a test can ask whether the acting
	// agent's bot was consulted at all.
	agentMemberBinding db.ChannelUserBinding
	agentMemberErr     error
	agentBindingAsked  []pgtype.UUID
	workspace          db.Workspace
	workspaceErr       error
	attachments        []db.Attachment
	attachmentsErr     error
	// lookupGate holds every attachment lookup open until it is closed, which
	// is what a slow database looks like from in here. lookupsEntered counts
	// the arrivals, so a test can ask how many deliveries got as far as the
	// query rather than how many the counter was told about.
	lookupGate     chan struct{}
	lookupsEntered atomic.Int64
	// tasks answers the retry-clone lookup: the round is bound under the turn
	// that owns the input batch, and a clone reaches it through
	// chat_input_task_id. A task with no row here reads as pgx.ErrNoRows —
	// cancelled and reaped while its ending was in flight.
	tasks    map[string]db.AgentTaskQueue
	taskErr  error
	taskGets int
	// originGateReads counts GetTaskChannelOrigin calls. It is the gate's whole
	// price: one keyed read per completion, where it used to be two.
	originGateReads int
	// channelIngested is the channel_ingested stamp on the input batch the
	// task owns: askedOverWecom for a question typed in the room,
	// askedInTheWebUI for one typed in Multica.
	//
	// It is a pointer, and it has no default on purpose. Two gates read this
	// one stamp in opposite directions — the answer path delivers only when it
	// is set, and the failure-notice path #6606 adds delivers unless it is — so
	// either zero value would let one of them pass a test that never said where
	// the question came from. Left unset the fake ends the test naming the
	// omission, which is what keeps this rig usable by whichever of the two
	// lands second.
	//
	// originAskedFor records which id the stamp was read for, which is the
	// whole of the retry-clone question.
	channelIngested *bool
	originErr       error
	originAskedFor  []string
	// perTaskIngested overrides channelIngested for one id. A rig needs it
	// whenever two runs of DIFFERENT origin share a session — a question typed
	// in the room and one typed in Multica against the same agent — which is
	// the population every binding rule here is about.
	perTaskIngested map[string]bool
	// deliveryFiled says whether channel_task_delivery holds a row for the run,
	// and sessionChannelType names the platform that row points at.
	//
	// These are SEPARATE from the channel_ingested stamp because production
	// writes them in different places, and collapsing them is what hid a live
	// bug: TaskService.enqueueChatTask takes requireDelivery, and only
	// EnqueueChannelChatTask passes true (internal/service/task.go:1912).
	// EnqueueChatTask passes false with the reason in its own doc — "no
	// external delivery snapshot is created: first-party sends reply only to
	// first-party clients" (:1882) — so a run typed in Multica has NO row even
	// in a chat with a WeCom binding, while another platform's run has a row
	// naming that platform.
	//
	// nil means filed, which is what every test written before this field
	// expects and what a channel-owned run really is.
	deliveryFiled      *bool
	perTaskDelivery    map[string]bool
	sessionChannelType string
	// transcript is task_message as the bubble reads it back
	// (ListTaskProgressSince). nil reads as a table with no rows.
	transcript *fakeTranscript
	// t is who an unset stamp is reported to. fileTask sets it, and a filed
	// row is the only route to the origin gate, so it is always there by the
	// time the gate reads.
	t testing.TB
}

// askedOverWecom and askedInTheWebUI are the two answers to "where was this
// question asked". One of them belongs in every rig whose run reaches the
// origin gate; there is no third answer and no default.
func askedOverWecom() *bool  { asked := true; return &asked }
func askedInTheWebUI() *bool { asked := false; return &asked }

// originFor answers "where was this question asked" for one task: the per-task
// stamp if the rig set one, else the rig-wide one, else unknown.
func (f *fakeOutboundQueries) originFor(id string) (asked bool, known bool) {
	if v, ok := f.perTaskIngested[id]; ok {
		return v, true
	}
	if f.channelIngested != nil {
		return *f.channelIngested, true
	}
	return false, false
}

// filedFor answers whether channel_task_delivery holds a row for the run.
func (f *fakeOutboundQueries) filedFor(id string) (filed bool, explicit bool) {
	if v, ok := f.perTaskDelivery[id]; ok {
		return v, true
	}
	if f.deliveryFiled != nil {
		return *f.deliveryFiled, true
	}
	// Unset: derive it from the enqueue that writes both. requireDelivery is
	// true exactly for EnqueueChannelChatTask, so a run the rig has called
	// first-party has no row, and one it has called channel-ingested does. A
	// rig that says neither keeps the row, which is what every test written
	// before this field expects.
	if asked, known := f.originFor(id); known {
		return asked, false
	}
	return true, false
}

// notFiled and filed are the two answers to "was a delivery route frozen for
// this run": filed for a channel-owned task, notFiled for one typed in Multica.
func notFiled() *bool { v := false; return &v }

// refuseImpossibleRouting ends the test when a rig asks for a state production
// cannot produce: a run with a WeCom delivery row whose question was typed in
// Multica. Both facts come from the same enqueue — requireDelivery is true
// exactly for EnqueueChannelChatTask — so a rig asserting both is asserting
// against a world that does not exist, and a gate tested in that world can
// pass while being unreachable in this one. That is precisely what happened:
// this double used to hand back a WeCom row for every id.
func (f *fakeOutboundQueries) refuseImpossibleRouting(id string) {
	asked, known := f.originFor(id)
	if !known || asked {
		return
	}
	if _, explicit := f.filedFor(id); !explicit {
		return // derived, not asserted
	}
	if f.t == nil {
		return
	}
	f.t.Helper()
	f.t.Fatalf("rig says task %s was asked in the web UI AND has a WeCom delivery row; production "+
		"writes the row only for EnqueueChannelChatTask (internal/service/task.go:1912), so use "+
		"deliveryFiled: notFiled() for a first-party run", id)
}

// GetChannelTaskDelivery answers BY TASK ID, because production does.
//
// A DELIVERY ROW EXISTS EXACTLY WHEN THE QUESTION CAME IN OVER A CHANNEL.
// EnqueueChatTask's own doc says a first-party run gets none ("no external
// delivery snapshot is created"), SendDirectChatMessage inserts none, and
// main's channel_new_e2e_test.go:353 says the direct task deliberately gets
// none — so for a run typed in Multica this query returns pgx.ErrNoRows.
//
// This double used to ignore the id and hand back a WeCom row for every one,
// which put a run in a state production cannot be in: asked in the web UI AND
// delivered over WeCom at once. Every test of the origin gate ran against that
// state, which is why ten of them passed over a gate that was unreachable for
// the whole population it was written for.
//
// A rig that never says where its question came from keeps the row — that is
// what every test written before the gate existed expects, and none of them
// reaches the gate.
func (f *fakeOutboundQueries) GetChannelTaskDelivery(_ context.Context, taskID pgtype.UUID) (db.ChannelTaskDelivery, error) {
	if f.sessionErr != nil {
		return db.ChannelTaskDelivery{}, f.sessionErr
	}
	id := util.UUIDToString(taskID)
	if filed, _ := f.filedFor(id); !filed {
		return db.ChannelTaskDelivery{}, pgx.ErrNoRows
	}
	channelType := f.sessionChannelType
	if channelType == "" {
		channelType = channelTypeWecom
	}
	if channelType == channelTypeWecom {
		f.refuseImpossibleRouting(id)
	}
	return db.ChannelTaskDelivery{
		BindingID: f.sessionBinding.ID, InstallationID: f.deliveryInstallationID(),
		ChannelType: channelType, ChannelChatID: f.sessionBinding.ChannelChatID,
		ChatType:         f.sessionBinding.ChatType,
		ChannelMessageID: f.sessionBinding.LastMessageID, ChannelThreadID: f.sessionBinding.LastThreadID,
		RouteRevision: f.sessionBinding.RouteRevision, Config: f.sessionBinding.Config,
	}, nil
}

// rigInstallationID is the bot a turn came in on when the rig never named one.
// The delivery row's installation_id is NOT NULL in production, and the write
// guard reads the installation by that id, so a rig that leaves it unset still
// has to be answering about some bot.
var rigInstallationID = pgtype.UUID{Bytes: [16]byte{0xfe, 0xed}, Valid: true}

// deliveryInstallationID is the bot the turn's delivery row names: the
// binding's when the rig set one, else the installation the rig filed, else
// rigInstallationID.
func (f *fakeOutboundQueries) deliveryInstallationID() pgtype.UUID {
	switch {
	case f.sessionBinding.InstallationID.Valid:
		return f.sessionBinding.InstallationID
	case f.installation.ID.Valid:
		return f.installation.ID
	}
	return rigInstallationID
}

// GetChannelInstallation answers BY ID, because production does — and the
// reply write guard asks it about whichever bot a frame is about to go out on.
//
// The delivery row's bot is the installation the rig filed. A bot a member
// binding was found on is active: both binding lookups join on ci.status =
// 'active' (queries/channel.sql), so production cannot hand back a binding on
// any other kind. Every other id has no row.
func (f *fakeOutboundQueries) GetChannelInstallation(_ context.Context, arg db.GetChannelInstallationParams) (db.ChannelInstallation, error) {
	if f.installErr != nil {
		return db.ChannelInstallation{}, f.installErr
	}
	switch {
	case arg.ID == f.deliveryInstallationID():
		inst := f.installation
		inst.ID = arg.ID
		return inst, nil
	case arg.ID.Valid && (arg.ID == f.memberBinding.InstallationID || arg.ID == f.agentMemberBinding.InstallationID):
		return db.ChannelInstallation{ID: arg.ID, Status: string(InstallationActive)}, nil
	}
	return db.ChannelInstallation{}, pgx.ErrNoRows
}
func (f *fakeOutboundQueries) FindChannelBindingForMember(context.Context, db.FindChannelBindingForMemberParams) (db.ChannelUserBinding, error) {
	return f.memberBinding, f.memberErr
}

// FindChannelBindingForMemberOnAgentInstallation answers only when the rig
// filed a binding on the agent's own bot. Production's answer for a bot this
// member never bound is pgx.ErrNoRows, and handing back a row for every agent
// would let a test pass that never said which bots the member is on.
func (f *fakeOutboundQueries) FindChannelBindingForMemberOnAgentInstallation(_ context.Context, arg db.FindChannelBindingForMemberOnAgentInstallationParams) (db.ChannelUserBinding, error) {
	f.agentBindingAsked = append(f.agentBindingAsked, arg.AgentID)
	if f.agentMemberErr != nil {
		return db.ChannelUserBinding{}, f.agentMemberErr
	}
	if !f.agentMemberBinding.InstallationID.Valid {
		return db.ChannelUserBinding{}, pgx.ErrNoRows
	}
	return f.agentMemberBinding, nil
}
func (f *fakeOutboundQueries) GetWorkspace(context.Context, pgtype.UUID) (db.Workspace, error) {
	return f.workspace, f.workspaceErr
}
func (f *fakeOutboundQueries) ListAttachmentsByChatMessage(context.Context, db.ListAttachmentsByChatMessageParams) ([]db.Attachment, error) {
	if f.lookupGate != nil {
		f.lookupsEntered.Add(1)
		<-f.lookupGate
	}
	return f.attachments, f.attachmentsErr
}

// GetChannelUserBindingByUserID answers by the channel userid it is given.
// Production returns pgx.ErrNoRows for a sender nobody has bound, so a double
// that hands back a binding for every id cannot express a room where one
// speaker is bound and another is not — which is every real room.
func (f *fakeOutboundQueries) GetChannelUserBindingByUserID(_ context.Context, arg db.GetChannelUserBindingByUserIDParams) (db.ChannelUserBinding, error) {
	if f.userBindErr != nil {
		return db.ChannelUserBinding{}, f.userBindErr
	}
	if id, ok := f.perUserBinding[arg.ChannelUserID]; ok {
		if !id.Valid {
			return db.ChannelUserBinding{}, pgx.ErrNoRows
		}
		return db.ChannelUserBinding{MulticaUserID: id}, nil
	}
	return db.ChannelUserBinding{MulticaUserID: f.userBindingID}, nil
}

func (f *fakeOutboundQueries) GetUser(_ context.Context, id pgtype.UUID) (db.User, error) {
	if f.userErr != nil {
		return db.User{}, f.userErr
	}
	return db.User{ID: id, Language: pgtype.Text{String: f.userLanguage, Valid: f.userLanguage != ""}}, nil
}

func (f *fakeOutboundQueries) GetAgentTask(_ context.Context, id pgtype.UUID) (db.AgentTaskQueue, error) {
	f.taskGets++
	if f.taskErr != nil {
		return db.AgentTaskQueue{}, f.taskErr
	}
	task, ok := f.tasks[util.UUIDToString(id)]
	if !ok {
		return db.AgentTaskQueue{}, pgx.ErrNoRows
	}
	return task, nil
}

// GetTaskChannelOrigin is one read in production, so it is one method here —
// but the ANSWER is composed from the same two facts the two-read path composes
// it from, rather than being a second stamp this double could set
// independently. A double that can disagree with
// engine.TaskInputIsChannelIngested about the same row is a double that will.
func (f *fakeOutboundQueries) GetTaskChannelOrigin(ctx context.Context, id pgtype.UUID) (db.GetTaskChannelOriginRow, error) {
	f.originGateReads++
	if f.taskErr != nil {
		return db.GetTaskChannelOriginRow{}, f.taskErr
	}
	task, ok := f.tasks[util.UUIDToString(id)]
	if !ok {
		// The query selects from agent_task_queue, so a task nobody filed has
		// no row here either — and ErrNoRows is the answer the caller tells
		// apart from a negative verdict.
		return db.GetTaskChannelOriginRow{}, pgx.ErrNoRows
	}
	if !task.ChatInputTaskID.Valid {
		// A batch with no owner is channel-ingested: no stamp is read, so no
		// rig is asked for one. fileNoOwnerTask is the only way to get here,
		// and it says in its own comment that it opts that task out of
		// failStampNotSet.
		return db.GetTaskChannelOriginRow{ChannelIngested: true, BatchOwnerUnknown: true}, nil
	}
	ingested, err := f.TaskHasChannelIngestedMessages(ctx, task.ChatInputTaskID)
	return db.GetTaskChannelOriginRow{ChannelIngested: ingested}, err
}

func (f *fakeOutboundQueries) TaskHasChannelIngestedMessages(_ context.Context, taskID pgtype.UUID) (bool, error) {
	f.originAskedFor = append(f.originAskedFor, util.UUIDToString(taskID))
	if f.originErr != nil {
		return false, f.originErr
	}
	asked, known := f.originFor(util.UUIDToString(taskID))
	if !known {
		f.failStampNotSet(util.UUIDToString(taskID))
		return false, nil // unreachable: failStampNotSet ends the test
	}
	return asked, nil
}

// failStampNotSet ends the test naming what the rig left out, instead of
// letting a zero value answer for it three layers away.
//
// It has to be t.Fatalf rather than a panic: the failure path arrives here
// through events.Bus.Publish, which recovers panics in listeners and logs
// them, so a panic would be swallowed and the test would fail on an assertion
// that says nothing about what was missing. Fatalf's runtime.Goexit is not
// recoverable, so it survives the bus.
func (f *fakeOutboundQueries) failStampNotSet(taskID string) {
	msg := "fakeOutboundQueries: the origin gate read the channel_ingested stamp for task " +
		taskID + ", but this rig never set channelIngested. Say where the question was asked: " +
		"channelIngested: askedOverWecom() for one typed in the room, askedInTheWebUI() for one " +
		"typed in Multica. There is no default — the answer path delivers only when the stamp is " +
		"set and the failure path delivers unless it is, so either zero value would let one of " +
		"those two pass a test that never stated what it meant."
	if f.t == nil {
		panic(msg)
	}
	f.t.Fatalf("%s", msg)
}

// fileTask records the agent_task_queue row GetAgentTask answers with, for a
// task that owns its own input batch — which every chat round's task has done
// since MUL-4351. id is the task id the ending event carries.
func (f *fakeOutboundQueries) fileTask(t testing.TB, id string) {
	t.Helper()
	f.fileRetryClone(t, id, id)
}

// fileRetryClone files FailTask's retry child: a fresh task id inheriting the
// parent's input batch, its own id owning nothing. This is the row that makes
// the batch owner the only id worth asking the stamp about.
func (f *fakeOutboundQueries) fileRetryClone(t testing.TB, id, owner string) {
	t.Helper()
	f.t = t
	taskID := mustParseTaskUUID(t, id)
	ownerID := mustParseTaskUUID(t, owner)
	if f.tasks == nil {
		f.tasks = map[string]db.AgentTaskQueue{}
	}
	f.tasks[util.UUIDToString(taskID)] = db.AgentTaskQueue{ID: taskID, ChatInputTaskID: ownerID}
}

// fileNoOwnerTask files a row migration 158 left behind: chat_input_task_id
// NULL, so the origin gate delivers it without evidence and the log level on a
// missing route has to come from somewhere else. Such a task reads no
// channel_ingested stamp, so this is the one way to file a task without
// answering failStampNotSet for it.
func (f *fakeOutboundQueries) fileNoOwnerTask(t testing.TB, id string) {
	t.Helper()
	f.t = t
	taskID := mustParseTaskUUID(t, id)
	if f.tasks == nil {
		f.tasks = map[string]db.AgentTaskQueue{}
	}
	f.tasks[util.UUIDToString(taskID)] = db.AgentTaskQueue{ID: taskID}
}

func mustParseTaskUUID(t testing.TB, id string) pgtype.UUID {
	t.Helper()
	parsed, err := util.ParseUUID(id)
	if err != nil || !parsed.Valid {
		t.Fatalf("parse task id %q: %v", id, err)
	}
	return parsed
}

// originAsked is the ids the provenance stamp was read for, in order.
func (f *fakeOutboundQueries) originAsked() []string { return f.originAskedFor }

func newOutboundWithConn(t *testing.T, q outboundQueries) (*Outbound, pgtype.UUID, *recordingConn) {
	t.Helper()
	reg := newSendersRegistry()
	instID := mustTestUUID(t)
	conn := &recordingConn{}
	reg.set(instID, conn.autoAck(newWSSender(conn, nil)))
	return NewOutbound(q, reg, nil, slog.Default()), instID, conn
}

func TestProcessEvent_DeliversChatReplyToBoundChat(t *testing.T) {
	t.Parallel()
	q := &fakeOutboundQueries{
		sessionBinding:  db.ChannelChatSessionBinding{ChannelChatID: "CHAT_1", ChatType: "group"},
		installation:    db.ChannelInstallation{Status: string(InstallationActive)},
		channelIngested: askedOverWecom(), // the question came in over WeCom
	}
	q.fileTask(t, "33333333-3333-3333-3333-333333333333")
	o, instID, conn := newOutboundWithConn(t, q)
	q.sessionBinding.InstallationID = instID
	q.installation.ID = instID

	err := o.processEvent(context.Background(), events.Event{
		ChatSessionID: "22222222-2222-2222-2222-222222222222",
		Payload: protocol.ChatDonePayload{
			Content: "the agent reply",
			TaskID:  "33333333-3333-3333-3333-333333333333",
		},
	})
	if err != nil {
		t.Fatalf("processEvent: %v", err)
	}
	body := conn.sendBody(t, 0)
	if body["chatid"] != "CHAT_1" {
		t.Errorf("reply chatid = %v, want CHAT_1", body["chatid"])
	}
	if body["chat_type"] != float64(chatTypeGroupInt) {
		t.Errorf("reply chat_type = %v, want group", body["chat_type"])
	}
	md, _ := body["markdown"].(map[string]any)
	if md == nil || md["content"] != "the agent reply" {
		t.Errorf("reply content = %v, want the agent reply", body["markdown"])
	}
}

func TestProcessEvent_NonWecomSessionIsNoop(t *testing.T) {
	t.Parallel()
	q := &fakeOutboundQueries{sessionErr: pgx.ErrNoRows}
	o, _, conn := newOutboundWithConn(t, q)
	if err := o.processEvent(context.Background(), events.Event{ChatSessionID: "22222222-2222-2222-2222-222222222222", Payload: protocol.ChatDonePayload{Content: "x"}}); err != nil {
		t.Fatalf("processEvent: %v", err)
	}
	if len(conn.frames) != 0 {
		t.Errorf("expected no send for a non-wecom session, got %d frames", len(conn.frames))
	}
}

func TestProcessEvent_EmptyContentIsNoop(t *testing.T) {
	t.Parallel()
	q := &fakeOutboundQueries{sessionBinding: db.ChannelChatSessionBinding{ChannelChatID: "CHAT_1"}}
	o, instID, conn := newOutboundWithConn(t, q)
	q.sessionBinding.InstallationID = instID
	if err := o.processEvent(context.Background(), events.Event{ChatSessionID: "22222222-2222-2222-2222-222222222222", Payload: protocol.ChatDonePayload{Content: ""}}); err != nil {
		t.Fatalf("processEvent: %v", err)
	}
	if len(conn.frames) != 0 {
		t.Errorf("empty completion should send nothing, got %d frames", len(conn.frames))
	}
}

// The origin gate now runs ahead of the installation lookup, so a completion
// has to carry a task id AND a WeCom origin to reach the revocation check at
// all. Without both, this test passes on the gate's refusal and never
// exercises the branch it is named after.
func TestProcessEvent_RevokedInstallationIsNoop(t *testing.T) {
	t.Parallel()
	q := &fakeOutboundQueries{
		sessionBinding:  db.ChannelChatSessionBinding{ChannelChatID: "CHAT_1"},
		installation:    db.ChannelInstallation{Status: "revoked"},
		channelIngested: askedOverWecom(), // so revocation is the only thing left to stop it
	}
	q.fileTask(t, "33333333-3333-3333-3333-333333333333")
	o, instID, conn := newOutboundWithConn(t, q)
	q.sessionBinding.InstallationID = instID
	q.installation.ID = instID
	if err := o.processEvent(context.Background(), events.Event{
		ChatSessionID: "22222222-2222-2222-2222-222222222222",
		Payload: protocol.ChatDonePayload{
			Content: "hi",
			TaskID:  "33333333-3333-3333-3333-333333333333",
		},
	}); err != nil {
		t.Fatalf("processEvent: %v", err)
	}
	if len(conn.frames) != 0 {
		t.Errorf("revoked installation should send nothing, got %d frames", len(conn.frames))
	}
}

func TestTryDeliverInbox_PushesToBoundMemberPrivately(t *testing.T) {
	t.Parallel()
	q := &fakeOutboundQueries{
		memberBinding: db.ChannelUserBinding{ChannelUserID: "T_USER_1"},
		workspace:     db.Workspace{Slug: "acme"},
	}
	o, instID, conn := newOutboundWithConn(t, q)
	q.memberBinding.InstallationID = instID

	item := map[string]any{
		"recipient_type": "member",
		"recipient_id":   "33333333-3333-3333-3333-333333333333",
		"workspace_id":   "44444444-4444-4444-4444-444444444444",
		"type":           "issue_assigned",
		"title":          "New issue",
	}
	if !o.tryDeliverInbox(context.Background(), item, "33333333-3333-3333-3333-333333333333", "44444444-4444-4444-4444-444444444444") {
		t.Fatal("tryDeliverInbox returned false; expected delivery to a bound member")
	}
	body := conn.sendBody(t, 0)
	if body["chatid"] != "T_USER_1" {
		t.Errorf("inbox push chatid = %v, want the member's bound userid", body["chatid"])
	}
	if body["chat_type"] != float64(chatTypeSingleInt) {
		t.Errorf("inbox push chat_type = %v, want single (1)", body["chat_type"])
	}
}

func TestTryDeliverInbox_NoBindingIsNoop(t *testing.T) {
	t.Parallel()
	q := &fakeOutboundQueries{memberErr: pgx.ErrNoRows}
	o, _, conn := newOutboundWithConn(t, q)
	if o.tryDeliverInbox(context.Background(), map[string]any{}, "33333333-3333-3333-3333-333333333333", "44444444-4444-4444-4444-444444444444") {
		t.Error("expected false when the member has no wecom binding")
	}
	if len(conn.frames) != 0 {
		t.Errorf("no binding should push nothing, got %d frames", len(conn.frames))
	}
}

// The multi-bot rule: a notification about one agent's work is
// pushed through THAT agent's bot, not through whichever bot the recipient
// happens to have bound most recently. The recipient-wide answer here names a
// different bot on purpose — delivering through the other one is the whole
// assertion.
func TestTryDeliverInbox_FollowsTheActingAgentsBot(t *testing.T) {
	t.Parallel()
	q := &fakeOutboundQueries{
		// What FindChannelBindingForMember answers: some other agent's bot.
		memberBinding: db.ChannelUserBinding{ChannelUserID: "T_LATEST_BOT"},
		workspace:     db.Workspace{Slug: "acme"},
	}
	o, instID, conn := newOutboundWithConn(t, q)
	// The member IS on the acting agent's bot, which is the socket this rig
	// holds.
	q.agentMemberBinding = db.ChannelUserBinding{ChannelUserID: "T_AGENT_A_BOT", InstallationID: instID}
	agentID := "55555555-5555-5555-5555-555555555555"

	if !o.tryDeliverInbox(context.Background(), agentInboxItem("new_comment", agentID),
		"33333333-3333-3333-3333-333333333333", "44444444-4444-4444-4444-444444444444") {
		t.Fatal("tryDeliverInbox returned false; the member is bound on the acting agent's bot")
	}
	body := conn.sendBody(t, 0)
	if body["chatid"] != "T_AGENT_A_BOT" {
		t.Errorf("inbox push chatid = %v, want the acting agent's bot", body["chatid"])
	}
	if len(q.agentBindingAsked) != 1 || util.UUIDToString(q.agentBindingAsked[0]) != agentID {
		t.Errorf("agent-pinned lookup asked for %v, want exactly [%s]", q.agentBindingAsked, agentID)
	}
}

// The fallback: the agent that acted has no bot this member linked, so the
// notification still goes out through the bot the recipient-wide lookup names.
// Without this, preferring the agent's bot would silently drop notifications
// for every agent the recipient never bound.
func TestTryDeliverInbox_FallsBackWhenTheActingAgentsBotIsUnbound(t *testing.T) {
	t.Parallel()
	q := &fakeOutboundQueries{
		memberBinding: db.ChannelUserBinding{ChannelUserID: "T_USER_1"},
		workspace:     db.Workspace{Slug: "acme"},
	}
	o, instID, conn := newOutboundWithConn(t, q)
	q.memberBinding.InstallationID = instID

	if !o.tryDeliverInbox(context.Background(), agentInboxItem("new_comment", "55555555-5555-5555-5555-555555555555"),
		"33333333-3333-3333-3333-333333333333", "44444444-4444-4444-4444-444444444444") {
		t.Fatal("tryDeliverInbox returned false; the recipient-wide binding should still deliver")
	}
	if body := conn.sendBody(t, 0); body["chatid"] != "T_USER_1" {
		t.Errorf("inbox push chatid = %v, want the recipient's own bot", body["chatid"])
	}
	if len(q.agentBindingAsked) != 1 {
		t.Errorf("agent-pinned lookup asked %d times, want 1 before the fallback", len(q.agentBindingAsked))
	}
}

// A notification a member authored names no agent, so there is nothing to
// attribute: the recipient-wide answer stands and the agent-pinned lookup is
// never issued (a member is not an agent id, and asking would be meaningless).
func TestTryDeliverInbox_MemberAuthoredNotificationKeepsTheRecipientWideAnswer(t *testing.T) {
	t.Parallel()
	q := &fakeOutboundQueries{
		memberBinding: db.ChannelUserBinding{ChannelUserID: "T_USER_1"},
		workspace:     db.Workspace{Slug: "acme"},
	}
	o, instID, conn := newOutboundWithConn(t, q)
	q.memberBinding.InstallationID = instID
	q.agentMemberBinding = db.ChannelUserBinding{ChannelUserID: "T_AGENT_BOT", InstallationID: instID}

	item := agentInboxItem("new_comment", "55555555-5555-5555-5555-555555555555")
	item["actor_type"] = util.TextToPtr(pgtype.Text{String: "member", Valid: true})
	if !o.tryDeliverInbox(context.Background(), item,
		"33333333-3333-3333-3333-333333333333", "44444444-4444-4444-4444-444444444444") {
		t.Fatal("tryDeliverInbox returned false; the member has a binding")
	}
	if body := conn.sendBody(t, 0); body["chatid"] != "T_USER_1" {
		t.Errorf("inbox push chatid = %v, want the recipient-wide answer", body["chatid"])
	}
	if len(q.agentBindingAsked) != 0 {
		t.Errorf("agent-pinned lookup issued for a member-authored notification: %v", q.agentBindingAsked)
	}
}

func TestTryDeliverInbox_UsesWorkspaceDefaultBotForMemberNotifications(t *testing.T) {
	t.Parallel()
	workspaceID := mustUUID("44444444-4444-4444-4444-444444444444")
	q := &fakeOutboundQueries{workspace: db.Workspace{
		ID:   workspaceID,
		Slug: "acme",
	}}
	o, instID, conn := newOutboundWithConn(t, q)
	q.workspace.Settings = []byte(fmt.Sprintf(`{"default_channel_installation_ids":{"wecom":"%s"}}`, instID.String()))
	q.installation = db.ChannelInstallation{
		ID:          instID,
		WorkspaceID: workspaceID,
		AgentID:     mustUUID("bbbbbbbb-2222-2222-2222-222222222222"),
		Status:      string(InstallationActive),
	}
	q.agentMemberBinding = db.ChannelUserBinding{ChannelUserID: "T_DEFAULT_BOT", InstallationID: q.installation.ID}
	q.memberBinding = db.ChannelUserBinding{ChannelUserID: "T_LATEST_BOT", InstallationID: instID}

	if !o.tryDeliverInbox(context.Background(), map[string]any{
		"recipient_type": "member",
		"recipient_id":   "33333333-3333-3333-3333-333333333333",
		"workspace_id":   workspaceID.String(),
		"type":           "issue_assigned",
		"title":          "New issue",
	}, "33333333-3333-3333-3333-333333333333", workspaceID.String()) {
		t.Fatal("tryDeliverInbox returned false; the default bot is linked")
	}
	if body := conn.sendBody(t, 0); body["chatid"] != "T_DEFAULT_BOT" {
		t.Errorf("inbox push chatid = %v, want the workspace default bot", body["chatid"])
	}
}

func TestMemberBindingFor_DefaultBotFallsBackWhenInstallationIsUnavailable(t *testing.T) {
	t.Parallel()
	workspaceID := mustUUID("44444444-4444-4444-4444-444444444444")
	cases := []struct {
		name       string
		status     string
		installWS  pgtype.UUID
		defaultRow bool
	}{
		{name: "revoked", status: "revoked", installWS: workspaceID, defaultRow: true},
		{name: "other workspace", status: string(InstallationActive), installWS: mustUUID("55555555-5555-5555-5555-555555555555"), defaultRow: true},
		{name: "member is not bound", status: string(InstallationActive), installWS: workspaceID, defaultRow: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			q := &fakeOutboundQueries{
				workspace:     db.Workspace{ID: workspaceID},
				memberBinding: db.ChannelUserBinding{ChannelUserID: "T_FALLBACK"},
			}
			o, instID, _ := newOutboundWithConn(t, q)
			q.workspace.Settings = []byte(fmt.Sprintf(`{"default_channel_installation_ids":{"wecom":"%s"}}`, instID.String()))
			q.installation = db.ChannelInstallation{ID: instID, WorkspaceID: tc.installWS, Status: tc.status}
			if tc.defaultRow {
				q.agentMemberBinding = db.ChannelUserBinding{ChannelUserID: "T_DEFAULT", InstallationID: instID}
			}
			binding, actingAgent, err := o.memberBindingFor(context.Background(), map[string]any{}, workspaceID, mustUUID("33333333-3333-3333-3333-333333333333"))
			if err != nil {
				t.Fatalf("memberBindingFor returned error: %v", err)
			}
			if actingAgent {
				t.Fatal("member notification was marked as agent-attributed")
			}
			if binding.ChannelUserID != "T_FALLBACK" {
				t.Fatalf("binding chat id = %q, want fallback", binding.ChannelUserID)
			}
		})
	}
}

func TestMemberBindingFor_AgentNotificationIgnoresWorkspaceDefault(t *testing.T) {
	t.Parallel()
	workspaceID := mustUUID("44444444-4444-4444-4444-444444444444")
	q := &fakeOutboundQueries{workspace: db.Workspace{ID: workspaceID}}
	o, instID, _ := newOutboundWithConn(t, q)
	q.workspace.Settings = []byte(fmt.Sprintf(`{"default_channel_installation_ids":{"wecom":"%s"}}`, instID.String()))
	q.installation = db.ChannelInstallation{ID: instID, WorkspaceID: workspaceID, Status: string(InstallationActive)}
	q.agentMemberBinding = db.ChannelUserBinding{ChannelUserID: "T_AGENT", InstallationID: instID}

	binding, actingAgent, err := o.memberBindingFor(context.Background(), agentInboxItem("new_comment", "55555555-5555-5555-5555-555555555555"), workspaceID, mustUUID("33333333-3333-3333-3333-333333333333"))
	if err != nil {
		t.Fatalf("memberBindingFor returned error: %v", err)
	}
	if !actingAgent || binding.ChannelUserID != "T_AGENT" {
		t.Fatalf("binding = %#v, actingAgent = %v, want agent binding", binding, actingAgent)
	}
}

// A failed agent-pinned read must not silence a notification the fallback can
// still deliver.
func TestTryDeliverInbox_AgentBotLookupFailureFallsBack(t *testing.T) {
	t.Parallel()
	q := &fakeOutboundQueries{
		memberBinding:  db.ChannelUserBinding{ChannelUserID: "T_USER_1"},
		agentMemberErr: errors.New("connection reset"),
		workspace:      db.Workspace{Slug: "acme"},
	}
	o, instID, conn := newOutboundWithConn(t, q)
	q.memberBinding.InstallationID = instID

	if !o.tryDeliverInbox(context.Background(), agentInboxItem("new_comment", "55555555-5555-5555-5555-555555555555"),
		"33333333-3333-3333-3333-333333333333", "44444444-4444-4444-4444-444444444444") {
		t.Fatal("tryDeliverInbox returned false; a failed agent-bot read must fall back")
	}
	if body := conn.sendBody(t, 0); body["chatid"] != "T_USER_1" {
		t.Errorf("inbox push chatid = %v, want the fallback bot", body["chatid"])
	}
}

// The other half of the multi-bot rule. Preferring the acting agent's bot must
// not make a notification LESS deliverable than the recipient-wide route was:
// when agent A's bot has no live socket anywhere in the fleet, the push has to
// fall back to the bot the recipient-wide lookup names — the same route that
// carried this notification before the agent's bot was preferred.
func TestTryDeliverInbox_FallsBackWhenTheActingAgentsBotHasNoLiveSender(t *testing.T) {
	t.Parallel()
	q := &fakeOutboundQueries{workspace: db.Workspace{Slug: "acme"}}
	agentInstID := mustUUID("aaaaaaaa-1111-1111-1111-111111111111") // registered nowhere: no socket on any replica
	fallbackInstID := mustUUID("bbbbbbbb-2222-2222-2222-222222222222")
	reg := newSendersRegistry()
	conn := &recordingConn{}
	reg.set(fallbackInstID, conn.autoAck(newWSSender(conn, nil)))
	o := NewOutbound(q, reg, nil, slog.Default())
	q.agentMemberBinding = db.ChannelUserBinding{ChannelUserID: "T_AGENT_A_BOT", InstallationID: agentInstID}
	q.memberBinding = db.ChannelUserBinding{ChannelUserID: "T_LATEST_BOT", InstallationID: fallbackInstID}

	if !o.tryDeliverInbox(context.Background(), agentInboxItem("new_comment", "55555555-5555-5555-5555-555555555555"),
		"33333333-3333-3333-3333-333333333333", "44444444-4444-4444-4444-444444444444") {
		t.Fatal("tryDeliverInbox returned false; the recipient-wide binding still has a live socket")
	}
	if body := conn.sendBody(t, 0); body["chatid"] != "T_LATEST_BOT" {
		t.Errorf("inbox push chatid = %v, want the recipient-wide bot", body["chatid"])
	}
}

// A registered socket that refuses the write deadline is a second shape of the
// same proof: SetWriteDeadline runs before WriteMessage, so nothing could have
// reached the wire, and the recipient-wide bot is still owed the push.
func TestTryDeliverInbox_FallsBackWhenTheActingAgentsBotWriteIsRefused(t *testing.T) {
	t.Parallel()
	q := &fakeOutboundQueries{workspace: db.Workspace{Slug: "acme"}}
	agentInstID := mustUUID("aaaaaaaa-1111-1111-1111-111111111111")
	fallbackInstID := mustUUID("bbbbbbbb-2222-2222-2222-222222222222")
	reg := newSendersRegistry()
	// Agent A's socket is up, but it will not accept a frame.
	refusing := &deadlineRefusingConn{recordingConn: &recordingConn{}}
	reg.set(agentInstID, refusing.recordingConn.autoAck(newWSSender(refusing, nil)))
	conn := &recordingConn{}
	reg.set(fallbackInstID, conn.autoAck(newWSSender(conn, nil)))
	o := NewOutbound(q, reg, nil, slog.Default())
	q.agentMemberBinding = db.ChannelUserBinding{ChannelUserID: "T_AGENT_A_BOT", InstallationID: agentInstID}
	q.memberBinding = db.ChannelUserBinding{ChannelUserID: "T_LATEST_BOT", InstallationID: fallbackInstID}

	if !o.tryDeliverInbox(context.Background(), agentInboxItem("new_comment", "55555555-5555-5555-5555-555555555555"),
		"33333333-3333-3333-3333-333333333333", "44444444-4444-4444-4444-444444444444") {
		t.Fatal("tryDeliverInbox returned false; a refused write is provably undelivered and must fall back")
	}
	if body := conn.sendBody(t, 0); body["chatid"] != "T_LATEST_BOT" {
		t.Errorf("inbox push chatid = %v, want the recipient-wide bot", body["chatid"])
	}
}

// The flip side of the fallback: a send whose fate is UNKNOWN — here, the
// verdict never came back — may already be in the member's chat, so the
// recipient-wide bot is deliberately NOT tried. Duplicating the card is worse
// than a late one.
func TestTryDeliverInbox_DoesNotFallBackOnAnUncertainSend(t *testing.T) {
	t.Parallel()
	q := &fakeOutboundQueries{workspace: db.Workspace{Slug: "acme"}}
	agentInstID := mustUUID("aaaaaaaa-1111-1111-1111-111111111111")
	fallbackInstID := mustUUID("bbbbbbbb-2222-2222-2222-222222222222")
	reg := newSendersRegistry()
	agentConn := &recordingConn{swallowAckFromSend: 1}
	agentSender := newWSSender(agentConn, nil)
	agentSender.ackTimeout = 50 * time.Millisecond
	reg.set(agentInstID, agentConn.autoAck(agentSender))
	fallbackConn := &recordingConn{}
	reg.set(fallbackInstID, fallbackConn.autoAck(newWSSender(fallbackConn, nil)))
	o := NewOutbound(q, reg, nil, slog.Default())
	q.agentMemberBinding = db.ChannelUserBinding{ChannelUserID: "T_AGENT_A_BOT", InstallationID: agentInstID}
	q.memberBinding = db.ChannelUserBinding{ChannelUserID: "T_LATEST_BOT", InstallationID: fallbackInstID}

	if o.tryDeliverInbox(context.Background(), agentInboxItem("new_comment", "55555555-5555-5555-5555-555555555555"),
		"33333333-3333-3333-3333-333333333333", "44444444-4444-4444-4444-444444444444") {
		t.Error("tryDeliverInbox returned true for a send whose verdict never came back")
	}
	if frames := fallbackConn.sendFrames(); len(frames) != 0 {
		t.Errorf("the recipient-wide bot was tried after an uncertain send: %d frames", len(frames))
	}
}

// TestTryDeliverInbox_TriStateRelayMapping pins what each relay verdict means
// to the fallback decision. Only a verdict that PROVES the card did not reach
// WeCom may be re-routed: relayNotWired (no relay attached) and relayNoHolder
// (published, but no replica ever took the delivery claim). relayAccepted is a
// delivery; relayUncertain may already be one, so it must stay put.
func TestTryDeliverInbox_TriStateRelayMapping(t *testing.T) {
	t.Parallel()
	const agentID = "55555555-5555-5555-5555-555555555555"
	for _, tc := range []struct {
		name          string
		state         relayPublish
		wantDelivered bool
		wantFallback  int
	}{
		{"accepted is a delivery", relayAccepted, true, 0},
		{"uncertain is not re-routed", relayUncertain, false, 0},
		{"no holder falls back", relayNoHolder, true, 1},
		{"no relay falls back", relayNotWired, true, 1},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			q := &fakeOutboundQueries{workspace: db.Workspace{Slug: "acme"}}
			agentInstID := mustUUID("aaaaaaaa-1111-1111-1111-111111111111") // no socket here
			fallbackInstID := mustUUID("bbbbbbbb-2222-2222-2222-222222222222")
			reg := newSendersRegistry()
			conn := &recordingConn{}
			reg.set(fallbackInstID, conn.autoAck(newWSSender(conn, nil)))
			relay := &scriptedRelay{state: tc.state}
			o := NewOutbound(q, reg, nil, slog.Default(), WithRelay(relay))
			q.agentMemberBinding = db.ChannelUserBinding{ChannelUserID: "T_AGENT_A_BOT", InstallationID: agentInstID}
			q.memberBinding = db.ChannelUserBinding{ChannelUserID: "T_LATEST_BOT", InstallationID: fallbackInstID}

			got := o.tryDeliverInbox(context.Background(), agentInboxItem("new_comment", agentID),
				"33333333-3333-3333-3333-333333333333", "44444444-4444-4444-4444-444444444444")
			if got != tc.wantDelivered {
				t.Errorf("tryDeliverInbox = %v, want %v", got, tc.wantDelivered)
			}
			if n := len(conn.sendFrames()); n != tc.wantFallback {
				t.Errorf("the recipient-wide bot was sent %d cards, want %d", n, tc.wantFallback)
			}
		})
	}
}

// TestTryDeliverInbox_OnlyTheAttemptWithASecondRouteWaits pins the split the
// latency tests are about: the relay is asked to WAIT for a verdict only on the
// agent-attributed attempt, because only that one has the recipient-wide bot
// behind it. A member-authored push has no fallback at all, and the fallback
// attempt has nothing behind it, so neither may hold the request's goroutine.
func TestTryDeliverInbox_OnlyTheAttemptWithASecondRouteWaits(t *testing.T) {
	t.Parallel()
	agentInstID := mustUUID("aaaaaaaa-1111-1111-1111-111111111111")
	fallbackInstID := mustUUID("bbbbbbbb-2222-2222-2222-222222222222")
	const agentID = "55555555-5555-5555-5555-555555555555"

	// Agent-authored, neither bot reachable here: the agent attempt waits (and
	// misses), then the fallback attempt runs -- and must not wait again.
	t.Run("agent attributed", func(t *testing.T) {
		t.Parallel()
		q := &fakeOutboundQueries{workspace: db.Workspace{Slug: "acme"}}
		relay := &scriptedRelay{state: relayNoHolder}
		o := NewOutbound(q, newSendersRegistry(), nil, slog.Default(), WithRelay(relay))
		q.agentMemberBinding = db.ChannelUserBinding{ChannelUserID: "T_AGENT_BOT", InstallationID: agentInstID}
		q.memberBinding = db.ChannelUserBinding{ChannelUserID: "T_LATEST_BOT", InstallationID: fallbackInstID}

		if o.tryDeliverInbox(context.Background(), agentInboxItem("new_comment", agentID),
			"33333333-3333-3333-3333-333333333333", "44444444-4444-4444-4444-444444444444") {
			t.Error("tryDeliverInbox = true; neither bot is reachable and no verdict was a delivery")
		}
		if len(relay.awaited) != 2 || !relay.awaited[0] || relay.awaited[1] {
			t.Errorf("awaited = %v, want the agent attempt to wait and the fallback attempt not to", relay.awaited)
		}
	})

	// Member-authored: the recipient-wide binding is the only route, so the one
	// attempt must not wait for a verdict nothing could act on.
	t.Run("member authored", func(t *testing.T) {
		t.Parallel()
		q := &fakeOutboundQueries{workspace: db.Workspace{Slug: "acme"}}
		relay := &scriptedRelay{state: relayNoHolder}
		o := NewOutbound(q, newSendersRegistry(), nil, slog.Default(), WithRelay(relay))
		q.memberBinding = db.ChannelUserBinding{ChannelUserID: "T_LATEST_BOT", InstallationID: fallbackInstID}

		item := agentInboxItem("new_comment", agentID)
		item["actor_type"] = util.TextToPtr(pgtype.Text{String: "member", Valid: true})
		if o.tryDeliverInbox(context.Background(), item,
			"33333333-3333-3333-3333-333333333333", "44444444-4444-4444-4444-444444444444") {
			t.Error("tryDeliverInbox = true; the only bot is unreachable")
		}
		if len(relay.awaited) != 1 || relay.awaited[0] {
			t.Errorf("awaited = %v, want the single member-authored attempt not to wait", relay.awaited)
		}
	})
}

// scriptedRelay is the router seam with a canned verdict, so the tri-state
// mapping in pushInbox can be pinned without a bus or a claim store.
type scriptedRelay struct {
	state relayPublish
	// awaited records whether the attempt that produced the verdict asked the
	// relay to WAIT for it. Only the agent-attributed attempt may, which is the
	// distinction the latency tests are about.
	awaited []bool
	frames  []relayFrame
}

func (r *scriptedRelay) publish(f relayFrame, _ string) relayPublish {
	r.frames = append(r.frames, f)
	r.awaited = append(r.awaited, false)
	return r.state
}

func (r *scriptedRelay) publishAwaitingHolder(_ context.Context, f relayFrame, _ string) relayPublish {
	r.frames = append(r.frames, f)
	r.awaited = append(r.awaited, true)
	return r.state
}

// deadlineRefusingConn is a socket whose write deadline cannot be set, which is
// the one write failure raised before WriteMessage is entered (ws_sender.go's
// writeLocked). It is the "provably nothing left this process" case the
// fallback is owed for.
type deadlineRefusingConn struct {
	*recordingConn
}

func (c *deadlineRefusingConn) SetWriteDeadline(time.Time) error {
	return errors.New("write deadline refused")
}

// inboxActorAgent reads the payload the way both publishers spell it, and
// answers "no agent" for everything else — an actor that is a member, a
// missing field, a nil pointer, or an id that is not a UUID.
func TestInboxActorAgent(t *testing.T) {
	t.Parallel()
	agentID := "55555555-5555-5555-5555-555555555555"
	for _, tc := range []struct {
		name string
		item map[string]any
		want string
	}{
		{name: "pointer fields, as published", item: agentInboxItem("new_comment", agentID), want: agentID},
		{name: "plain fields, as re-encoded", want: agentID, item: map[string]any{
			"actor_type": "agent", "actor_id": agentID,
		}},
		{name: "member actor", want: "", item: map[string]any{
			"actor_type": util.TextToPtr(pgtype.Text{String: "member", Valid: true}),
			"actor_id":   util.UUIDToPtr(mustUUID(agentID)),
		}},
		{name: "no actor", want: "", item: map[string]any{"actor_type": (*string)(nil)}},
		{name: "agent actor with no id", want: "", item: map[string]any{
			"actor_type": util.TextToPtr(pgtype.Text{String: "agent", Valid: true}),
		}},
		{name: "agent actor with an unparsable id", want: "", item: map[string]any{
			"actor_type": "agent", "actor_id": "not-a-uuid",
		}},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := inboxActorAgent(tc.item)
			if tc.want == "" {
				if ok {
					t.Errorf("inboxActorAgent = %q, want no agent", util.UUIDToString(got))
				}
				return
			}
			if !ok || util.UUIDToString(got) != tc.want {
				t.Errorf("inboxActorAgent = (%q, %v), want (%s, true)", util.UUIDToString(got), ok, tc.want)
			}
		})
	}
}

// agentInboxItem is one issue-comment notification as the listeners publish
// it: a member recipient, and the agent whose comment it is as the actor —
// behind pointers, which is how inbox.Deliver builds the map.
func agentInboxItem(notifType, agentID string) map[string]any {
	return map[string]any{
		"recipient_type": "member",
		"recipient_id":   "33333333-3333-3333-3333-333333333333",
		"workspace_id":   "44444444-4444-4444-4444-444444444444",
		"type":           notifType,
		"title":          "An issue",
		"actor_type":     util.TextToPtr(pgtype.Text{String: "agent", Valid: true}),
		"actor_id":       util.UUIDToPtr(mustUUID(agentID)),
	}
}

func TestHandleInboxNew_IgnoresNonMemberRecipient(t *testing.T) {
	t.Parallel()
	// memberErr set so that if it somehow reached the query it would no-op;
	// the recipient_type guard should return before any query.
	q := &fakeOutboundQueries{memberErr: errors.New("must not be called")}
	o, _, conn := newOutboundWithConn(t, q)
	o.handleInboxNew(events.Event{Payload: map[string]any{
		"item": map[string]any{"recipient_type": "agent", "recipient_id": "x", "workspace_id": "y"},
	}})
	if len(conn.frames) != 0 {
		t.Errorf("agent recipient should not be pushed to, got %d frames", len(conn.frames))
	}
}

func TestChatDoneContent(t *testing.T) {
	t.Parallel()
	if got := chatDoneContent(protocol.ChatDonePayload{Content: "typed"}); got != "typed" {
		t.Errorf("typed payload = %q, want typed", got)
	}
	roundTripped := map[string]any{"content": "mapped"}
	if got := chatDoneContent(roundTripped); got != "mapped" {
		t.Errorf("map payload = %q, want mapped", got)
	}
	if got := chatDoneContent(map[string]any{"other": 1}); got != "" {
		t.Errorf("payload without content = %q, want empty", got)
	}
	if got := chatDoneContent(json.RawMessage(`{}`)); got != "" {
		t.Errorf("unknown payload type = %q, want empty", got)
	}
}

// TestProcessEvent_DoesNotPushAWebUIAnswerIntoTheRoom is the privacy case. A
// session that originated in WeCom can be continued from the Multica web UI,
// and that answer belongs only in Multica. Without the origin gate it is
// pushed to the bound chat — which in a group means in front of everyone in
// the room, an answer to a question none of them saw asked.
func TestProcessEvent_DoesNotPushAWebUIAnswerIntoTheRoom(t *testing.T) {
	t.Parallel()
	q := &fakeOutboundQueries{
		sessionBinding:  db.ChannelChatSessionBinding{ChannelChatID: "CHAT_1", ChatType: "group"},
		installation:    db.ChannelInstallation{Status: string(InstallationActive)},
		channelIngested: askedInTheWebUI(), // asked in the web UI, not over WeCom
	}
	q.fileTask(t, "33333333-3333-3333-3333-333333333333")
	o, instID, conn := newOutboundWithConn(t, q)
	q.sessionBinding.InstallationID = instID
	q.installation.ID = instID

	err := o.processEvent(context.Background(), events.Event{
		ChatSessionID: "22222222-2222-2222-2222-222222222222",
		Payload: protocol.ChatDonePayload{
			Content: "something the room was never meant to read",
			TaskID:  "33333333-3333-3333-3333-333333333333",
		},
	})
	if err != nil {
		t.Fatalf("processEvent: %v", err)
	}
	conn.mu.Lock()
	n := len(conn.frames)
	conn.mu.Unlock()
	if n != 0 {
		t.Fatalf("a web-UI answer was pushed into the WeCom chat (%d frame(s) written)", n)
	}
}

// An origin that cannot be established must fail closed — silence is
// recoverable, a leak is not.
func TestProcessEvent_FailsClosedWhenTheTaskIdIsMissing(t *testing.T) {
	t.Parallel()
	q := &fakeOutboundQueries{
		sessionBinding: db.ChannelChatSessionBinding{ChannelChatID: "CHAT_1", ChatType: "group"},
		installation:   db.ChannelInstallation{Status: string(InstallationActive)},
		// Stamped as a WeCom question, and deliberately so: the gate would say
		// deliver if it were ever consulted. Nothing here is refused for want
		// of a permissive origin — it is refused for want of an id to ask
		// about. No task row is filed, because there is no id to file one under.
		channelIngested: askedOverWecom(),
	}
	o, instID, conn := newOutboundWithConn(t, q)
	q.sessionBinding.InstallationID = instID
	q.installation.ID = instID

	// No TaskID anywhere: the envelope's is empty and the payload carries none.
	err := o.processEvent(context.Background(), events.Event{
		ChatSessionID: "22222222-2222-2222-2222-222222222222",
		Payload:       protocol.ChatDonePayload{Content: "unattributable"},
	})
	if err != nil {
		t.Fatalf("processEvent: %v", err)
	}
	conn.mu.Lock()
	n := len(conn.frames)
	conn.mu.Unlock()
	if n != 0 {
		t.Fatalf("delivered a completion whose origin could not be established (%d frame(s))", n)
	}
}
