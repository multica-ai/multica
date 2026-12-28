package dingtalk

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
)

func TestDingTalkFlagNeverFailsTheCallback(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  bool
	}{
		{`"1"`, true}, {`"true"`, true}, {`1`, true}, {`true`, true},
		{`"0"`, false}, {`""`, false}, {`0`, false}, {`false`, false},
		{`null`, false}, {`{}`, false}, {`[]`, false}, {`"yes"`, false},
	} {
		var cb botCallbackData
		wire := `{"msgtype":"text","senderStaffId":"s","isForwardMsg":` + tc.value + `,"text":{"content":"hi"}}`
		if err := json.Unmarshal([]byte(wire), &cb); err != nil {
			t.Fatalf("isForwardMsg=%s rejected the callback: %v", tc.value, err)
		}
		if bool(cb.IsForwardMsg) != tc.want || cb.Text.Content != "hi" {
			t.Errorf("isForwardMsg=%s decoded to %v, want %v", tc.value, cb.IsForwardMsg, tc.want)
		}
	}
	var absent botCallbackData
	if err := json.Unmarshal([]byte(`{"msgtype":"text"}`), &absent); err != nil || absent.IsForwardMsg {
		t.Fatalf("absent flag = %v, err=%v", absent.IsForwardMsg, err)
	}
}

func TestInboundFromCallback_ForwardedCommandsNeverRun(t *testing.T) {
	commands := []string{"/issue Fix it", "/new hello", "/clear", "/help", "\n /issue x", "context first\n/issue second line"}
	for _, command := range commands {
		quoted := strings.TrimSpace(command)
		t.Run("text "+quoted, func(t *testing.T) {
			cb := mutateCapture(t, "001-095454-text", func(doc map[string]any) {
				doc["text"] = map[string]any{"content": command}
			})
			msg, ok := inboundFromCallback(cb, "app-key")
			if !ok || !msg.HasSelectedContext {
				t.Fatalf("forwarded text = %+v, ok=%v", msg, ok)
			}
			assertNotACommand(t, msg)
			if want := channel.FormatQuotedMessage("Forwarded message", quoted); msg.Text != want {
				t.Fatalf("text = %q, want %q", msg.Text, want)
			}
		})
		t.Run("rich text "+quoted, func(t *testing.T) {
			cb := mutateCapture(t, "003-095454-richText", func(doc map[string]any) {
				nodes := doc["content"].(map[string]any)["richText"].([]any)
				nodes[0] = map[string]any{"text": command}
				nodes[1] = map[string]any{"text": ""}
			})
			msg, ok := inboundFromCallback(cb, "app-key")
			if !ok || !msg.HasSelectedContext {
				t.Fatalf("forwarded rich text = %+v, ok=%v", msg, ok)
			}
			assertNotACommand(t, msg)
			if !strings.Contains(msg.Text, "> "+strings.Split(quoted, "\n")[0]) || !strings.HasSuffix(msg.Text, "> [Image]") {
				t.Fatalf("text = %q", msg.Text)
			}
			assertMarkerPositions(t, msg)
		})
		t.Run("chat record "+quoted, func(t *testing.T) {
			cb := mutateCapture(t, "036-100022-chatRecord", func(doc map[string]any) {
				entries, _ := json.Marshal([]map[string]any{{"msgType": "text", "content": command}})
				doc["content"] = map[string]any{"chatRecord": string(entries), "summary": "[]"}
			})
			msg, ok := inboundFromCallback(cb, "app-key")
			if !ok || !msg.HasSelectedContext {
				t.Fatalf("chat record = %+v, ok=%v", msg, ok)
			}
			assertNotACommand(t, msg)
			if want := channel.FormatQuotedMessage("Forwarded chat history", quoted); msg.Text != want {
				t.Fatalf("text = %q, want %q", msg.Text, want)
			}
		})
	}
}

