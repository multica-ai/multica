package dingtalk

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func chatRecordPayload(t *testing.T, entries any, summary any, embed bool) json.RawMessage {
	t.Helper()
	encode := func(v any) json.RawMessage {
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if !embed {
			return data
		}
		wrapped, _ := json.Marshal(string(data))
		return wrapped
	}
	payload, _ := json.Marshal(map[string]json.RawMessage{"chatRecord": encode(entries), "summary": encode(summary)})
	return payload
}

func textEntry(sender, content string) map[string]any {
	return map[string]any{"senderId": sender, "msgType": "text", "content": content}
}

func TestRenderDingTalkChatRecord_Decoding(t *testing.T) {
	entries := []map[string]any{textEntry("s1", "A1"), {"msgType": "unknownMsgType"}}
	summary := []string{"Alice:A1"}
	const want = "Alice: A1\n\n[Message not provided by DingTalk]"
	for _, embed := range []bool{true, false} {
		if got, media := renderDingTalkChatRecord(chatRecordPayload(t, entries, summary, embed)); got != want || len(media) != 0 {
			t.Fatalf("embedded=%v: %q / %+v, want %q", embed, got, media, want)
		}
	}
	for name, content := range map[string]string{
		"not JSON":          `{"chatRecord":"not json","summary":"[]"}`,
		"empty array":       `{"chatRecord":"[]","summary":"[]"}`,
		"null":              `{"chatRecord":null}`,
		"missing":           `{}`,
		"object":            `{"chatRecord":{"a":1}}`,
		"content not a map": `"chatRecord"`,
		"content absent":    ``,
	} {
		if got, media := renderDingTalkChatRecord(json.RawMessage(content)); got != dingtalkRecordUnavailable || media != nil {
			t.Errorf("%s: %q / %+v, want unavailable", name, got, media)
		}
	}
}

func TestRenderDingTalkChatRecord_BadEntryKeepsNeighbours(t *testing.T) {
	content := json.RawMessage(`{"chatRecord":"[{\"msgType\":\"text\",\"content\":\"first\"},7,{\"msgType\":\"text\",\"content\":{\"nested\":1}},{\"msgType\":\"location\"},{\"msgType\":\"text\",\"content\":\"[合并的聊天记录]\"}]","summary":"not json"}`)
	want := "first\n\n[Message not provided by DingTalk]\n\n[Message not provided by DingTalk]\n\n[Message not provided by DingTalk]\n\n[合并的聊天记录]"
	if got, _ := renderDingTalkChatRecord(content); got != want {
		t.Fatalf("record = %q, want %q", got, want)
	}
}

func TestRenderDingTalkChatRecord_CapsEntries(t *testing.T) {
	entries := make([]map[string]any, maxChatRecordEntries+1)
	for i := range entries {
		entries[i] = textEntry("", fmt.Sprintf("m%d", i))
	}
	got, _ := renderDingTalkChatRecord(chatRecordPayload(t, entries, []string{}, true))
	parts := strings.Split(got, "\n\n")
	if len(parts) != maxChatRecordEntries+1 || parts[maxChatRecordEntries-1] != "m99" || parts[maxChatRecordEntries] != "[1 more messages not shown]" {
		t.Fatalf("capped record has %d parts, tail %q", len(parts), parts[len(parts)-2:])
	}
}

