package lark

import (
	"encoding/json"
	"errors"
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
	body := "/issue Login failure\nSteps to reproduce\n[attach-screenshot]"
	return f, InboundMessage{MessageID: "trigger", ParentID: "report", MessageType: "text", Body: body, CommandBody: body,
		ChatID: "group", ChatType: ChatTypeGroup, AddressedToBot: true, SenderOpenID: "teammate", CreateTime: "200000"}
}

func TestAttachScreenshot(t *testing.T) {
	for _, kind := range []string{"issue", "chat-in-topic"} {
		t.Run(kind, func(t *testing.T) {
			f, in := screenshotRequest()
			if kind == "chat-in-topic" {
				content, err := json.Marshal(`{"content":[[{"tag":"at","user_id":"@_user_1"},{"tag":"text","text":"Investigate"}],[{"tag":"text","text":"[attach-screenshot]"}]]}`)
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
				for i := range f.byChat["group"] {
					f.byChat["group"][i].ThreadID = in.ThreadID
				}
				f.byID["report"][0].ThreadID = in.ThreadID
			}
			out := enrich(t, f, in, InboundEnricherConfig{RecentContextSize: 10})
			if len(out.ContextMedia) != 1 || out.ContextMedia[0].MessageID != "screenshot" || strings.Count(out.Body, "Login failed") != 1 ||
				strings.Contains(out.Body, "[attach-screenshot]") || strings.Count(out.Body, out.ContextMedia[0].Placeholder) != 1 || len(f.listCalls) != 1 || len(f.calls) != 1 {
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
			if len(out.ContextMedia) != 0 || !strings.Contains(out.Body, "[Screenshot unavailable]") || strings.Contains(out.CommandBody, "[attach-screenshot]") {
				t.Fatalf("expected graceful fallback: %+v", out)
			}
		})
	}
}

func TestAttachScreenshotRequiresExplicitRequest(t *testing.T) {
	for _, body := range []string{"inspect", "explain [attach-screenshot]", "inspect\n[attach-screenshot]\nexample"} {
		f, in := screenshotRequest()
		f.byID["report"][0].Content = `{"text":"Login failed\n[attach-screenshot]"}`
		in.Body, in.CommandBody = body, body
		out := enrich(t, f, in, InboundEnricherConfig{RecentContextSize: 10})
		if len(out.ContextMedia) != 0 || !strings.Contains(out.Body, "[Image]") || out.CommandBody != body {
			t.Fatalf("ordinary history triggered selection: %+v", out)
		}
	}
}

func TestAttachScreenshotIgnoresPostCodeExample(t *testing.T) {
	f, in := screenshotRequest()
	in.MessageType = "post"
	in.Content = `{"content":[[{"tag":"text","text":"Explain this example"}],[{"tag":"code_block","text":"[attach-screenshot]"}]]}`
	in.Body = flattenPostContent(in.Content)
	in.CommandBody = in.Body
	out := enrich(t, f, in, InboundEnricherConfig{RecentContextSize: 10})
	if len(out.ContextMedia) != 0 || out.CommandBody != in.CommandBody || !strings.Contains(out.Body, in.Body) {
		t.Fatalf("code example triggered attachment: %+v", out)
	}
}
