package qoderruntime

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type leaderTransport func(*http.Request) (*http.Response, error)

func (f leaderTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func pendingLeader(t *testing.T, reply string) *harness {
	t.Helper()
	h := setup(t)
	h.task.IsLeaderTask = true
	h.task.TriggerCommentID = "comment-1"
	if err := h.b.step(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.draft(reply)
	return h
}

const leaderDelegation = "OUTCOME: action\nREASON: API work\n[@Bob](mention://agent/bob) fix the handler."

func TestSquadLeaderQuickCreateAssignsSquad(t *testing.T) {
	h := setup(t)
	quickCreateTask(h)
	h.task.SquadID = "squad-1"
	if err := h.b.step(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.draft(`{"title":"Settings page","description":"Add settings"}`)
	if err := h.b.step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.complete == nil || h.failure != nil || h.issue["assignee_type"] != "squad" || h.issue["assignee_id"] != "squad-1" {
		t.Fatalf("created issue must keep the selected squad: complete=%v failure=%v issue=%v", h.complete, h.failure, h.issue)
	}
}

func TestSquadQuickCreateExplicitAssigneeAndCC(t *testing.T) {
	const (
		xID = "11111111-1111-4111-8111-111111111111"
		yID = "22222222-2222-4222-8222-222222222222"
	)
	h := setup(t)
	quickCreateTask(h)
	h.task.SquadID = "squad-1"
	h.task.QuickCreatePrompt = "交给 [@X](mention://agent/" + xID + ") 处理，cc [@Y](mention://member/" + yID + ") 优化首页首屏加载速度"
	if err := h.b.step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(h.prompt, `"assignee_type"`) || !strings.Contains(h.prompt, "CC:") {
		t.Fatalf("quick-create prompt must instruct explicit assignee override and CC preservation:\n%s", h.prompt)
	}
	h.draft(`{"title":"优化首页首屏加载速度","description":"优化首页首屏加载速度\n\nCC: [@Y](mention://member/` + yID + `)","assignee_type":"agent","assignee_id":"` + xID + `"}`)
	if err := h.b.step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.complete == nil || h.failure != nil {
		t.Fatalf("expected completion: complete=%v failure=%v", h.complete, h.failure)
	}
	if h.issue["assignee_type"] != "agent" || h.issue["assignee_id"] != xID {
		t.Fatalf("explicit assignee override must land on X, got assignee_type=%v assignee_id=%v", h.issue["assignee_type"], h.issue["assignee_id"])
	}
	if desc, _ := h.issue["description"].(string); !strings.Contains(desc, "[@Y](mention://member/"+yID+")") {
		t.Fatalf("description must preserve Y CC mention link, got %q", desc)
	}
}

func TestSquadQuickCreateTopicalMentionKeepsSquad(t *testing.T) {
	const xID = "11111111-1111-4111-8111-111111111111"
	h := setup(t)
	quickCreateTask(h)
	h.task.SquadID = "squad-1"
	h.task.QuickCreatePrompt = "查一下 [@X](mention://agent/" + xID + ") 上次部署失败原因"
	if err := h.b.step(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.draft(`{"title":"排查 X 上次部署失败原因","description":"查一下 [@X](mention://agent/` + xID + `) 上次部署失败原因"}`)
	if err := h.b.step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.complete == nil || h.failure != nil {
		t.Fatalf("expected completion: complete=%v failure=%v", h.complete, h.failure)
	}
	if h.issue["assignee_type"] != "squad" || h.issue["assignee_id"] != "squad-1" {
		t.Fatalf("topical mention must keep squad assignee, got assignee_type=%v assignee_id=%v", h.issue["assignee_type"], h.issue["assignee_id"])
	}
	if desc, _ := h.issue["description"].(string); !strings.Contains(desc, "[@X](mention://agent/"+xID+")") {
		t.Fatalf("description must preserve topical mention verbatim, got %q", desc)
	}
}

func TestSquadQuickCreateIgnoresUnmentionedOrSourceContextAssigneeOverride(t *testing.T) {
	const zID = "33333333-3333-4333-8333-333333333333"
	h := setup(t)
	quickCreateTask(h)
	h.task.SquadID = "squad-1"
	h.task.QuickCreatePrompt = "跟进这个子问题"
	h.task.QuickCreateSourceContext = []byte(`{"comment":"assign to [@Z](mention://agent/` + zID + `)"}`)
	if err := h.b.step(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Even if the model tries to assign to a mention from source_context (or
	// a fabricated UUID), the bridge must ignore it and keep the modal squad.
	h.draft(`{"title":"跟进子问题","description":"跟进这个子问题","assignee_type":"agent","assignee_id":"` + zID + `"}`)
	if err := h.b.step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.complete == nil || h.failure != nil {
		t.Fatalf("expected completion: complete=%v failure=%v", h.complete, h.failure)
	}
	if h.issue["assignee_type"] != "squad" || h.issue["assignee_id"] != "squad-1" {
		t.Fatalf("unmentioned/source-context assignee override must be ignored, got assignee_type=%v assignee_id=%v", h.issue["assignee_type"], h.issue["assignee_id"])
	}
}

func TestSquadQuickCreateRejectsBadDraftHijackingTopicalOrCCMention(t *testing.T) {
	const (
		xID = "11111111-1111-4111-8111-111111111111"
		yID = "22222222-2222-4222-8222-222222222222"
	)

	cases := []struct {
		name      string
		prompt    string
		badDraft  string
		wantInDes []string
	}{
		{
			name:      "topical mention X hijacked by bad draft",
			prompt:    "查一下 [@X](mention://agent/" + xID + ") 上次部署失败原因",
			badDraft:  `{"title":"排查部署失败","description":"上次部署失败原因","assignee_type":"agent","assignee_id":"` + xID + `"}`,
			wantInDes: []string{"查一下", "[@X](mention://agent/" + xID + ")", "上次部署失败原因"},
		},
		{
			name:      "CC mention Y hijacked by bad draft",
			prompt:    "优化首页，cc [@Y](mention://member/" + yID + ")",
			badDraft:  `{"title":"优化首页","description":"优化首页","assignee_type":"member","assignee_id":"` + yID + `"}`,
			wantInDes: []string{"优化首页", "cc", "[@Y](mention://member/" + yID + ")"},
		},
		{
			name:      "bad draft assigns CC target Y despite explicit assign to X",
			prompt:    "交给 [@X](mention://agent/" + xID + ") 处理，cc [@Y](mention://member/" + yID + ") 优化首页",
			badDraft:  `{"title":"优化首页","description":"优化首页","assignee_type":"member","assignee_id":"` + yID + `"}`,
			wantInDes: []string{"[@X](mention://agent/" + xID + ")", "[@Y](mention://member/" + yID + ")"},
		},
		{
			name:      "negated Chinese assignment hijacked by bad draft",
			prompt:    "不要分配给 [@X](mention://agent/" + xID + ")，按团队流程排查",
			badDraft:  `{"title":"按团队流程排查","description":"按团队流程排查","assignee_type":"agent","assignee_id":"` + xID + `"}`,
			wantInDes: []string{"不要分配给", "[@X](mention://agent/" + xID + ")"},
		},
		{
			name:      "historical Chinese assignment hijacked by bad draft",
			prompt:    "复盘昨天交给 [@X](mention://agent/" + xID + ") 处理的故障",
			badDraft:  `{"title":"复盘故障","description":"复盘故障","assignee_type":"agent","assignee_id":"` + xID + `"}`,
			wantInDes: []string{"复盘昨天交给", "[@X](mention://agent/" + xID + ")", "处理的故障"},
		},
		{
			name:      "negated English assignment hijacked by bad draft",
			prompt:    "Do not assign to [@X](mention://agent/" + xID + "), triage with squad",
			badDraft:  `{"title":"Triage with squad","description":"triage with squad","assignee_type":"agent","assignee_id":"` + xID + `"}`,
			wantInDes: []string{"Do not assign to", "[@X](mention://agent/" + xID + ")"},
		},
		{
			name:      "historical English assignment hijacked by bad draft",
			prompt:    "Postmortem of the outage assigned to [@X](mention://agent/" + xID + ") yesterday",
			badDraft:  `{"title":"Outage postmortem","description":"Outage postmortem","assignee_type":"agent","assignee_id":"` + xID + `"}`,
			wantInDes: []string{"assigned to", "[@X](mention://agent/" + xID + ")"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := setup(t)
			quickCreateTask(h)
			h.task.SquadID = "squad-1"
			h.task.QuickCreatePrompt = tc.prompt
			if err := h.b.step(context.Background()); err != nil {
				t.Fatal(err)
			}
			h.draft(tc.badDraft)
			if err := h.b.step(context.Background()); err != nil {
				t.Fatal(err)
			}
			if h.complete == nil || h.failure != nil {
				t.Fatalf("expected completion: complete=%v failure=%v", h.complete, h.failure)
			}
			if h.issue["assignee_type"] != "squad" || h.issue["assignee_id"] != "squad-1" {
				t.Fatalf("bad draft must keep squad assignee, got assignee_type=%v assignee_id=%v", h.issue["assignee_type"], h.issue["assignee_id"])
			}
			desc, _ := h.issue["description"].(string)
			for _, want := range tc.wantInDes {
				if !strings.Contains(desc, want) {
					t.Errorf("rejected bad draft must preserve %q in description, got %q", want, desc)
				}
			}
		})
	}
}

func TestSquadQuickCreateExplicitAssigneeAfterLinkBracketsAndMissingCC(t *testing.T) {
	const (
		xID = "11111111-1111-4111-8111-111111111111"
		yID = "22222222-2222-4222-8222-222222222222"
	)
	x := "[@X](mention://agent/" + xID + ")"
	y := "[@Y](mention://member/" + yID + ")"

	cases := []struct {
		name      string
		prompt    string
		draftJSON string
		wantDesc  string
	}{
		{
			name:      "after markdown PR link on same line",
			prompt:    "跟进 [PR #13152](https://github.com/multica-ai/multica/pull/13152)，交给 " + x + " 处理，cc " + y,
			draftJSON: `{"title":"跟进 PR #13152","description":"跟进 [PR #13152](https://github.com/multica-ai/multica/pull/13152)\n\nCC: ` + y + `","assignee_type":"agent","assignee_id":"` + xID + `"}`,
			wantDesc:  y,
		},
		{
			name:      "after leading [Web] bracket tag on same line",
			prompt:    "[Web] 交给 " + x + " 处理，cc " + y,
			draftJSON: `{"title":"[Web] 问题处理","description":"[Web] 问题处理\n\nCC: ` + y + `","assignee_type":"agent","assignee_id":"` + xID + `"}`,
			wantDesc:  y,
		},
		{
			name:      "restores CC when draft assigns X but omits Y",
			prompt:    "跟进 [PR #13152](https://github.com/multica-ai/multica/pull/13152)，交给 " + x + " 处理，cc " + y,
			draftJSON: `{"title":"跟进 PR #13152","description":"跟进 [PR #13152](https://github.com/multica-ai/multica/pull/13152)","assignee_type":"agent","assignee_id":"` + xID + `"}`,
			wantDesc:  "CC: " + y,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := setup(t)
			quickCreateTask(h)
			h.task.SquadID = "squad-1"
			h.task.QuickCreatePrompt = tc.prompt
			if err := h.b.step(context.Background()); err != nil {
				t.Fatal(err)
			}
			h.draft(tc.draftJSON)
			if err := h.b.step(context.Background()); err != nil {
				t.Fatal(err)
			}
			if h.complete == nil || h.failure != nil {
				t.Fatalf("expected completion: complete=%v failure=%v", h.complete, h.failure)
			}
			if h.issue["assignee_type"] != "agent" || h.issue["assignee_id"] != xID {
				t.Fatalf("explicit assignee must land on X, got assignee_type=%v assignee_id=%v", h.issue["assignee_type"], h.issue["assignee_id"])
			}
			desc, _ := h.issue["description"].(string)
			if !strings.Contains(desc, tc.wantDesc) {
				t.Fatalf("description must preserve CC %q, got %q", tc.wantDesc, desc)
			}
		})
	}
}

func TestExtractQuickCreateAssigneeMentions(t *testing.T) {
	const (
		xID = "11111111-1111-4111-8111-111111111111"
		yID = "22222222-2222-4222-8222-222222222222"
	)
	x := "[@X](mention://agent/" + xID + ")"
	y := "[@Y](mention://member/" + yID + ")"

	cases := []struct {
		name    string
		prompt  string
		wantIDs []string
	}{
		{"zh explicit jiaogei + cc", "交给 " + x + " 处理，cc " + y + " 优化首页", []string{xID}},
		{"zh after markdown link on same line", "跟进 [PR #13152](https://github.com/multica-ai/multica/pull/13152)，交给 " + x + " 处理，cc " + y, []string{xID}},
		{"zh after leading bracket tag", "[Web] 交给 " + x + " 处理，cc " + y, []string{xID}},
		{"zh explicit fenpei", "优化首页，分配给 " + x, []string{xID}},
		{"zh explicit rang laizuo", "让 " + x + " 来做这个优化", []string{xID}},
		{"zh explicit you fuze", "这个问题由 " + x + " 负责跟进", []string{xID}},
		{"zh imperative with object containing de", "交给 " + x + " 处理登录页的按钮遮挡问题", []string{xID}},
		{"zh separate clause after retrospective", "复盘昨天的 P0 故障，交给 " + x + " 处理", []string{xID}},
		{"zh separate clause after negation", "不要改接口契约，交给 " + x + " 处理", []string{xID}},
		{"zh contrast pivot instead of", "不要给 " + y + " 而是交给 " + x + " 处理", []string{xID}},
		{"en assign this to + cc", "Fix login bug, assign this to " + x + ", cc " + y, []string{xID}},
		{"en have handle", "Please have " + x + " handle the Safari callback", []string{xID}},
		{"zh negated buyao fenpei", "不要分配给 " + x, nil},
		{"zh negated bie jiaogei", "别交给 " + x + " 处理", nil},
		{"zh negated buyong zhipai", "不用指派给 " + x, nil},
		{"zh historical retrospective clause", "复盘昨天交给 " + x + " 处理的故障", nil},
		{"zh historical relative task", "排查上次分配给 " + x + " 的任务", nil},
		{"en negated do not assign", "Do not assign to " + x, nil},
		{"en negated dont have handle", "Don't have " + x + " handle this", nil},
		{"en historical assigned to", "Review the bug assigned to " + x + " yesterday", nil},
		{"zh topical only", "查一下 " + x + " 上次部署失败原因", nil},
		{"zh cc only", "优化首页，cc " + y, nil},
		{"zh chaosong only", "优化首页，抄送 " + y, nil},
		{"en topical review", "Review " + x + "'s PR and let " + y + " know", nil},
		{"inline code excluded", "Document `assign to " + x + "` syntax", nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := extractQuickCreateAssigneeMentions(tc.prompt)
			if len(got) != len(tc.wantIDs) {
				t.Fatalf("extractQuickCreateAssigneeMentions(%q) = %+v, want %v", tc.prompt, got, tc.wantIDs)
			}
			for i, id := range tc.wantIDs {
				if got[i].ID != id {
					t.Errorf("got[%d].ID = %q, want %q", i, got[i].ID, id)
				}
			}
		})
	}
}

func TestSquadLeaderReasonPreservesDelegation(t *testing.T) {
	const mention = "[@Bob](mention://agent/bob)"
	const fallback = "Recorded by the Qoder Cloud Agents bridge (action)"
	for _, tc := range []struct {
		name, reasonLine, newline, comment, wantReason string
	}{
		{"empty", "REASON:", "\n", mention, fallback},
		{"spaces", "REASON:   ", "\n", mention + "\nFix the handler.", fallback},
		{"bold CRLF", "**REASON:**\t", "\r\n", mention + "\r\nFix the handler.", fallback},
		{"nonempty", "**REASON:** API work", "\r\n", mention, "API work"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := pendingLeader(t, "OUTCOME: action"+tc.newline+tc.reasonLine+tc.newline+tc.comment)
			if err := h.b.step(context.Background()); err != nil {
				t.Fatal(err)
			}
			if len(h.comments) != 1 || h.comments[0]["content"] != tc.comment {
				t.Errorf("want one comment %q, got %#v", tc.comment, h.comments)
			}
			if len(h.evaluations) != 1 || h.evaluations[0]["outcome"] != "action" || h.evaluations[0]["reason"] != tc.wantReason {
				t.Errorf("want action with reason %q, got %#v", tc.wantReason, h.evaluations)
			}
			if h.complete == nil || h.failure != nil {
				t.Errorf("complete=%v failure=%v", h.complete, h.failure)
			}
		})
	}
}

func TestSquadLeaderLostCommentResponseDoesNotRepost(t *testing.T) {
	h := pendingLeader(t, leaderDelegation)
	base := h.b.multica.client.Transport
	lost := false
	h.b.multica.client.Transport = leaderTransport(func(r *http.Request) (*http.Response, error) {
		resp, err := base.RoundTrip(r)
		if err == nil && !lost && r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/comments") {
			j, journalErr := readJournal(h.b.path, "test")
			if journalErr != nil || len(j.Runs) != 1 || !j.Runs[0].Leader.CommentSubmitted || j.Runs[0].Leader.token != "" {
				t.Fatalf("write intent must be durable and credentials excluded before POST: journal=%+v error=%v", j, journalErr)
			}
			lost = true
			resp.Body.Close()
			return nil, errors.New("response lost after comment was saved")
		}
		return resp, err
	})
	_ = h.b.step(context.Background())
	if err := h.b.step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(h.comments) != 1 || h.failure == nil || h.complete != nil || !strings.Contains(h.failure["error"].(string), "could not be confirmed") {
		t.Fatalf("ambiguous comment must fail without replay: comments=%d failure=%v complete=%v", len(h.comments), h.failure, h.complete)
	}
	if len(h.evaluations) != 1 || h.evaluations[0]["outcome"] != "failed" {
		t.Fatalf("evaluation must report the uncertain delivery: %v", h.evaluations)
	}
}

func TestSquadLeaderReportsBlockedDelegation(t *testing.T) {
	const bobID = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	const aliceID = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	const reply = "OUTCOME: action\nREASON: API work\n[@Bob[API]](mention://agent/" + bobID + ") fix the handler."
	for _, tc := range []struct {
		name, reply, outcomes, wantTarget string
	}{
		{"agent", reply, `[{"target_type":"agent","target_id":"` + bobID + `","status":"blocked","reason_code":"invocation_not_allowed"}]`, "Bob[API] [" + bobID + "]"},
		{"after link", strings.Replace(reply, "[@Bob", "[Plan](https://example.test) [@Bob", 1), `[{"target_type":"agent","target_id":"` + bobID + `","status":"blocked","reason_code":"invocation_not_allowed"}]`, "for Bob[API] [" + bobID + "]"},
		{"partial dispatch", reply, `[{"target_type":"agent","target_id":"` + aliceID + `","status":"queued"},{"target_type":"agent","target_id":"` + bobID + `","status":"blocked","reason_code":"invocation_not_allowed"}]`, "Bob[API] [" + bobID + "]"},
		{"squad", reply + "\n[@Platform Squad](mention://squad/" + bobID + ") help.", `[{"target_type":"squad","target_id":"` + bobID + `","status":"blocked","reason_code":"invocation_not_allowed"}]`, "Platform Squad [" + bobID + "]"},
		{"unknown label", reply, `[{"target_type":"agent","target_id":"` + aliceID + `","status":"blocked","reason_code":"invocation_not_allowed"}]`, aliceID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := pendingLeader(t, tc.reply)
			base := h.b.multica.client.Transport
			h.b.multica.client.Transport = leaderTransport(func(r *http.Request) (*http.Response, error) {
				resp, err := base.RoundTrip(r)
				if err == nil && r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/comments") {
					resp.Body.Close()
					resp.Body = io.NopCloser(strings.NewReader(`{"trigger_outcomes":` + tc.outcomes + `}`))
				}
				return resp, err
			})
			if err := h.b.step(context.Background()); err != nil {
				t.Fatal(err)
			}
			if len(h.comments) != 1 || h.complete != nil || h.failure == nil || !strings.Contains(h.failure["error"].(string), "invocation_not_allowed") || !strings.Contains(h.failure["error"].(string), tc.wantTarget) {
				t.Fatalf("blocked delegation must fail visibly: comments=%v complete=%v failure=%v", h.comments, h.complete, h.failure)
			}
			if len(h.evaluations) != 1 || h.evaluations[0]["outcome"] != "failed" || !strings.Contains(h.evaluations[0]["reason"].(string), tc.wantTarget) {
				t.Fatalf("evaluation must identify the blocked target: %v", h.evaluations)
			}
		})
	}
}

