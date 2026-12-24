package handler

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/llm"
)

func TestSanitizeDescriptionForLLMStripsAttachmentURLsAndMentionUUIDs(t *testing.T) {
	raw := "请 [@林晓](mention://member/01950000-0000-7000-8000-000000000001) 看一下报错截图\n" +
		"![error.png](https://cdn.example.com/ws/att.png?X-Amz-Signature=secret123)\n" +
		"[report.pdf](https://app.example.com/api/attachments/01950000-0000-7000-8000-000000000002/download)\n" +
		"以及 [性能文档](https://docs.example.com/perf)"

	got := sanitizeDescriptionForLLM(raw)
	if !strings.Contains(got, "@林晓") {
		t.Fatalf("expected display name preserved, got %q", got)
	}
	if !strings.Contains(got, "性能文档") {
		t.Fatalf("expected ordinary link text preserved, got %q", got)
	}
	for _, forbidden := range []string{"01950000-0000-7000-8000-000000000001", "01950000-0000-7000-8000-000000000002", "secret123", "/api/attachments/", "cdn.example.com"} {
		if strings.Contains(got, forbidden) {
			t.Fatalf("sanitized text leaked %q: %q", forbidden, got)
		}
	}
}

func TestParseIssueTitleJSONHandlesThinkAndFormatting(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "plain json",
			raw:  `{"title":"Fix login redirect loop"}`,
			want: "Fix login redirect loop",
		},
		{
			name: "think block and wrapped label",
			raw:  "<think>reasoning here</think>\n{\"title\":\"「标题：修复深色模式登录对比度」。\"}",
			want: "修复深色模式登录对比度",
		},
		{
			name: "fenced json",
			raw:  "```json\n{\"title\": \"Title: Optimize quick issue creation.\"}\n```",
			want: "Optimize quick issue creation",
		},
		{
			name: "invalid json returns empty",
			raw:  "not json at all",
			want: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseIssueTitleJSON(tc.raw); got != tc.want {
				t.Fatalf("parseIssueTitleJSON(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestFallbackIssueTitle(t *testing.T) {
	cases := []struct {
		name string
		desc string
		snap *service.SourceContextSnapshot
		want string
	}{
		{
			name: "cjk first sentence break",
			desc: "登录页在深色模式下底部协议文字对比度太低，切换企业账号时偶尔会闪回旧工作区。另外把移动端窄屏布局也一起测一下，修完补个前后对比图，确保各种屏幕尺寸都正常显示。",
			want: "登录页在深色模式下底部协议文字对比度太低，切换企业账号时偶尔会闪回旧工作区",
		},
		{
			name: "markdown heading prefix stripped",
			desc: "## Fix mobile drawer animation flicker\nMore details below.",
			want: "Fix mobile drawer animation flicker",
		},
		{
			name: "screenshot only falls back to image alt",
			desc: "![login-dark-bug.png](https://cdn.example.com/a.png)",
			want: "login-dark-bug.png",
		},
		{
			name: "source context fallback when attachment only",
			desc: "![](https://cdn.example.com/a.png)",
			snap: &service.SourceContextSnapshot{
				SourceIssue: service.SourceContextIssueSnapshot{Title: "Refactor sidebar layout"},
			},
			want: "Refactor sidebar layout",
		},
		{
			name: "completely empty falls back to New issue",
			desc: "   ",
			want: "New issue",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := fallbackIssueTitle(tc.desc, tc.snap); got != tc.want {
				t.Fatalf("fallbackIssueTitle = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPromoteShortDescriptionToTitle(t *testing.T) {
	if got, ok := promoteShortDescriptionToTitle("修复侧边栏折叠卡顿？", nil, false); !ok || got != "修复侧边栏折叠卡顿？" {
		t.Fatalf("expected short plain text promoted verbatim, got (%q, %v)", got, ok)
	}
	if _, ok := promoteShortDescriptionToTitle("line one\nline two", nil, false); ok {
		t.Fatal("multiline input must not promote directly")
	}
	if _, ok := promoteShortDescriptionToTitle("请 [@林晓](mention://member/123) 看下", nil, false); ok {
		t.Fatal("mention link must preserve description for auto-subscription")
	}
	if _, ok := promoteShortDescriptionToTitle("short", nil, true); ok {
		t.Fatal("attachment-backed input must preserve description")
	}
	if _, ok := promoteShortDescriptionToTitle("short", &service.SourceContextSnapshot{}, false); ok {
		t.Fatal("source-context input must preserve description")
	}
}

func TestCreateIssueAutoTitle_ValidationAndShortPromotion(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	var llmCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		llmCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"cmpl-1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"{\"title\":\"Should Not Run\"}"},"finish_reason":"stop"}]}`)
	}))
	t.Cleanup(srv.Close)
	withStubLLM(t, srv)

	// 1. Blank title without auto_title stays 400 (backward compatible).
	testutil.Call(t, testHandler.CreateIssue, newRequest(http.MethodPost, "/api/issues", map[string]any{
		"title":       "",
		"description": "Some description without opt-in",
	})).Want(http.StatusBadRequest)

	// 2. Blank title + blank description with auto_title -> 400 and zero LLM calls.
	testutil.Call(t, testHandler.CreateIssue, newRequest(http.MethodPost, "/api/issues", map[string]any{
		"title":       "",
		"description": "   ",
		"auto_title":  true,
	})).Want(http.StatusBadRequest)

	// 3. Explicit title + auto_title -> keeps exact title, zero LLM calls.
	var explicit CreateIssueResponse
	testutil.Call(t, testHandler.CreateIssue, newRequest(http.MethodPost, "/api/issues", map[string]any{
		"title":       "Explicit manual title",
		"description": "Long description line 1\nLong description line 2",
		"auto_title":  true,
	})).Want(http.StatusCreated).JSON(&explicit)
	if explicit.Title != "Explicit manual title" {
		t.Fatalf("explicit title = %q, want %q", explicit.Title, "Explicit manual title")
	}

	// 4. Short single-line plain description -> promoted directly to title, description empty, zero LLM calls.
	var promoted CreateIssueResponse
	testutil.Call(t, testHandler.CreateIssue, newRequest(http.MethodPost, "/api/issues", map[string]any{
		"title":       "",
		"description": "Fix sidebar toggle jitter",
		"auto_title":  true,
	})).Want(http.StatusCreated).JSON(&promoted)
	if promoted.Title != "Fix sidebar toggle jitter" {
		t.Fatalf("promoted title = %q, want %q", promoted.Title, "Fix sidebar toggle jitter")
	}
	if promoted.Description != nil && *promoted.Description != "" {
		t.Fatalf("expected empty description after short promotion, got %q", *promoted.Description)
	}

	if llmCalls.Load() != 0 {
		t.Fatalf("expected 0 LLM calls across validation/explicit/short-promotion paths, got %d", llmCalls.Load())
	}
}

func TestCreateIssueAutoTitle_UsesLLMAndPreservesVerbatimDescription(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	var capturedUserPrompt string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(raw, &req)
		for _, m := range req.Messages {
			if m.Role == "user" {
				capturedUserPrompt = m.Content
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"cmpl-1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"{\"title\":\"修复登录页深色模式对比度与工作区回跳\"}"},"finish_reason":"stop"}]}`)
	}))
	t.Cleanup(srv.Close)
	withStubLLM(t, srv)

	desc := "登录页在深色模式下底部协议文字对比度太低，切换企业账号时偶尔会闪回旧工作区。\n![shot.png](https://cdn.example.com/private/shot.png?Signature=topsecret)\n麻烦一并检查移动端布局。"
	var created CreateIssueResponse
	testutil.Call(t, testHandler.CreateIssue, newRequest(http.MethodPost, "/api/issues", map[string]any{
		"title":         "",
		"description":   desc,
		"auto_title":    true,
		"assignee_type": "member",
		"assignee_id":   testUserID,
	})).Want(http.StatusCreated).JSON(&created)

	if created.Title != "修复登录页深色模式对比度与工作区回跳" {
		t.Fatalf("title = %q, want LLM-generated title", created.Title)
	}
	if created.Description == nil || *created.Description != desc {
		t.Fatalf("description was modified; got %v, want verbatim %q", created.Description, desc)
	}
	if created.AssigneeType == nil || *created.AssigneeType != "member" || created.AssigneeID == nil || *created.AssigneeID != testUserID {
		t.Fatalf("assignee = (%v, %v), want member %s", created.AssigneeType, created.AssigneeID, testUserID)
	}
	if strings.Contains(capturedUserPrompt, "topsecret") || strings.Contains(capturedUserPrompt, "cdn.example.com") {
		t.Fatalf("LLM prompt leaked attachment URL: %q", capturedUserPrompt)
	}
}

