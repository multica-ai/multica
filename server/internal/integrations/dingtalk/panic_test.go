package dingtalk

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
)

func TestDispatchContinuesAfterMessageThatPanics(t *testing.T) {
	handled := make(chan string, 2)
	c := &dingtalkChannel{appID: "app", logger: slog.Default(), handler: func(_ context.Context, m channel.InboundMessage) error {
		if m.MessageID == "bad" {
			panic("bad message")
		}
		handled <- m.MessageID
		return nil
	}}
	c.dispatch = newDispatcher(c.runInbound, c.logger)
	c.dispatch.enqueue("conv", dispatchMsg("conv", "bad"))
	c.dispatch.enqueue("conv", dispatchMsg("conv", "good"))

	select {
	case got := <-handled:
		if got != "good" {
			t.Fatalf("handled %q, want good", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the message after the panic was not handled")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if !c.dispatch.drainAndClose(ctx) {
		t.Fatal("the dispatcher did not drain")
	}
}

func TestCallbackThatPanicsIsAcked(t *testing.T) {
	c := newTestConnector(newFakeWSConn(), func(context.Context, *botCallbackData) error { panic("bad callback") })
	acks := 0
	c.dispatchCallback(context.Background(), &dataFrame{
		Type:    frameTypeCallback,
		Headers: map[string]string{"topic": botMessageTopic, "messageId": "mid-1"},
		Data:    testCallbackData,
	}, func(dataFrameResponse) error { acks++; return nil })
	if acks != 1 {
		t.Fatalf("ACKs = %d, want 1", acks)
	}
}

// panicOnceLedger panics on the first resource it is asked to record.
type panicOnceLedger struct {
	engine.MediaIntentLedger
	calls atomic.Int32
}

func (l *panicOnceLedger) RecordPendingMediaObject(ctx context.Context, p engine.RecordPendingMediaObjectParams) (bool, error) {
	if l.calls.Add(1) == 1 {
		panic("bad image")
	}
	return l.MediaIntentLedger.RecordPendingMediaObject(ctx, p)
}

// Images download in parallel, each on its own goroutine.
func TestResolveMediaKeepsOtherImagesAfterOnePanics(t *testing.T) {
	env := newMediaTestEnvWith(t, map[string]mediaTestFile{"c1": {body: pngBytes}, "c2": {body: pngBytes}})
	env.resolver.ledger = &panicOnceLedger{MediaIntentLedger: env.resolver.ledger}
	inst, messageID, msg := mediaFixture(imageRes("c1"), imageRes("c2"))

	got := env.resolve(context.Background(), inst, messageID, msg)
	if len(got.MediaRefs) != 1 {
		t.Fatalf("refs = %d, want the other image", len(got.MediaRefs))
	}
	if strings.Count(got.Text, "not attached: DingTalk download failed") != 1 {
		t.Fatalf("text = %q, want one image marked as failed", got.Text)
	}
	if notices := env.sentNotices(); len(notices) != 1 {
		t.Fatalf("notices = %q, want one", notices)
	}
}

func TestSharedLookupsReturnAnErrorAfterPanic(t *testing.T) {
	var panicOn atomic.Value
	panicOn.Store(accessTokenPath)
	client := NewClient(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, panicOn.Load().(string)) {
			panic("bad response")
		}
		body := `{"chatbotInstanceVOList":[{"robotCode":"release","name":"Release Bot"}]}`
		if r.URL.Path == accessTokenPath {
			body = `{"accessToken":"tok","expireIn":7200}`
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(strings.NewReader(body))}, nil
	})}, "https://api.example.test")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if token, err := client.accessToken(ctx, "app", "secret"); token != "" || !errors.Is(err, errPanicked) {
		t.Fatalf("accessToken = %q, %v, want errPanicked", token, err)
	}
	panicOn.Store("never")
	if token, err := client.accessToken(ctx, "app", "secret"); token != "tok" || err != nil {
		t.Fatalf("accessToken after the panic = %q, %v", token, err)
	}

	// The token is cached now, so only the name lookup reaches the transport.
	resolver := NewBotNameResolver(client, nil)
	inst := botIdentityInstallation(t, "app", "release")
	panicOn.Store("")
	if name, err := resolver.Resolve(ctx, inst, "group"); name != "" || !errors.Is(err, errPanicked) {
		t.Fatalf("Resolve = %q, %v, want errPanicked", name, err)
	}
	panicOn.Store("never")
	if name, err := resolver.Resolve(ctx, inst, "group"); name != "Release Bot" || err != nil {
		t.Fatalf("Resolve after the panic = %q, %v", name, err)
	}
}
