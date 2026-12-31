package lark

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
)

func screenshotRequest() (*enricherFakeClient, InboundMessage) {
	f := newEnricherFake()
	report := textMsg("report", "source", "Login failed", "1000")
	image := budgetImage("screenshot")
	image.CreateTime = "2000"
	f.byID["report"] = []LarkMessage{report}
	f.byChat["group"] = []LarkMessage{image, report}
	body := "/issue Login failure\nSteps to reproduce"
	return f, InboundMessage{MessageID: "trigger", ParentID: "report", MessageType: "text", Body: body, CommandBody: body,
		ChatID: "group", ChatType: ChatTypeGroup, AddressedToBot: true, SenderOpenID: "teammate", CreateTime: "200000"}
}

func TestAttachScreenshot(t *testing.T) {
	for _, kind := range []string{"issue", "chat-in-topic"} {
		t.Run(kind, func(t *testing.T) {
			f, in := screenshotRequest()
			if kind == "chat-in-topic" {
				content, err := json.Marshal(`{"content":[[{"tag":"at","user_id":"@_user_1"},{"tag":"text","text":"Investigate"}]]}`)
				if err != nil {
					t.Fatal(err)
				}
				raw := []byte(`{
     "type":"event_callback",
     "header":{"event_id":"e","event_type":"im.message.receive_v1","app_id":"a"},
     "event":{"sender":{"sender_id":{"open_id":"teammate"}},
      "message":{"message_id":"trigger","parent_id":"report","thread_id":"topic","create_time":"200000",
      "chat_id":"group","chat_type":"group","message_type":"post","content":` + string(content) + `,
      "mentions":[{"key":"@_user_1","id":{"open_id":"ou_bot"},"name":"Bot"}]}}}`)
				decoded, ok, err := NewLarkJSONFrameDecoder().Decode(raw, Installation{BotOpenID: "ou_bot"})
				if err != nil || !ok {
					t.Fatalf("decode: %v, %v", ok, err)
				}
				in = decoded
				f.byID["report"][0].MessageType = "post"
				f.byID["report"][0].Content = `{"content":[[{"tag":"text","text":"Login failed"}]]}`
				f.byChat["group"][1] = f.byID["report"][0]
				for i := range f.byChat["group"] {
					f.byChat["group"][i].ThreadID = in.ThreadID
				}
				f.byID["report"][0].ThreadID = in.ThreadID
			}
			out := enrich(t, f, in, InboundEnricherConfig{RecentContextSize: 10})
			if len(out.ContextMedia) != 1 || out.ContextMedia[0].MessageID != "screenshot" || strings.Count(out.Body, "Login failed") != 1 ||
				out.CommandBody != in.CommandBody || strings.Count(out.Body, out.ContextMedia[0].Placeholder) != 1 || len(f.listCalls) != 1 || len(f.calls) != 1 {
				t.Fatalf("expected one selected screenshot and one report: %+v", out)
			}
			msg := channelMessageFromLark(out)
			if kind == "issue" {
				cmd, ok := engine.ParseIssueCommand(msg.CommandText)
				if !ok || cmd.Title != "Login failure" || cmd.Description != "Steps to reproduce" {
					t.Fatalf("unexpected issue: %+v", cmd)
				}
			}
			api := &fakeSender{downloaded: DownloadedResource{Data: []byte("image bytes"), ContentType: "image/png", Filename: "screen.png"}}
			resolver := NewFeishuMediaResolver(api, fakeCreds{secret: "plain"}, &fakeMediaStorage{}, &fakeMediaLedger{}, newDiscardLogger())
			result := resolver.ResolveMedia(t.Context(), testMediaInstallation(t), engine.ResolvedIdentity{}, uuidFromString(t, "22222222-2222-2222-2222-222222222222"), uuidFromString(t, "33333333-3333-4333-8333-333333333333"), msg)
			if len(api.downloadCalls) != 1 || api.downloadCalls[0].MessageID != "screenshot" || len(result.MediaRefs) != 1 || !result.MediaRefs[0].InlineIDOnly {
				t.Fatalf("unexpected downloads or attachment references: %+v %+v", api.downloadCalls, result.MediaRefs)
			}
		})
	}
}