// The same text without the forward flag is the sender's own instruction.
func TestInboundFromCallback_OwnCommandStillRunsWithoutForwardFlag(t *testing.T) {
	cb := mutateCapture(t, "001-095454-text", func(doc map[string]any) {
		delete(doc, "isForwardMsg")
		doc["text"] = map[string]any{"content": "/clear hi"}
	})
	msg, ok := inboundFromCallback(cb, "app-key")
	if !ok || msg.HasSelectedContext || msg.Text != "/clear hi" || msg.CommandText != "/clear hi" {
		t.Fatalf("own command = %+v, ok=%v", msg, ok)
	}
	if control, ok := engine.ParseControlCommand(msg.CommandText); !ok || control.Body != "hi" {
		t.Fatalf("control command = %+v, ok=%v", control, ok)
	}
}

func TestInboundFromCallback_ForwardedQuoteKeepsQuoteFirstAndMediaOrder(t *testing.T) {
	// A forwarded picture that also quotes a file: the quote block leads, the
	// forwarded block follows, and resources stay in body order.
	cb := mutateCapture(t, "032-095946-picture", func(doc map[string]any) {
		doc["content"].(map[string]any)["isReplyMsg"] = true
		doc["content"].(map[string]any)["repliedMsg"] = map[string]any{
			"msgType": "file", "msgId": "quoted", "senderNick": "Bob",
			"content": map[string]any{"downloadCode": "quoted-file", "fileName": "plan.pdf"},
		}
	})
	msg, ok := inboundFromCallback(cb, "app-key")
	if !ok {
		t.Fatal("callback rejected")
	}
	want := "> **Bob:**\n>\n> [File]\n\n> **Forwarded message:**\n>\n> [Image]"
	if msg.Text != want || msg.CommandText != "Forwarded message: [Image]" || !msg.HasSelectedContext {
		t.Fatalf("text/command = %q / %q, want %q", msg.Text, msg.CommandText, want)
	}
	if got := assertMarkerPositions(t, msg); got != "> **Bob:**\n>\n> <quoted-file>\n\n> **Forwarded message:**\n>\n> <<downloadCode-18>>" {
		t.Fatalf("resources address %q", got)
	}
	assertNotACommand(t, msg)
}

func TestInboundFromCallback_CardLabelsAndMissingLink(t *testing.T) {
	for _, tc := range []struct {
		name    string
		forward bool
		content any
		want    string
	}{
		{name: "shared", content: map[string]any{"biz_custom_action_url": " https://example.test/doc?id=1 "}, want: "> **Shared card:**\n>\n> https://example.test/doc?id=1"},
		{name: "forwarded", forward: true, content: map[string]any{"biz_custom_action_url": "http://example.test/doc"}, want: "> **Forwarded card:**\n>\n> http://example.test/doc"},
		{name: "no link", content: map[string]any{}, want: "> **Shared card:**\n>\n> [Card content not provided by DingTalk]"},
		{name: "content absent", content: nil, want: "> **Shared card:**\n>\n> [Card content not provided by DingTalk]"},
		{name: "relative link", content: map[string]any{"biz_custom_action_url": "/doc"}, want: "> **Shared card:**\n>\n> [Card content not provided by DingTalk]"},
		{name: "other scheme", content: map[string]any{"biz_custom_action_url": "dingtalk://dingtalkclient/page"}, want: "> **Shared card:**\n>\n> [Card content not provided by DingTalk]"},
		{name: "link is not a string", content: map[string]any{"biz_custom_action_url": 7}, want: "> **Shared card:**\n>\n> [Card content not provided by DingTalk]"},
		{name: "command as link", content: map[string]any{"biz_custom_action_url": "/new hello"}, want: "> **Shared card:**\n>\n> [Card content not provided by DingTalk]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cb := mutateCapture(t, "007-095455-interactiveCard", func(doc map[string]any) {
				if !tc.forward {
					delete(doc, "isForwardMsg")
				}
				if tc.content == nil {
					delete(doc, "content")
				} else {
					doc["content"] = tc.content
				}
			})
			msg, ok := inboundFromCallback(cb, "app-key")
			if !ok || msg.Text != tc.want || msg.Type != channel.MsgTypeText || !msg.HasSelectedContext {
				t.Fatalf("card = %q (type %s), want %q", msg.Text, msg.Type, tc.want)
			}
			assertNotACommand(t, msg)
		})
	}
}