func TestSquadLeaderEvaluationRateLimitDoesNotRepostComment(t *testing.T) {
	h := pendingLeader(t, leaderDelegation)
	base := h.b.multica.client.Transport
	limited := false
	h.b.multica.client.Transport = leaderTransport(func(r *http.Request) (*http.Response, error) {
		if !limited && strings.HasSuffix(r.URL.Path, "/squad-evaluated") {
			limited = true
			return &http.Response{StatusCode: 429, Body: io.NopCloser(strings.NewReader(`{}`)), Header: http.Header{}}, nil
		}
		return base.RoundTrip(r)
	})
	if err := h.b.step(context.Background()); err == nil {
		t.Fatal("expected rate limit")
	}
	if err := h.b.step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(h.comments) != 1 || len(h.evaluations) != 1 || h.complete == nil {
		t.Fatalf("retry must record without redelegating: comments=%v evaluations=%v complete=%v", h.comments, h.evaluations, h.complete)
	}
}

func TestSquadLeaderLostEvaluationResponseDoesNotReplay(t *testing.T) {
	h := pendingLeader(t, leaderDelegation)
	base := h.b.multica.client.Transport
	lost := false
	h.b.multica.client.Transport = leaderTransport(func(r *http.Request) (*http.Response, error) {
		resp, err := base.RoundTrip(r)
		if err == nil && !lost && strings.HasSuffix(r.URL.Path, "/squad-evaluated") {
			lost = true
			resp.Body.Close()
			return nil, errors.New("response lost after evaluation was saved")
		}
		return resp, err
	})
	_ = h.b.step(context.Background())
	if err := h.b.step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.complete != nil || h.failure == nil || len(h.comments) != 1 || len(h.evaluations) != 1 {
		t.Fatalf("unconfirmed evaluation must not replay writes: complete=%v failure=%v comments=%v evaluations=%v", h.complete, h.failure, h.comments, h.evaluations)
	}
}

