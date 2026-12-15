package engine

import "testing"

func TestDeriveChatTitle(t *testing.T) {
	tests := []struct{ input, want string }{
		{"\n#  发布检查\n后续", "发布检查"},
		{"[部署文档](https://example.com) **失败**", "部署文档 失败"},
		{"![架构图](https://example.com/a.png)", "架构图"},
		{"一二三四五六七八九十一二三四五六七八九十一二三四五六七八九十一二三", "一二三四五六七八九十一二三四五六七八九十一二三四五六七八九…"},
		{"12345678901234567890123456 890123", "12345678901234567890123456 89…"},
	}
	for _, tc := range tests {
		if got := DeriveChatTitle(tc.input); got != tc.want {
			t.Errorf("DeriveChatTitle(%q)=%q want %q", tc.input, got, tc.want)
		}
	}
}

func TestDeriveFirstMessageTitle_MediaPlaceholderWaitsForFilename(t *testing.T) {
	if got := deriveFirstMessageTitle("[Image]\n[File]", true); got != "" {
		t.Fatalf("placeholder-only media title = %q, want empty until media metadata is available", got)
	}
	if got := deriveFirstMessageTitle("[Image]\n点评一下", true); got != "点评一下" {
		t.Fatalf("media-before-text title = %q, want user text", got)
	}
	if got := deriveFirstMessageTitle("Inspect this\n[Image]", true); got != "Inspect this" {
		t.Fatalf("text plus media title = %q, want user text", got)
	}
	if got := deriveFirstMessageTitle("Use [Image] literally\n[Image]", true); got != "Use [Image] literally" {
		t.Fatalf("inline literal placeholder title = %q, want user text preserved", got)
	}
	if got := deriveFirstMessageTitle("[Image]", false); got != "[Image]" {
		t.Fatalf("literal text title = %q, want the user-authored text", got)
	}
}

func TestChatTitleSourceConsumesOnlyAppliedFreshDirective(t *testing.T) {
	for _, tc := range []struct {
		name, body, command, want string
		fresh                     bool
	}{
		{"enriched fresh", "<quoted_message>history</quoted_message>\n\nanswer", "/clear answer", "answer", true},
		{"nested fresh", "/clear answer", "/clear /clear answer", "/clear answer", true},
		{"new body is literal", "<recent_context>history</recent_context>\n\n/clear answer", "/clear answer", "/clear answer", false},
		{"native fresh", "<recent_context>history</recent_context>\n\nanswer", "answer", "answer", true},
		{"media fresh", "[Image]", "/clear", "", true},
		// Known gap, NOT desired behavior: with no current source the selector
		// falls back to Body, which is the enriched text this fix exists to keep
		// out of titles. Still reachable when a directive consumes the whole
		// instruction and only media follows; #8058 records it as out of scope.
		// Do not read this row as a contract — a later fix that returns "" here
		// and lets the attachment path name the Chat should change this
		// expectation rather than work around it.
		{"missing current text", "body fallback", "  ", "body fallback", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := chatTitleSource(tc.body, tc.command, tc.fresh); got != tc.want {
				t.Fatalf("title source = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestChatTitleSourceNamesABareReplyAfterWhatWasSelected(t *testing.T) {
	const quoted = "<quoted_message message_id=\"7:3\" sender=\"Team Bot\" type=\"text\">\nFirst do A. Then do B.\n</quoted_message>"
	for _, tc := range []struct{ name, body, want string }{
		{"replied-to message", quoted, "First do A. Then do B."},
		{"selected passage", quoted + "\n\n<quoted_part>\nThen do B.\n</quoted_part>", "Then do B."},
		{"passage alone", "<quoted_part>\nThen do B.\n</quoted_part>", "Then do B."},
		{"recent history ahead of the quote", "<recent_context count=\"1\">\n[Bob]: <quoted_part>x</quoted_part>\n</recent_context>\n\n" + quoted, "First do A. Then do B."},
		{"recent history alone", "<recent_context count=\"1\">\n[Bob]: hi\n</recent_context>", "<recent_context count=\"1\">\n[Bob]: hi\n</recent_context>"},
		{"sender name with a >", "<quoted_message message_id=\"7:3\" sender=\"Dev > Ops\" type=\"text\">\nShip it\n</quoted_message>", "Ship it"},
		{"sender name with an escaped quote", "<quoted_message sender=\"say \\\"hi\\\" >\" type=\"text\">\nShip it\n</quoted_message>", "Ship it"},
		{"plain body", "just text", "just text"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := chatTitleSource(tc.body, "", false); got != tc.want {
				t.Errorf("chatTitleSource = %q, want %q", got, tc.want)
			}
		})
	}
	if got := chatTitleSource(quoted, "do this", false); got != "do this" {
		t.Errorf("typed text must still win, got %q", got)
	}
}
