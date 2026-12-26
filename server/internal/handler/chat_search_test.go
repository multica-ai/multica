package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// chatMessage seeds one assistant message. Its minute orders it among the
// other messages, inside its session and across sessions.
func chatMessage(t *testing.T, session, kind, text string, minute int) {
	t.Helper()
	dbfx.Insert(t, "chat_message", testutil.Cols{
		"chat_session_id": session, "role": "assistant", "message_kind": kind, "content": text,
		"created_at": testutil.Raw(fmt.Sprintf("'2026-01-01 00:%02d:00+00'::timestamptz", minute)),
	})
}

// searchChatsAs runs the search as userID, with the workspace and member
// context the router's middleware would set.
func searchChatsAs(t *testing.T, userID, query string) *testutil.Response {
	t.Helper()
	req := chatPendingCtxAs(t, newRequestAs(userID, http.MethodGet, "/api/chat/sessions/search?"+query, nil), userID)
	return testutil.Call(t, testHandler.SearchChatSessions, req)
}

func hitIDs(hits []SearchChatResponse) []string {
	ids := make([]string, len(hits))
	for i, hit := range hits {
		ids[i] = hit.ID
	}
	return ids
}

func TestSearchChatSessions(t *testing.T) {
	private, _, member := privateAgentTestFixture(t)
	agent := createHandlerTestAgent(t, "Chat search", []byte("[]"))
	mine := testutil.Cols{"creator_id": member}
	active := dbfx.ChatSession(t, agent, mine)
	archived := dbfx.ChatSession(t, agent, testutil.Cols{"creator_id": member, "status": "archived"})
	project := dbfx.Project(t, "Chat search")
	main := dbfx.ChatSession(t, agent, testutil.Cols{"creator_id": member, "project_id": project, "is_project_main": true})
	channel := dbfx.ChatSession(t, agent, testutil.Cols{"creator_id": member, "project_id": project, "is_project_channel": true})
	const phrase = "发布 Release_50%"
	chatMessage(t, main, "message", phrase, 11)
	chatMessage(t, channel, "message", phrase, 10)
	chatMessage(t, active, "message", "old "+phrase, 1)
	chatMessage(t, active, "message", strings.Repeat("前", 800)+"最新 "+phrase+strings.Repeat("后", 800), 9)
	chatMessage(t, active, "message", "unrelated", 5)
	chatMessage(t, archived, "message", "Release_50% 预定周五发布", 8)
	chatMessage(t, dbfx.ChatSession(t, agent), "message", phrase, 7)
	chatMessage(t, dbfx.ChatSession(t, private, mine), "message", phrase, 7)
	builder := dbfx.Agent(t, "Builder", "", testutil.Cols{"kind": "system", "owner_id": member})
	chatMessage(t, dbfx.ChatSession(t, builder, mine), "message", phrase, 7)
	other := dbfx.Workspace(t, "Other", "chat-search-other")
	chatMessage(t, dbfx.ChatSession(t, agent, testutil.Cols{"workspace_id": other, "creator_id": member}), "message", phrase, 7)
	chatMessage(t, dbfx.ChatSession(t, agent, mine), "message", "发布 ReleaseX500", 7)
	// The other kind the transcript shows.
	opening := dbfx.ChatSession(t, agent, mine)
	chatMessage(t, opening, "onboarding_opening", phrase, 6)
	// The known internal kinds and one no server knows yet: only the two
	// listed kinds are searched, so a kind added later stays out by default.
	hidden := dbfx.ChatSession(t, agent, mine)
	for _, kind := range []string{"channel_command", "onboarding_kickoff", "hidden_context", "wakeup", "no_response", "future_internal"} {
		chatMessage(t, hidden, kind, phrase, 7)
	}
	search := func(limit string) []SearchChatResponse {
		t.Helper()
		var out struct{ Chats []SearchChatResponse }
		searchChatsAs(t, member, "q="+url.QueryEscape(strings.ToLower(phrase))+"&limit="+limit).
			Want(http.StatusOK).JSON(&out)
		return out.Chats
	}
	hits := search("10")
	// A phrase hit outranks a newer message that only holds its terms.
	if got := hitIDs(hits); !slices.Equal(got, []string{active, opening, archived}) {
		t.Fatalf("expected only the member's visible chats, phrase hits newest first: %+v", hits)
	}
	if got := hits[0].MatchedSnippet; !strings.Contains(got, "最新 "+phrase) || len([]rune(got)) > 150 {
		t.Fatalf("expected a centered excerpt of the latest phrase match, got %q", got)
	}
	if got := hits[1].MatchedSnippet; got != phrase {
		t.Fatalf("expected the onboarding opening's own text, got %q", got)
	}
	if limited := search("1"); !slices.Equal(hitIDs(limited), []string{active}) {
		t.Fatalf("unexpected limited results: %+v", limited)
	}
}

