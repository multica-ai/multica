package dingtalk

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
)

// loadCapture reads a redacted real callback from testdata/captures.
func loadCapture(t *testing.T, name string) *botCallbackData {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "captures", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var cb botCallbackData
	if err := json.Unmarshal(data, &cb); err != nil {
		t.Fatalf("decode %s: %v", name, err)
	}
	return &cb
}

// mutateCapture loads a capture as a generic document, lets edit change it,
// and decodes the result the way a live callback is decoded.
func mutateCapture(t *testing.T, name string, edit func(doc map[string]any)) *botCallbackData {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "captures", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	edit(doc)
	edited, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	var cb botCallbackData
	if err := json.Unmarshal(edited, &cb); err != nil {
		t.Fatalf("decode edited %s: %v", name, err)
	}
	return &cb
}

func assertNotACommand(t *testing.T, msg channel.InboundMessage) {
	t.Helper()
	if _, ok := engine.ParseControlCommand(msg.CommandText); ok {
		t.Errorf("CommandText %q parses as a control command", msg.CommandText)
	}
	if _, ok := engine.ParseIssueCommand(msg.CommandText); ok {
		t.Errorf("CommandText %q parses as an /issue command", msg.CommandText)
	}
	if engine.IsHelpCommand(msg.CommandText) {
		t.Errorf("CommandText %q parses as /help", msg.CommandText)
	}
	if msg.ForceFresh {
		t.Errorf("ForceFresh set for %q", msg.CommandText)
	}
}

// assertMarkerPositions checks that every resource addresses an existing
// occurrence of its own marker in the final body, and returns the body with
// each addressed marker replaced by <ref>, in place.
func assertMarkerPositions(t *testing.T, msg channel.InboundMessage) string {
	t.Helper()
	raw, err := decodeDingTalkRaw(msg)
	if err != nil {
		t.Fatal(err)
	}
	type edit struct {
		start, end int
		text       string
	}
	var edits []edit
	for _, res := range raw.Media {
		start := nthMarkerIndex(msg.Text, res.placeholder(), res.InlineIndex)
		if start < 0 {
			t.Fatalf("resource %+v: occurrence %d of %q is not in %q", res, res.InlineIndex, res.placeholder(), msg.Text)
		}
		edits = append(edits, edit{start, start + len(res.placeholder()), "<" + res.Ref + ">"})
	}
	out := msg.Text
	for i := len(edits) - 1; i >= 0; i-- {
		for j := 0; j < i; j++ {
			if edits[j].start >= edits[i].start {
				t.Fatalf("resources are not in body order: %+v", raw.Media)
			}
		}
		out = out[:edits[i].start] + edits[i].text + out[edits[i].end:]
	}
	return out
}

type wantMedia struct {
	ref   string
	kind  channel.MsgType
	name  string
	index int
}

