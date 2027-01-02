package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func newRuntimePreferenceTestCmd(t *testing.T, serverURL, operation string) *cobra.Command {
	t.Helper()
	cmd := &cobra.Command{Use: operation}
	cmd.Flags().String("server-url", "", "")
	cmd.Flags().String("workspace-id", "", "")
	cmd.Flags().String("profile", "", "")
	cmd.Flags().String("output", "json", "")
	_ = cmd.Flags().Set("server-url", serverURL)
	_ = cmd.Flags().Set("workspace-id", "ws-1")
	return cmd
}

func addRuntimePreferenceSetTestFlags(cmd *cobra.Command) {
	cmd.Flags().String("runtime-id", "", "")
	cmd.Flags().String("model", "", "")
	cmd.Flags().String("thinking-level", "", "")
	cmd.Flags().String("service-tier", "", "")
	cmd.Flags().Int32("max-concurrent-tasks", 0, "")
	cmd.Flags().Bool("prioritize-over-recommended", false, "")
}

func TestRuntimePreferenceCommands(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("MULTICA_TOKEN", "mul_test")

	t.Run("get", func(t *testing.T) {
		var method, path string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			method, path = r.Method, r.URL.Path
			_ = json.NewEncoder(w).Encode(map[string]any{
				"runtime_id":                  "rt-1",
				"prioritize_over_recommended": true,
				"persisted":                   true,
				"resolution_status":           "ready",
			})
		}))
		defer srv.Close()

		cmd := newRuntimePreferenceTestCmd(t, srv.URL, "get")
		output, err := captureRuntimeStdout(t, func() error { return runRuntimePreferenceGet(cmd, nil) })
		if err != nil {
			t.Fatalf("get preference: %v", err)
		}
		if method != http.MethodGet || path != "/api/runtime-preferences" {
			t.Fatalf("request = %s %s", method, path)
		}
		var got map[string]any
		if err := json.Unmarshal([]byte(output), &got); err != nil {
			t.Fatalf("decode output: %v", err)
		}
		if got["runtime_id"] != "rt-1" || got["prioritize_over_recommended"] != true {
			t.Fatalf("got = %#v", got)
		}
	})

	t.Run("set sends only changed flags", func(t *testing.T) {
		var body map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPut || r.URL.Path != "/api/runtime-preferences" {
				t.Fatalf("request = %s %s", r.Method, r.URL.Path)
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"prioritize_over_recommended": true, "max_concurrent_tasks": 4})
		}))
		defer srv.Close()

		cmd := newRuntimePreferenceTestCmd(t, srv.URL, "set")
		addRuntimePreferenceSetTestFlags(cmd)
		_ = cmd.Flags().Set("prioritize-over-recommended", "true")
		_ = cmd.Flags().Set("max-concurrent-tasks", "4")
		if _, err := captureRuntimeStdout(t, func() error { return runRuntimePreferenceSet(cmd, nil) }); err != nil {
			t.Fatalf("set preference: %v", err)
		}
		if len(body) != 2 || body["prioritize_over_recommended"] != true || body["max_concurrent_tasks"] != float64(4) {
			t.Fatalf("body = %#v, want only changed flags", body)
		}
	})

	t.Run("reset", func(t *testing.T) {
		var method, path string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			method, path = r.Method, r.URL.Path
			_ = json.NewEncoder(w).Encode(map[string]any{"persisted": false, "resolution_status": "ready"})
		}))
		defer srv.Close()

		cmd := newRuntimePreferenceTestCmd(t, srv.URL, "reset")
		if _, err := captureRuntimeStdout(t, func() error { return runRuntimePreferenceReset(cmd, nil) }); err != nil {
			t.Fatalf("reset preference: %v", err)
		}
		if method != http.MethodDelete || path != "/api/runtime-preferences" {
			t.Fatalf("request = %s %s", method, path)
		}
	})

	t.Run("set validation", func(t *testing.T) {
		cmd := newRuntimePreferenceTestCmd(t, "http://127.0.0.1", "set")
		addRuntimePreferenceSetTestFlags(cmd)
		if err := runRuntimePreferenceSet(cmd, nil); err == nil {
			t.Fatal("expected error when no flags specified")
		}
		_ = cmd.Flags().Set("max-concurrent-tasks", "99")
		if err := runRuntimePreferenceSet(cmd, nil); err == nil {
			t.Fatal("expected error for out-of-range max-concurrent-tasks")
		}
	})

	t.Run("table output", func(t *testing.T) {
		cmd := newRuntimePreferenceTestCmd(t, "http://127.0.0.1", "get")
		_ = cmd.Flags().Set("output", "table")
		out, err := captureRuntimeStdout(t, func() error {
			return printRuntimePreference(cmd, map[string]any{
				"runtime_id":                  "rt-1",
				"max_concurrent_tasks":        6,
				"prioritize_over_recommended": true,
				"persisted":                   true,
				"resolution_status":           "ready",
			})
		})
		if err != nil {
			t.Fatalf("print table: %v", err)
		}
		if !strings.Contains(out, "PRIORITIZE") || !strings.Contains(out, "MAX_RUNS") {
			t.Fatalf("unexpected table output: %q", out)
		}
	})
}
