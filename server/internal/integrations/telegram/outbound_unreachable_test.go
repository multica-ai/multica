package telegram

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// cutNetwork makes every new connection fail until the outage is over on the
// test's clock, and drops the connections kept from before it.
func cutNetwork(o *Outbound, c *auditClock, outage time.Duration) {
	until := c.now().Add(outage)
	o.client.CloseIdleConnections()
	o.client = &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if c.now().Before(until) {
				return nil, &net.OpError{Op: "dial", Net: network, Err: syscall.ECONNREFUSED}
			}
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
	}}
}

// A request that never reached Telegram put nothing in the chat, so an outage
// may delay a reply but must not lose it.
func TestOutboundReplyOutlastsAnOutage(t *testing.T) {
	const outage = time.Minute
	answer := func(e events.Event) string { return chatDoneContent(e.Payload) }
	finish := func(o *Outbound, e events.Event) { o.enqueueTerminalReply(e) }
	fail := func(o *Outbound, e events.Event) {
		o.handleTaskFailed(events.Event{Type: protocol.EventTaskFailed, TaskID: e.TaskID, ChatSessionID: e.ChatSessionID})
	}
	for _, tc := range []struct {
		name string
		run  func(o *Outbound, c *auditClock, e events.Event)
		want func(e events.Event) string
	}{
		{
			name: "it begins at the first progress message",
			run: func(o *Outbound, c *auditClock, e events.Event) {
				cutNetwork(o, c, outage)
				o.handleTaskMessage(auditPartial(e))
				c.advance(outage)
				finish(o, e)
			},
			want: answer,
		},
		{
			name: "it begins at the answer, with nothing sent yet",
			run: func(o *Outbound, c *auditClock, e events.Event) {
				cutNetwork(o, c, outage)
				finish(o, e)
			},
			want: answer,
		},
		{
			name: "it begins at the answer, with progress on screen",
			run: func(o *Outbound, c *auditClock, e events.Event) {
				o.handleTaskMessage(telegramPartialEvent(e.TaskID, "partial"))
				cutNetwork(o, c, outage)
				finish(o, e)
			},
			want: answer,
		},
		{
			name: "it begins at the failure notice, with nothing sent yet",
			run: func(o *Outbound, c *auditClock, e events.Event) {
				cutNetwork(o, c, outage)
				fail(o, e)
			},
			want: func(events.Event) string { return taskFailedText },
		},
		{
			name: "it begins at the failure notice, with progress on screen",
			run: func(o *Outbound, c *auditClock, e events.Event) {
				o.handleTaskMessage(telegramPartialEvent(e.TaskID, "partial"))
				cutNetwork(o, c, outage)
				fail(o, e)
			},
			want: func(events.Event) string { return taskFailedText },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bot := &auditBot{}
			o, _, c, e := review8545Setup(t, bot)
			tc.run(o, c, e)
			auditDrain(t, o, c, e.ChatSessionID)
			review8545MessageCount(t, bot, 1)
			if got := bot.messages[1]; !strings.Contains(got, tc.want(e)) {
				t.Fatalf("the chat shows %q, want %q", got, tc.want(e))
			}
		})
	}
}

// A reply waits for as long as Telegram cannot be reached. A bot disconnected
// during that wait must not post once the connection is back.
func TestOutboundDelayedReplyStopsAfterDisconnect(t *testing.T) {
	for _, tc := range []struct {
		name string
		end  func(o *Outbound, e events.Event)
	}{
		{"the answer", func(o *Outbound, e events.Event) { o.enqueueTerminalReply(e) }},
		{"the failure notice", func(o *Outbound, e events.Event) {
			o.handleTaskFailed(events.Event{Type: protocol.EventTaskFailed, TaskID: e.TaskID, ChatSessionID: e.ChatSessionID})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bot := &auditBot{}
			o, q, c, e := review8545Setup(t, bot)
			cutNetwork(o, c, time.Minute)
			tc.end(o, e)
			o.terminalMu.Lock()
			reply := o.terminalSessions[e.ChatSessionID].queue[0]
			o.terminalMu.Unlock()
			waiting := false
			for i := 0; i < 5 && !waiting; i++ {
				result := o.sendNextTerminalRequest(context.Background(), reply)
				if result.done {
					t.Fatalf("the delivery ended during the outage: %v", result.err)
				}
				waiting = result.retryAt.Sub(c.now()) == unreachableRetryDelay
			}
			if !waiting {
				t.Fatal("the reply is not waiting for Telegram to come back")
			}

			q.routing.installation.Status = "revoked"
			c.advance(time.Minute)
			auditDrain(t, o, c, e.ChatSessionID)
			bot.mu.Lock()
			defer bot.mu.Unlock()
			if len(bot.methods) != 0 {
				t.Fatalf("the disconnected bot called Telegram: %v, chat shows %v", bot.methods, bot.messages)
			}
		})
	}
}

