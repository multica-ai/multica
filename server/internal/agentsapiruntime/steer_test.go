package agentsapiruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

type steerRoundTrip func(*http.Request) (*http.Response, error)

func (f steerRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func steerTestClient(t *testing.T, serve func(*http.Request) (int, string)) *SteerClient {
	t.Helper()
	// A public IP literal exercises the production constructor without DNS or I/O.
	c, err := NewSteerClient(t.Context(), "https://1.1.1.1/", "test-only")
	if err != nil {
		t.Fatal(err)
	}
	c.remote.client.Transport = steerRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "1.1.1.1" || r.Header.Get("Authorization") != "Bearer test-only" {
			t.Fatalf("incorrect origin or authorization")
		}
		code, body := serve(r)
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
	})
	return c
}

const steerTestPath = "/v1/agents-api/sessions/s/events"

func TestSteerConstructor(t *testing.T) {
	for _, base := range []string{"http://1.1.1.1", "https://127.0.0.1", "https://user@1.1.1.1", "https://1.1.1.1/?x=y"} {
		if _, err := NewSteerClient(t.Context(), base, "test-only"); err == nil {
			t.Errorf("accepted %q", base)
		}
	}
	if _, err := NewSteerClient(t.Context(), "https://1.1.1.1", ""); err == nil {
		t.Error("accepted empty token")
	}
}

func TestSteerTargetUsesOnlyPrimaryOfExactSession(t *testing.T) {
	for _, tc := range []struct {
		name, data string
		ok         bool
	}{
		{"active", `[{"id":"primary","session_id":"s","parent_thread_id":null,"active_turn_id":"turn","runtime_turn_id":"native"}]`, true},
		{"inactive", `[{"id":"primary","session_id":"s","parent_thread_id":null,"active_turn_id":null,"runtime_turn_id":"native"}]`, false},
		{"child", `[{"id":"child","session_id":"s","parent_thread_id":"primary","active_turn_id":"childTurn"}]`, false},
		{"other session", `[{"id":"primary","session_id":"elsewhere","parent_thread_id":null,"active_turn_id":"turn"}]`, false},
		{"missing parent field", `[{"id":"child","session_id":"s","active_turn_id":"turn"}]`, false},
		{"no threads", `[]`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := steerTestClient(t, func(r *http.Request) (int, string) {
				if r.Method != "GET" || r.URL.RequestURI() != "/v1/agents-api/sessions/s/threads?limit=1" {
					t.Fatalf("unexpected target request %s %v", r.Method, r.URL)
				}
				return 200, `{"data":` + tc.data + `}`
			})
			thread, turn, err := c.Target(t.Context(), "s")
			if tc.ok {
				if thread != "primary" || turn != "turn" || err != nil {
					t.Fatalf("target = %q, %q, %v", thread, turn, err)
				}
			} else if err == nil || thread != "" || turn != "" {
				t.Fatalf("unexpected target = %q, %q, %v", thread, turn, err)
			}
		})
	}
}

const steerTestEcho = `{"id":"input","type":"user.message","mode":"steer","session_thread_id":"primary","expected_turn_id":"turn","metadata":{"multica_chat_message_id":"msg"}}`

