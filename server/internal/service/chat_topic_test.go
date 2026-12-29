package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/featureflag"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// ---- Pure helpers ----

func TestParseChatTopicRouterAnswer(t *testing.T) {
	cases := []struct {
		raw  string
		ok   bool
		want ChatTopicRouterAnswer
	}{
		{"T7", true, ChatTopicRouterAnswer{Kind: ChatTopicRouterHit, Number: 7}},
		{"  t12. ", true, ChatTopicRouterAnswer{Kind: ChatTopicRouterHit, Number: 12}},
		{"`T3`", true, ChatTopicRouterAnswer{Kind: ChatTopicRouterHit, Number: 3}},
		{"general", true, ChatTopicRouterAnswer{Kind: ChatTopicRouterGeneral}},
		{"General.", true, ChatTopicRouterAnswer{Kind: ChatTopicRouterGeneral}},
		{"new: Release   upgrade", true, ChatTopicRouterAnswer{Kind: ChatTopicRouterNew, Title: "Release upgrade"}},
		{`NEW: "Docs"`, true, ChatTopicRouterAnswer{Kind: ChatTopicRouterNew, Title: "Docs"}},
		{"T2: Billing export bug", true, ChatTopicRouterAnswer{Kind: ChatTopicRouterHit, Number: 2}},
		{"general: small talk", true, ChatTopicRouterAnswer{Kind: ChatTopicRouterGeneral}},
		{"generally T2", false, ChatTopicRouterAnswer{}},
		{"T0", false, ChatTopicRouterAnswer{}},
		{"T0: nothing", false, ChatTopicRouterAnswer{}},
		{"T7 because it matches", false, ChatTopicRouterAnswer{}},
		// Only the first non-empty line counts; what follows is ignored.
		{"T7\ngeneral", true, ChatTopicRouterAnswer{Kind: ChatTopicRouterHit, Number: 7}},
		{"T3: Q1 planning doc\nBecause it mentions the doc", true, ChatTopicRouterAnswer{Kind: ChatTopicRouterHit, Number: 3}},
		{"\n\nT2\n", true, ChatTopicRouterAnswer{Kind: ChatTopicRouterHit, Number: 2}},
		{"general\nsmall talk", true, ChatTopicRouterAnswer{Kind: ChatTopicRouterGeneral}},
		{"\r\n  new: Docs\r\nA fresh subject", true, ChatTopicRouterAnswer{Kind: ChatTopicRouterNew, Title: "Docs"}},
		{"The message belongs to T7.\nT7", false, ChatTopicRouterAnswer{}},
		{"\n \n", false, ChatTopicRouterAnswer{}},
		{"new:", false, ChatTopicRouterAnswer{}},
		{"new: " + strings.Repeat("x", ChatTopicTitleMax+1), false, ChatTopicRouterAnswer{}},
		{"", false, ChatTopicRouterAnswer{}},
		{"The message belongs to T7.", false, ChatTopicRouterAnswer{}},
	}
	for _, tc := range cases {
		got, ok := ParseChatTopicRouterAnswer(tc.raw)
		if ok != tc.ok || got != tc.want {
			t.Errorf("ParseChatTopicRouterAnswer(%q) = %+v, %v; want %+v, %v", tc.raw, got, ok, tc.want, tc.ok)
		}
	}
}

func TestNormalizeChatTopicNoteAssignsIDsAndStamps(t *testing.T) {
	now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	actor := ChatTopicNoteActor{Type: "agent", ID: "agent-1", TaskID: "task-1"}
	answered := "2026-03-01T00:00:00Z"
	in := ChatTopicNoteBody{
		Summary: "  Upgrade the release pipeline  ",
		Status:  "waiting\non   review",
		Decisions: []ChatTopicDecision{
			{ID: "d4", Text: "Ship on Friday"},
			{Text: "Keep the old runner"},
			{ID: "d4", Text: "A repeated id gets a new one"},
		},
		OpenQuestions: []ChatTopicQuestion{
			{Text: "Which region first?"},
			{Text: "Old question", Answer: "Yes", AnsweredAt: &answered},
			{Text: "Answered without a time", Answer: "No"},
		},
		Links: []ChatTopicLink{{Kind: "pull_request", Ref: "acme/app#12", Title: " The   PR "}},
	}
	out, raw, err := normalizeChatTopicNote(in, actor, now)
	if err != nil {
		t.Fatal(err)
	}
	if out.Summary != "Upgrade the release pipeline" || out.Status != "waiting on review" {
		t.Fatalf("summary/status = %q / %q", out.Summary, out.Status)
	}
	ids := []string{out.Decisions[0].ID, out.Decisions[1].ID, out.Decisions[2].ID}
	if ids[0] != "d4" || ids[1] != "d5" || ids[2] != "d6" {
		t.Fatalf("decision ids = %v, want d4 d5 d6", ids)
	}
	if d := out.Decisions[1]; d.At != "2026-03-04T05:06:07Z" || d.ByType != "agent" || d.ByID != "agent-1" {
		t.Fatalf("decision stamp = %+v", d)
	}
	q := out.OpenQuestions
	if q[0].ID != "q1" || q[0].TaskID == nil || *q[0].TaskID != "task-1" || q[0].Answered() {
		t.Fatalf("open question = %+v, want q1 asked by task-1", q[0])
	}
	if q[1].TaskID != nil || !q[1].Answered() || *q[1].AnsweredAt != answered {
		t.Fatalf("answered question = %+v", q[1])
	}
	if !q[2].Answered() || *q[2].AnsweredAt != "2026-03-04T05:06:07Z" {
		t.Fatalf("an answer without a time is answered now: %+v", q[2])
	}
	if l := out.Links[0]; l.ID != "l1" || l.Title != "The PR" {
		t.Fatalf("link = %+v", l)
	}
	if len(raw) == 0 || len(raw) > ChatTopicNoteMaxBytes {
		t.Fatalf("raw body size = %d", len(raw))
	}
}