func TestAttachScreenshotRequiresUnambiguousMatch(t *testing.T) {
	for name, change := range map[string]func(*enricherFakeClient, *InboundMessage){
		"wrong reply": func(f *enricherFakeClient, _ *InboundMessage) { f.byChat["group"][0].ParentID = "other" },
		"duplicate ID": func(f *enricherFakeClient, _ *InboundMessage) {
			f.byChat["group"] = append(f.byChat["group"], budgetImage("screenshot"))
		},
		"other author":          func(f *enricherFakeClient, _ *InboundMessage) { f.byChat["group"][0].SenderID = "other" },
		"other topic":           func(f *enricherFakeClient, _ *InboundMessage) { f.byChat["group"][0].ThreadID = "other" },
		"deleted":               func(f *enricherFakeClient, _ *InboundMessage) { f.byChat["group"][0].Deleted = true },
		"missing key":           func(f *enricherFakeClient, _ *InboundMessage) { f.byChat["group"][0].Content = "{}" },
		"old report":            func(f *enricherFakeClient, _ *InboundMessage) { f.byChat["group"][0].CreateTime = "121001" },
		"future":                func(_ *enricherFakeClient, in *InboundMessage) { in.CreateTime = "1999" },
		"invalid time":          func(_ *enricherFakeClient, in *InboundMessage) { in.CreateTime = "" },
		"report outside window": func(f *enricherFakeClient, _ *InboundMessage) { f.byChat["group"] = f.byChat["group"][:1] },
		"intervening message": func(f *enricherFakeClient, _ *InboundMessage) {
			f.byChat["group"] = append(f.byChat["group"], textMsg("other", "source", "unrelated", "1500"))
		},
		"timestamp tie": func(f *enricherFakeClient, _ *InboundMessage) {
			f.byChat["group"] = append(f.byChat["group"], textMsg("other", "source", "unrelated", "2000"))
		},
		"missing quote":       func(f *enricherFakeClient, _ *InboundMessage) { f.errByID["report"] = errors.New("denied") },
		"history unavailable": func(f *enricherFakeClient, _ *InboundMessage) { f.errByChat["group"] = errors.New("denied") },
	} {
		t.Run(name, func(t *testing.T) {
			f, in := screenshotRequest()
			change(f, &in)
			out := enrich(t, f, in, InboundEnricherConfig{RecentContextSize: 10})
			if len(out.ContextMedia) != 0 || out.CommandBody != in.CommandBody {
				t.Fatalf("expected no automatic media: %+v", out)
			}
		})
	}
}

func reportImage(at int) LarkMessage {
	m := budgetImage(fmt.Sprint(at))
	m.CreateTime = m.MessageID
	m.Content = fmt.Sprintf(`{"image_key":"img_%d"}`, at)
	return m
}

func TestAutomaticScreenshots(t *testing.T) {
	report := textMsg("report", "source", "Login failed", "200000")
	other := textMsg("second", "source", "Different problem", "205000")
	unrelated := reportImage(203000)
	unrelated.SenderID = "other"
	linked := reportImage(204000)
	linked.ParentID = report.MessageID
	for _, tc := range []struct {
		name    string
		history []LarkMessage
		want    []string
	}{
		{"before and after inclusive", []LarkMessage{reportImage(320000), report, reportImage(80000)}, []string{"80000", "320000"}},
		{"outside window", []LarkMessage{reportImage(320001), report, reportImage(79999)}, nil},
		{"next report", []LarkMessage{report, reportImage(201000), other, reportImage(206000)}, []string{"201000"}},
		{"previous report owns image", []LarkMessage{textMsg("older", "source", "Previous problem", "190000"), reportImage(195000), report}, nil},
		{"other sender breaks run", []LarkMessage{report, reportImage(201000), unrelated, reportImage(204000)}, []string{"201000"}},
		{"explicit reply after interjection", []LarkMessage{report, textMsg("ack", "other", "OK", "203000"), linked}, []string{"204000"}},
		{"nearest five in time order", []LarkMessage{reportImage(110000), reportImage(191000), reportImage(197000), report, reportImage(201000), reportImage(204000), reportImage(205000), reportImage(230000)}, []string{"191000", "197000", "201000", "204000", "205000"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, in := screenshotRequest()
			in.CreateTime = "400000"
			f.byID["report"] = []LarkMessage{report}
			f.byChat["group"] = tc.history
			out := enrich(t, f, in, InboundEnricherConfig{RecentContextSize: 10})
			var got []string
			for _, item := range out.ContextMedia {
				got = append(got, item.MessageID)
			}
			if !slices.Equal(got, tc.want) || out.CommandBody != in.CommandBody {
				t.Fatalf("got %v, want %v; command %q", got, tc.want, out.CommandBody)
			}
		})
	}
}

func TestAutomaticScreenshotsRespectScope(t *testing.T) {
	for name, change := range map[string]func(*InboundMessage){
		"no quote":      func(in *InboundMessage) { in.ParentID = "" },
		"not addressed": func(in *InboundMessage) { in.AddressedToBot = false },
		"private":       func(in *InboundMessage) { in.ChatType = ChatTypeP2P },
		"reset":         func(in *InboundMessage) { in.Body = "/clear"; in.CommandBody = in.Body },
		"empty issue":   func(in *InboundMessage) { in.Body = "/issue"; in.CommandBody = in.Body },
		"new chat":      func(in *InboundMessage) { in.Body = "/new"; in.CommandBody = in.Body },
	} {
		t.Run(name, func(t *testing.T) {
			f, in := screenshotRequest()
			change(&in)
			out := enrich(t, f, in, InboundEnricherConfig{RecentContextSize: 10})
			if len(out.ContextMedia) != 0 || out.CommandBody != in.CommandBody {
				t.Fatalf("unexpected automatic media: %+v", out)
			}
		})
	}
}

