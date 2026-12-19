package sharecrm

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
)

func TestInboundFromEvent_Direct(t *testing.T) {
	data := &botMessageData{
		MessageID: "m1",
		ChatID:    "0:fs:session123:",
		ChatType:  "direct",
		From:      botSender{ID: "E.fs.7618", Name: "7618"},
		Text:      "hello",
		Message:   &botTextMessage{Type: "text", Content: "hello"},
		EA:        "fs",
		BotFullID: "B.fs.bot_demo",
		SessionID: "gateway-session-1",
	}
	msg, ok := inboundFromEvent(data, "app-1", "B.fs.bot_demo")
	if !ok {
		t.Fatal("expected ok")
	}
	if msg.Source.ChannelType != TypeShareCRM {
		t.Fatalf("channel type = %q", msg.Source.ChannelType)
	}
	if msg.Source.ChatType != channel.ChatTypeP2P {
		t.Fatalf("chat type = %q", msg.Source.ChatType)
	}
	if msg.Source.SenderID != "E.fs.7618" {
		t.Fatalf("sender = %q", msg.Source.SenderID)
	}
	if msg.Source.ChatID != "0:fs:session123:" {
		t.Fatalf("chat_id = %q", msg.Source.ChatID)
	}
	if msg.Text != "hello" {
		t.Fatalf("text = %q", msg.Text)
	}
	if !msg.AddressedToBot {
		t.Fatal("expected addressed")
	}
	var raw sharecrmRawEvent
	if err := json.Unmarshal(msg.Raw, &raw); err != nil {
		t.Fatal(err)
	}
	if raw.AppID != "app-1" {
		t.Fatalf("raw app_id = %q", raw.AppID)
	}
	if raw.SessionID != "gateway-session-1" {
		t.Fatalf("raw session_id = %q, want gateway-session-1", raw.SessionID)
	}
}

func TestInboundFromEvent_GroupStripsMention(t *testing.T) {
	data := &botMessageData{
		MessageID: "m2",
		ChatID:    "0:fs:group1:",
		ChatType:  "group",
		From:      botSender{ID: "7618", Name: "7618"},
		Text:      "@B.fs.bot_demo  fix the login",
		EA:        "fs",
		BotFullID: "B.fs.bot_demo",
	}
	msg, ok := inboundFromEvent(data, "app-1", "B.fs.bot_demo")
	if !ok {
		t.Fatal("expected ok")
	}
	if msg.Source.ChatType != channel.ChatTypeGroup {
		t.Fatalf("chat type = %q", msg.Source.ChatType)
	}
	if msg.Source.SenderID != "E.fs.7618" {
		t.Fatalf("sender normalized = %q", msg.Source.SenderID)
	}
	if msg.Text != "fix the login" {
		t.Fatalf("text after strip = %q", msg.Text)
	}
}