func TestNormalizeChatTopicNoteLimits(t *testing.T) {
	now := time.Now()
	actor := ChatTopicNoteActor{Type: "member", ID: "u"}
	many := func(n int) []ChatTopicDecision {
		out := make([]ChatTopicDecision, n)
		for i := range out {
			out[i] = ChatTopicDecision{Text: fmt.Sprintf("decision %d", i)}
		}
		return out
	}
	questions := func(open, answered int) []ChatTopicQuestion {
		out := []ChatTopicQuestion{}
		for i := 0; i < answered; i++ {
			at := time.Date(2026, 1, 1+i, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)
			out = append(out, ChatTopicQuestion{Text: fmt.Sprintf("answered %d", i), AskedAt: at, Answer: "ok"})
		}
		for i := 0; i < open; i++ {
			out = append(out, ChatTopicQuestion{Text: fmt.Sprintf("open %d", i)})
		}
		return out
	}
	limit := []struct {
		name string
		body ChatTopicNoteBody
	}{
		{"summary", ChatTopicNoteBody{Summary: strings.Repeat("s", ChatTopicNoteSummaryMax+1)}},
		{"status", ChatTopicNoteBody{Status: strings.Repeat("s", ChatTopicNoteStatusMax+1)}},
		{"decisions", ChatTopicNoteBody{Decisions: many(ChatTopicNoteMaxDecisions + 1)}},
		{"decision text", ChatTopicNoteBody{Decisions: []ChatTopicDecision{{Text: strings.Repeat("x", ChatTopicNoteItemTextMax+1)}}}},
		{"open questions", ChatTopicNoteBody{OpenQuestions: questions(ChatTopicNoteMaxOpenQuestions+1, 0)}},
		{"links", ChatTopicNoteBody{Links: make([]ChatTopicLink, ChatTopicNoteMaxLinks+1)}},
		{"bytes", ChatTopicNoteBody{Summary: strings.Repeat("é", 1900), Decisions: []ChatTopicDecision{{Text: strings.Repeat("é", 500)}, {Text: strings.Repeat("é", 500)}, {Text: strings.Repeat("é", 500)}, {Text: strings.Repeat("é", 500)}, {Text: strings.Repeat("é", 500)}}}},
	}
	for _, tc := range limit {
		if tc.name == "links" {
			for i := range tc.body.Links {
				tc.body.Links[i] = ChatTopicLink{Kind: "url", Ref: "https://example.test"}
			}
		}
		if _, _, err := normalizeChatTopicNote(tc.body, actor, now); !errors.Is(err, ErrChatTopicNoteLimit) {
			t.Errorf("%s: err = %v, want a note limit error", tc.name, err)
		}
	}

	// Answered questions beyond the total are pruned oldest first, never the
	// open ones.
	out, _, err := normalizeChatTopicNote(ChatTopicNoteBody{OpenQuestions: questions(15, 10)}, actor, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.OpenQuestions) != ChatTopicNoteMaxQuestions || len(out.UnansweredQuestions()) != 15 {
		t.Fatalf("kept %d questions (%d open), want %d with all 15 open", len(out.OpenQuestions), len(out.UnansweredQuestions()), ChatTopicNoteMaxQuestions)
	}
	for _, q := range out.OpenQuestions {
		if q.Text == "answered 0" || q.Text == "answered 4" {
			t.Fatalf("oldest answered question %q was kept", q.Text)
		}
	}

	if _, _, err := normalizeChatTopicNote(ChatTopicNoteBody{Links: []ChatTopicLink{{Kind: "ftp", Ref: "x"}}}, actor, now); !errors.Is(err, ErrChatTopicInput) {
		t.Fatalf("unknown link kind: err = %v, want an input error", err)
	}
}

func TestChatTopicResumeFor(t *testing.T) {
	runtime := util.MustParseUUID("11111111-1111-1111-1111-111111111111")
	other := util.MustParseUUID("22222222-2222-2222-2222-222222222222")
	now := time.Now()
	session := db.ChatSession{WorkDir: pgtype.Text{String: "/chat", Valid: true}}
	task := db.AgentTaskQueue{RuntimeID: runtime}
	sized := func(base, last int32) db.ChatTopic {
		return db.ChatTopic{
			SessionID:         pgtype.Text{String: "topic-session", Valid: true},
			RuntimeID:         runtime,
			BaseContextTokens: pgtype.Int4{Int32: base, Valid: true},
			LastContextTokens: pgtype.Int4{Int32: last, Valid: true},
		}
	}
	// A large fixed setup alone never counts against the budget.
	topic := sized(70_000, 150_000)
	r := ChatTopicResumeFor(session, topic, task, now)
	if r.Restart || r.PriorSessionID != "topic-session" || r.PriorWorkDir != "/chat" {
		t.Fatalf("resume with 80k of history = %+v", r)
	}

	topic.RuntimeID = other
	if r := ChatTopicResumeFor(session, topic, task, now); r.PriorSessionID != "" {
		t.Fatalf("another runtime's session was resumed: %+v", r)
	}
	topic.RuntimeID = runtime

	topic = sized(70_000, 70_000+ChatTopicDefaultContextBudget+1)
	r = ChatTopicResumeFor(session, topic, task, now)
	if !r.Restart || r.PriorSessionID != "" || !r.NotBefore.Valid {
		t.Fatalf("history over the default budget = %+v, want a restart", r)
	}
	if r := ChatTopicResumeFor(session, sized(70_000, 70_000+ChatTopicDefaultContextBudget), task, now); r.Restart {
		t.Fatalf("history at the budget restarted: %+v", r)
	}

	// Without both measurements there is no history and no restart.
	unmeasured := topic
	unmeasured.BaseContextTokens = pgtype.Int4{}
	if r := ChatTopicResumeFor(session, unmeasured, task, now); r.Restart {
		t.Fatalf("a topic without a measured base restarted: %+v", r)
	}
	unmeasured = topic
	unmeasured.LastContextTokens = pgtype.Int4{}
	if r := ChatTopicResumeFor(session, unmeasured, task, now); r.Restart {
		t.Fatalf("a topic without a measured last call restarted: %+v", r)
	}

	session.TopicContextBudget = pgtype.Int4{Int32: 0, Valid: true}
	if r := ChatTopicResumeFor(session, sized(0, 2_000_000_000), task, now); r.Restart {
		t.Fatalf("a budget of 0 never restarts: %+v", r)
	}
	session.TopicContextBudget = pgtype.Int4{Int32: 1000, Valid: true}
	topic = sized(60_000, 61_001)
	topic.WorkDir = pgtype.Text{String: "/topic", Valid: true}
	if r := ChatTopicResumeFor(session, topic, task, now); !r.Restart || r.PriorWorkDir != "/topic" {
		t.Fatalf("history over a chat budget = %+v", r)
	}
}