func TestInboundFromCallback_ForwardedUnknownAndEmptyBodies(t *testing.T) {
	cb := mutateCapture(t, "001-095454-text", func(doc map[string]any) {
		doc["msgtype"] = "location"
		delete(doc, "text")
	})
	if msg, _ := inboundFromCallback(cb, "app-key"); msg.Text != "> **Forwarded message:**\n>\n> [Unsupported DingTalk message]" {
		t.Fatalf("forwarded unknown = %q", msg.Text)
	}
	cb = mutateCapture(t, "001-095454-text", func(doc map[string]any) {
		doc["text"] = map[string]any{"content": "   "}
	})
	msg, _ := inboundFromCallback(cb, "app-key")
	if msg.Text != "> **Forwarded message:**\n>\n> [quoted content unavailable]" || !msg.HasSelectedContext {
		t.Fatalf("forwarded empty = %q", msg.Text)
	}
}

// Payloads without a usable download reference never produce a resource: the
// body says the item is unavailable instead of showing an attachable marker.
func TestInboundFromCallback_MediaPayloadFailures(t *testing.T) {
	for _, tc := range []struct {
		msgType string
		content string // "" leaves content out
		want    string
	}{
		{"file", "", "[File unavailable]"},
		{"file", `null`, "[File unavailable]"},
		{"file", `{}`, "[File unavailable]"},
		{"file", `"text"`, "[File unavailable]"},
		{"file", `{"downloadCode":1}`, "[File unavailable]"},
		{"file", `{"downloadCode":" ","fileName":"a.txt"}`, "[File unavailable: a.txt]"},
		{"file", `{"fileName":"notes [draft].txt"}`, "[File unavailable: notes (draft).txt]"},
		{"file", `{"downloadCode":1,"fileName":"a.txt"}`, "[File unavailable: a.txt]"},
		{"audio", "", "[Audio unavailable]"},
		{"audio", `null`, "[Audio unavailable]"},
		{"audio", `{}`, "[Audio unavailable]"},
		{"audio", `{"downloadCode":1}`, "[Audio unavailable]"},
		{"audio", `{"downloadCode":" "}`, "[Audio unavailable]"},
		{"audio", `{"recognition":"/new spoken"}`, "[Audio unavailable]\nVoice transcript: /new spoken"},
		{"video", "", "[Video unavailable]"},
		{"video", `null`, "[Video unavailable]"},
		{"video", `{}`, "[Video unavailable]"},
		{"video", `{"downloadCode":1}`, "[Video unavailable]"},
		{"video", `{"downloadCode":" "}`, "[Video unavailable]"},
		{"picture", `{"pictureDownloadCode":"only-picture-code"}`, "[Image unavailable]"},
	} {
		t.Run(tc.msgType+" "+tc.content, func(t *testing.T) {
			cb := textCallback(convTypeP2P, false)
			cb.Msgtype = tc.msgType
			cb.Text = botCallbackText{}
			if tc.content != "" {
				cb.Content = json.RawMessage(tc.content)
			}
			msg, ok := inboundFromCallback(cb, "app-key")
			if !ok || msg.Text != tc.want || msg.CommandText != tc.want || msg.HasSelectedContext {
				t.Fatalf("message = %q / %q, want %q", msg.Text, msg.CommandText, tc.want)
			}
			raw, err := decodeDingTalkRaw(msg)
			if err != nil || len(raw.Media) != 0 || raw.CurrentText != tc.want {
				t.Fatalf("raw = %+v, err=%v", raw, err)
			}
			assertNotACommand(t, msg)
		})
	}
}

