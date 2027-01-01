package agentsapiruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type usageCapture struct {
	posts int
	rows  []usageRow
	fail  bool
}

func (c *usageCapture) bridge(t *testing.T) *Bridge {
	t.Helper()
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if c.fail {
			c.fail = false
			http.Error(w, "retry", http.StatusServiceUnavailable)
			return
		}
		var payload struct {
			Usage    []usageRow
			Snapshot bool
		}
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil || !payload.Snapshot {
			t.Errorf("invalid usage snapshot %+v: %v", payload, err)
			http.Error(w, "invalid", http.StatusBadRequest)
			return
		}
		c.rows = payload.Usage
		c.posts++
	}))
	t.Cleanup(sink.Close)
	api, err := newAPI(sink.URL, "test", "")
	if err != nil {
		t.Fatal(err)
	}
	return &Bridge{multica: api}
}

func parseUsage(t *testing.T, body string) *sessionUsage {
	t.Helper()
	var e event
	if err := json.Unmarshal([]byte(`{"type":"session.usage","usage":`+body+`}`), &e); err != nil {
		t.Fatal(err)
	}
	return e.Usage
}

func TestUsageCreditReceipt(t *testing.T) {
	for _, tc := range []struct {
		amount string
		want   int64
	}{
		{"0", 0}, {"0.000001", 1}, {"12.345678", 12345678}, {"100.4", 100400000}, {"9223372036854.775807", 1<<63 - 1},
	} {
		rows := parseUsage(t, fmt.Sprintf(`{"billing_complete":true,"model_credits":%q}`, tc.amount)).taskRows(nil, false)
		if len(rows) != 1 || rows[0].Credits == nil || *rows[0].Credits != tc.want || rows[0].Model != "" || rows[0].Provider != Provider || rows[0].Output != 0 {
			t.Fatalf("%s: %+v", tc.amount, rows)
		}
	}
	for _, body := range []string{
		`{"model_credits":null,"billing_complete":false}`, `{"model_credits":"1","billing_complete":false}`,
		`{"model_credits":1,"billing_complete":true}`, `{"model_credits":"1"}`, `{"output_tokens":1000}`,
		`{"custom_model_usage":{"complete":false,"models":[{"model":"a","input_tokens":10,"output_tokens":7}]}}`,
		`{"custom_model_usage":{"complete":true,"models":[{"model":"a","input_tokens":10}]}}`,
		`{"custom_model_usage":{"complete":true,"models":[{"model":"a","input_tokens":-1,"output_tokens":0}]}}`,
		`{"custom_model_usage":{"complete":true,"models":[{"model":"a","input_tokens":1,"output_tokens":0},{"model":"a","input_tokens":1,"output_tokens":0}]}}`,
	} {
		if rows := parseUsage(t, body).taskRows(nil, false); len(rows) != 0 {
			t.Fatalf("unconfirmed %s: %+v", body, rows)
		}
	}
	for _, bad := range []string{"", "1.", ".2", "+1", "-1", "1e3", " 1", "0.0000009", "9223372036854.775808", "4.3.2"} {
		if _, ok := parseUsage(t, fmt.Sprintf(`{"model_credits":%q,"billing_complete":true}`, bad)).micros(); ok {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestUsageMixedContinuation(t *testing.T) {
	base := parseUsage(t, `{"model_credits":"1.9","billing_complete":true,"custom_model_usage":{"complete":true,"models":[{"model":"a","input_tokens":10,"output_tokens":7}]}}`)
	next := parseUsage(t, `{"model_credits":"2.000001","billing_complete":true,"custom_model_usage":{"complete":true,"models":[{"model":"b","input_tokens":2,"output_tokens":5},{"model":"a","input_tokens":14,"output_tokens":7}]}}`)
	rows := next.taskRows(base, true)
	if len(rows) != 3 || *rows[0].Credits != 100001 || rows[1].Model != "b" || rows[1].Input != 2 || rows[1].Output != 5 || rows[1].Credits != nil || rows[2].Model != "a" || rows[2].Input != 4 || rows[2].Output != 0 {
		t.Fatalf("mixed usage: %+v", rows)
	}
	if len(base.taskRows(next, true)) != 0 || len(next.taskRows(nil, true)) != 0 {
		t.Fatal("charged a regression or missing baseline")
	}
	partial := parseUsage(t, `{"model_credits":"1","billing_complete":false}`)
	if len(next.taskRows(partial, true)) != 0 {
		t.Fatal("charged an unsettled previous turn")
	}
	r := run{InputEventID: "input", UsageBase: partial}
	r.recordUsage(base)
	r.recordUsage(partial)
	if r.UsageBase != base || r.Usage != nil {
		t.Fatal("recovery failed to advance the previous turn")
	}
	r.Started = true
	r.recordUsage(next)
	if r.UsageBase != base || r.Usage != next {
		t.Fatal("lost run boundary")
	}
	r.recordUsage(parseUsage(t, `{"model_credits":2,"billing_complete":true}`))
	if rows := r.Usage.taskRows(r.UsageBase, true); len(rows) != 0 {
		t.Fatal("reused an intermediate snapshot after a malformed final reading")
	}
}

func TestUsageCustomModelOnly(t *testing.T) {
	u := parseUsage(t, `{"custom_model_usage":{"complete":true,"models":[{"model":"local","input_tokens":1300,"output_tokens":1000}]}}`)
	rows := u.taskRows(nil, false)
	if len(rows) != 1 || rows[0].Input != 1300 || rows[0].Output != 1000 || rows[0].Credits != nil || rows[0].Model != "local" {
		t.Fatalf("tokens: %+v", rows)
	}
}

func TestUsageLateReceiptAfterRestart(t *testing.T) {
	var sink usageCapture
	b := sink.bridge(t)
	b.state = &journal{Binding: "b"}
	var saved []byte
	b.cfg.SaveState = func(_ context.Context, data []byte) error { saved = data; return nil }
	r := &run{TaskID: "task", SessionID: "session", Started: true, Continued: true, UsageBase: parseUsage(t, `{"billing_complete":true,"model_credits":"2"}`)}
	ctx := context.Background()
	r.recordUsage(parseUsage(t, `{"billing_complete":false,"model_credits":"2.3"}`))
	if err := b.forwardEvent(ctx, r, event{ID: "idle", Type: "session.status_idle"}); err != nil {
		t.Fatal(err)
	}
	if sink.posts != 0 || len(b.state.PendingUsage) != 1 {
		t.Fatal("partial amount was posted or lost")
	}
	if err := b.persist(); err != nil {
		t.Fatal(err)
	}
	var err error
	b.state, err = decodeJournal(saved, "b")
	if err != nil {
		t.Fatal(err)
	}
	body := `{"data":[{"type":"session.usage","id":"late","usage":{"billing_complete":true,"model_credits":"3.000001"}},{"type":"session.status_idle","id":"idle"}]}`
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != "GET" || req.URL.Path != "/sessions/session/events" || req.URL.Query().Get("sort_order") != "desc" {
			t.Error("unexpected lookup")
		}
		fmt.Fprint(w, body)
	}))
	defer remote.Close()
	b.remote, err = newAPI(remote.URL, "test", "")
	if err != nil {
		t.Fatal(err)
	}
	p := b.state.PendingUsage[0]
	sink.fail = true
	b.state.PendingUsage[0].RetryAt = time.Time{}
	if b.reconcileUsage(ctx) != nil || len(b.state.PendingUsage) != 1 {
		t.Fatal("lost failed usage post")
	}
	b.state.PendingUsage[0].RetryAt = time.Time{}
	if b.reconcileUsage(ctx) != nil || len(b.state.PendingUsage) != 0 || sink.posts != 1 || *sink.rows[0].Credits != 1000001 {
		t.Fatal("incorrect reconciliation")
	}
	body = `{"data":[{"type":"session.usage","id":"other","usage":{"model_credits":"9","billing_complete":true}},{"type":"session.input_status","id":"new-input"},{"type":"session.status_idle","id":"idle"}]}`
	if _, err = b.readReceipt(ctx, &p); err != nil || sink.posts != 1 {
		t.Fatal("charged another turn")
	}
	body = `{"data":[{"type":"session.usage","id":"other","usage":{"model_credits":"9","billing_complete":true}},{"type":"session.input_status","id":"new-input"},{"type":"session.usage","id":"late","usage":{"billing_complete":true,"model_credits":"3.1"}},{"type":"session.status_idle","id":"idle"}]}`
	if done, err := b.readReceipt(ctx, &p); err != nil || !done || sink.posts != 2 || *sink.rows[0].Credits != 1100000 {
		t.Fatal("lost the settled receipt just before another turn")
	}
}

func TestUsageMissingSnapshotAtIdle(t *testing.T) {
	var sink usageCapture
	b := sink.bridge(t)
	b.state = &journal{}
	r := &run{TaskID: "task", SessionID: "session", Started: true}
	if err := b.finishUsage(t.Context(), r, "idle"); err != nil || len(b.state.PendingUsage) != 1 || sink.posts != 0 {
		t.Fatal("missing snapshot should wait without reporting zero")
	}
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		fmt.Fprint(w, `{"data":[{"type":"session.usage","id":"partial","usage":{"billing_complete":true,"model_credits":"0.125","custom_model_usage":{"complete":false,"models":[]}}},{"type":"session.status_idle","id":"idle"}]}`)
	}))
	defer remote.Close()
	var err error
	b.remote, err = newAPI(remote.URL, "test", "")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if done, err := b.readReceipt(t.Context(), &b.state.PendingUsage[0]); err != nil || done {
			t.Fatalf("should still be waiting for custom model usage: %v", err)
		}
	}
	if sink.posts != 1 || len(sink.rows) != 1 || *sink.rows[0].Credits != 125000 {
		t.Fatal("did not report the confirmed part exactly once")
	}
}