func TestRenderChatTopicContext(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	topic := db.ChatTopic{Number: 7, Title: "Release upgrade", Status: ChatTopicStatusOpen}
	others := []ChatTopicView{
		{Topic: db.ChatTopic{Number: 3, Title: "Staging", Status: ChatTopicStatusOpen, LastActivityAt: pgtype.Timestamptz{Time: now.Add(-2 * time.Hour), Valid: true}}, OpenQuestionCount: 1},
		{Topic: db.ChatTopic{Number: 5, Title: "Docs", Status: ChatTopicStatusClosed, LastActivityAt: pgtype.Timestamptz{Time: now, Valid: true}}},
	}
	block := RenderChatTopicContext(ChatTopicContextInput{
		Topic: &topic,
		Note: ChatTopicNoteBody{
			Status:        "Waiting on review",
			Summary:       "Move the pipeline to the new runner.",
			Decisions:     []ChatTopicDecision{{Text: "Ship Friday", At: "2026-12-16T10:00:00Z"}},
			OpenQuestions: []ChatTopicQuestion{{ID: "q3", Text: "Which region?", AskedAt: "2026-12-16T10:00:00Z"}},
			Links:         []ChatTopicLink{{Kind: "pull_request", Ref: "acme/app#123", Title: "Runner"}},
		},
		Recent: []db.ChatMessage{
			{Role: "user", Content: "Can we ship?", CreatedAt: pgtype.Timestamptz{Time: now.Add(-time.Hour), Valid: true}},
			{Role: "assistant", Content: "Yes,\nafter review.", CreatedAt: pgtype.Timestamptz{Time: now.Add(-time.Hour), Valid: true}},
		},
		Others: others,
		Now:    now,
	})
	for _, want := range []string{
		`[Topic] This turn belongs to topic T7 "Release upgrade" in this chat.`,
		"Status: Waiting on review\n",
		"Summary: Move the pipeline to the new runner.\n",
		"- Ship Friday (Dec 16)\n",
		"- q3: Which region? (asked Dec 16)\n",
		"- pull_request: acme/app#123 (Runner)\n",
		"- person (Dec 16 11:00): Can we ship?\n",
		"- you (Dec 16 11:00): Yes, after review.\n",
		`- T3 "Staging" (1 open question, 2 h ago)`,
		`- T5 "Docs" (closed)`,
		"multica chat topic --help",
	} {
		if !strings.Contains(block, want) {
			t.Errorf("block lacks %q:\n%s", want, block)
		}
	}

	empty := RenderChatTopicContext(ChatTopicContextInput{Topic: &topic, Now: now})
	for _, absent := range []string{"Status:", "Summary:", "Decisions:", "Open questions:", "Links:", "Recent messages", "[Other topics]"} {
		if strings.Contains(empty, absent) {
			t.Errorf("empty sections must be omitted; found %q in:\n%s", absent, empty)
		}
	}

	general := RenderChatTopicContext(ChatTopicContextInput{Others: others, Now: now})
	if !strings.Contains(general, "general stream") || !strings.Contains(general, `T3 "Staging"`) || strings.Contains(general, "Summary:") {
		t.Errorf("general block:\n%s", general)
	}
	if got := RenderChatTopicContext(ChatTopicContextInput{Now: now}); got != "" {
		t.Errorf("a general turn with no active topics gets no block, got %q", got)
	}
}

// ---- Database-backed ----

type fakeTopicLLM struct {
	answer string
	err    error
	calls  int
	prompt string
}

func (f *fakeTopicLLM) Enabled() bool { return true }

func (f *fakeTopicLLM) GenerateText(_ context.Context, _, _, user string) (string, error) {
	f.calls++
	f.prompt = user
	return f.answer, f.err
}

type fakeTopicRouterMetrics struct{ results []string }

func (m *fakeTopicRouterMetrics) RecordChatTopicRouter(result string, _ float64) {
	m.results = append(m.results, result)
}

type chatTopicFixture struct {
	fx      *testutil.Fixture
	q       *db.Queries
	tasks   *TaskService
	topics  *ChatTopicService
	llm     *fakeTopicLLM
	metrics *fakeTopicRouterMetrics
	agent   string
	runtime string
	session db.ChatSession
}

