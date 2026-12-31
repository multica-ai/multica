package slack

import (
	"context"
	"log/slog"
	"testing"

	"github.com/slack-go/slack/slackevents"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
)

func TestDispatchEventsAPISkipsMessageThatPanics(t *testing.T) {
	calls := 0
	c := &slackChannel{botUserID: "UBOT", logger: slog.Default(), handler: func(context.Context, channel.InboundMessage) error {
		calls++
		panic("bad message")
	}}
	event := slackevents.EventsAPIEvent{InnerEvent: slackevents.EventsAPIInnerEvent{
		Type: "app_mention",
		Data: &slackevents.AppMentionEvent{User: "U1", Channel: "C1", Text: "<@UBOT> hi", TimeStamp: "1.1"},
	}}
	if err := c.dispatchEventsAPI(context.Background(), event, compileMentionRe("UBOT")); err != nil {
		t.Fatalf("err = %v, want nil so the connection stays up", err)
	}
	if calls != 1 {
		t.Fatalf("handler calls = %d, want 1", calls)
	}
}