func TestSteerSendNativeContractAndIdempotency(t *testing.T) {
	type saved struct{ body, echo string }
	byKey := map[string]saved{}
	var messageID, message string
	c := steerTestClient(t, func(r *http.Request) (int, string) {
		if r.Method != "POST" || r.URL.RequestURI() != steerTestPath || r.Header.Get("Content-Type") != "application/json" || r.GetBody != nil {
			t.Fatalf("unexpected or replayable send %s %s", r.Method, r.URL)
		}
		key := r.Header.Get("Idempotency-Key")
		if key == "" {
			t.Fatal("missing idempotency key")
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		event := map[string]any{
			"type": "user.message", "mode": "steer", "session_thread_id": "primary", "expected_turn_id": "turn",
			"metadata": map[string]any{"multica_chat_message_id": messageID},
			"content":  []any{map[string]any{"type": "text", "text": message}},
		}
		if !reflect.DeepEqual(got, map[string]any{"events": []any{event}}) {
			t.Fatalf("unexpected native body %s", raw)
		}
		if old, ok := byKey[key]; ok {
			if old.body != string(raw) {
				return 409, `{"error":{"type":"conflict_error","message":"Idempotency key was used with a different body"}}`
			}
			return 200, old.echo
		}
		event["id"] = "input-" + messageID
		reply, err := json.Marshal(map[string]any{"data": []any{event}})
		if err != nil {
			t.Fatal(err)
		}
		byKey[key] = saved{string(raw), string(reply)}
		return 200, string(reply)
	})
	messageID, message = "msg", "  include 总额\n"
	send := func() (string, error) { return c.Send(t.Context(), "s", "primary", "turn", messageID, "task", message) }
	for range 2 {
		if id, err := send(); id != "input-msg" || err != nil {
			t.Fatalf("identical submission = %q, %v", id, err)
		}
	}
	message = "changed"
	if id, err := send(); id != "" || err == nil || IsSteerRejected(err) {
		t.Fatalf("changed body under existing key = %q, %v", id, err)
	}
	messageID, message = "msg2", "  include 总额\n"
	if id, err := send(); id != "input-msg2" || err != nil || len(byKey) != 2 {
		t.Fatalf("distinct message = %q, %v, keys %d", id, err, len(byKey))
	}
}

func TestSteerSendFailureClassification(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		code       int
		rejected   bool
	}{
		{"stale turn", `{"error":{"details":{"error_code":"steer_target_unavailable"}}}`, 409, true},
		{"invalid", "", 400, true}, {"forbidden", "", 403, true},
		{"timeout", "", 408, false}, {"rate limited", "", 429, false}, {"service failure", "", 503, false},
		{"broken JSON", "{", 200, false}, {"missing echo", `{"data":[]}`, 200, false},
		{"wrong turn", `{"data":[` + strings.Replace(steerTestEcho, `:"turn"`, `:"foreign"`, 1) + `]}`, 200, false},
		{"wrong label", `{"data":[` + strings.Replace(steerTestEcho, `:"msg"`, `:"other"`, 1) + `]}`, 200, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			c := steerTestClient(t, func(r *http.Request) (int, string) {
				calls++
				return tc.code, tc.body
			})
			id, err := c.Send(t.Context(), "s", "primary", "turn", "msg", "task", "text")
			if err == nil || id != "" || calls != 1 || IsSteerRejected(fmt.Errorf("handler: %w", err)) != tc.rejected {
				t.Fatalf("send = %q, %v, calls %d", id, err, calls)
			}
		})
	}
	c := steerTestClient(t, func(*http.Request) (int, string) { t.Fatal("unexpected HTTP"); return 500, "" })
	for _, args := range [][5]string{{"", "p", "t", "m", "text"}, {"..", "p", "t", "m", "text"}, {"s", "", "t", "m", "text"}, {"s", "p", "", "m", "text"}, {"s", "p", "t", "", "text"}, {"s", "p", "t", "m", " "}} {
		if _, err := c.Send(t.Context(), args[0], args[1], args[2], args[3], "task", args[4]); !IsSteerRejected(err) {
			t.Errorf("preflight error = %v", err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.Send(ctx, "s", "p", "t", "m", "task", "text"); !errors.Is(err, context.Canceled) || !IsSteerRejected(err) {
		t.Errorf("preflight cancellation = %v", err)
	}
}

func steerPage(items ...string) string {
	return `{"has_more":false,"data":[` + strings.Join(items, ",") + `]}`
}

// The cursor contains reserved query characters to catch double encoding and
// accidental use of last_id. Require identical filters on both pages.
func steerTwoPages(t *testing.T, eventType, first, second string) *SteerClient {
	t.Helper()
	const cursor = "opaque +/&="
	pages := 0
	t.Cleanup(func() {
		if pages != 2 {
			t.Errorf("read %d history pages, want 2", pages)
		}
	})
	return steerTestClient(t, func(r *http.Request) (int, string) {
		want := url.Values{"limit": {"100"}, "types[]": {eventType}}
		pages++
		if pages == 2 {
			want.Set("page", cursor)
		}
		if r.Method != "GET" || r.URL.Path != steerTestPath || !reflect.DeepEqual(r.URL.Query(), want) || r.Header.Get("Idempotency-Key") != "" {
			t.Fatalf("unexpected history request %s %v", r.Method, r.URL)
		}
		if pages == 1 {
			return 200, strings.Replace(first, `"has_more":false`, `"has_more":true,"last_id":"different","next_page":"`+cursor+`"`, 1)
		}
		return 200, second
	})
}

func TestSteerStatusReadsExactOrderedReceipts(t *testing.T) {
	const accepted = `{"type":"session.input_status","mode":"steer","input_event_id":"input","expected_turn_id":"turn","status":"accepted"}`
	noise := steerPage(
		strings.Replace(accepted, "session.input_status", "user.message", 1),
		strings.Replace(accepted, `:"input"`, `:"foreign"`, 1),
		strings.Replace(accepted, `:"turn"`, `:"foreign"`, 1),
		strings.Replace(accepted, "steer", "queue", 1),
	)
	for _, tc := range []struct{ name, first, second, want string }{
		{"not observed", noise, steerPage(), ""},
		{"accepted", noise, steerPage(accepted), "accepted"},
		{"applied", steerPage(accepted), steerPage(strings.Replace(accepted, "accepted", "applied", 1)), "applied"},
		{"rejected", steerPage(accepted), steerPage(strings.Replace(accepted, "accepted", "rejected", 1)), "rejected"},
		{"unknown", steerPage(accepted), steerPage(strings.Replace(accepted, "accepted", "unknown", 1)), "unknown"},
		{"late acknowledgment after unknown", steerPage(strings.Replace(accepted, "accepted", "unknown", 1)), steerPage(accepted), "accepted"},
		{"late acknowledgment after applied", steerPage(strings.Replace(accepted, "accepted", "applied", 1)), steerPage(accepted), "applied"},
		{"late acknowledgment after rejected", steerPage(strings.Replace(accepted, "accepted", "rejected", 1)), steerPage(accepted), "rejected"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := steerTwoPages(t, "session.input_status", tc.first, tc.second)
			if got, err := c.Status(t.Context(), "s", "input", "turn"); got != tc.want || err != nil {
				t.Fatalf("status = %q, %v", got, err)
			}
		})
	}
}

func TestSteerRecoverRequiresUniqueExactEcho(t *testing.T) {
	noise := steerPage(
		strings.Replace(steerTestEcho, "user.message", "agent.message", 1),
		strings.Replace(steerTestEcho, "steer", "queue", 1),
		strings.Replace(steerTestEcho, `:"primary"`, `:"child"`, 1),
		strings.Replace(steerTestEcho, `:"turn"`, `:"other"`, 1),
		strings.Replace(steerTestEcho, `:"msg"`, `:"other"`, 1),
	)
	for _, tc := range []struct {
		name, first, second, want string
		fails                     bool
	}{
		{"found", noise, steerPage(steerTestEcho), "input", false},
		{"not observed", noise, steerPage(), "", false},
		{"ambiguous", steerPage(steerTestEcho), steerPage(strings.Replace(steerTestEcho, `:"input"`, `:"another"`, 1)), "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := steerTwoPages(t, "user.message", tc.first, tc.second)
			id, err := c.Recover(t.Context(), "s", "primary", "turn", "msg")
			if id != tc.want || (err != nil) != tc.fails || IsSteerRejected(err) {
				t.Fatalf("recover = %q, %v", id, err)
			}
		})
	}
}