func newChatTopicFixture(t *testing.T) *chatTopicFixture {
	t.Helper()
	pool := sharedTestPool(t)
	fx := testutil.New(pool, "", "")
	suffix := fmt.Sprint(time.Now().UnixNano())
	owner := fx.User(t, "Topic owner", "chat-topic-"+suffix+"@example.test")
	workspace := fx.Workspace(t, "Chat topics", "chat-topic-"+suffix, testutil.Cols{"issue_prefix": "TP"})
	fx.UserID, fx.WorkspaceID = owner, workspace
	fx.Member(t, workspace, owner, "owner")
	runtime := fx.Runtime(t, "Topic runtime")
	agent := fx.Agent(t, "Topic agent", runtime)
	sessionID := fx.ChatSession(t, agent)
	t.Cleanup(func() {
		ctx := context.Background()
		q := db.New(pool)
		_ = q.DeleteChatTopicsBySession(ctx, util.MustParseUUID(sessionID))
		pool.Exec(ctx, "DELETE FROM chat_message WHERE chat_session_id = $1", sessionID)
		pool.Exec(ctx, "DELETE FROM chat_wakeup WHERE chat_session_id = $1", sessionID)
		pool.Exec(ctx, "DELETE FROM agent_task_queue WHERE chat_session_id = $1", sessionID)
	})
	q := db.New(pool)
	session, err := q.GetChatSession(context.Background(), util.MustParseUUID(sessionID))
	if err != nil {
		t.Fatal(err)
	}
	provider := featureflag.NewStaticProvider()
	provider.Set(featureflags.ChatTopics, featureflag.Rule{Default: true})
	tasks := &TaskService{Queries: q, TxStarter: pool, Bus: events.New(), FeatureFlags: featureflag.NewService(provider)}
	f := &chatTopicFixture{fx: fx, q: q, tasks: tasks, llm: &fakeTopicLLM{}, metrics: &fakeTopicRouterMetrics{}, agent: agent, runtime: runtime, session: session}
	f.topics = &ChatTopicService{Tasks: tasks, LLM: f.llm, Metrics: f.metrics}
	return f
}

func (f *chatTopicFixture) create(t *testing.T, title string) db.ChatTopic {
	t.Helper()
	topic, err := f.topics.Create(context.Background(), f.session, title, "member", util.MustParseUUID(f.fx.UserID))
	if err != nil {
		t.Fatalf("create topic %q: %v", title, err)
	}
	return topic
}

// turn stores one finished exchange: the person's message, and the agent's
// reply through the task that answered it.
func (f *chatTopicFixture) turn(t *testing.T, topicID pgtype.UUID, status string) (db.AgentTaskQueue, db.ChatMessage) {
	t.Helper()
	cols := testutil.Cols{"runtime_id": f.runtime, "chat_session_id": util.UUIDToString(f.session.ID), "status": status}
	if topicID.Valid {
		cols["chat_topic_id"] = util.UUIDToString(topicID)
	}
	taskID := f.fx.Task(t, f.agent, cols)
	f.fx.Exec(t, "UPDATE agent_task_queue SET chat_input_task_id = id WHERE id = $1", taskID)
	task, err := f.q.GetAgentTask(context.Background(), util.MustParseUUID(taskID))
	if err != nil {
		t.Fatal(err)
	}
	user, err := f.q.CreateChatMessage(context.Background(), db.CreateChatMessageParams{
		ID: dbid.NewV7(), ChatSessionID: f.session.ID, Role: "user", Content: "question", TaskID: task.ID,
		TopicID: topicID, TopicFiledBy: pgtype.Text{String: ChatTopicFiledByPerson, Valid: topicID.Valid},
	})
	if err != nil {
		t.Fatal(err)
	}
	return task, user
}