func TestCreateIssueAutoTitle_FallbackWhenDisabledOrUpstreamFails(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	// Disabled LLM -> zero upstream calls, deterministic first-sentence title.
	prev := testHandler.LLM
	testHandler.LLM = llm.New(llm.Config{})
	t.Cleanup(func() { testHandler.LLM = prev })

	desc := "First sentence explains the core failure cleanly.\nSecond line adds stack trace details."
	var createdDisabled CreateIssueResponse
	testutil.Call(t, testHandler.CreateIssue, newRequest(http.MethodPost, "/api/issues", map[string]any{
		"title":       "",
		"description": desc,
		"auto_title":  true,
	})).Want(http.StatusCreated).JSON(&createdDisabled)
	if createdDisabled.Title != "First sentence explains the core failure cleanly" {
		t.Fatalf("disabled LLM fallback title = %q", createdDisabled.Title)
	}
	if createdDisabled.Description == nil || *createdDisabled.Description != desc {
		t.Fatalf("description not preserved verbatim on disabled LLM")
	}

	// Upstream 500 -> silent fallback, issue still created.
	errSrv := stubLLMCompletion(t, http.StatusInternalServerError, "")
	testHandler.LLM = llm.New(llm.Config{APIKey: "k", BaseURL: errSrv.URL})
	desc2 := "Second fallback scenario after upstream failure.\nMore context below."
	var createdErr CreateIssueResponse
	testutil.Call(t, testHandler.CreateIssue, newRequest(http.MethodPost, "/api/issues", map[string]any{
		"title":       "",
		"description": desc2,
		"auto_title":  true,
	})).Want(http.StatusCreated).JSON(&createdErr)
	if createdErr.Title != "Second fallback scenario after upstream failure" {
		t.Fatalf("upstream error fallback title = %q", createdErr.Title)
	}
}