func TestSteerRecoveryDiscardsIncompleteHistory(t *testing.T) {
	for _, end := range []string{`{"data":[],"has_more":true,"next_page":"A"}`, `{"data":[],"has_more":true}`, `{}`, "read failed"} {
		calls := 0
		c := steerTestClient(t, func(r *http.Request) (int, string) {
			calls++
			switch calls {
			case 1:
				return 200, `{"data":[` + steerTestEcho + `],"has_more":true,"next_page":"A"}`
			case 2:
				return 200, `{"data":[],"has_more":true,"next_page":"B"}`
			case 3:
				if end == "read failed" {
					return 404, ""
				}
				return 200, end
			default:
				t.Fatal("cursor loop")
				return 500, ""
			}
		})
		if id, err := c.Recover(t.Context(), "s", "primary", "turn", "msg"); id != "" || err == nil || IsSteerRejected(err) {
			t.Fatalf("incomplete history = %q, %v", id, err)
		}
	}
}

func TestSteerRecoverShrinksLargeHistoryPageAtSameCursor(t *testing.T) {
	calls := 0
	c := steerTestClient(t, func(r *http.Request) (int, string) {
		calls++
		q := r.URL.Query()
		if r.Method != "GET" || r.URL.Path != steerTestPath || q.Get("types[]") != "user.message" {
			t.Fatalf("unexpected history request %s %v", r.Method, r.URL)
		}
		switch {
		case calls == 1 && q.Get("page") == "":
			return 200, `{"data":[],"has_more":true,"next_page":"cursor"}`
		case calls == 2 && q.Get("page") == "cursor" && q.Get("limit") == "100":
			return 200, strings.Repeat(" ", (8<<20)+1)
		case calls == 3 && q.Get("page") == "cursor" && q.Get("limit") == "50":
			return 200, steerPage(steerTestEcho)
		default:
			t.Fatalf("unexpected page %d: %v", calls, q)
			return 500, ""
		}
	})
	if id, err := c.Recover(t.Context(), "s", "primary", "turn", "msg"); id != "input" || err != nil {
		t.Fatalf("recover = %q, %v", id, err)
	}
}