func (f *chatTopicFixture) reply(t *testing.T, task db.AgentTaskQueue, content string) db.ChatMessage {
	t.Helper()
	msg, err := f.q.CreateChatMessage(context.Background(), db.CreateChatMessageParams{
		ID: dbid.NewV7(), ChatSessionID: f.session.ID, Role: "assistant", Content: content, TaskID: task.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	return msg
}

func TestChatTopicFilingOrder(t *testing.T) {
	f := newChatTopicFixture(t)
	ctx := context.Background()

	// No open topic: nothing is filed, and the router is never asked.
	f.llm.answer = "general"
	if filing, err := f.topics.File(ctx, f.session, "", "hello"); err != nil || filing.Filed() || f.llm.calls != 0 {
		t.Fatalf("filing without topics = %+v, %v (router calls %d)", filing, err, f.llm.calls)
	}

	release := f.create(t, "Release upgrade")
	docs := f.create(t, "Docs")

	// 1. An explicit topic, or the general stream.
	if filing, err := f.topics.File(ctx, f.session, util.UUIDToString(docs.ID), "T1: still docs"); err != nil || filing.TopicID != docs.ID || filing.FiledBy != ChatTopicFiledByPerson {
		t.Fatalf("explicit topic = %+v, %v", filing, err)
	}
	if filing, err := f.topics.File(ctx, f.session, ChatTopicGeneral, "T1: anything"); err != nil || filing.TopicID.Valid || filing.FiledBy != ChatTopicFiledByPerson {
		t.Fatalf("explicit general = %+v, %v", filing, err)
	}
	if _, err := f.topics.File(ctx, f.session, "not-a-topic", "x"); !errors.Is(err, ErrChatTopicInput) {
		t.Fatalf("bad explicit topic: err = %v", err)
	}

	// 2. A T<n>: prefix.
	if filing, err := f.topics.File(ctx, f.session, "", "  t1: when do we ship?"); err != nil || filing.TopicID != release.ID || filing.FiledBy != ChatTopicFiledByPrefix {
		t.Fatalf("prefix = %+v, %v", filing, err)
	}

	// 3. A short reply to the question the latest reply asked.
	task, _ := f.turn(t, docs.ID, "completed")
	f.reply(t, task, "Should the guide cover Windows?")
	if _, err := f.topics.WriteNote(ctx, docs.ID, 0, ChatTopicNoteBody{OpenQuestions: []ChatTopicQuestion{{Text: "Cover Windows?"}}},
		ChatTopicNoteActor{Type: "agent", ID: f.agent, TaskID: util.UUIDToString(task.ID)}); err != nil {
		t.Fatal(err)
	}
	if filing, err := f.topics.File(ctx, f.session, "", "yes please"); err != nil || filing.TopicID != docs.ID || filing.FiledBy != ChatTopicFiledByReply {
		t.Fatalf("reply = %+v, %v", filing, err)
	}
	if f.llm.calls != 0 {
		t.Fatalf("the router ran before the cheaper rules: %d calls", f.llm.calls)
	}

	// 4. The router: a hit, a new topic, the general stream.
	long := strings.Repeat("a long message about the pipeline ", 20)
	f.llm.answer = "T1"
	if filing, err := f.topics.File(ctx, f.session, "", long); err != nil || filing.TopicID != release.ID || filing.FiledBy != ChatTopicFiledByRouter {
		t.Fatalf("router hit = %+v, %v", filing, err)
	}
	if !strings.Contains(f.llm.prompt, `T1 "Release upgrade"`) || !strings.Contains(f.llm.prompt, "Latest assistant reply (topic T2)") {
		t.Fatalf("router prompt:\n%s", f.llm.prompt)
	}
	f.llm.answer = "new: Billing export"
	filing, err := f.topics.File(ctx, f.session, "", long)
	if err != nil || filing.Created == nil || filing.Created.Title != "Billing export" || filing.Created.CreatedByType != "system" || filing.TopicID != filing.Created.ID {
		t.Fatalf("router new = %+v, %v", filing, err)
	}
	f.llm.answer = "general"
	if filing, err := f.topics.File(ctx, f.session, "", long); err != nil || filing.TopicID.Valid || filing.FiledBy != ChatTopicFiledByRouter {
		t.Fatalf("router general = %+v, %v", filing, err)
	}

	// 5. The fallback after a failed or off-contract answer: the topic of the
	// latest message while it is open, else general.
	// The unusable answer is logged by its shape only, never its text.
	var logs bytes.Buffer
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo})))
	f.llm.answer = "I think T1\nprivate plan"
	filing, err = f.topics.File(ctx, f.session, "", long)
	slog.SetDefault(prevLogger)
	if err != nil || filing.TopicID != docs.ID || filing.FiledBy != ChatTopicFiledByFallback {
		t.Fatalf("fallback = %+v, %v", filing, err)
	}
	line := logs.String()
	if !strings.Contains(line, "chat topic router answer unusable; falling back") ||
		!strings.Contains(line, "chat_session_id="+util.UUIDToString(f.session.ID)) ||
		!strings.Contains(line, "answer_runes=23") || !strings.Contains(line, "answer_lines=2") ||
		strings.Contains(line, "private plan") || strings.Contains(line, "I think") {
		t.Fatalf("unusable answer log:\n%s", line)
	}
	f.llm.answer, f.llm.err = "", errors.New("timeout")
	closed := ChatTopicStatusClosed
	if _, err := f.topics.Update(ctx, docs, nil, &closed); err != nil {
		t.Fatal(err)
	}
	if filing, err := f.topics.File(ctx, f.session, "", long); err != nil || filing.TopicID.Valid || filing.FiledBy != ChatTopicFiledByFallback {
		t.Fatalf("fallback after the latest topic closed = %+v, %v", filing, err)
	}

	want := []string{ChatTopicRouterHit, ChatTopicRouterNew, ChatTopicRouterGeneral, ChatTopicRouterFailure, ChatTopicRouterFailure}
	if strings.Join(f.metrics.results, ",") != strings.Join(want, ",") {
		t.Fatalf("router metrics = %v, want %v", f.metrics.results, want)
	}
}

