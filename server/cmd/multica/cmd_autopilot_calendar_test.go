package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func newAutopilotTriggerAddCalendarTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "trigger-add"}
	cmd.Flags().String("kind", "schedule", "")
	cmd.Flags().String("cron", "", "")
	cmd.Flags().String("timezone", "", "")
	cmd.Flags().String("calendar", "", "")
	cmd.Flags().Bool("exclude-holidays", false, "")
	cmd.Flags().Bool("exclude-swap-workdays", false, "")
	cmd.Flags().String("label", "", "")
	cmd.Flags().String("event-filters-file", "", "")
	cmd.Flags().Bool("clear-event-filters", false, "")
	cmd.Flags().String("output", "json", "")
	cmd.Flags().String("server-url", "", "")
	cmd.Flags().String("workspace-id", "", "")
	cmd.Flags().String("profile", "", "")
	return cmd
}

func newAutopilotTriggerUpdateCalendarTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "trigger-update"}
	cmd.Flags().Bool("enabled", true, "")
	cmd.Flags().String("cron", "", "")
	cmd.Flags().String("timezone", "", "")
	cmd.Flags().String("calendar", "", "")
	cmd.Flags().Bool("exclude-holidays", false, "")
	cmd.Flags().Bool("exclude-swap-workdays", false, "")
	cmd.Flags().String("label", "", "")
	cmd.Flags().String("event-filters-file", "", "")
	cmd.Flags().Bool("clear-event-filters", false, "")
	cmd.Flags().String("output", "json", "")
	cmd.Flags().String("server-url", "", "")
	cmd.Flags().String("workspace-id", "", "")
	cmd.Flags().String("profile", "", "")
	return cmd
}

func TestAutopilotTriggerCalendarFlags(t *testing.T) {
	const (
		autopilotID = "11111111-1111-1111-1111-111111111111"
		triggerID   = "22222222-2222-2222-2222-222222222222"
	)

	var gotMethod, gotPath string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		if r.Body != nil && r.Method != http.MethodGet {
			_ = json.NewDecoder(r.Body).Decode(&gotBody)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"` + triggerID + `","kind":"schedule"}`))
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "33333333-3333-3333-3333-333333333333")
	t.Setenv("MULTICA_TOKEN", "test-token")

	t.Run("trigger-add sends calendar and exclusions", func(t *testing.T) {
		gotBody = nil
		cmd := newAutopilotTriggerAddCalendarTestCmd()
		if err := cmd.ParseFlags([]string{
			"--kind", "schedule",
			"--cron", "0 9 * * 1-5",
			"--timezone", "Asia/Shanghai",
			"--calendar", "workday",
			"--exclude-holidays=false",
			"--exclude-swap-workdays=false",
		}); err != nil {
			t.Fatal(err)
		}
		if err := runAutopilotTriggerAdd(cmd, []string{autopilotID}); err != nil {
			t.Fatalf("runAutopilotTriggerAdd failed: %v", err)
		}
		if gotMethod != http.MethodPost || gotPath != "/api/autopilots/"+autopilotID+"/triggers" {
			t.Fatalf("unexpected request: %s %s", gotMethod, gotPath)
		}
		if gotBody["calendar"] != "workday" {
			t.Fatalf("calendar = %#v, want workday", gotBody["calendar"])
		}
		if gotBody["exclude_holidays"] != false || gotBody["exclude_swap_workdays"] != false {
			t.Fatalf("unexpected exclusions: %#v", gotBody)
		}
	})

	t.Run("trigger-add omits calendar flags when unset", func(t *testing.T) {
		gotBody = nil
		cmd := newAutopilotTriggerAddCalendarTestCmd()
		if err := cmd.ParseFlags([]string{"--kind", "schedule", "--cron", "0 9 * * *"}); err != nil {
			t.Fatal(err)
		}
		if err := runAutopilotTriggerAdd(cmd, []string{autopilotID}); err != nil {
			t.Fatalf("runAutopilotTriggerAdd failed: %v", err)
		}
		for _, key := range []string{"calendar", "exclude_holidays", "exclude_swap_workdays"} {
			if _, ok := gotBody[key]; ok {
				t.Fatalf("expected %s omitted, got %#v", key, gotBody)
			}
		}
	})

	t.Run("trigger-add rejects calendar flags for webhook", func(t *testing.T) {
		for _, tc := range []struct {
			flag []string
			want string
		}{
			{[]string{"--kind", "webhook", "--calendar", "workday"}, "--calendar is only valid with --kind schedule"},
			{[]string{"--kind", "webhook", "--exclude-holidays"}, "--exclude-holidays is only valid with --kind schedule"},
			{[]string{"--kind", "webhook", "--exclude-swap-workdays"}, "--exclude-swap-workdays is only valid with --kind schedule"},
		} {
			cmd := newAutopilotTriggerAddCalendarTestCmd()
			if err := cmd.ParseFlags(tc.flag); err != nil {
				t.Fatal(err)
			}
			err := runAutopilotTriggerAdd(cmd, []string{autopilotID})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("flags %v: err = %v, want substring %q", tc.flag, err, tc.want)
			}
		}
	})

	t.Run("trigger-update sends calendar and exclusion flags", func(t *testing.T) {
		gotBody = nil
		cmd := newAutopilotTriggerUpdateCalendarTestCmd()
		if err := cmd.ParseFlags([]string{
			"--calendar", "none",
			"--exclude-holidays=true",
			"--exclude-swap-workdays=false",
		}); err != nil {
			t.Fatal(err)
		}
		if err := runAutopilotTriggerUpdate(cmd, []string{autopilotID, triggerID}); err != nil {
			t.Fatalf("runAutopilotTriggerUpdate failed: %v", err)
		}
		if gotMethod != http.MethodPatch || gotPath != "/api/autopilots/"+autopilotID+"/triggers/"+triggerID {
			t.Fatalf("unexpected request: %s %s", gotMethod, gotPath)
		}
		if gotBody["calendar"] != "none" || gotBody["exclude_holidays"] != true || gotBody["exclude_swap_workdays"] != false {
			t.Fatalf("unexpected update body: %#v", gotBody)
		}
	})
}