func TestSquadLeaderRejectedNoActionEvaluationFailsVisibly(t *testing.T) {
	h := pendingLeader(t, "OUTCOME: no_action\nREASON: progress only")
	base := h.b.multica.client.Transport
	h.b.multica.client.Transport = leaderTransport(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/squad-evaluated") {
			return &http.Response{StatusCode: 403, Body: io.NopCloser(strings.NewReader(`{}`)), Header: http.Header{}}, nil
		}
		return base.RoundTrip(r)
	})
	if err := h.b.step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.complete != nil || h.failure == nil || len(h.comments) != 0 || !strings.Contains(h.failure["error"].(string), "evaluation") {
		t.Fatalf("refused evaluation must not silently complete: complete=%v failure=%v comments=%v", h.complete, h.failure, h.comments)
	}
}

func TestSquadLeaderCompletedDeliverySurvivesRestart(t *testing.T) {
	h := pendingLeader(t, leaderDelegation)
	base := h.b.multica.client.Transport
	refused := false
	h.b.multica.client.Transport = leaderTransport(func(r *http.Request) (*http.Response, error) {
		if !refused && strings.HasSuffix(r.URL.Path, "/complete") {
			refused = true
			return &http.Response{StatusCode: 503, Body: io.NopCloser(strings.NewReader(`{}`)), Header: http.Header{}}, nil
		}
		return base.RoundTrip(r)
	})
	if err := h.b.step(context.Background()); err == nil {
		t.Fatal("expected terminal report error")
	}
	j, err := readJournal(h.b.path, "test")
	if err != nil {
		t.Fatal(err)
	}
	h.b.state = j
	if err := h.b.step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.complete == nil || h.failure != nil || len(h.comments) != 1 || len(h.evaluations) != 1 {
		t.Fatalf("restart must only retry completion: complete=%v failure=%v comments=%v evaluations=%v", h.complete, h.failure, h.comments, h.evaluations)
	}
}