// deadableConn takes nothing more once it is dead, as a kept connection the
// other side has closed.
type deadableConn struct {
	net.Conn
	dead atomic.Bool
}

func (c *deadableConn) Write(p []byte) (int, error) {
	if c.dead.Load() {
		return 0, syscall.EPIPE
	}
	return c.Conn.Write(p)
}

// Only a request that never got a connection may be made again: over one that
// was lost, Telegram may already have posted the message.
func TestIsUnsent(t *testing.T) {
	never := func(ctx context.Context, _, _ string) (net.Conn, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	drop := func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }
	hang := func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	}
	serve := func(t *testing.T, h http.HandlerFunc, http2 bool) *httptest.Server {
		srv := httptest.NewUnstartedServer(h)
		srv.Config.ErrorLog = log.New(io.Discard, "", 0)
		srv.EnableHTTP2 = http2
		if http2 {
			srv.StartTLS()
		} else {
			srv.Start()
		}
		t.Cleanup(srv.Close)
		return srv
	}
	// redirected is a host that takes the request and points at one that
	// refuses the connection.
	redirected := func(code int) func(t *testing.T) (string, *http.Client) {
		return func(t *testing.T) (string, *http.Client) {
			gone := serve(t, drop, false)
			gone.Close()
			srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				http.Redirect(w, r, gone.URL, code)
			}, false)
			return srv.URL, srv.Client()
		}
	}
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T) (string, *http.Client)
		want  bool
	}{
		{"connection refused", func(t *testing.T) (string, *http.Client) {
			srv := serve(t, drop, false)
			srv.Close()
			return srv.URL, srv.Client()
		}, true},
		{"no connection before the deadline", func(t *testing.T) (string, *http.Client) {
			return "http://telegram.test", &http.Client{Transport: &http.Transport{DialContext: never}}
		}, true},
		{"TLS handshake failed", func(t *testing.T) (string, *http.Client) {
			return serve(t, drop, true).URL, &http.Client{Transport: &http.Transport{}}
		}, true},
		{"kept connection dead, no new one", func(t *testing.T) (string, *http.Client) {
			srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, `{"ok":true,"result":{}}`)
			}, false)
			var kept *deadableConn
			client := &http.Client{Transport: &http.Transport{
				DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
					if kept != nil {
						return nil, syscall.ECONNREFUSED
					}
					conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
					kept = &deadableConn{Conn: conn}
					return kept, err
				},
			}}
			if _, err := newBotAPI(srv.URL, "1:test", client).SendMessage(context.Background(), sendMessageParams{ChatID: 1, Text: "hi"}); err != nil {
				t.Fatal(err)
			}
			kept.dead.Store(true)
			return srv.URL, client
		}, true},
		{"connection lost before the answer", func(t *testing.T) (string, *http.Client) {
			srv := serve(t, drop, false)
			return srv.URL, srv.Client()
		}, false},
		{"connection lost before the answer, HTTP/2", func(t *testing.T) (string, *http.Client) {
			srv := serve(t, drop, true)
			return srv.URL, srv.Client()
		}, false},
		{"no answer before the deadline", func(t *testing.T) (string, *http.Client) {
			srv := serve(t, hang, false)
			return srv.URL, srv.Client()
		}, false},
		{"no answer before the deadline, HTTP/2", func(t *testing.T) (string, *http.Client) {
			srv := serve(t, hang, true)
			return srv.URL, srv.Client()
		}, false},
		{"answered with a 302 to a host that refuses", redirected(http.StatusFound), false},
		{"answered with a 303 to a host that refuses", redirected(http.StatusSeeOther), false},
		{"answered with a 307 to a host that refuses", redirected(http.StatusTemporaryRedirect), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, client := tc.setup(t)
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			_, err := newBotAPI(base, "1:test", client).SendMessage(ctx, sendMessageParams{ChatID: 1, Text: "hi"})
			if err == nil {
				t.Fatal("the request succeeded")
			}
			if got := isUnsent(err); got != tc.want {
				t.Fatalf("isUnsent(%v) = %v, want %v", errors.Unwrap(err), got, tc.want)
			}
		})
	}
}