func TestChatTopicNoteCASAndRevisions(t *testing.T) {
	f := newChatTopicFixture(t)
	ctx := context.Background()
	topic := f.create(t, "Release")
	actor := ChatTopicNoteActor{Type: "member", ID: f.fx.UserID}

	empty, err := f.topics.GetNote(ctx, topic.ID)
	if err != nil || empty.Revision != 0 || empty.Body.Decisions == nil {
		t.Fatalf("unwritten note = %+v, %v", empty, err)
	}
	first, err := f.topics.WriteNote(ctx, topic.ID, 0, ChatTopicNoteBody{Summary: "one"}, actor)
	if err != nil || first.Revision != 1 {
		t.Fatalf("first write = %+v, %v", first, err)
	}
	_, err = f.topics.WriteNote(ctx, topic.ID, 0, ChatTopicNoteBody{Summary: "stale"}, actor)
	var conflict *ChatTopicNoteConflictError
	if !errors.As(err, &conflict) || !errors.Is(err, ErrChatTopicNoteConflict) || conflict.Current.Revision != 1 || conflict.Current.Body.Summary != "one" {
		t.Fatalf("stale write: err = %v", err)
	}
	if _, err := f.topics.WriteNote(ctx, topic.ID, 1, ChatTopicNoteBody{Summary: strings.Repeat("x", ChatTopicNoteSummaryMax+1)}, actor); !errors.Is(err, ErrChatTopicNoteLimit) {
		t.Fatalf("over the limit: err = %v", err)
	}

	for rev := int32(1); rev < ChatTopicNoteRevisionsKept+3; rev++ {
		if _, err := f.topics.WriteNote(ctx, topic.ID, rev, ChatTopicNoteBody{Summary: fmt.Sprint(rev + 1)}, actor); err != nil {
			t.Fatalf("write revision %d: %v", rev+1, err)
		}
	}
	revisions, err := f.topics.ListNoteRevisions(ctx, topic.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	newest := int32(ChatTopicNoteRevisionsKept + 3)
	if len(revisions) != ChatTopicNoteRevisionsKept || revisions[0].Revision != newest || revisions[len(revisions)-1].Revision != newest-ChatTopicNoteRevisionsKept+1 {
		t.Fatalf("kept %d revisions, newest %d", len(revisions), revisions[0].Revision)
	}
	view, err := f.topics.View(ctx, topic.ID)
	if err != nil || view.StatusLine != "" || !view.Topic.UpdatedAt.Time.After(topic.UpdatedAt.Time) {
		t.Fatalf("topic after note writes = %+v, %v", view, err)
	}
}

func TestChatTopicMerge(t *testing.T) {
	f := newChatTopicFixture(t)
	ctx := context.Background()
	source := f.create(t, "Staging")
	target := f.create(t, "Release")
	actor := ChatTopicNoteActor{Type: "member", ID: f.fx.UserID}
	if _, err := f.topics.WriteNote(ctx, source.ID, 0, ChatTopicNoteBody{
		Decisions:     []ChatTopicDecision{{Text: "Use the new cluster"}},
		OpenQuestions: []ChatTopicQuestion{{Text: "Who owns staging?"}},
		Links:         []ChatTopicLink{{Kind: "url", Ref: "https://example.test/staging"}},
	}, actor); err != nil {
		t.Fatal(err)
	}
	if _, err := f.topics.WriteNote(ctx, target.ID, 0, ChatTopicNoteBody{Summary: "Ship it", Decisions: []ChatTopicDecision{{Text: "Friday"}}}, actor); err != nil {
		t.Fatal(err)
	}
	queued, msg := f.turn(t, source.ID, "queued")
	running, _ := f.turn(t, source.ID, "running")

	result, err := f.topics.Merge(ctx, f.session.ID, source.ID, target.ID, actor)
	if err != nil {
		t.Fatal(err)
	}
	if result.Source.Status != ChatTopicStatusMerged || result.Source.MergedIntoID != target.ID || result.TargetNote == nil {
		t.Fatalf("merge result = %+v", result)
	}
	note, _ := f.topics.GetNote(ctx, target.ID)
	if note.Body.Summary != "Ship it" || len(note.Body.Decisions) != 2 || len(note.Body.OpenQuestions) != 1 || len(note.Body.Links) != 1 || note.Body.Decisions[1].ID != "d2" {
		t.Fatalf("merged note = %+v", note.Body)
	}
	moved, _ := f.q.GetChatMessage(ctx, msg.ID)
	if moved.TopicID != target.ID {
		t.Fatalf("message stayed in the merged topic: %+v", moved)
	}
	if got, _ := f.q.GetAgentTask(ctx, queued.ID); got.ChatTopicID != target.ID {
		t.Fatalf("queued turn did not move: %+v", got.ChatTopicID)
	}
	if got, _ := f.q.GetAgentTask(ctx, running.ID); got.ChatTopicID != source.ID {
		t.Fatalf("a running turn must keep its topic: %+v", got.ChatTopicID)
	}
	resolved, err := f.topics.Resolve(ctx, f.session.ID, ChatTopicRef(source.Number))
	if err != nil || resolved.ID != target.ID {
		t.Fatalf("merged reference resolves to %+v, %v", resolved, err)
	}
	if _, err := f.topics.Merge(ctx, f.session.ID, source.ID, target.ID, actor); !errors.Is(err, ErrChatTopicMerged) {
		t.Fatalf("merging a merged topic: err = %v", err)
	}
	if _, err := f.topics.Merge(ctx, f.session.ID, target.ID, target.ID, actor); !errors.Is(err, ErrChatTopicInput) {
		t.Fatalf("merging into itself: err = %v", err)
	}
	views, _ := f.topics.List(ctx, f.session.ID, []string{ChatTopicStatusOpen, ChatTopicStatusClosed})
	if len(views) != 1 || views[0].Topic.ID != target.ID || views[0].OpenQuestionCount != 1 {
		t.Fatalf("topics after merge = %+v", views)
	}
}

func TestChatTopicMoveMessage(t *testing.T) {
	f := newChatTopicFixture(t)
	ctx := context.Background()
	release := f.create(t, "Release")
	_, queuedMsg := f.turn(t, pgtype.UUID{}, "queued")
	runningTask, runningMsg := f.turn(t, pgtype.UUID{}, "running")

	moved, err := f.topics.MoveMessage(ctx, f.session.ID, queuedMsg.ID, release.ID, ChatTopicFiledByMove)
	if err != nil || !moved.TaskMoved || moved.Message.TopicID != release.ID || moved.Message.TopicFiledBy.String != ChatTopicFiledByMove {
		t.Fatalf("move a queued turn's message = %+v, %v", moved, err)
	}
	if task, _ := f.q.GetAgentTask(ctx, queuedMsg.TaskID); task.ChatTopicID != release.ID {
		t.Fatalf("queued turn's topic = %v", task.ChatTopicID)
	}
	moved, err = f.topics.MoveMessage(ctx, f.session.ID, runningMsg.ID, release.ID, ChatTopicFiledByAgent)
	if err != nil || moved.TaskMoved {
		t.Fatalf("move a running turn's message = %+v, %v", moved, err)
	}
	if task, _ := f.q.GetAgentTask(ctx, runningTask.ID); task.ChatTopicID.Valid {
		t.Fatalf("a running turn must keep its topic, got %v", task.ChatTopicID)
	}
	moved, err = f.topics.MoveMessage(ctx, f.session.ID, queuedMsg.ID, pgtype.UUID{}, ChatTopicFiledByMove)
	if err != nil || moved.Message.TopicID.Valid {
		t.Fatalf("move back to general = %+v, %v", moved, err)
	}
	if _, err := f.topics.MoveMessage(ctx, f.session.ID, dbid.NewV7(), release.ID, ChatTopicFiledByMove); !errors.Is(err, ErrChatMessageNotFound) {
		t.Fatalf("unknown message: err = %v", err)
	}
}

func TestChatTopicAssistantReplyInheritsTurnTopic(t *testing.T) {
	f := newChatTopicFixture(t)
	ctx := context.Background()
	topic := f.create(t, "Release")
	before, _ := f.q.GetChatTopic(ctx, topic.ID)
	task, _ := f.turn(t, topic.ID, "running")
	reply := f.reply(t, task, "Done")
	if reply.TopicID != topic.ID || reply.TopicFiledBy.Valid {
		t.Fatalf("reply topic = %v filed by %v, want the turn's topic", reply.TopicID, reply.TopicFiledBy)
	}
	after, _ := f.q.GetChatTopic(ctx, topic.ID)
	if !after.LastActivityAt.Time.After(before.LastActivityAt.Time) {
		t.Fatal("a message must bump the topic's last activity")
	}
}

// A topic turn's completion writes the topic's resume pointer and its measured
// size; the chat-wide pointer stays with general turns.
func TestChatTopicTurnPointer(t *testing.T) {
	f := newChatTopicFixture(t)
	ctx := context.Background()
	topic := f.create(t, "Release")
	task, _ := f.turn(t, topic.ID, "running")
	write := func(turn TurnContextTokens, fresh bool) db.ChatTopic {
		t.Helper()
		if err := f.tasks.runInTx(ctx, func(qtx *db.Queries) error {
			return updateChatTurnResumePointer(ctx, qtx, task, "provider-session", "/work", task.RuntimeID, turn, fresh)
		}); err != nil {
			t.Fatal(err)
		}
		got, err := f.q.GetChatTopic(ctx, topic.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	sizes := func(got db.ChatTopic) [2]int32 {
		return [2]int32{got.BaseContextTokens.Int32, got.LastContextTokens.Int32}
	}

	// The first measured turn of a session sets its base.
	got := write(TurnContextTokens{FirstCall: 60_000, LastCall: 72_000}, false)
	if got.SessionID.String != "provider-session" || got.WorkDir.String != "/work" || got.RuntimeID != task.RuntimeID || sizes(got) != [2]int32{60_000, 72_000} {
		t.Fatalf("topic pointer = %+v", got)
	}
	session, _ := f.q.GetChatSession(ctx, f.session.ID)
	if session.SessionID.Valid {
		t.Fatalf("a topic turn wrote the chat-wide pointer: %+v", session.SessionID)
	}

	// A resumed turn keeps the base and moves the last call.
	if got := write(TurnContextTokens{FirstCall: 73_000, LastCall: 90_000}, false); sizes(got) != [2]int32{60_000, 90_000} {
		t.Fatalf("resumed turn sizes = %v", sizes(got))
	}
	// A turn that measured nothing leaves both alone.
	if got := write(TurnContextTokens{}, false); sizes(got) != [2]int32{60_000, 90_000} || !got.BaseContextTokens.Valid {
		t.Fatalf("unmeasured turn sizes = %v", sizes(got))
	}
	if got := write(TurnContextTokens{LastCall: 95_000}, false); sizes(got) != [2]int32{60_000, 90_000} {
		t.Fatalf("half-measured turn sizes = %v", sizes(got))
	}
	// A turn that left its session for a new one starts a new base.
	if got := write(TurnContextTokens{FirstCall: 58_000, LastCall: 61_000}, true); sizes(got) != [2]int32{58_000, 61_000} {
		t.Fatalf("fresh-session turn sizes = %v", sizes(got))
	}

	if err := f.tasks.runInTx(ctx, func(qtx *db.Queries) error {
		return clearChatTurnResumePointerIfMatches(ctx, qtx, task, "provider-session")
	}); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.q.GetChatTopic(ctx, topic.ID); got.SessionID.Valid {
		t.Fatalf("retired session still on the topic: %+v", got.SessionID)
	}

	// A fresh session clears the sizes; its first turn sets the new base.
	if err := f.tasks.MarkChatTopicFreshSession(ctx, topic.ID, true); err != nil {
		t.Fatal(err)
	}
	got, _ = f.q.GetChatTopic(ctx, topic.ID)
	if got.LastContextTokens.Valid || got.BaseContextTokens.Valid || !got.RestartedAt.Valid {
		t.Fatalf("restarted topic = %+v", got)
	}
	if got := write(TurnContextTokens{FirstCall: 62_000, LastCall: 64_000}, false); sizes(got) != [2]int32{62_000, 64_000} {
		t.Fatalf("first turn after a restart sizes = %v", sizes(got))
	}
}

// A chat keeps one resume pointer per agent. A topic turn resumes its topic's
// session instead, so it neither writes that record nor clears it, and an
// overflow in a topic restarts only that topic.
func TestChatTopicTurnLeavesChatWideStateAlone(t *testing.T) {
	f := newChatTopicFixture(t)
	ctx := context.Background()
	topic := f.create(t, "Release")
	topicTask, _ := f.turn(t, topic.ID, "running")
	generalTask, _ := f.turn(t, pgtype.UUID{}, "running")
	inTx := func(run func(qtx *db.Queries) error) {
		t.Helper()
		if err := f.tasks.runInTx(ctx, run); err != nil {
			t.Fatal(err)
		}
	}
	agentState := func() (db.ChatSessionAgentState, error) {
		return f.q.GetChatSessionAgentState(ctx, db.GetChatSessionAgentStateParams{ChatSessionID: f.session.ID, AgentID: topicTask.AgentID})
	}

	inTx(func(qtx *db.Queries) error {
		return updateChatTurnResumePointer(ctx, qtx, topicTask, "topic-session", "/work", topicTask.RuntimeID, TurnContextTokens{}, false)
	})
	if got, err := agentState(); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("a topic turn wrote the agent's chat state: %+v, %v", got, err)
	}
	inTx(func(qtx *db.Queries) error {
		return updateChatTurnResumePointer(ctx, qtx, generalTask, "general-session", "/work", generalTask.RuntimeID, TurnContextTokens{}, false)
	})
	if got, err := agentState(); err != nil || got.SessionID.String != "general-session" {
		t.Fatalf("general turn's chat state = %+v, %v", got, err)
	}
	inTx(func(qtx *db.Queries) error {
		return clearChatTurnResumePointerIfMatches(ctx, qtx, topicTask, "general-session")
	})
	if got, err := agentState(); err != nil || got.SessionID.String != "general-session" {
		t.Fatalf("a topic turn cleared the agent's chat state: %+v, %v", got, err)
	}

	inTx(func(qtx *db.Queries) error { return stampChatTurnRollover(ctx, qtx, topicTask) })
	if got, _ := f.q.GetChatTopic(ctx, topic.ID); !got.RestartedAt.Valid || got.SessionID.Valid {
		t.Fatalf("overflowed topic = %+v", got)
	}
	if got, _ := f.q.GetChatSession(ctx, f.session.ID); got.SessionRolloverAt.Valid {
		t.Fatalf("a topic overflow stamped the chat: %+v", got.SessionRolloverAt)
	}
	inTx(func(qtx *db.Queries) error { return stampChatTurnRollover(ctx, qtx, generalTask) })
	if got, _ := f.q.GetChatSession(ctx, f.session.ID); !got.SessionRolloverAt.Valid {
		t.Fatal("a general overflow did not stamp the chat")
	}
}

// The completion path carries the daemon's measured call contexts to the
// topic, and a completion without them leaves the topic's sizes alone.
func TestChatTopicCompletionRecordsCallContexts(t *testing.T) {
	f := newChatTopicFixture(t)
	ctx := context.Background()
	topic := f.create(t, "Release")

	first, _ := f.turn(t, topic.ID, "running")
	if _, _, err := f.tasks.CompleteTaskWithTurnContext(ctx, first.ID, []byte(`{"output":"done"}`), "provider-session", "/work", "", false, "", "",
		TurnContextTokens{FirstCall: 55_000, LastCall: 70_000}); err != nil {
		t.Fatal(err)
	}
	got, _ := f.q.GetChatTopic(ctx, topic.ID)
	if got.SessionID.String != "provider-session" || got.BaseContextTokens.Int32 != 55_000 || got.LastContextTokens.Int32 != 70_000 {
		t.Fatalf("topic after a measured turn = %+v", got)
	}

	second, _ := f.turn(t, topic.ID, "running")
	if _, _, err := f.tasks.CompleteTaskWithTransition(ctx, second.ID, []byte(`{"output":"done"}`), "provider-session", "/work", "", false, "", ""); err != nil {
		t.Fatal(err)
	}
	got, _ = f.q.GetChatTopic(ctx, topic.ID)
	if got.BaseContextTokens.Int32 != 55_000 || got.LastContextTokens.Int32 != 70_000 {
		t.Fatalf("an unmeasured completion changed the sizes: %+v", got)
	}

	third, _ := f.turn(t, topic.ID, "running")
	if _, _, err := f.tasks.FailTaskWithTransition(ctx, third.ID, protocol.TaskFailRequest{
		Error: "stopped", SessionID: "provider-session", FailureReason: "timeout",
		FirstCallContextTokens: 71_000, LastCallContextTokens: 99_000,
	}); err != nil {
		t.Fatal(err)
	}
	got, _ = f.q.GetChatTopic(ctx, topic.ID)
	if got.BaseContextTokens.Int32 != 55_000 || got.LastContextTokens.Int32 != 99_000 {
		t.Fatalf("topic after a measured failed turn = %+v", got)
	}
}

func TestChatWakeupFiresIntoTopic(t *testing.T) {
	f := newChatWakeupFixture(t)
	ctx := context.Background()
	provider := featureflag.NewStaticProvider()
	provider.Set(featureflags.ChatTopics, featureflag.Rule{Default: true})
	f.svc.Tasks.FeatureFlags = featureflag.NewService(provider)
	topics := &ChatTopicService{Tasks: f.svc.Tasks}
	session, err := f.q.GetChatSession(ctx, f.source.ChatSessionID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.q.DeleteChatTopicsBySession(context.Background(), session.ID) })
	release, err := topics.Create(ctx, session, "Release", "member", pgtype.UUID{})
	if err != nil {
		t.Fatal(err)
	}
	docs, err := topics.Create(ctx, session, "Docs", "member", pgtype.UUID{})
	if err != nil {
		t.Fatal(err)
	}
	f.fx.Exec(t, "UPDATE agent_task_queue SET chat_topic_id = $1 WHERE id = $2", util.UUIDToString(release.ID), util.UUIDToString(f.source.ID))
	f.source.ChatTopicID = release.ID

	inherited := f.create(t, ChatWakeupInput{AfterSeconds: 60})
	general := f.create(t, ChatWakeupInput{AfterSeconds: 60, Topic: "general"})
	other := f.create(t, ChatWakeupInput{AfterSeconds: 60, Topic: "T2"})
	if inherited.TopicID != release.ID || general.TopicID.Valid || other.TopicID != docs.ID {
		t.Fatalf("wakeup topics = %v / %v / %v", inherited.TopicID, general.TopicID, other.TopicID)
	}
	if _, err := f.svc.Create(ctx, f.source, ChatWakeupInput{Title: "x", Instruction: "y", AfterSeconds: 60, Topic: "T9"}); !errors.Is(err, ErrChatWakeupInput) {
		t.Fatalf("unknown topic: err = %v", err)
	}

	// Merged meanwhile: the wakeup follows the merge, and a closed target
	// still receives it.
	if _, err := topics.Merge(ctx, session.ID, docs.ID, release.ID, ChatTopicNoteActor{Type: "member"}); err != nil {
		t.Fatal(err)
	}
	closed := ChatTopicStatusClosed
	if _, err := topics.Update(ctx, release, nil, &closed); err != nil {
		t.Fatal(err)
	}
	f.dueNow(t, other.ID)
	fired := f.process(t, other.ID)
	task, msg := f.turn(t, fired)
	if task.ChatTopicID != release.ID || msg.TopicID != release.ID || msg.TopicFiledBy.String != ChatTopicFiledByWakeup {
		t.Fatalf("wakeup turn topic = %v, message %v (%v)", task.ChatTopicID, msg.TopicID, msg.TopicFiledBy)
	}
	f.dueNow(t, general.ID)
	task, msg = f.turn(t, f.process(t, general.ID))
	if task.ChatTopicID.Valid || msg.TopicID.Valid || msg.TopicFiledBy.Valid {
		t.Fatalf("general wakeup turn = %v / %v", task.ChatTopicID, msg.TopicID)
	}
}
