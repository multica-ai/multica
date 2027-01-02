package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestChatThreadJSONPassesSourceMetadata(t *testing.T) {
	want := map[string]any{"channel_type": "slack", "channel_id": "C1", "channel_name": "engineering", "permalink": "https://example.slack.com/archives/C1/p100000000", "thread_id": "100.000000", "messages": []any{}, "next_cursor": "99.000000"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/api/chat/thread" || q.Get("id") != "100.000000" || q.Get("before") != "101.000000" || q.Get("limit") != "5" {
			t.Errorf("unexpected request: %s", r.URL)
		}
		json.NewEncoder(w).Encode(want)
	}))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)
	t.Setenv("MULTICA_TOKEN", "mat_test-token")
	cmd := &cobra.Command{Use: "thread"}
	cmd.Flags().Int("limit", 5, "")
	cmd.Flags().String("before", "101.000000", "")
	cmd.Flags().String("output", "json", "")
	out, err := captureStdout(t, func() error { return runChatThread(cmd, []string{"100.000000"}) })
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err = json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"channel_type", "channel_id", "channel_name", "permalink", "thread_id", "next_cursor"} {
		if got[key] != want[key] {
			t.Errorf("%s = %v, want %v", key, got[key], want[key])
		}
	}
}

func TestChatSearchCLISendsQueryAndFlags(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/api/chat/history/search" || q.Get("q") != "MUL-8401 幂等" || q.Get("limit") != "7" || q.Get("exclude_checkins") != "true" {
			t.Errorf("unexpected request: %s", r.URL)
		}
		json.NewEncoder(w).Encode(map[string]any{
			"query":          "MUL-8401 幂等",
			"matches":        []any{map[string]any{"id": "msg-1", "ts": "2026-12-23T00:00:00Z", "author": "User", "snippet": "MUL-8401 幂等", "is_checkin": false}},
			"total_returned": 1,
		})
	}))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)
	t.Setenv("MULTICA_TOKEN", "mat_test-token")

	cmd := &cobra.Command{Use: "search"}
	cmd.Flags().Int("limit", 7, "")
	cmd.Flags().Bool("exclude-checkins", true, "")
	cmd.Flags().String("output", "json", "")
	out, err := captureStdout(t, func() error { return runChatSearch(cmd, []string{"MUL-8401", "幂等"}) })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"msg-1"`) {
		t.Fatalf("unexpected search json output: %s", out)
	}

	cmd.Flags().Set("output", "table")
	tableOut, err := captureStdout(t, func() error { return runChatSearch(cmd, []string{"MUL-8401", "幂等"}) })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tableOut, "msg-1") || !strings.Contains(tableOut, "SNIPPET") {
		t.Fatalf("unexpected search table output: %s", tableOut)
	}
}

func TestChatHistoryAroundCLISendsParamsAndRejectsBefore(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/api/chat/history" || q.Get("around") != "msg-anchor" || q.Get("window") != "3" {
			t.Errorf("unexpected request: %s", r.URL)
		}
		json.NewEncoder(w).Encode(map[string]any{
			"anchor_id": "msg-anchor",
			"messages":  []any{},
			"task_feishu_source": map[string]string{
				"chat_id": "oc_current", "message_id": "om_trigger",
			},
		})
	}))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)
	t.Setenv("MULTICA_TOKEN", "mat_test-token")

	cmd := &cobra.Command{Use: "history"}
	cmd.Flags().Int("limit", 0, "")
	cmd.Flags().String("before", "", "")
	cmd.Flags().String("around", "msg-anchor", "")
	cmd.Flags().Int("window", 3, "")
	cmd.Flags().String("output", "json", "")
	out, err := captureStdout(t, func() error { return runChatHistory(cmd, nil) })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"anchor_id": "msg-anchor"`) {
		t.Fatalf("unexpected around output: %s", out)
	}
	var got struct {
		TaskFeishuSource map[string]string `json:"task_feishu_source"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got.TaskFeishuSource["chat_id"] != "oc_current" || got.TaskFeishuSource["message_id"] != "om_trigger" {
		t.Fatalf("task source missing from CLI output: %s", out)
	}

	cmd.Flags().Set("before", "cursor-1")
	if err := runChatHistory(cmd, nil); err == nil || !strings.Contains(err.Error(), "cannot combine --around and --before") {
		t.Fatalf("expected conflict error when combining --around and --before, got: %v", err)
	}
}