func TestInboundFromCallback_RichTextPictureWithoutDownloadCode(t *testing.T) {
	cb := textCallback(convTypeP2P, false)
	cb.Text.Content = "look"
	cb.Text.IsReplyMsg = true
	cb.Text.RepliedMsg = &botCallbackRepliedMessage{}
	if err := json.Unmarshal([]byte(`{"msgType":"richText","content":{"richText":[
		{"msgType":"text","content":"before"},
		{"msgType":"picture","pictureDownloadCode":"only-picture-code"},
		{"msgType":"picture","downloadCode":"usable"}
	]}}`), cb.Text.RepliedMsg); err != nil {
		t.Fatal(err)
	}
	msg, ok := inboundFromCallback(cb, "app-key")
	if !ok || msg.Text != "> before\n> [Image unavailable]\n> [Image]\n\nlook" {
		t.Fatalf("quoted rich text = %q", msg.Text)
	}
	raw, _ := decodeDingTalkRaw(msg)
	if len(raw.Media) != 1 || raw.Media[0].Ref != "usable" || raw.Media[0].InlineIndex != 0 {
		t.Fatalf("media = %+v", raw.Media)
	}
}

func TestInboundFromCallback_QuotedMediaKinds(t *testing.T) {
	for _, tc := range []struct {
		name    string
		replied string
		want    string
		media   []wantMedia
		msgType channel.MsgType
	}{
		{
			name:    "audio with code and transcript",
			replied: `{"msgType":"audio","content":{"downloadCode":"a1","duration":"2000","recognition":"spoken"}}`,
			want:    "> [Audio]\n> Voice transcript: spoken",
			media:   []wantMedia{{ref: "a1", kind: channel.MsgTypeAudio}}, msgType: channel.MsgTypeAudio,
		},
		{
			name:    "audio with code only",
			replied: `{"msgType":"audio","content":{"downloadCode":"a1"}}`,
			want:    "> [Audio]",
			media:   []wantMedia{{ref: "a1", kind: channel.MsgTypeAudio}}, msgType: channel.MsgTypeAudio,
		},
		{
			name:    "audio transcript with ambiguous separator",
			replied: `{"msgType":"audio","content":{"downloadCode":"a1","recognition":"a || b"}}`,
			want:    "> [Audio]\n> Voice transcript: [quoted content unavailable]",
			media:   []wantMedia{{ref: "a1", kind: channel.MsgTypeAudio}}, msgType: channel.MsgTypeAudio,
		},
		{
			name:    "file with code",
			replied: `{"msgType":"file","senderNick":"Bob","content":{"downloadCode":"f1","fileName":"../plan [v2].pdf"}}`,
			want:    "> **Bob:**\n>\n> [File]",
			media:   []wantMedia{{ref: "f1", kind: channel.MsgTypeFile, name: "plan [v2].pdf"}}, msgType: channel.MsgTypeFile,
		},
		{
			name:    "file name only",
			replied: `{"msgType":"file","content":{"fileName":"plan.pdf"}}`,
			want:    "> [File unavailable: plan.pdf]", msgType: channel.MsgTypeText,
		},
		{
			name:    "video with code",
			replied: `{"msgType":"video","content":{"downloadCode":"v1","videoType":"mp4"}}`,
			want:    "> [Video]",
			media:   []wantMedia{{ref: "v1", kind: channel.MsgTypeVideo}}, msgType: channel.MsgTypeVideo,
		},
		{
			name:    "video without code",
			replied: `{"msgType":"video","content":{"videoType":"mp4"}}`,
			want:    "> [Video unavailable]", msgType: channel.MsgTypeText,
		},
		{
			name:    "picture with only pictureDownloadCode",
			replied: `{"msgType":"picture","content":{"pictureDownloadCode":"p1"}}`,
			want:    "> [Image unavailable]", msgType: channel.MsgTypeText,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cb := textCallback(convTypeP2P, false)
			cb.Text.Content = "current [File] [Audio] [Video]"
			cb.Text.IsReplyMsg = true
			cb.Text.RepliedMsg = &botCallbackRepliedMessage{}
			if err := json.Unmarshal([]byte(tc.replied), cb.Text.RepliedMsg); err != nil {
				t.Fatal(err)
			}
			msg, ok := inboundFromCallback(cb, "app-key")
			if !ok || msg.Text != tc.want+"\n\ncurrent [File] [Audio] [Video]" || msg.Type != tc.msgType {
				t.Fatalf("message = %q (type %s), want quote %q type %s", msg.Text, msg.Type, tc.want, tc.msgType)
			}
			raw, _ := decodeDingTalkRaw(msg)
			var got []wantMedia
			for _, res := range raw.Media {
				got = append(got, wantMedia{ref: res.Ref, kind: res.kind(), name: res.Name, index: res.InlineIndex})
			}
			if len(got) != len(tc.media) || (len(got) == 1 && got[0] != tc.media[0]) {
				t.Fatalf("media = %+v, want %+v", got, tc.media)
			}
			assertMarkerPositions(t, msg)
		})
	}
}