func TestInboundFromCallback_RealCaptures(t *testing.T) {
	const cardURL = "https://alidocs.dingtalk.com/i/nodes/EXAMPLE?corpId=<chatbotCorpId-1>&utm_medium=im_card&iframeQuery=utm_medium%3Dim_card%26utm_source%3Dim&utm_scene=person_space&utm_source=im"
	const quotedHistory = "> [Chat history: 群聊的聊天记录]\n> Alice:[消息]\n> Alice:[消息]\n> Alice:[语音]\n> Alice:[视频]"
	const record036 = "Alice: A1\n\n[Message not provided by DingTalk]\n\n[Message not provided by DingTalk]\n\nAlice: A4\n\n[Message not provided by DingTalk]"
	const record006 = "@MulticaBot富文本测试\n[Image]\n\n@MulticaBot\n[Image]\n\n[Message not provided by DingTalk]\n\n[Message not provided by DingTalk]"
	for _, tc := range []struct {
		capture  string
		botName  string
		msgType  channel.MsgType
		text     string
		command  string
		current  string
		selected bool
		replyTo  string
		media    []wantMedia
		// inert marks content that must never be read as a command.
		inert bool
	}{
		{
			capture: "001-095454-text", msgType: channel.MsgTypeText, selected: true, inert: true,
			text:    "> **Forwarded message:**\n>\n> 1. 纯文本测试",
			command: "Forwarded message: 1. 纯文本测试", current: "1. 纯文本测试",
		},
		{
			capture: "002-095454-video", msgType: channel.MsgTypeVideo, selected: true, inert: true,
			text:    "> **Forwarded message:**\n>\n> [Video]",
			command: "Forwarded message: [Video]", current: "[Video]",
			media: []wantMedia{{ref: "<downloadCode-1>", kind: channel.MsgTypeVideo}},
		},
		{
			capture: "003-095454-richText", msgType: channel.MsgTypeImage, selected: true, inert: true,
			text:    "> **Forwarded message:**\n>\n> @MulticaBot富文本测试\n>\n> [Image]",
			command: "Forwarded message: @MulticaBot富文本测试\n\n[Image]", current: "@MulticaBot富文本测试\n\n[Image]",
			media: []wantMedia{{ref: "<downloadCode-2>", kind: channel.MsgTypeImage}},
		},
		{
			capture: "005-095455-text", msgType: channel.MsgTypeText, selected: true, inert: true,
			text:    quotedHistory + "\n\n> **Forwarded message:**\n>\n> 这能看见吗",
			command: "Forwarded message: 这能看见吗", current: "这能看见吗", replyTo: "<originalMsgId-1>",
		},
		{
			capture: "006-095455-chatRecord", msgType: channel.MsgTypeImage, selected: true, inert: true,
			text:    "> **Forwarded chat history:**\n>\n> @MulticaBot富文本测试\n> [Image]\n>\n> @MulticaBot\n> [Image]\n>\n> [Message not provided by DingTalk]\n>\n> [Message not provided by DingTalk]",
			command: "Forwarded chat history: " + record006, current: record006,
			media: []wantMedia{
				{ref: "<downloadCode-4>", kind: channel.MsgTypeImage, index: 0},
				{ref: "<downloadCode-5>", kind: channel.MsgTypeImage, index: 1},
			},
		},
		{
			capture: "007-095455-interactiveCard", msgType: channel.MsgTypeText, selected: true, inert: true,
			text:    "> **Forwarded card:**\n>\n> " + cardURL,
			command: "Forwarded card: " + cardURL, current: cardURL,
		},
		{
			capture: "008-095455-text", msgType: channel.MsgTypeAudio, selected: true, inert: true,
			text:    "> [Audio]\n> Voice transcript: 这是语音测试\n\n> **Forwarded message:**\n>\n> 这能看见吗",
			command: "Forwarded message: 这能看见吗", current: "这能看见吗", replyTo: "<originalMsgId-2>",
			media: []wantMedia{{ref: "<downloadCode-6>", kind: channel.MsgTypeAudio}},
		},
		{
			capture: "012-095532-text", botName: "MulticaBot", msgType: channel.MsgTypeText, selected: true, inert: true,
			text:    "> **Forwarded message:**\n>\n> 1. 纯文本测试",
			command: "Forwarded message: 1. 纯文本测试", current: "1. 纯文本测试",
		},
		{
			capture: "013-095532-richText", botName: "MulticaBot", msgType: channel.MsgTypeImage, selected: true, inert: true,
			text:    "> **Forwarded message:**\n>\n> 富文本测试\n>\n> [Image]",
			command: "Forwarded message: 富文本测试\n\n[Image]", current: "富文本测试\n\n[Image]",
			media: []wantMedia{{ref: "<downloadCode-8>", kind: channel.MsgTypeImage}},
		},
		{
			capture: "015-095532-text", botName: "MulticaBot", msgType: channel.MsgTypeText, selected: true, inert: true,
			text:    quotedHistory + "\n\n> **Forwarded message:**\n>\n> 这能看见吗",
			command: "Forwarded message: 这能看见吗", current: "这能看见吗", replyTo: "<originalMsgId-1>",
		},
		{
			capture: "018-095730-picture", msgType: channel.MsgTypeImage,
			text: "[Image]", command: "[Image]", current: "[Image]",
			media: []wantMedia{{ref: "<downloadCode-11>", kind: channel.MsgTypeImage}},
		},
		{
			capture: "020-095743-audio", msgType: channel.MsgTypeAudio, inert: true,
			text:    "[Audio]\nVoice transcript: 这是一条测试",
			command: "[Audio]\nVoice transcript: 这是一条测试", current: "[Audio]\nVoice transcript: 这是一条测试",
			media: []wantMedia{{ref: "<downloadCode-12>", kind: channel.MsgTypeAudio}},
		},
		{
			capture: "022-095821-file", msgType: channel.MsgTypeFile,
			text: "[File]", command: "[File]", current: "[File]",
			media: []wantMedia{{ref: "<downloadCode-13>", kind: channel.MsgTypeFile, name: "report.docx"}},
		},
		{
			capture: "026-095852-file", msgType: channel.MsgTypeFile,
			text: "[File]", command: "[File]", current: "[File]",
			media: []wantMedia{{ref: "<downloadCode-15>", kind: channel.MsgTypeFile, name: "speech.mp3"}},
		},
		{
			capture: "028-095914-file", msgType: channel.MsgTypeFile,
			text: "[File]", command: "[File]", current: "[File]",
			media: []wantMedia{{ref: "<downloadCode-16>", kind: channel.MsgTypeFile, name: "random-25MB.bin"}},
		},
		{
			capture: "029-095924-file", msgType: channel.MsgTypeFile,
			text: "[File]", command: "[File]", current: "[File]",
			media: []wantMedia{{ref: "<downloadCode-17>", kind: channel.MsgTypeFile, name: "中文文件名-测试报告.txt"}},
		},
		{
			capture: "032-095946-picture", msgType: channel.MsgTypeImage, selected: true, inert: true,
			text:    "> **Forwarded message:**\n>\n> [Image]",
			command: "Forwarded message: [Image]", current: "[Image]",
			media: []wantMedia{{ref: "<downloadCode-18>", kind: channel.MsgTypeImage}},
		},
		{
			capture: "036-100022-chatRecord", msgType: channel.MsgTypeText, selected: true, inert: true,
			text:    "> **Forwarded chat history:**\n>\n> Alice: A1\n>\n> [Message not provided by DingTalk]\n>\n> [Message not provided by DingTalk]\n>\n> Alice: A4\n>\n> [Message not provided by DingTalk]",
			command: "Forwarded chat history: " + record036, current: record036,
		},
		{
			capture: "037-100038-richText", botName: "MulticaBot", msgType: channel.MsgTypeImage,
			text: "123\n\n[Image]", command: "123", current: "123\n\n[Image]",
			media: []wantMedia{{ref: "<downloadCode-20>", kind: channel.MsgTypeImage}},
		},
	} {
		t.Run(tc.capture, func(t *testing.T) {
			msg, ok := inboundFromCallbackWithBotName(loadCapture(t, tc.capture), "app-key", tc.botName)
			if !ok {
				t.Fatal("callback rejected")
			}
			if msg.Type != tc.msgType || msg.Text != tc.text || msg.CommandText != tc.command {
				t.Fatalf("type/text/command =\n%q\n%q\n%q\nwant\n%q\n%q\n%q", msg.Type, msg.Text, msg.CommandText, tc.msgType, tc.text, tc.command)
			}
			if msg.HasSelectedContext != tc.selected || msg.ForceFresh || !msg.AddressedToBot {
				t.Fatalf("selected/fresh/addressed = %v/%v/%v", msg.HasSelectedContext, msg.ForceFresh, msg.AddressedToBot)
			}
			gotReply := ""
			if msg.ReplyTo != nil {
				gotReply = msg.ReplyTo.MessageID
			}
			if gotReply != tc.replyTo {
				t.Fatalf("reply to = %q, want %q", gotReply, tc.replyTo)
			}
			raw, err := decodeDingTalkRaw(msg)
			if err != nil {
				t.Fatal(err)
			}
			if raw.AppID != "app-key" || raw.CurrentText != tc.current {
				t.Fatalf("raw app/current = %q/%q, want current %q", raw.AppID, raw.CurrentText, tc.current)
			}
			var got []wantMedia
			for _, res := range raw.Media {
				got = append(got, wantMedia{ref: res.Ref, kind: res.kind(), name: res.Name, index: res.InlineIndex})
			}
			if !reflect.DeepEqual(got, tc.media) {
				t.Fatalf("media = %+v, want %+v", got, tc.media)
			}
			if tc.inert {
				assertNotACommand(t, msg)
			}
			replaced := assertMarkerPositions(t, msg)
			for _, res := range raw.Media {
				if !strings.Contains(replaced, "<"+res.Ref+">") {
					t.Fatalf("resource %q has no marker in %q", res.Ref, replaced)
				}
			}
		})
	}
}

// Without a verified bot name the adapter keeps every visible mention.
func TestInboundFromCallback_GroupCapturesWithoutVerifiedBotName(t *testing.T) {
	msg, ok := inboundFromCallbackWithBotName(loadCapture(t, "037-100038-richText"), "app-key", "")
	if !ok || msg.Text != "@MulticaBot123\n\n[Image]" || msg.CommandText != "@MulticaBot123" {
		t.Fatalf("group rich text = %q / %q", msg.Text, msg.CommandText)
	}
	msg, ok = inboundFromCallbackWithBotName(loadCapture(t, "013-095532-richText"), "app-key", "")
	if !ok || msg.Text != "> **Forwarded message:**\n>\n> @MulticaBot富文本测试\n>\n> [Image]" {
		t.Fatalf("forwarded group rich text = %q", msg.Text)
	}
}
