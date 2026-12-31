package connectedapps

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/multica-ai/multica/server/pkg/composio"
)

// Exercise both JSON boundaries over HTTP, including the final MCP text,
// without a real app account or any external tool execution.
func TestAppNumbersSurviveHTTPAndResultFormatting(t *testing.T) {
	for _, literal := range []string{"9007199254740993", "18446744073709551615", "340282366920938463463374607431768211455", "-9223372036854775808", "0.12345678901234567890123456789", "1e400", "1e-400", "-0"} {
		t.Run(literal, func(t *testing.T) {
			assertArgs := func(raw []byte) error {
				var args struct {
					Number json.RawMessage `json:"number"`
					Nested []struct {
						Value json.RawMessage `json:"value"`
					} `json:"nested"`
					Text  string          `json:"text"`
					Flag  bool            `json:"flag"`
					Empty json.RawMessage `json:"empty"`
				}
				if err := json.Unmarshal(raw, &args); err != nil {
					return err
				}
				if string(args.Number) != literal || len(args.Nested) != 1 || string(args.Nested[0].Value) != literal {
					return fmt.Errorf("numeric literal changed in %s", raw)
				}
				if args.Text != literal || !args.Flag || string(args.Empty) != "null" {
					return fmt.Errorf("non-number values changed in %s", raw)
				}
				return nil
			}
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.Method != http.MethodPost || r.URL.Path != "/tools/execute/GMAIL_FETCH_EMAILS" {
					t.Error("unexpected SDK request")
					http.Error(w, "unexpected request", http.StatusBadRequest)
					return
				}
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
					http.Error(w, "read failed", http.StatusBadRequest)
					return
				}
				var wire struct {
					Arguments json.RawMessage `json:"arguments"`
				}
				if err = json.Unmarshal(body, &wire); err != nil {
					t.Error(err)
					http.Error(w, "invalid body", http.StatusBadRequest)
					return
				}
				if err = assertArgs(wire.Arguments); err != nil {
					t.Error(err)
					http.Error(w, "arguments changed", http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"successful": true, "data": json.RawMessage(wire.Arguments), "log_id": "number-fixture"})
			}))
			t.Cleanup(srv.Close)
			client, err := composio.NewClient(composio.Options{APIKey: "synthetic-test-key", BaseURL: srv.URL})
			if err != nil {
				t.Fatal(err)
			}
			args := fmt.Sprintf(`{"number":%s,"nested":[{"value":%s}],"text":%q,"flag":true,"empty":null}`, literal, literal, literal)
			params := json.RawMessage(`{"name":"apps_run_tool","arguments":{"tool":"GMAIL_FETCH_EMAILS","arguments":` + args + `}}`)
			call, err := decodeToolCall(params)
			if err != nil {
				t.Fatal(err)
			}
			toolArgs, ok := call.Arguments["arguments"].(map[string]any)
			if !ok {
				t.Fatal("missing nested tool arguments")
			}
			response, err := client.ExecuteTool(t.Context(), "GMAIL_FETCH_EMAILS", composio.ExecuteToolRequest{Arguments: toolArgs, UserID: "fixture-user", Version: "latest"})
			if err != nil {
				t.Fatal(err)
			}
			if !response.Successful || response.LogID != "number-fixture" {
				t.Fatal("response metadata changed")
			}
			// Use the production result formatter, rather than inspecting only the SDK map.
			result := jsonResult(response.Data)
			if result["isError"] != false {
				t.Fatal("result formatting failed")
			}
			items := result["content"].([]map[string]any)
			text, ok := items[0]["text"].(string)
			if !ok || !json.Valid([]byte(text)) {
				t.Fatal("MCP result is not JSON text")
			}
			if err = assertArgs([]byte(text)); err != nil {
				t.Fatal(err)
			}
			// A consumer retaining JSON number tokens can safely reuse the same IDs.
			decoder := json.NewDecoder(bytes.NewBufferString(text))
			decoder.UseNumber()
			var reused map[string]any
			if err = decoder.Decode(&reused); err != nil {
				t.Fatal(err)
			}
			next, err := json.Marshal(reused)
			if err != nil {
				t.Fatal(err)
			}
			if err = assertArgs(next); err != nil {
				t.Fatal(err)
			}
			if requests.Load() != 1 {
				t.Fatalf("requests=%d, want one", requests.Load())
			}
		})
	}
}