// A marker the sender typed must not take the place of a real attachment.
func TestInboundFromCallback_TypedMarkersDoNotShiftResources(t *testing.T) {
	cb := textCallback(convTypeP2P, false)
	cb.Msgtype = "file"
	cb.Text = botCallbackText{}
	cb.Content = json.RawMessage(`{
		"downloadCode":"own-file","fileName":"own.txt",
		"isReplyMsg":true,
		"repliedMsg":{"msgType":"richText","senderNick":"[File] fan","content":{"richText":[
			{"msgType":"text","content":"typed [File] and [Image]"},
			{"msgType":"picture","downloadCode":"quoted-image"}
		]}}
	}`)
	msg, ok := inboundFromCallback(cb, "app-key")
	if !ok {
		t.Fatal("callback rejected")
	}
	want := "> **\\[File\\] fan:**\n>\n> typed [File] and [Image]\n> <quoted-image>\n\n<own-file>"
	if got := assertMarkerPositions(t, msg); got != want {
		t.Fatalf("resources address %q, want %q", got, want)
	}
}

func TestInboundFromCallback_ForwardedRichTextUnavailablePicture(t *testing.T) {
	for _, tc := range []struct {
		items, text, command string
		media                []string
	}{
		{
			items:   `{"pictureDownloadCode":"pdl-1"}`,
			text:    "> **Forwarded message:**\n>\n> [Image unavailable]",
			command: "Forwarded message: [Image unavailable]",
		},
		{
			items:   `{"text":"look"},{"pictureDownloadCode":"pdl-1"},{"type":"picture","downloadCode":"dl-1"}`,
			text:    "> **Forwarded message:**\n>\n> look\n> [Image unavailable]\n> [Image]",
			command: "Forwarded message: look\n[Image unavailable]\n[Image]",
			media:   []string{"dl-1@0"},
		},
	} {
		cb := textCallback(convTypeP2P, false)
		cb.Msgtype = "richText"
		cb.Text = botCallbackText{}
		cb.IsForwardMsg = true
		cb.Content = json.RawMessage(`{"richText":[` + tc.items + `]}`)
		msg, ok := inboundFromCallback(cb, "appkey-A")
		if !ok || msg.Text != tc.text || msg.CommandText != tc.command || !msg.HasSelectedContext {
			t.Fatalf("forwarded rich text = %q / %q, want %q / %q", msg.Text, msg.CommandText, tc.text, tc.command)
		}
		assertNotACommand(t, msg)
		raw, _ := decodeDingTalkRaw(msg)
		var media []string
		for _, res := range raw.Media {
			media = append(media, fmt.Sprintf("%s@%d", res.Ref, res.InlineIndex))
		}
		if !reflect.DeepEqual(media, tc.media) {
			t.Fatalf("media = %v, want %v", media, tc.media)
		}
	}
}
