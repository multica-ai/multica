package agent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// TestParseCommandCodeCatalogMapsModels pins the catalog → Model mapping,
// including the per-model effort list that decides whether the picker appears.
func TestParseCommandCodeCatalogMapsModels(t *testing.T) {
	t.Parallel()

	raw := []byte(`{
	  "schemaVersion": 1,
	  "data": [
	    {
	      "id": "deepseek/deepseek-v4.1-flash",
	      "name": "DeepSeek V4.1 Flash (latest)",
	      "reasoningEfforts": ["off", "low", "high", "max"],
	      "display": {"label": "DeepSeek V4.1 Flash", "group": "Open Source"}
	    },
	    {
	      "id": "deepseek/deepseek-v4-pro",
	      "name": "DeepSeek V4 Pro",
	      "reasoningEfforts": ["off", "high", "max"],
	      "display": {"label": "DeepSeek V4 Pro", "group": "Open Source"}
	    }
	  ]
	}`)

	models := parseCommandCodeCatalog(raw)
	if len(models) != 2 {
		t.Fatalf("model count = %d, want 2", len(models))
	}

	flash := models[0]
	if flash.ID != "deepseek/deepseek-v4.1-flash" {
		t.Errorf("id = %q", flash.ID)
	}
	if flash.Label != "DeepSeek V4.1 Flash" {
		t.Errorf("label = %q, want display.label to win over name", flash.Label)
	}
	if flash.Provider != "Open Source" {
		t.Errorf("provider group = %q", flash.Provider)
	}
	if flash.Thinking == nil {
		t.Fatal("flash must advertise an effort catalog")
	}
	got := make([]string, 0, len(flash.Thinking.SupportedLevels))
	for _, l := range flash.Thinking.SupportedLevels {
		got = append(got, l.Value)
	}
	if strings.Join(got, ",") != "off,low,high,max" {
		t.Errorf("efforts = %v, want [off low high max]", got)
	}

	// The pro model declares a narrower set; the mapping must not widen it.
	pro := models[1].Thinking
	if pro == nil {
		t.Fatal("pro must advertise an effort catalog")
	}
	var proValues []string
	for _, l := range pro.SupportedLevels {
		proValues = append(proValues, l.Value)
	}
	if strings.Contains(strings.Join(proValues, ","), "low") {
		t.Errorf("pro must not advertise low: %v", proValues)
	}
}

// TestParseCommandCodeCatalogRejectsUnknownSchema pins the fail-closed rule: a
// schema this parser does not understand yields no models, because guessing
// past a rename would attach wrong efforts to wrong models.
func TestParseCommandCodeCatalogRejectsUnknownSchema(t *testing.T) {
	t.Parallel()

	for name, raw := range map[string]string{
		"future schema": `{"schemaVersion": 2, "data": [{"id": "x/y", "reasoningEfforts": ["high"]}]}`,
		"missing":       `{"data": [{"id": "x/y"}]}`,
		"not json":      `nope`,
	} {
		if models := parseCommandCodeCatalog([]byte(raw)); len(models) != 0 {
			t.Errorf("%s: got %d models, want 0", name, len(models))
		}
	}
}

// TestParseCommandCodeCatalogWithoutEffortsHasNoPicker pins the honest reading
// of an absent list: a model that declares no efforts exposes no dial, so the
// UI must hide it rather than offer a level the CLI would reject.
func TestParseCommandCodeCatalogWithoutEffortsHasNoPicker(t *testing.T) {
	t.Parallel()

	raw := []byte(`{"schemaVersion":1,"data":[{"id":"moonshotai/kimi-k3","name":"Kimi K3"}]}`)
	models := parseCommandCodeCatalog(raw)
	if len(models) != 1 {
		t.Fatalf("model count = %d, want 1", len(models))
	}
	if models[0].Thinking != nil {
		t.Errorf("model with no reasoningEfforts must have nil Thinking, got %+v", models[0].Thinking)
	}
	if models[0].Label != "Kimi K3" {
		t.Errorf("label falls back to name, got %q", models[0].Label)
	}
}

// TestFetchCommandCodeModelsDegradesToEmptyOnFailure pins every transport
// failure mode to an empty catalog rather than an error: discovery is a UI
// affordance, and manual entry must keep working without a catalog.
func TestFetchCommandCodeModelsDegradesToEmptyOnFailure(t *testing.T) {
	t.Parallel()

	original := commandCodeHTTPClient
	t.Cleanup(func() { commandCodeHTTPClient = original })

	transport := func(status int, body string) *http.Client {
		return &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: status,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     make(http.Header),
			}, nil
		})}
	}

	for name, client := range map[string]*http.Client{
		"unauthorized": transport(http.StatusUnauthorized, `{"error":"no"}`),
		"server error": transport(http.StatusInternalServerError, ``),
	} {
		commandCodeHTTPClient = client
		if models := fetchCommandCodeModels(context.Background()); len(models) != 0 {
			t.Errorf("%s: got %d models, want 0", name, len(models))
		}
	}
}

// TestFetchCommandCodeModelsParsesLivePayload proves the real endpoint shape is
// understood without a network call.
func TestFetchCommandCodeModelsParsesLivePayload(t *testing.T) {
	t.Parallel()

	original := commandCodeHTTPClient
	t.Cleanup(func() { commandCodeHTTPClient = original })

	body, err := json.Marshal(map[string]any{
		"schemaVersion": 1,
		"data": []map[string]any{{
			"id":               "deepseek/deepseek-v4.1-flash",
			"name":             "DeepSeek V4.1 Flash (latest)",
			"reasoningEfforts": []string{"off", "low", "high", "max"},
			"display":          map[string]any{"label": "DeepSeek V4.1 Flash", "group": "Open Source"},
		}},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	commandCodeHTTPClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(string(body))),
			Header:     make(http.Header),
		}, nil
	})}

	models := fetchCommandCodeModels(context.Background())
	if len(models) != 1 {
		t.Fatalf("model count = %d, want 1", len(models))
	}
	if models[0].Thinking == nil || len(models[0].Thinking.SupportedLevels) != 4 {
		t.Errorf("effort levels not mapped: %+v", models[0].Thinking)
	}
}

// TestThinkingControlSupportedForCommandCode pins both halves of the policy:
// the provider now reports effort support, and a well-formed token is accepted
// so the daemon's per-model catalog performs the exact check.
func TestThinkingControlSupportedForCommandCode(t *testing.T) {
	t.Parallel()

	if !ThinkingControlSupported("commandcode") {
		t.Fatal("commandcode must report effort support now that its catalog is discovered")
	}
	for _, value := range []string{"off", "low", "high", "max"} {
		if !IsKnownThinkingValue("commandcode", value) {
			t.Errorf("%q should be a well-formed token", value)
		}
	}
	if !IsKnownThinkingValue("commandcode", "") {
		t.Error("empty must always be accepted (runtime default)")
	}
	if IsKnownThinkingValue("commandcode", "not a token!") {
		t.Error("malformed tokens must still be rejected")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
