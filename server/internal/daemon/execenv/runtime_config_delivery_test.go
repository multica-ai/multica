package execenv

import (
	"strings"
	"testing"
)

// TestBriefChannelDeliveryCopyIsPlatformNeutral: whether a file reaches a room
// depends on the deployment, and the per-turn message states it. Two
// channel-backed briefs may differ only in the platform they name, so the brief
// cannot promise or deny delivery for one platform (MUL-4899).
//
// Add a new channel type from channel_type.go to the list below.
func TestBriefChannelDeliveryCopyIsPlatformNeutral(t *testing.T) {
	t.Parallel()
	neutral := func(channelType string) string {
		out := buildMetaSkillContent("claude", TaskContextForEnv{ChatSessionID: "chat-1", ChatChannelType: channelType, AgentName: "Eve", AgentID: "agent-1"})
		if !strings.Contains(out, ChannelDisplayName(channelType)+" conversation") {
			t.Errorf("brief does not name %q", channelType)
		}
		return strings.ReplaceAll(out, ChannelDisplayName(channelType), "<CHANNEL>")
	}
	want := neutral(ChannelTypeSlack)
	for _, channelType := range []string{ChannelTypeFeishu, ChannelTypeWecom} {
		if got := neutral(channelType); got != want {
			t.Errorf("brief for %q differs beyond the platform name.\n%s", channelType, firstBriefDiff(want, got))
		}
	}
}

func TestChannelDisplayName(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		ChannelTypeSlack:  "Slack",
		ChannelTypeFeishu: "Feishu/Lark",
		"":                "",
		// An unmapped channel names itself rather than reading as "unknown".
		"discord": "discord",
	}
	for in, want := range cases {
		if got := ChannelDisplayName(in); got != want {
			t.Errorf("ChannelDisplayName(%q) = %q, want %q", in, got, want)
		}
	}
}