func TestMatchChatRecordSenders(t *testing.T) {
	rich := func(sender string) chatRecordEntry { return chatRecordEntry{SenderId: sender, MsgType: "richText"} }
	text := func(sender, content string) chatRecordEntry {
		raw, _ := json.Marshal(content)
		return chatRecordEntry{SenderId: sender, MsgType: "text", Content: raw}
	}
	for _, tc := range []struct {
		name    string
		entries []chatRecordEntry
		summary []string
		want    []string
	}{
		{name: "exact", entries: []chatRecordEntry{text("a", "A1"), text("b", "B1")}, summary: []string{"Alice:A1", "Bob:B1"}, want: []string{"Alice", "Bob"}},
		{name: "name containing a colon", entries: []chatRecordEntry{text("a", "hi")}, summary: []string{"Team: Alice:hi"}, want: []string{"Team: Alice"}},
		{
			name:    "mismatch keeps the cursor",
			entries: []chatRecordEntry{text("", "edited"), text("", "B1")},
			summary: []string{"Bob:B1"}, want: []string{"", "Bob"},
		},
		{name: "summary shorter than entries", entries: []chatRecordEntry{text("", "A1"), text("", "A2")}, summary: []string{"Alice:A1"}, want: []string{"Alice", ""}},
		{name: "empty summary", entries: []chatRecordEntry{text("a", "A1")}, summary: nil, want: []string{""}},
		{name: "line without a name", entries: []chatRecordEntry{text("a", "A1")}, summary: []string{":A1"}, want: []string{""}},
		{
			name:    "sender id carries the name to other entries",
			entries: []chatRecordEntry{rich("a"), text("a", "A1"), {MsgType: "unknownMsgType"}, rich("b"), rich("")},
			summary: []string{"Alice:A1"}, want: []string{"Alice", "Alice", "", "", ""},
		},
		{name: "no propagation without a sender id", entries: []chatRecordEntry{text("", "A1"), rich("")}, summary: []string{"Alice:A1"}, want: []string{"Alice", ""}},
		{name: "name cannot add a marker", entries: []chatRecordEntry{text("a", "A1")}, summary: []string{"[Image]:A1"}, want: []string{"(Image)"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := matchChatRecordSenders(tc.entries, tc.summary); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("names = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRenderDingTalkChatRecord_RichTextEntries(t *testing.T) {
	entries := []map[string]any{
		textEntry("a", "typed [Image] here"),
		{"senderId": "a", "msgType": "richText", "richText": []map[string]any{
			{"msgType": "text", "content": "caption"},
			{"msgType": "picture", "pictureDownloadCode": "only-picture-code"},
			{"msgType": "picture", "downloadCode": "real"},
		}},
		{"senderId": "b", "msgType": "richText", "richText": []map[string]any{}},
		{"senderId": "c", "msgType": "richText", "richText": []map[string]any{
			{"msgType": "picture", "pictureDownloadCode": "only-picture-code"},
			{"msgType": "text", "content": "after"},
		}},
	}
	text, media := renderDingTalkChatRecord(chatRecordPayload(t, entries, []string{"Alice:typed [Image] here"}, true))
	want := "Alice: typed [Image] here\n\nAlice: caption\n[Image unavailable]\n[Image]\n\n[Message not provided by DingTalk]\n\n[Image unavailable]\nafter"
	if text != want {
		t.Fatalf("record = %q, want %q", text, want)
	}
	if len(media) != 1 || media[0].Ref != "real" || media[0].InlineIndex != 1 {
		t.Fatalf("media = %+v, want the real picture at occurrence 1", media)
	}
}

func TestRenderDingTalkQuotedChatRecord(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content string
		want    string
	}{
		{"plain summary", `{"title":"群聊的聊天记录","summary":"Alice:[消息]\nAlice:[语音]"}`, "[Chat history: 群聊的聊天记录]\nAlice:[消息]\nAlice:[语音]"},
		{"JSON array summary", `{"title":"History","summary":"[\"Alice:A1\",\"Bob:B1\"]"}`, "[Chat history: History]\nAlice:A1\nBob:B1"},
		{"no title", `{"summary":"Alice:A1"}`, "[Chat history]\nAlice:A1"},
		{"title only", `{"title":"History [Image]"}`, "[Chat history: History (Image)]"},
		{"ambiguous separator in a line", `{"title":"History","summary":"Alice:a || b\nBob:ok"}`, "[Chat history: History]\n[quoted content unavailable]\nBob:ok"},
		{"wrong types", `{"title":7,"summary":["Alice:A1"]}`, "[Chat history]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var content botCallbackRepliedContent
			if err := json.Unmarshal([]byte(tc.content), &content); err != nil {
				t.Fatal(err)
			}
			if got := renderDingTalkQuotedChatRecord(content); got != tc.want {
				t.Fatalf("quoted record = %q, want %q", got, tc.want)
			}
		})
	}
}
