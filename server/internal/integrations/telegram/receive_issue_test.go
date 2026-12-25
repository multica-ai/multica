// Canonical layer for a bot that is connected but receives nothing: what the
// polling loop reports, and what the installation keeps of it.
package telegram

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/integrations/channel"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// polling is one Connect against a Bot API that gives answers in turn, then
// holds the poll open.
type polling struct {
	answers []string
	// settle and retry stand in for the loop's waits.
	settle, retry time.Duration
	// failClears is how many writes of "receiving again" fail first.
	failClears int
}

// connectReports runs p and returns what the loop tried to record.
func connectReports(t *testing.T, p polling) []string {
	t.Helper()
	answers := p.answers
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var polls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int(polls.Add(1))
		if n > len(answers) {
			cancel()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(answers[n-1]))
	}))
	defer srv.Close()

	const installation = "11111111-1111-1111-1111-111111111111"
	sealed := base64.StdEncoding.EncodeToString([]byte("999:abc"))
	var reports []string
	built, err := newTelegramFactory(ChannelDeps{
		Logger: testLogger(), APIBase: srv.URL, HTTPClient: srv.Client(),
		RecordReceiveIssue: func(_ context.Context, id pgtype.UUID, token, issue string) error {
			if id != resolverUUID(t, installation) || token != sealed {
				t.Errorf("reported for installation %v with token %q", id, token)
			}
			reports = append(reports, issue)
			if issue == "" && p.failClears > 0 {
				p.failClears--
				return errors.New("database is away")
			}
			return nil
		},
	})(channel.Config{
		ID:      resolverUUID(t, installation),
		Raw:     json.RawMessage(fmt.Sprintf(`{"app_id":"999","bot_token_encrypted":%q}`, sealed)),
		Handler: func(context.Context, channel.InboundMessage) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	c := built.(*telegramChannel)
	c.receiveSettle, c.receiveRetry = p.settle, p.retry
	_ = c.Connect(ctx)
	return reports
}

func TestConnectReportsWhyNothingIsReceived(t *testing.T) {
	const (
		received = `{"ok":true,"result":[]}`
		conflict = `{"ok":false,"error_code":409,"description":"Conflict: terminated by other getUpdates request"}`
	)
	for name, p := range map[string]struct {
		polling
		want []string
	}{
		"token replaced or bot deleted": {
			polling: polling{answers: []string{`{"ok":false,"error_code":401,"description":"Unauthorized"}`}},
			want:    []string{ReceiveIssueTokenRejected},
		},
		// Somebody tried the token by hand. The bot receives again right after.
		"one getUpdates call from elsewhere": {
			polling: polling{answers: []string{conflict, received, received}, settle: time.Hour},
		},
		"another program keeps polling": {
			polling: polling{answers: []string{conflict, received, conflict}, settle: time.Hour},
			want:    []string{ReceiveIssueConflict},
		},
		"the bot has a webhook": {
			polling: polling{answers: []string{conflict, conflict}, settle: time.Hour},
			want:    []string{ReceiveIssueConflict},
		},
		"Telegram is down": {
			polling: polling{answers: []string{`{"ok":false,"error_code":502,"description":"Bad Gateway"}`}},
		},
		"receiving, reported once": {
			polling: polling{answers: []string{received, received, received}},
			want:    []string{""},
		},
		// Two programs on one token take turns, so a poll that works right
		// after a conflict says nothing yet.
		"receiving for a moment": {
			polling: polling{answers: []string{received, received}, settle: time.Hour},
		},
		"receiving, and the write fails once": {
			polling: polling{answers: []string{received, received, received}, failClears: 1},
			want:    []string{"", ""},
		},
		"receiving, and the write keeps failing": {
			polling: polling{answers: []string{received, received, received}, failClears: 3, retry: time.Hour},
			want:    []string{""},
		},
	} {
		t.Run(name, func(t *testing.T) {
			// The loop waits out a conflict and an outage.
			t.Parallel()
			if got := connectReports(t, p.polling); !slices.Equal(got, p.want) {
				t.Errorf("reported %q, want %q", got, p.want)
			}
		})
	}
}

func TestReceiveIssueRecorder(t *testing.T) {
	r := newResolverFixture(t)
	q := db.New(testPool)
	inst := resolverUUID(t, r.instID)
	bus := events.New()
	var published []events.Event
	bus.Subscribe(protocol.EventTelegramInstallationUpdated, func(e events.Event) { published = append(published, e) })
	record := NewReceiveIssueRecorder(q, bus)

	connect := func(sealed string) {
		r.fx.Exec(t, `UPDATE channel_installation SET status = 'active', config = $2 WHERE id = $1`,
			r.instID, fmt.Sprintf(`{"app_id":%q,"bot_token_encrypted":%q}`, r.botID, sealed))
	}
	step := func(name, sealed, issue, want string, wantEvents int) {
		t.Helper()
		published = nil
		if err := record(context.Background(), inst, sealed, issue); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		row, err := q.GetChannelInstallation(context.Background(), db.GetChannelInstallationParams{ID: inst, ChannelType: string(TypeTelegram)})
		if err != nil {
			t.Fatal(err)
		}
		public := DecodePublicConfig(row.Config)
		if public.ReceiveIssue != want {
			t.Errorf("%s: installation says %q, want %q", name, public.ReceiveIssue, want)
		}
		if public.BotID != r.botID {
			t.Errorf("%s: bot id became %q", name, public.BotID)
		}
		if len(published) != wantEvents {
			t.Errorf("%s: %d events, want %d", name, len(published), wantEvents)
		}
		for _, e := range published {
			if e.WorkspaceID != r.wsID {
				t.Errorf("%s: event for workspace %q", name, e.WorkspaceID)
			}
		}
	}

	connect("first")
	step("receiving all along", "first", "", "", 0)
	step("token rejected", "first", ReceiveIssueTokenRejected, ReceiveIssueTokenRejected, 1)
	step("still rejected on the next retry", "first", ReceiveIssueTokenRejected, ReceiveIssueTokenRejected, 0)
	step("another program instead", "first", ReceiveIssueConflict, ReceiveIssueConflict, 1)
	step("receiving again", "first", "", "", 1)

	connect("second")
	step("the loop of the replaced token", "first", ReceiveIssueTokenRejected, "", 0)

	r.fx.Exec(t, `UPDATE channel_installation SET status = 'revoked' WHERE id = $1`, r.instID)
	step("after a disconnect", "second", ReceiveIssueTokenRejected, "", 0)
}