func TestSearchChatSessionsPrefersPhraseHits(t *testing.T) {
	member := createPlainMember(t, "chat-search-phrase@multica.test")
	agent := createHandlerTestAgent(t, "Chat search phrase", []byte("[]"))
	mine := testutil.Cols{"creator_id": member}
	loose := dbfx.ChatSession(t, agent, mine)
	exact := dbfx.ChatSession(t, agent, mine)
	older := dbfx.ChatSession(t, agent, mine)
	const phrase = "发布 notes"
	chatMessage(t, loose, "message", "notes 已发布", 9)
	// Newer than the phrase in its own session.
	chatMessage(t, exact, "message", "notes 已发布", 8)
	chatMessage(t, exact, "message", "请 "+phrase+" 说明", 7)
	chatMessage(t, older, "message", phrase, 1)

	var out struct{ Chats []SearchChatResponse }
	searchChatsAs(t, member, "q="+url.QueryEscape(phrase)).Want(http.StatusOK).JSON(&out)
	// Across sessions the phrase outranks the newer loose match, and inside a
	// session it picks the message the excerpt comes from.
	if got := hitIDs(out.Chats); !slices.Equal(got, []string{exact, older, loose}) {
		t.Fatalf("expected phrase hits newest first, then the loose hit: %+v", out.Chats)
	}
	if got := out.Chats[0].MatchedSnippet; got != "请 "+phrase+" 说明" {
		t.Fatalf("expected the phrase message as the excerpt, got %q", got)
	}
	if got := out.Chats[2].MatchedSnippet; got != "notes 已发布" {
		t.Fatalf("expected the loose match as its own excerpt, got %q", got)
	}
}

func TestSearchChatSessionsBoundsTheTerms(t *testing.T) {
	member := createPlainMember(t, "chat-search-terms@multica.test")
	agent := createHandlerTestAgent(t, "Chat search terms", []byte("[]"))
	chatMessage(t, dbfx.ChatSession(t, agent, testutil.Cols{"creator_id": member}), "message", "t1 t2 t3 t4 t5 t6 done", 1)
	search := func(query string) int {
		t.Helper()
		var out struct{ Chats []SearchChatResponse }
		searchChatsAs(t, member, "q="+url.QueryEscape(query)).Want(http.StatusOK).JSON(&out)
		return len(out.Chats)
	}
	// A seventh term is dropped rather than scanned for.
	if hits := search("t1 t2 t3 t4 t5 t6 missing"); hits != 1 {
		t.Fatalf("a seventh term still filtered the search: %d chats", hits)
	}
	if hits := search("t1 t2 t3 t4 t5 missing"); hits != 0 {
		t.Fatalf("a sixth term was dropped: %d chats", hits)
	}
	// A repeat does not spend the cap in place of a distinct term.
	if hits := search("t1 t1 t2 t3 t4 t5 missing"); hits != 0 {
		t.Fatalf("a repeat hid the sixth distinct term: %d chats", hits)
	}
}

func TestSearchChatSessionsRejectsEmptyQuery(t *testing.T) {
	for _, query := range []string{"", "q=", "q=%20%09"} {
		searchChatsAs(t, testUserID, query).Want(http.StatusBadRequest)
	}
}