func TestSteerRecoversLostResponseWithoutReplayingPOST(t *testing.T) {
	var posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/sessions/s/threads":
			fmt.Fprint(w, `{"data":[{"session_id":"s","id":"primary","parent_thread_id":null,"active_turn_id":"turn"}]}`)
		case r.Method == "POST" && r.URL.Path == "/sessions/s/events":
			posts.Add(1)
			_, _ = io.Copy(io.Discard, r.Body)
			// Simulate the server persisting the input and losing the response.
			panic(http.ErrAbortHandler)
		case r.Method == "GET" && r.URL.Path == "/sessions/s/events" && r.URL.Query().Get("types[]") == "user.message":
			fmt.Fprint(w, steerPage(steerTestEcho))
		default:
			t.Errorf("unexpected %s %v", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	newClient := func() *SteerClient {
		remote, err := newAPI(server.URL, "test-only", "")
		if err != nil {
			t.Fatal(err)
		}
		return &SteerClient{remote: remote}
	}
	c := newClient()
	thread, turn, err := c.Target(t.Context(), "s") // Warm the connection used for POST.
	if err != nil {
		t.Fatal(err)
	}
	if id, err := c.Send(t.Context(), "s", thread, turn, "msg", "task", "text"); id != "" || err == nil || IsSteerRejected(err) {
		t.Fatalf("lost response = %q, %v", id, err)
	}
	id, err := newClient().Recover(t.Context(), "s", thread, turn, "msg")
	if err != nil || id != "input" || posts.Load() != 1 {
		t.Fatalf("after restart = %q, %v; POSTs %d", id, err, posts.Load())
	}
}