func TestCreateIssueAutoTitle_ShedsAtConcurrencyCeiling(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"cmpl-1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"{\"title\":\"LLM Title\"}"},"finish_reason":"stop"}]}`)
	}))
	t.Cleanup(srv.Close)

	counter := &atomic.Int32{}
	counter.Store(issueTitleMaxConcurrent)
	h := &Handler{
		LLM:               llm.New(llm.Config{APIKey: "k", BaseURL: srv.URL}),
		issueTitleRunning: counter,
	}
	desc := "A multi-line description that would normally hit the LLM.\nLine 2."
	title, outDesc := h.resolveAutoIssueTitle(context.Background(), &desc, nil, false)
	if calls.Load() != 0 {
		t.Fatalf("expected 0 upstream calls when concurrency ceiling reached, got %d", calls.Load())
	}
	if title != "A multi-line description that would normally hit the LLM" {
		t.Fatalf("fallback title = %q", title)
	}
	if outDesc == nil || *outDesc != desc {
		t.Fatalf("description not preserved on shed fallback")
	}
}

func TestFormatIssueTitleSourceContext_SanitizesTitleAndComment(t *testing.T) {
	snap := &service.SourceContextSnapshot{
		AnchorCommentID: "c-1",
		SourceIssue: service.SourceContextIssueSnapshot{
			Title: "Checkout payment flow https://app.multica.ai/api/attachments/11111111-2222-3333-4444-555555555555/download [@Bob](mention://member/00000000-0000-0000-0000-0000000000bb)",
		},
		CommentThread: []service.SourceContextCommentSnapshot{
			{
				ID:      "c-1",
				Content: "See ![err.png](https://cdn.example.com/e.png?Signature=topsecret) and /api/attachments/22222222-3333-4444-5555-666666666666/download for Stripe timeouts",
			},
		},
	}

	got := formatIssueTitleSourceContext(snap)
	for _, forbidden := range []string{
		"/api/attachments/",
		"11111111-2222-3333-4444-555555555555",
		"22222222-3333-4444-5555-666666666666",
		"Signature=",
		"topsecret",
		"mention://",
		"00000000-0000-0000-0000-0000000000bb",
	} {
		if strings.Contains(got, forbidden) {
			t.Errorf("formatIssueTitleSourceContext leaked %q in %q", forbidden, got)
		}
	}
	if !strings.Contains(got, "Checkout payment flow") || !strings.Contains(got, "@Bob") || !strings.Contains(got, "Stripe timeouts") {
		t.Errorf("formatIssueTitleSourceContext dropped readable prose: %q", got)
	}
}

func TestCommentSubIssueAutoTitle_UsesSourceContextBackground(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	sourceID := dbfx.Issue(t, "Checkout payment flow https://app.multica.ai/api/attachments/aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee/download")
	commentID := dbfx.Comment(t, sourceID, "Seeing occasional Stripe webhook timeout spikes under load. See https://cdn.example.com/trace.log?Signature=leakme")
	var preview sourceContextPreviewResponse
	testutil.Call(t, testHandler.PreviewCommentSubIssue, withURLParam(newRequest(http.MethodGet,
		"/api/comments/"+commentID+"/sub-issue-preview", nil), "commentId", commentID)).Want(http.StatusOK).JSON(&preview)

	var capturedRawBody string
	var capturedUserPrompt string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		capturedRawBody = string(raw)
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(raw, &req)
		for _, m := range req.Messages {
			if m.Role == "user" {
				capturedUserPrompt = m.Content
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"cmpl-1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"{\"title\":\"Investigate Stripe webhook timeout spikes\"}"},"finish_reason":"stop"}]}`)
	}))
	t.Cleanup(srv.Close)
	withStubLLM(t, srv)

	desc := "跟进一下评论里提到的超时问题，顺便加个告警阈值。"
	var created CreateIssueResponse
	testutil.Call(t, testHandler.CreateCommentSubIssue, withURLParam(newRequest(http.MethodPost,
		"/api/comments/"+commentID+"/sub-issues", map[string]any{
			"mode":          "manual",
			"capture_token": preview.CaptureToken,
			"issue": map[string]any{
				"title":         "",
				"description":   desc,
				"auto_title":    true,
				"assignee_type": "member",
				"assignee_id":   testUserID,
			},
		}), "commentId", commentID)).Want(http.StatusCreated).JSON(&created)

	if created.Title != "Investigate Stripe webhook timeout spikes" {
		t.Fatalf("sub-issue title = %q, want LLM title", created.Title)
	}
	if created.Description == nil || *created.Description != desc {
		t.Fatalf("sub-issue description not preserved verbatim")
	}
	if n := unprocessedChildEvents(t, sourceID); n != 0 {
		t.Fatalf("creating a sub-issue from a comment left %d changes to the sweep", n)
	}
	if !strings.Contains(capturedUserPrompt, "Checkout payment flow") || !strings.Contains(capturedUserPrompt, "Stripe webhook timeout spikes") {
		t.Fatalf("expected source context background in LLM prompt, got %q", capturedUserPrompt)
	}
	for _, forbidden := range []string{"/api/attachments/", "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", "Signature=", "leakme"} {
		if strings.Contains(capturedRawBody, forbidden) {
			t.Fatalf("LLM request body leaked %q: %s", forbidden, capturedRawBody)
		}
	}
}
