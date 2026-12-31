package telegram

import "testing"

func TestPrivateMessagesPreserveLiteralBotMentions(t *testing.T) {
	for _, text := range []string{
		"当然是 @example_bot 可以继续",
		"当然是\n@example_bot\n可以继续",
		"😀 @example_bot and @another_bot",
		"@example_bot",
	} {
		for _, caption := range []bool{false, true} {
			m := &Message{MessageID: 7, From: &User{ID: 111}, Chat: Chat{ID: 111, Type: "private"}}
			want := text
			if caption {
				m.Caption = text
				m.Photo = []PhotoSize{{FileID: "fake-photo"}}
				want = "[Image]\n" + text
			} else {
				m.Text = text
			}
			msg, ok := inboundFromUpdate(Update{Message: m}, 999, "example_bot")
			if !ok || msg.Text != want || msg.CommandText != text {
				t.Errorf("caption=%v: got text=%q command=%q; want text=%q command=%q", caption, msg.Text, msg.CommandText, want, text)
			}
		}
	}
}

func TestPrivateCommandsStripOnlyRoutingSuffix(t *testing.T) {
	for _, tc := range []struct {
		input, command, body string
		fresh                bool
	}{
		{"/issue@my_bot fix @my_bot", "/issue fix @my_bot", "/issue fix @my_bot", false},
		{"/clear@MY_BOT continue @my_bot", "/clear continue @my_bot", "continue @my_bot", true},
		{"/issue@another_bot mention @my_bot", "/issue@another_bot mention @my_bot", "/issue@another_bot mention @my_bot", false},
	} {
		msg, ok := inboundFromUpdate(Update{Message: &Message{
			MessageID: 8, From: &User{ID: 111}, Chat: Chat{ID: 111, Type: "private"}, Text: tc.input,
		}}, 999, "my_bot")
		if !ok || msg.CommandText != tc.command || msg.Text != tc.body || msg.ForceFresh != tc.fresh {
			t.Errorf("%q: command=%q text=%q fresh=%v", tc.input, msg.CommandText, msg.Text, msg.ForceFresh)
		}
	}
}

func TestGroupMentionsPreserveUnicodeText(t *testing.T) {
	for _, tc := range []struct {
		name, input, want string
	}{
		{"shorter lowercase", "İstanbul @EXAMPLE_BOT continue", "İstanbul  continue"},
		{"shorter lowercase at end", "İ @example_bot", "İ"},
		{"longer lowercase", "Ⱥ @example_bot continue", "Ⱥ  continue"},
		{"longer lowercase at end", "Ⱥ @example_bot", "Ⱥ"},
		{"multiple mentions", "İ @example_bot Ⱥ @EXAMPLE_BOT done", "İ  Ⱥ  done"},
		{"different username", "İ @example_bot_other then @example_bot done", "İ @example_bot_other then  done"},
		{"unicode after mention", "@example_bot İstanbul Ⱥ", "İstanbul Ⱥ"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, caption := range []bool{false, true} {
				m := &Message{MessageID: 9, From: &User{ID: 111}, Chat: Chat{ID: -100, Type: "supergroup"}}
				want := tc.want
				if caption {
					m.Caption = tc.input
					m.Photo = []PhotoSize{{FileID: "fake-photo"}}
					want = "[Image]\n" + want
				} else {
					m.Text = tc.input
				}
				msg, ok := inboundFromUpdate(Update{Message: m}, 999, "example_bot")
				if !ok || !msg.AddressedToBot || msg.Text != want || msg.CommandText != tc.want {
					t.Errorf("caption=%v: ok=%v addressed=%v text=%q command=%q; want text=%q command=%q", caption, ok, msg.AddressedToBot, msg.Text, msg.CommandText, want, tc.want)
				}
			}
		})
	}
}