func TestUnavailableScreenshotKeepsIssueCommand(t *testing.T) {
	f, in := screenshotRequest()
	f.errByChat["group"] = errors.New("denied")
	out := enrich(t, f, in, InboundEnricherConfig{RecentContextSize: 10})
	cmd, ok := engine.ParseIssueCommand(out.CommandBody)
	if !ok || cmd.Title != "Login failure" || cmd.Description != "Steps to reproduce" || !strings.Contains(out.Body, "[Screenshot unavailable]") {
		t.Fatalf("unexpected fallback: %+v", out)
	}
}

func TestScreenshotFailureNotice(t *testing.T) {
	for _, mode := range []string{"download", "timeout", "success"} {
		t.Run(mode, func(t *testing.T) {
			f, in := screenshotRequest()
			f.byChat["group"] = append(f.byChat["group"], reportImage(3000))
			out := enrich(t, f, in, InboundEnricherConfig{RecentContextSize: 10})
			api := &fakeSender{downloaded: DownloadedResource{Data: []byte("screen"), ContentType: "image/png"}}
			if mode == "download" {
				api.downloadErrByKey = map[string]error{"img_3000": errors.New("denied")}
			}
			resolver := NewFeishuMediaResolver(api, fakeCreds{secret: "plain"}, &fakeMediaStorage{}, &fakeMediaLedger{}, newDiscardLogger())
			inst := testMediaInstallation(t)
			msg := channelMessageFromLark(out)
			if mode == "timeout" {
				resolver.(engine.MediaAbandonNotifier).NotifyMediaAbandoned(t.Context(), inst, msg, engine.MediaAbandonment{})
			} else {
				result := resolver.ResolveMedia(t.Context(), inst, engine.ResolvedIdentity{}, uuidFromString(t, "22222222-2222-2222-2222-222222222222"), uuidFromString(t, "33333333-3333-4333-8333-333333333333"), msg)
				if (mode == "download" && len(result.MediaRefs) != 1) || (mode == "success" && len(result.MediaRefs) != 2) {
					t.Fatalf("media refs: %+v", result.MediaRefs)
				}
			}
			resolver.(engine.MediaNoticeDrainer).DrainMediaNotices()
			if mode == "success" {
				if api.last.Text != "" {
					t.Fatal("successful download produced a warning")
				}
			} else if api.last.Text != screenshotNotice || api.last.ReplyTarget.MessageID != in.MessageID || api.last.ChatID != in.ChatID {
				t.Fatalf("missing failure notice in original chat: %q", api.last.Text)
			}
		})
	}
}

func TestIssueOutcomeMentionsUnavailableScreenshots(t *testing.T) {
	f, in := screenshotRequest()
	f.errByChat["group"] = errors.New("denied")
	out := enrich(t, f, in, InboundEnricherConfig{RecentContextSize: 10})
	stub := &stubAPIClientWithRecorder{configured: true}
	rep := NewLarkOutcomeReplier(OutcomeReplierConfig{APIClient: stub, BindingSvc: &BindingTokenService{}, Credentials: stubCredentialsResolver{secret: "s"}, Queries: stubReplierQueries{}, Logger: newDiscardLogger()})
	rep.Reply(t.Context(), Installation{AppID: "cli_x"}, out, DispatchResult{Outcome: OutcomeIngested, IssueID: mustUUID("22222222-2222-2222-2222-222222222222"), IssueIdentifier: "TST-42"})
	if len(stub.textOut) != 1 || !strings.Contains(stub.textOut[0].Text, "TST-42") || !strings.Contains(stub.textOut[0].Text, screenshotNotice) {
		t.Fatal("missing issue confirmation or screenshot warning")
	}
}

type earlierReportClient struct {
	*enricherFakeClient
	earlier []LarkMessage
}

func (c *earlierReportClient) ListChatMessages(ctx context.Context, creds InstallationCredentials, params ListMessagesParams) ([]LarkMessage, error) {
	items, err := c.enricherFakeClient.ListChatMessages(ctx, creds, params)
	if len(c.listCalls) == 2 {
		return c.earlier, nil
	}
	return items, err
}

