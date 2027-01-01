package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAgentQuotaRead(t *testing.T) {
	const aid = "aaaa0000-0000-4000-8000-000000000001"
	const rid = "aaaa0000-0000-4000-8000-000000000002"
	for _, tc := range []string{"window", "zero", "expired", "denied", "unbound", "missing", "otherpool", "reset", "mixed", "differentaccount"} {
		t.Run(tc, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Errorf("unexpected method %s", r.Method)
				}
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/api/agents/" + aid:
					if tc == "otherpool" || tc == "reset" || tc == "mixed" {
						fmt.Fprintf(w, `{"runtime_bound":true,"runtime_id":"%s","model":"gemini-pro"}`, rid)
						return
					}
					if tc == "zero" || tc == "expired" {
						fmt.Fprintf(w, `{"runtime_bound":true,"runtime_id":"%s","model":"deepseek-account/deepseek-v4-flash"}`, rid)
						return
					}
					fmt.Fprintf(w, `{"runtime_bound":%t,"runtime_id":"%s"}`, tc != "unbound", rid)
				case "/api/runtimes/" + rid + "/rate-limits":
					switch tc {
					case "denied":
						w.WriteHeader(403)
					case "unbound":
						t.Error("unexpected request")
					case "window":
						fmt.Fprint(w, `{"rate_limits":{"windows":[{"used_percent":100}]}}`)
					case "missing":
						fmt.Fprint(w, `{"rate_limits":null}`)
					case "mixed":
						fmt.Fprint(w, `{"provider":"antigravity","rate_limits":{"windows":[{"label":"Claude","used_percent":100},{"label":"Gemini Models","used_percent":20}]}}`)
					case "otherpool":
						fmt.Fprint(w, `{"rate_limits":{"windows":[{"label":"Claude and GPT models","used_percent":100}]}}`)
					case "reset":
						fmt.Fprint(w, `{"rate_limits":{"windows":[{"label":"Gemini Models","used_percent":100,"resets_at":"2020-01-01T00:00:00Z"}]}}`)
					default:
						now := time.Now()
						if tc == "expired" {
							now = now.Add(-16 * time.Minute)
						}
						fmt.Fprintf(w, `{"provider":"dsh","rate_limits":{"credits":{"has_credits":true,"balance":"¥0.00000000"},"observed_at":"%s"}}`, now.UTC().Format(time.RFC3339))
					}
				default:
					t.Error("unexpected endpoint")
				}
			}))
			defer srv.Close()
			setCLITestServerEnv(t, srv.URL)
			out, err := captureStdout(t, func() error { return runAgentQuota(newAgentTasksTestCmd(), []string{aid}) })
			if tc == "denied" {
				if err == nil || out != "" {
					t.Fatal("denied read exposed data")
				}
				return
			}
			var data map[string]any
			if err != nil || json.Unmarshal([]byte(out), &data) != nil || data["agent_id"] != aid {
				t.Fatalf("read failed %v", err)
			}
			want := map[string]string{
				"mixed": "reported", "differentaccount": "no_matching_pool",
				"zero": "reported", "window": "reported", "expired": "stale", "unbound": "unbound",
				"missing": "missing", "otherpool": "no_matching_pool", "reset": "reset",
			}[tc]
			if tc == "mixed" && (strings.Contains(out, "Claude") || !strings.Contains(out, "Gemini Models")) {
				t.Fatal("wrong model pool")
			}
			if data["quota_state"] != want {
				t.Fatalf("got state %v, want %s", data["quota_state"], want)
			}
			if (data["rate_limits"] != nil) != (want == "reported") {
				t.Fatal("wrong availability")
			}
		})
	}
}