func TestStripLeadingMention_Boundaries(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"full id with space", "@B.fs.bot_demo hello", "hello"},
		{"suffix with CJK thin space", "@bot_demo\u2005/issue fix bug", "/issue fix bug"},
		{"does not strip bare word without @", "bot_demo is broken", "bot_demo is broken"},
		{"does not strip partial prefix @bot_demo2", "@bot_demo2 hello", "@bot_demo2 hello"},
		{"repeated mention", "@bot_demo @bot_demo: check", "check"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := stripLeadingMention(tc.in, "B.fs.bot_demo"); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestInboundFromEvent_ImageUsesSignedURL(t *testing.T) {
	data := &botMessageData{
		MessageID: "m3",
		ChatID:    "0:fs:session123:",
		ChatType:  "direct",
		From:      botSender{ID: "E.fs.7618", Name: "7618"},
		// Gateway v1.4+ populates data.Text with a legacy "[image] <signed_url>"
		// string while message.content is "". Pure-image handling must NOT leak
		// data.Text into msg.Text or msg.CommandText.
		Text:        "[image] https://img.example/FilesOne/Sign?secret=123",
		MessageType: "I",
		Message: &botTextMessage{
			Type:    "image",
			Content: "",
			Images: []botImageRef{{
				URL:      "https://img.example/sign",
				Filename: "a.jpg",
				Width:    10,
				Height:   10,
				Size:     70,
			}},
		},
		EA:        "fs",
		BotFullID: "B.fs.bot_demo",
	}
	msg, ok := inboundFromEvent(data, "app-1", "B.fs.bot_demo")
	if !ok {
		t.Fatal("expected ok")
	}
	if msg.Type != channel.MsgTypeImage {
		t.Fatalf("type = %q", msg.Type)
	}
	if msg.Text != sharecrmImagePlaceholder {
		t.Fatalf("text = %q, want %q (must not leak data.Text signed URL)", msg.Text, sharecrmImagePlaceholder)
	}
	if msg.CommandText != "" {
		t.Fatalf("command text = %q, want empty for a pure image", msg.CommandText)
	}
	var raw sharecrmRawEvent
	if err := json.Unmarshal(msg.Raw, &raw); err != nil {
		t.Fatal(err)
	}
	if len(raw.Images) != 1 || raw.Images[0].URL != "https://img.example/sign" {
		t.Fatalf("raw images = %+v", raw.Images)
	}
}

func TestInboundFromEvent_MixedKeepsCaptionAndImage(t *testing.T) {
	data := &botMessageData{
		MessageID: "m4",
		ChatID:    "0:fs:group1:",
		ChatType:  "group",
		From:      botSender{ID: "7618", Name: "7618"},
		Message: &botTextMessage{
			Type:    "mixed",
			Content: "@B.fs.bot_demo 图文测试",
			Images:  []botImageRef{{URL: "https://img.example/b", Filename: "b.png"}},
		},
		EA:        "fs",
		BotFullID: "B.fs.bot_demo",
	}
	msg, ok := inboundFromEvent(data, "app-1", "B.fs.bot_demo")
	if !ok {
		t.Fatal("expected ok")
	}
	if msg.Text != "图文测试\n"+sharecrmImagePlaceholder {
		t.Fatalf("text = %q", msg.Text)
	}
	if msg.CommandText != "图文测试" {
		t.Fatalf("command text = %q", msg.CommandText)
	}
	if msg.Type != channel.MsgTypeText {
		t.Fatalf("mixed caption+image type = %q", msg.Type)
	}
}

func TestInboundFromEvent_QuotedTextAndImages(t *testing.T) {
	data := &botMessageData{
		MessageID: "m-quote",
		ChatID:    "0:fs:session123:",
		ChatType:  "direct",
		From:      botSender{ID: "E.fs.7618"},
		Message: &botTextMessage{
			Type:    "mixed",
			Content: "看看这两个",
			Images:  []botImageRef{{URL: "https://img.example/own.png", Filename: "own.png"}},
		},
		Quoted: &botQuotedMessage{
			MessageID:   "q-1",
			MessageType: "MIX",
			Text:        "报错截图如下，还有字面量 [Image: unavailable] 和 [Image]",
			ImagesTotal: 3,
			Images: []botImageRef{
				{URL: "https://img.example/q1.png", Filename: "q1.png"},
				{URL: "", Filename: "q2-missing.png"},
			},
		},
		EA: "fs",
	}
	msg, ok := inboundFromEvent(data, "app-1", "B.fs.bot_demo")
	if !ok {
		t.Fatal("expected ok")
	}
	if !msg.HasSelectedContext {
		t.Fatal("expected HasSelectedContext=true")
	}
	if msg.ReplyTo == nil || msg.ReplyTo.MessageID != "q-1" {
		t.Fatalf("ReplyTo = %+v, want q-1", msg.ReplyTo)
	}
	if !strings.Contains(msg.Text, "> 报错截图如下") ||
		!strings.Contains(msg.Text, "> [Image: unavailable]") ||
		!strings.Contains(msg.Text, "> [1 more image(s) unavailable]") ||
		!strings.HasSuffix(msg.Text, "\n\n看看这两个\n[Image]") {
		t.Fatalf("unexpected quoted body: %q", msg.Text)
	}
	var raw sharecrmRawEvent
	if err := json.Unmarshal(msg.Raw, &raw); err != nil {
		t.Fatal(err)
	}
	if len(raw.Images) != 2 {
		t.Fatalf("raw images = %d, want 2 (1 downloadable quoted + 1 own)", len(raw.Images))
	}
	// Quoted text already contained a literal "[Image: unavailable]", so the
	// first downloadable quoted image must get InlineIndex == 1 and InlineIDOnly == true.
	if !raw.Images[0].InlineIDOnly || raw.Images[0].InlinePlaceholder != sharecrmQuotedImagePlaceholder || raw.Images[0].InlineIndex != 1 {
		t.Fatalf("quoted image metadata = %+v, want InlineIDOnly=true index=1", raw.Images[0])
	}
	// Quoted text already contained a literal "[Image]", so the own image gets index 1.
	if raw.Images[1].InlineIDOnly || raw.Images[1].InlinePlaceholder != sharecrmImagePlaceholder || raw.Images[1].InlineIndex != 1 {
		t.Fatalf("own image metadata = %+v, want InlineIDOnly=false index=1", raw.Images[1])
	}
}

func TestInboundFromEvent_QuotedBlankLineExactOffset(t *testing.T) {
	data := &botMessageData{
		MessageID: "m-qblank",
		ChatID:    "0:fs:session123:",
		ChatType:  "direct",
		From:      botSender{ID: "E.fs.7618"},
		Message:   &botTextMessage{Type: "text", Content: "check this"},
		Quoted: &botQuotedMessage{
			MessageID: "q-blank",
			Text:      "line1\r\n\r\nline2 [Image: unavailable]",
			Images: []botImageRef{
				{URL: "https://img.example/qblank.png", Filename: "qblank.png"},
			},
		},
	}
	msg, ok := inboundFromEvent(data, "app-1", "")
	if !ok {
		t.Fatal("expected ok")
	}
	var raw sharecrmRawEvent
	if err := json.Unmarshal(msg.Raw, &raw); err != nil {
		t.Fatal(err)
	}
	if len(raw.Images) != 1 || raw.Images[0].InlineIndex != 1 {
		t.Fatalf("quoted blank-line image metadata = %+v, want InlineIndex=1", raw.Images)
	}
}

func TestInboundFromEvent_QuotedMissingAndUnavailableImages(t *testing.T) {
	data := &botMessageData{
		MessageID: "m-qmiss",
		ChatID:    "0:fs:session123:",
		ChatType:  "direct",
		From:      botSender{ID: "E.fs.7618"},
		Message:   &botTextMessage{Type: "text", Content: "/new"},
		Quoted: &botQuotedMessage{
			MessageID: "q-miss",
			Missing:   true,
		},
	}
	msg, ok := inboundFromEvent(data, "app-1", "")
	if !ok {
		t.Fatal("expected ok")
	}
	if !msg.HasSelectedContext || msg.CommandText != "/new" || msg.Text != "> [quoted content unavailable]" {
		t.Fatalf("quoted bare /new = %+v", msg)
	}

	// Bare /clear with quoted image must set ForceFresh and keep quoted image as turn.
	data2 := &botMessageData{
		MessageID: "m-qclear",
		ChatID:    "0:fs:session123:",
		ChatType:  "direct",
		From:      botSender{ID: "E.fs.7618"},
		Message:   &botTextMessage{Type: "text", Content: "/clear"},
		Quoted: &botQuotedMessage{
			MessageID:         "q-unavail",
			ImagesUnavailable: true,
		},
	}
	msg2, ok := inboundFromEvent(data2, "app-1", "")
	if !ok {
		t.Fatal("expected ok")
	}
	if !msg2.ForceFresh || !msg2.HasSelectedContext || msg2.Text != "> [Image: unavailable]" || msg2.CommandText != "> [Image: unavailable]" {
		t.Fatalf("quoted bare /clear = %+v", msg2)
	}
}

func TestInboundFromEvent_GroupHistoryRendersRecentContextAndProtectsTitle(t *testing.T) {
	data := &botMessageData{
		MessageID: "m-curr",
		ChatID:    "0:fs:group1:",
		ChatType:  "group",
		From:      botSender{ID: "7618"},
		EA:        "fs",
		BotFullID: "B.fs.bot_demo",
		Message: &botTextMessage{
			Type:    "image",
			Content: "",
			Images:  []botImageRef{{URL: "https://img.example/curr.png", Filename: "curr.png"}},
		},
		HistoryMessages: []historyMsg{
			{MessageID: "h2", MessageType: "T", SenderID: "B.fs.bot_demo", FullSenderID: "B.fs.bot_demo", Content: "我看看", MessageTimestamp: 200},
			{MessageID: "h1", MessageType: "T", SenderID: "7001", FullSenderID: "E.fs.7001", Content: "登录页报错", MessageTimestamp: 100},
			{MessageID: "m-curr", MessageType: "I", SenderID: "7618", FullSenderID: "E.fs.7618", Content: "dup", MessageTimestamp: 300},
		},
	}
	msg, ok := inboundFromEvent(data, "app-1", "B.fs.bot_demo")
	if !ok {
		t.Fatal("expected ok")
	}
	want := "<recent_context count=\"2\">\n[User 1]: 登录页报错\n[Bot]: 我看看\n</recent_context>\n\n[Image]"
	if msg.Text != want {
		t.Fatalf("Text =\n%q\nwant:\n%q", msg.Text, want)
	}
	if msg.HasSelectedContext {
		t.Fatal("automatic group history must NOT set HasSelectedContext")
	}
	if msg.CommandText != "[Image]" {
		t.Fatalf("CommandText = %q, want [Image] so <recent_context> never becomes Chat title", msg.CommandText)
	}
}

func TestInboundFromEvent_ClearWithImageIsNotBareCommand(t *testing.T) {
	data := &botMessageData{
		MessageID: "m-clear-image",
		ChatID:    "0:fs:session123:",
		ChatType:  "direct",
		From:      botSender{ID: "E.fs.7618", Name: "7618"},
		Message: &botTextMessage{
			Type:    "mixed",
			Content: "/clear",
			Images:  []botImageRef{{URL: "https://img.example/c", Filename: "c.png"}},
		},
		EA:        "fs",
		BotFullID: "B.fs.bot_demo",
	}
	msg, ok := inboundFromEvent(data, "app-1", "B.fs.bot_demo")
	if !ok {
		t.Fatal("expected ok")
	}
	if !msg.ForceFresh {
		t.Fatal("media-bearing /clear must set ForceFresh so Router does not take the bare pending-fresh path")
	}
	if msg.CommandText != sharecrmImagePlaceholder || msg.Text != sharecrmImagePlaceholder {
		t.Fatalf("media-bearing /clear = command %q text %q, want placeholder-only turn", msg.CommandText, msg.Text)
	}
}

func TestInboundFromEvent_ClearWithCaptionKeepsImagePlaceholder(t *testing.T) {
	data := &botMessageData{
		MessageID: "m-clear-caption",
		ChatID:    "0:fs:session123:",
		ChatType:  "direct",
		From:      botSender{ID: "E.fs.7618", Name: "7618"},
		Message: &botTextMessage{
			Type:    "mixed",
			Content: "/clear inspect this",
			Images:  []botImageRef{{URL: "https://img.example/d", Filename: "d.png"}},
		},
		EA:        "fs",
		BotFullID: "B.fs.bot_demo",
	}
	msg, ok := inboundFromEvent(data, "app-1", "B.fs.bot_demo")
	if !ok {
		t.Fatal("expected ok")
	}
	if !msg.ForceFresh {
		t.Fatal("expected ForceFresh on /clear with a remaining body")
	}
	if msg.CommandText != "/clear inspect this" {
		t.Fatalf("command text = %q", msg.CommandText)
	}
	if msg.Text != "inspect this\n"+sharecrmImagePlaceholder {
		t.Fatalf("text = %q, want caption without /clear plus placeholder", msg.Text)
	}
}

func TestInboundFromEvent_BareClearStaysForSharedPendingPath(t *testing.T) {
	data := &botMessageData{
		MessageID: "m-bare-clear",
		ChatID:    "0:fs:session123:",
		ChatType:  "direct",
		From:      botSender{ID: "E.fs.7618", Name: "7618"},
		Message:   &botTextMessage{Type: "text", Content: "/clear"},
		EA:        "fs",
		BotFullID: "B.fs.bot_demo",
	}
	msg, ok := inboundFromEvent(data, "app-1", "B.fs.bot_demo")
	if !ok {
		t.Fatal("expected ok")
	}
	if msg.ForceFresh || msg.Text != "/clear" || msg.CommandText != "/clear" {
		t.Fatalf("bare /clear must remain visible to the shared Router: %+v", msg)
	}
}

func TestInboundFromEvent_DropNoSender(t *testing.T) {
	_, ok := inboundFromEvent(&botMessageData{ChatID: "0:fs:s:", Text: "x"}, "app", "")
	if ok {
		t.Fatal("expected drop")
	}
}

func TestStripMarkdown(t *testing.T) {
	in := "**bold** and [link](https://ex.com)"
	out := stripMarkdown(in)
	if out != "bold and link (https://ex.com)" {
		t.Fatalf("got %q", out)
	}
}