func TestScreenshotsOutsideRecentWindow(t *testing.T) {
	f, in := screenshotRequest()
	in.CreateTime = "900000"
	earlier := append(f.byChat["group"], textMsg("unrelated", "someone", "outside original context", "4000"))
	f.byChat["group"] = []LarkMessage{textMsg("recent", "someone", "latest", "850000")}
	client := &earlierReportClient{f, earlier}
	e := NewInboundEnricher(client, InboundEnricherConfig{RecentContextSize: 1})
	out := e.Enrich(t.Context(), in, InstallationCredentials{})
	if len(f.listCalls) != 2 || f.listParams[1].ChatID != in.ChatID || f.listParams[1].EndTime > 122 || f.listParams[1].EndTime < 121 ||
		len(out.ContextMedia) != 1 || out.ContextMedia[0].MessageID != "screenshot" ||
		strings.Contains(out.Body, "outside original context") || !strings.Contains(out.Body, "latest") {
		t.Fatalf("unexpected lookup: %+v, %s", f.listParams, out.Body)
	}
}

func TestChatWarnsWhenReportHistoryUnavailable(t *testing.T) {
	f, in := screenshotRequest()
	in.CommandBody = "Please investigate"
	in.Body = in.CommandBody
	f.errByChat[in.ChatID] = errors.New("denied")
	out := enrich(t, f, in, InboundEnricherConfig{RecentContextSize: 10})
	stub := &stubAPIClientWithRecorder{configured: true}
	rep := NewLarkOutcomeReplier(OutcomeReplierConfig{APIClient: stub, BindingSvc: &BindingTokenService{}, Credentials: stubCredentialsResolver{secret: "s"}, Queries: stubReplierQueries{}, Logger: newDiscardLogger()})
	rep.Reply(t.Context(), Installation{AppID: "cli_x"}, out, DispatchResult{Outcome: OutcomeIngested})
	if len(stub.interactiveOut) != 1 || stub.interactiveOut[0].ReplyTarget.MessageID != in.MessageID || !strings.Contains(string(stub.interactiveOut[0].CardJSON), screenshotNotice) {
		t.Fatal("missing screenshot warning in chat")
	}
}

func TestScreenshotLookupKeepsTopicScope(t *testing.T) {
	f, in := screenshotRequest()
	in.ThreadID = "topic"
	f.byID["report"][0].ThreadID = in.ThreadID
	sibling := reportImage(2000)
	sibling.ThreadID = "sibling"
	client := &earlierReportClient{f, []LarkMessage{f.byID["report"][0], sibling}}
	f.byChat["group"] = nil
	out := NewInboundEnricher(client, InboundEnricherConfig{RecentContextSize: 10}).Enrich(t.Context(), in, InstallationCredentials{})
	if len(out.ContextMedia) != 0 || len(f.listParams) != 2 {
		t.Fatalf("unexpected scope: %+v", out)
	}
	for _, params := range f.listParams {
		if params.ThreadID != in.ThreadID || params.EndTime != 0 {
			t.Fatalf("widened topic request: %+v", params)
		}
	}
}

func TestScreenshotPageBoundary(t *testing.T) {
	for _, tc := range []struct {
		name        string
		count       int
		thread      string
		priorReport bool
		want        int
	}{
		{"five images belong to earlier report", 5, "", true, 0},
		{"trigger excluded from full page", 1, "topic", true, 0},
		{"image before visible topic history", 0, "topic", false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, in := screenshotRequest()
			in.ThreadID = tc.thread
			report := textMsg("report", "source", "New problem", "9000")
			report.ThreadID = tc.thread
			f.byID["report"] = []LarkMessage{report}
			page := []LarkMessage{report}
			for i := 0; i < tc.count; i++ {
				page = append(page, reportImage(2000+i*1000))
			}
			if tc.thread != "" {
				page = append(page, textMsg(in.MessageID, "teammate", "investigate", in.CreateTime))
			}
			for len(page) < 10 {
				page = append(page, textMsg(fmt.Sprint(len(page)), "other", "discussion", fmt.Sprint(10000+len(page))))
			}
			for i := range page {
				page[i].ThreadID = tc.thread
			}
			f.byChat["group"] = page
			previous := reportImage(1000)
			if tc.priorReport {
				previous = textMsg("previous", "source", "Earlier problem", "1000")
			}
			previous.ThreadID = tc.thread
			client := &earlierReportClient{f, append(slices.Clone(page), previous)}
			out := NewInboundEnricher(client, InboundEnricherConfig{RecentContextSize: 10}).Enrich(t.Context(), in, InstallationCredentials{})
			if len(f.listCalls) != 2 || len(out.ContextMedia) != tc.want || strings.Contains(out.Body, "Earlier problem") {
				t.Fatalf("calls=%d screenshots=%v, want %d", len(f.listCalls), out.ScreenshotIDs, tc.want)
			}
		})
	}
}