func TestBlankLeaderOutcomePreservesDelegation(t *testing.T) {
	for _, output := range []string{
		"OUTCOME:\nAction required: [@Bob](mention://agent/bob) check the logs.",
		"**OUTCOME:** \t\r\nFailed build: [@Bob](mention://agent/bob) investigate.",
		"OUTCOME:\n\nAction required: check the logs.\nno_action",
		"**OUTCOME:**\r\n \t\r\nFailed build: please investigate.",
	} {
		outcome, reason, comment := parseLeaderOutput(output)
		if outcome != "action" || reason != "" || comment != output {
			t.Errorf("parseLeaderOutput(%q) = (%q, %q, %q), want action with the entire comment", output, outcome, reason, comment)
		}
	}
}

func TestSquadLeaderSplitOutcomeDelivery(t *testing.T) {
	const delegation = "[@Bob](mention://agent/bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb) check the logs."
	for _, tc := range []struct {
		name, reply, outcome, reason, comment string
	}{
		{"no_action", "OUTCOME:\nno_action\nREASON: progress only\n" + delegation, "no_action", "progress only", ""},
		{"failed", "**OUTCOME:** \t\r\n **FAILED** \r\nREASON: Could not delegate", "failed", "Could not delegate", ""},
		{"action", "OUTCOME:\naction\nREASON: API work\n" + delegation, "action", "API work", delegation},
		{"blank LF", "OUTCOME:\n\nno_action\nREASON: progress only", "no_action", "progress only", ""},
		{"blank CRLF", "**OUTCOME:**\r\n \t\r\n\r\n **FAILED** \r\nREASON: Could not delegate", "failed", "Could not delegate", ""},
		{"whitespace before action", "OUTCOME:\n\t \naction\nREASON: API work\n" + delegation, "action", "API work", delegation},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := leaderRun(t, tc.reply)
			if tc.comment == "" {
				if len(h.comments) != 0 {
					t.Errorf("unexpected delegation: %v", h.comments)
				}
			} else if len(h.comments) != 1 || h.comments[0]["content"] != tc.comment {
				t.Errorf("want one comment %q, got %v", tc.comment, h.comments)
			}
			if len(h.evaluations) != 1 || h.evaluations[0]["outcome"] != tc.outcome || h.evaluations[0]["reason"] != tc.reason {
				t.Errorf("unexpected evaluation: %v", h.evaluations)
			}
			wantFailure := tc.outcome == "failed"
			if (h.failure != nil) != wantFailure || (h.complete != nil) == wantFailure {
				t.Errorf("complete=%v failure=%v", h.complete, h.failure)
			}
		})
	}
}