func TestSearchChatSessionsClampsLimit(t *testing.T) {
	member := createPlainMember(t, "chat-search-limit@multica.test")
	agent := createHandlerTestAgent(t, "Chat search limit", []byte("[]"))
	for range 51 {
		chatMessage(t, dbfx.ChatSession(t, agent, testutil.Cols{"creator_id": member}), "message", "clamp needle", 1)
	}
	search := func(limit string) []SearchChatResponse {
		t.Helper()
		var out struct{ Chats []SearchChatResponse }
		searchChatsAs(t, member, "q=clamp+needle&limit="+limit).Want(http.StatusOK).JSON(&out)
		return out.Chats
	}
	if hits := search("500"); len(hits) != 50 {
		t.Fatalf("limit 500 returned %d chats, want the cap of 50", len(hits))
	}
	if hits := search("0"); len(hits) != 20 {
		t.Fatalf("limit 0 returned %d chats, want the default of 20", len(hits))
	}
}

func TestSearchChatSessionsSkipsTheQueryWithoutAccessibleAgents(t *testing.T) {
	// A workspace without agents: its member reaches none.
	workspace := dbfx.Workspace(t, "No agents", "chat-search-no-agents")
	member := dbfx.User(t, "No agents", "chat-search-no-agents@multica.test")
	dbfx.Member(t, workspace, member, "member")
	memberRow, err := testHandler.Queries.GetMemberByUserAndWorkspace(context.Background(), db.GetMemberByUserAndWorkspaceParams{
		UserID: util.MustParseUUID(member), WorkspaceID: util.MustParseUUID(workspace),
	})
	if err != nil {
		t.Fatalf("load member row: %v", err)
	}
	// A search that ran would fail here.
	h := *testHandler
	h.TxStarter = searchFailureTxStarter{tx: searchFailureTx{err: errors.New("the search ran")}}
	req := newRequestAs(member, http.MethodGet, "/api/chat/sessions/search?q=needle", nil)
	req = req.WithContext(middleware.SetMemberContext(req.Context(), workspace, memberRow))
	res := testutil.Call(t, h.SearchChatSessions, req).Want(http.StatusOK)
	if body := strings.TrimSpace(res.Text()); body != `{"chats":[]}` {
		t.Fatalf("expected an empty list, got %s", body)
	}
}

func TestSearchChatSessionsRefusesGuest(t *testing.T) {
	agent := createHandlerTestAgent(t, "Chat search guest", []byte("[]"))
	guest := createPlainMember(t, "chat-search-guest@multica.test")
	// The chat predates the demotion, on an agent a guest can still reach.
	chatMessage(t, dbfx.ChatSession(t, agent, testutil.Cols{"creator_id": guest}), "message", "guest needle", 1)
	dbfx.Exec(t, `UPDATE member SET role = 'guest' WHERE workspace_id = $1 AND user_id = $2`, testWorkspaceID, guest)
	const search = "/api/chat/sessions/search?q=guest+needle"

	// As the router serves it, behind the workspace middleware.
	guestRequest(t, testHandler.SearchChatSessions, guest, http.MethodGet, search, nil).Want(http.StatusForbidden)
	// And called directly, with the guest's member row in the context.
	searchChatsAs(t, guest, "q=guest+needle").Want(http.StatusForbidden)
}

func TestSearchChatSessionsCancellationAndTimeout(t *testing.T) {
	dbfx.Agent(t, "Search errors", testRuntimeID)
	for _, status := range []int{499, http.StatusServiceUnavailable} {
		req := chatPendingCtxAs(t, newRequest("GET", "/api/chat/sessions/search?q=needle", nil), testUserID)
		ctx, cancel := context.WithCancel(req.Context())
		tx := searchFailureTx{err: &pgconn.PgError{Code: "57014"}}
		if status == 499 {
			tx.cancel = cancel
		}
		h := *testHandler
		h.TxStarter = searchFailureTxStarter{tx: tx}
		res := testutil.Call(t, h.SearchChatSessions, req.WithContext(ctx)).Want(status)
		cancel()
		if status == 499 && res.Body.Len() != 0 {
			t.Fatalf("disconnected search wrote a body: %s", res.Body.String())
		}
	}
}
