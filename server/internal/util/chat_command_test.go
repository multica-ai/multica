package util

import "testing"

func TestParseChatControlCommand(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		wantOK   bool
		wantKind ChatCommandKind
		wantArgs string
		wantTit  string
		wantDesc string
	}{
		{
			name:     "bare clear",
			input:    "/clear",
			wantOK:   true,
			wantKind: ChatCommandClear,
			wantArgs: "",
		},
		{
			name:     "clear with leading blank lines and message",
			input:    "\n  \n  /clear   Start fresh\nwith details  ",
			wantOK:   true,
			wantKind: ChatCommandClear,
			wantArgs: "Start fresh\nwith details",
		},
		{
			name:     "new with message",
			input:    "/new Investigate latency spike",
			wantOK:   true,
			wantKind: ChatCommandNew,
			wantArgs: "Investigate latency spike",
		},
		{
			name:     "compact with focus",
			input:    "/compact keep auth decisions",
			wantOK:   true,
			wantKind: ChatCommandCompact,
			wantArgs: "keep auth decisions",
		},
		{
			name:     "plan with multiline task",
			input:    "/plan Refactor router\nCover edge cases",
			wantOK:   true,
			wantKind: ChatCommandPlan,
			wantArgs: "Refactor router\nCover edge cases",
		},
		{
			name:     "help",
			input:    "/help",
			wantOK:   true,
			wantKind: ChatCommandHelp,
		},
		{
			name:     "issue with title and description",
			input:    "/issue Fix login race\nLine 1\nLine 2",
			wantOK:   true,
			wantKind: ChatCommandIssue,
			wantArgs: "Fix login race\nLine 1\nLine 2",
			wantTit:  "Fix login race",
			wantDesc: "Line 1\nLine 2",
		},
		{
			name:     "bare issue",
			input:    "/issue   ",
			wantOK:   true,
			wantKind: ChatCommandIssue,
			wantTit:  "",
			wantDesc: "",
		},
		{
			name:   "case sensitive rejects uppercase",
			input:  "/CLEAR",
			wantOK: false,
		},
		{
			name:   "token boundary rejects prefix collision",
			input:  "/cleared now",
			wantOK: false,
		},
		{
			name:   "second line command is prose",
			input:  "Hello\n/clear",
			wantOK: false,
		},
		{
			name:   "unknown slash command is prose",
			input:  "/unknown arg",
			wantOK: false,
		},
		{
			name:   "empty input",
			input:  "   \n  ",
			wantOK: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ParseChatControlCommand(tc.input)
			if ok != tc.wantOK {
				t.Fatalf("ParseChatControlCommand(%q) ok = %v, want %v (got=%+v)", tc.input, ok, tc.wantOK, got)
			}
			if !ok {
				return
			}
			if got.Kind != tc.wantKind {
				t.Errorf("Kind = %q, want %q", got.Kind, tc.wantKind)
			}
			if got.Args != tc.wantArgs {
				t.Errorf("Args = %q, want %q", got.Args, tc.wantArgs)
			}
			if got.Title != tc.wantTit {
				t.Errorf("Title = %q, want %q", got.Title, tc.wantTit)
			}
			if got.Description != tc.wantDesc {
				t.Errorf("Description = %q, want %q", got.Description, tc.wantDesc)
			}
		})
	}
}
