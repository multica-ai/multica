package agent

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestCursorACPSupportsParameterized(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		raw  string
		want bool
	}{
		{
			name: "parameterized configOptions",
			raw:  `{"sessionId":"s1","configOptions":[{"id":"mode","category":"mode","currentValue":"agent","options":[{"value":"agent"}]},{"id":"model","category":"model","currentValue":"gpt-6.3-astra","options":[{"value":"default"},{"value":"gpt-6.3-astra"}]},{"id":"reasoning","category":"thought_level","currentValue":"high","options":[{"value":"low"},{"value":"high"}]}]}`,
			want: true,
		},
		{
			name: "legacy variants configOptions",
			raw:  `{"sessionId":"s1","configOptions":[{"id":"model","category":"model","currentValue":"gpt-6.3-astra[context=272k,reasoning=high,fast=false]","options":[{"value":"default[]"},{"value":"gpt-6.3-astra[context=272k,reasoning=high,fast=false]"}]}]}`,
			want: false,
		},
		{
			name: "models only without configOptions",
			raw:  `{"sessionId":"s1","models":{"currentModelId":"composer-2.5","availableModels":[{"modelId":"composer-2.5"}]}}`,
			want: false,
		},
		{
			name: "empty model options",
			raw:  `{"sessionId":"s1","configOptions":[{"id":"model","category":"model","options":[]}]}`,
			want: false,
		},
		{
			name: "invalid json",
			raw:  `{not-json`,
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := cursorACPSupportsParameterized(json.RawMessage(tc.raw)); got != tc.want {
				t.Fatalf("cursorACPSupportsParameterized() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestResolveCursorACPParameterizedSelection(t *testing.T) {
	t.Parallel()

	sessionResult := json.RawMessage(`{
		"sessionId": "ses-1",
		"configOptions": [
			{"id": "mode", "category": "mode", "currentValue": "agent", "options": [{"value": "agent"}]},
			{"id": "model", "category": "model", "currentValue": "grok-4.7", "options": [
				{"value": "default"},
				{"value": "gpt-6.3-astra"},
				{"value": "gpt-5.4"},
				{"value": "gpt-5.5"},
				{"value": "claude-opus-5"},
				{"value": "claude-opus-5-5"},
				{"value": "claude-opus-4-8"},
				{"value": "claude-opus-4-6"},
				{"value": "claude-opus-4-5"},
				{"value": "claude-sonnet-4-6"},
				{"value": "claude-sonnet-4"},
				{"value": "grok-4.6"},
				{"value": "grok-4.7"},
				{"value": "composer-2.5"},
				{"value": "gemini-3.1-pro"}
			]}
		]
	}`)

	modelConfigs := map[string]string{
		"default": `{"configOptions":[
			{"id":"mode","category":"mode","currentValue":"agent","options":[{"value":"agent"}]},
			{"id":"model","category":"model","currentValue":"default","options":[{"value":"default"}]}
		]}`,
		"gpt-6.3-astra": `{"configOptions":[
			{"id":"model","category":"model","currentValue":"gpt-6.3-astra","options":[{"value":"gpt-6.3-astra"}]},
			{"id":"context","category":"model_config","currentValue":"272k","options":[{"value":"272k"},{"value":"1m"}]},
			{"id":"reasoning","category":"thought_level","currentValue":"high","options":[{"value":"low"},{"value":"medium"},{"value":"high"},{"value":"xhigh"},{"value":"max"}]},
			{"id":"fast","category":"model_config","currentValue":"false","options":[{"value":"false"},{"value":"true"}]}
		]}`,
		"gpt-5.4": `{"configOptions":[
			{"id":"model","category":"model","currentValue":"gpt-5.4","options":[{"value":"gpt-5.4"}]},
			{"id":"context","category":"model_config","currentValue":"272k","options":[{"value":"272k"},{"value":"1m"}]},
			{"id":"reasoning","category":"thought_level","currentValue":"medium","options":[{"value":"none"},{"value":"low"},{"value":"medium"},{"value":"high"},{"value":"extra-high"}]},
			{"id":"fast","category":"model_config","currentValue":"false","options":[{"value":"false"},{"value":"true"}]}
		]}`,
		"gpt-5.5": `{"configOptions":[
			{"id":"model","category":"model","currentValue":"gpt-5.5","options":[{"value":"gpt-5.5"}]},
			{"id":"context","category":"model_config","currentValue":"272k","options":[{"value":"272k"},{"value":"1m"}]},
			{"id":"reasoning","category":"thought_level","currentValue":"medium","options":[{"value":"none"},{"value":"low"},{"value":"medium"},{"value":"high"},{"value":"extra-high"}]},
			{"id":"fast","category":"model_config","currentValue":"false","options":[{"value":"false"},{"value":"true"}]}
		]}`,
		"claude-opus-5": `{"configOptions":[
			{"id":"model","category":"model","currentValue":"claude-opus-5","options":[{"value":"claude-opus-5"}]},
			{"id":"thinking","category":"thought_level","currentValue":"true","options":[{"value":"false"},{"value":"true"}]},
			{"id":"context","category":"model_config","currentValue":"300k","options":[{"value":"300k"},{"value":"1m"}]},
			{"id":"effort","category":"thought_level","currentValue":"high","options":[{"value":"low"},{"value":"medium"},{"value":"high"},{"value":"xhigh"},{"value":"max"}]},
			{"id":"fast","category":"model_config","currentValue":"false","options":[{"value":"false"},{"value":"true"}]}
		]}`,
		"claude-opus-5-5": `{"configOptions":[
			{"id":"model","category":"model","currentValue":"claude-opus-5-5","options":[{"value":"claude-opus-5-5"}]},
			{"id":"context","category":"model_config","currentValue":"300k","options":[{"value":"300k"},{"value":"1m"}]},
			{"id":"effort","category":"thought_level","currentValue":"medium","options":[{"value":"low"},{"value":"medium"},{"value":"high"},{"value":"xhigh"},{"value":"max"}]},
			{"id":"fast","category":"model_config","currentValue":"false","options":[{"value":"false"},{"value":"true"}]}
		]}`,
		"claude-opus-4-8": `{"configOptions":[
			{"id":"model","category":"model","currentValue":"claude-opus-4-8","options":[{"value":"claude-opus-4-8"}]},
			{"id":"thinking","category":"thought_level","currentValue":"true","options":[{"value":"false"},{"value":"true"}]},
			{"id":"context","category":"model_config","currentValue":"300k","options":[{"value":"300k"},{"value":"1m"}]},
			{"id":"effort","category":"thought_level","currentValue":"high","options":[{"value":"low"},{"value":"medium"},{"value":"high"},{"value":"xhigh"},{"value":"max"}]}
		]}`,
		"claude-opus-4-6": `{"configOptions":[
			{"id":"model","category":"model","currentValue":"claude-opus-4-6","options":[{"value":"claude-opus-4-6"}]},
			{"id":"thinking","category":"thought_level","currentValue":"true","options":[{"value":"false"},{"value":"true"}]},
			{"id":"context","category":"model_config","currentValue":"200k","options":[{"value":"200k"},{"value":"1m"}]},
			{"id":"effort","category":"thought_level","currentValue":"high","options":[{"value":"low"},{"value":"medium"},{"value":"high"},{"value":"max"}]}
		]}`,
		"claude-opus-4-5": `{"configOptions":[
			{"id":"model","category":"model","currentValue":"claude-opus-4-5","options":[{"value":"claude-opus-4-5"}]},
			{"id":"thinking","category":"thought_level","currentValue":"true","options":[{"value":"false"},{"value":"true"}]}
		]}`,
		"claude-sonnet-4-6": `{"configOptions":[
			{"id":"model","category":"model","currentValue":"claude-sonnet-4-6","options":[{"value":"claude-sonnet-4-6"}]},
			{"id":"thinking","category":"thought_level","currentValue":"true","options":[{"value":"false"},{"value":"true"}]},
			{"id":"context","category":"model_config","currentValue":"200k","options":[{"value":"200k"},{"value":"1m"}]},
			{"id":"effort","category":"thought_level","currentValue":"medium","options":[{"value":"low"},{"value":"medium"},{"value":"high"},{"value":"max"}]}
		]}`,
		"claude-sonnet-4": `{"configOptions":[
			{"id":"model","category":"model","currentValue":"claude-sonnet-4","options":[{"value":"claude-sonnet-4"}]},
			{"id":"thinking","category":"thought_level","currentValue":"false","options":[{"value":"false"},{"value":"true"}]}
		]}`,
		"grok-4.6": `{"configOptions":[
			{"id":"model","category":"model","currentValue":"grok-4.6","options":[{"value":"grok-4.6"}]},
			{"id":"effort","category":"thought_level","currentValue":"high","options":[{"value":"low"},{"value":"medium"},{"value":"high"},{"value":"xhigh"}]},
			{"id":"fast","category":"model_config","currentValue":"true","options":[{"value":"false"},{"value":"true"}]}
		]}`,
		"grok-4.7": `{"configOptions":[
			{"id":"model","category":"model","currentValue":"grok-4.7","options":[{"value":"grok-4.7"}]},
			{"id":"context","category":"model_config","currentValue":"256k","options":[{"value":"256k"},{"value":"500k"}]},
			{"id":"reasoning_effort","category":"thought_level","currentValue":"high","options":[{"value":"low"},{"value":"medium"},{"value":"high"},{"value":"xhigh"}]},
			{"id":"fast","category":"model_config","currentValue":"true","options":[{"value":"false"},{"value":"true"}]}
		]}`,
		"composer-2.5": `{"configOptions":[
			{"id":"model","category":"model","currentValue":"composer-2.5","options":[{"value":"composer-2.5"}]},
			{"id":"fast","category":"model_config","currentValue":"true","options":[{"value":"false"},{"value":"true"}]}
		]}`,
		"gemini-3.1-pro": `{"configOptions":[
			{"id":"model","category":"model","currentValue":"gemini-3.1-pro","options":[{"value":"gemini-3.1-pro"}]}
		]}`,
	}

	cases := []struct {
		name          string
		model         string
		thinkingLevel string
		wantPlanOK    bool
		wantBase      string
		wantUpdates   []cursorACPParamUpdate
		wantParamErr  bool
	}{
		{
			name:        "gpt-6.3-astra-low",
			model:       "gpt-6.3-astra-low",
			wantPlanOK:  true,
			wantBase:    "gpt-6.3-astra",
			wantUpdates: []cursorACPParamUpdate{{ConfigID: "reasoning", Value: "low"}, {ConfigID: "fast", Value: "false"}},
		},
		{
			name:        "gpt-6.3-astra-low-fast",
			model:       "gpt-6.3-astra-low-fast",
			wantPlanOK:  true,
			wantBase:    "gpt-6.3-astra",
			wantUpdates: []cursorACPParamUpdate{{ConfigID: "reasoning", Value: "low"}, {ConfigID: "fast", Value: "true"}},
		},
		{
			name:        "gpt-6.3-astra-high",
			model:       "gpt-6.3-astra-high",
			wantPlanOK:  true,
			wantBase:    "gpt-6.3-astra",
			wantUpdates: []cursorACPParamUpdate{{ConfigID: "reasoning", Value: "high"}, {ConfigID: "fast", Value: "false"}},
		},
		{
			name:        "gpt-6.3-astra-xhigh",
			model:       "gpt-6.3-astra-xhigh",
			wantPlanOK:  true,
			wantBase:    "gpt-6.3-astra",
			wantUpdates: []cursorACPParamUpdate{{ConfigID: "reasoning", Value: "xhigh"}, {ConfigID: "fast", Value: "false"}},
		},
		{
			name:        "gpt-6.3-astra-max",
			model:       "gpt-6.3-astra-max",
			wantPlanOK:  true,
			wantBase:    "gpt-6.3-astra",
			wantUpdates: []cursorACPParamUpdate{{ConfigID: "reasoning", Value: "max"}, {ConfigID: "fast", Value: "false"}},
		},
		{
			name:        "gpt-5.4-xhigh maps xhigh to extra-high",
			model:       "gpt-5.4-xhigh",
			wantPlanOK:  true,
			wantBase:    "gpt-5.4",
			wantUpdates: []cursorACPParamUpdate{{ConfigID: "reasoning", Value: "extra-high"}, {ConfigID: "fast", Value: "false"}},
		},
		{
			name:        "gpt-5.5-extra-high-fast",
			model:       "gpt-5.5-extra-high-fast",
			wantPlanOK:  true,
			wantBase:    "gpt-5.5",
			wantUpdates: []cursorACPParamUpdate{{ConfigID: "reasoning", Value: "extra-high"}, {ConfigID: "fast", Value: "true"}},
		},
		{
			name:        "claude-opus-5-thinking-low picks effort not thinking for effort level",
			model:       "claude-opus-5-thinking-low",
			wantPlanOK:  true,
			wantBase:    "claude-opus-5",
			wantUpdates: []cursorACPParamUpdate{{ConfigID: "thinking", Value: "true"}, {ConfigID: "effort", Value: "low"}, {ConfigID: "fast", Value: "false"}},
		},
		{
			name:        "claude-opus-5-low disables thinking toggle explicitly",
			model:       "claude-opus-5-low",
			wantPlanOK:  true,
			wantBase:    "claude-opus-5",
			wantUpdates: []cursorACPParamUpdate{{ConfigID: "thinking", Value: "false"}, {ConfigID: "effort", Value: "low"}, {ConfigID: "fast", Value: "false"}},
		},
		{
			name:        "claude-opus-5-thinking-low-fast",
			model:       "claude-opus-5-thinking-low-fast",
			wantPlanOK:  true,
			wantBase:    "claude-opus-5",
			wantUpdates: []cursorACPParamUpdate{{ConfigID: "thinking", Value: "true"}, {ConfigID: "effort", Value: "low"}, {ConfigID: "fast", Value: "true"}},
		},
		{
			name:        "claude-opus-5-5-low longest base prefix",
			model:       "claude-opus-5-5-low",
			wantPlanOK:  true,
			wantBase:    "claude-opus-5-5",
			wantUpdates: []cursorACPParamUpdate{{ConfigID: "effort", Value: "low"}, {ConfigID: "fast", Value: "false"}},
		},
		{
			name:        "claude-4.6-opus-low-thinking legacy alias",
			model:       "claude-4.6-opus-low-thinking",
			wantPlanOK:  true,
			wantBase:    "claude-opus-4-6",
			wantUpdates: []cursorACPParamUpdate{{ConfigID: "thinking", Value: "true"}, {ConfigID: "effort", Value: "low"}},
		},
		{
			name:        "claude-4.6-sonnet-low legacy alias",
			model:       "claude-4.6-sonnet-low",
			wantPlanOK:  true,
			wantBase:    "claude-sonnet-4-6",
			wantUpdates: []cursorACPParamUpdate{{ConfigID: "thinking", Value: "false"}, {ConfigID: "effort", Value: "low"}},
		},
		{
			name:        "claude-4.5-opus-high legacy implicit high",
			model:       "claude-4.5-opus-high",
			wantPlanOK:  true,
			wantBase:    "claude-opus-4-5",
			wantUpdates: []cursorACPParamUpdate{{ConfigID: "thinking", Value: "false"}},
		},
		{
			name:        "claude-4.5-opus-high-thinking legacy implicit high with thinking",
			model:       "claude-4.5-opus-high-thinking",
			wantPlanOK:  true,
			wantBase:    "claude-opus-4-5",
			wantUpdates: []cursorACPParamUpdate{{ConfigID: "thinking", Value: "true"}},
		},
		{
			name:        "claude-4-sonnet legacy alias",
			model:       "claude-4-sonnet",
			wantPlanOK:  true,
			wantBase:    "claude-sonnet-4",
			wantUpdates: []cursorACPParamUpdate{{ConfigID: "thinking", Value: "false"}},
		},
		{
			name:        "claude-4-sonnet-thinking legacy alias",
			model:       "claude-4-sonnet-thinking",
			wantPlanOK:  true,
			wantBase:    "claude-sonnet-4",
			wantUpdates: []cursorACPParamUpdate{{ConfigID: "thinking", Value: "true"}},
		},
		{
			name:        "cursor-grok-4.6-low-fast",
			model:       "cursor-grok-4.6-low-fast",
			wantPlanOK:  true,
			wantBase:    "grok-4.6",
			wantUpdates: []cursorACPParamUpdate{{ConfigID: "effort", Value: "low"}, {ConfigID: "fast", Value: "true"}},
		},
		{
			name:        "grok-4.7-low sets fast=false explicitly",
			model:       "grok-4.7-low",
			wantPlanOK:  true,
			wantBase:    "grok-4.7",
			wantUpdates: []cursorACPParamUpdate{{ConfigID: "reasoning_effort", Value: "low"}, {ConfigID: "fast", Value: "false"}},
		},
		{
			name:       "auto resolves to default",
			model:      "auto",
			wantPlanOK: true,
			wantBase:   "default",
		},
		{
			name:       "default stays default",
			model:      "default",
			wantPlanOK: true,
			wantBase:   "default",
		},
		{
			name:       "default[] bracket form",
			model:      "default[]",
			wantPlanOK: true,
			wantBase:   "default",
		},
		{
			name:        "composer-2 alias resolves to non-fast composer-2.5",
			model:       "composer-2",
			wantPlanOK:  true,
			wantBase:    "composer-2.5",
			wantUpdates: []cursorACPParamUpdate{{ConfigID: "fast", Value: "false"}},
		},
		{
			name:        "composer-2-fast alias",
			model:       "composer-2-fast",
			wantPlanOK:  true,
			wantBase:    "composer-2.5",
			wantUpdates: []cursorACPParamUpdate{{ConfigID: "fast", Value: "true"}},
		},
		{
			name:        "composer-2.5 base model sets fast=false",
			model:       "composer-2.5",
			wantPlanOK:  true,
			wantBase:    "composer-2.5",
			wantUpdates: []cursorACPParamUpdate{{ConfigID: "fast", Value: "false"}},
		},
		{
			name:        "composer-2.5-fast",
			model:       "composer-2.5-fast",
			wantPlanOK:  true,
			wantBase:    "composer-2.5",
			wantUpdates: []cursorACPParamUpdate{{ConfigID: "fast", Value: "true"}},
		},
		{
			name:        "bracket override gpt-6.3-astra",
			model:       "gpt-6.3-astra[context=272k,reasoning=low,fast=false]",
			wantPlanOK:  true,
			wantBase:    "gpt-6.3-astra",
			wantUpdates: []cursorACPParamUpdate{{ConfigID: "context", Value: "272k"}, {ConfigID: "reasoning", Value: "low"}, {ConfigID: "fast", Value: "false"}},
		},
		{
			name:        "bracket override claude-opus-4-8",
			model:       "claude-opus-4-8[context=1m,effort=low]",
			wantPlanOK:  true,
			wantBase:    "claude-opus-4-8",
			wantUpdates: []cursorACPParamUpdate{{ConfigID: "context", Value: "1m"}, {ConfigID: "effort", Value: "low"}},
		},
		{
			name:          "base model with ThinkingLevel",
			model:         "gpt-6.3-astra",
			thinkingLevel: "low",
			wantPlanOK:    true,
			wantBase:      "gpt-6.3-astra",
			wantUpdates:   []cursorACPParamUpdate{{ConfigID: "fast", Value: "false"}, {ConfigID: "reasoning", Value: "low"}},
		},
		// Strict rejections
		{
			name:         "gpt-6.3-astra-none rejected by option choices",
			model:        "gpt-6.3-astra-none",
			wantPlanOK:   true,
			wantBase:     "gpt-6.3-astra",
			wantParamErr: true,
		},
		{
			name:         "gemini-3.1-pro-low rejected without effort option",
			model:        "gemini-3.1-pro-low",
			wantPlanOK:   true,
			wantBase:     "gemini-3.1-pro",
			wantParamErr: true,
		},
		{
			name:         "gemini-3.1-pro-fast rejected without fast option",
			model:        "gemini-3.1-pro-fast",
			wantPlanOK:   true,
			wantBase:     "gemini-3.1-pro",
			wantParamErr: true,
		},
		{
			name:         "gpt-6.3-astra-thinking-low rejected without thinking toggle",
			model:        "gpt-6.3-astra-thinking-low",
			wantPlanOK:   true,
			wantBase:     "gpt-6.3-astra",
			wantParamErr: true,
		},
		{
			name:       "unknown suffix token rejected at plan time",
			model:      "gpt-6.3-astra-turbo",
			wantPlanOK: false,
		},
		{
			name:         "unknown bracket param rejected",
			model:        "gpt-6.3-astra[unknown=1]",
			wantPlanOK:   true,
			wantBase:     "gpt-6.3-astra",
			wantParamErr: true,
		},
		{
			name:         "invalid bracket param value rejected",
			model:        "gpt-6.3-astra[reasoning=invalid]",
			wantPlanOK:   true,
			wantBase:     "gpt-6.3-astra",
			wantParamErr: true,
		},
		{
			name:       "malformed bracket rejected at plan time",
			model:      "gpt-6.3-astra[malformed",
			wantPlanOK: false,
		},
		{
			name:       "bracket model override rejected at plan time",
			model:      "gpt-6.3-astra[reasoning=low,model=grok-4.7]",
			wantPlanOK: false,
		},
		{
			name:       "bracket uppercase MODEL override rejected at plan time",
			model:      "gpt-6.3-astra[MODEL=grok-4.7]",
			wantPlanOK: false,
		},
		{
			name:       "bracket mode override rejected at plan time",
			model:      "gpt-6.3-astra[mode=plan]",
			wantPlanOK: false,
		},
		{
			name:       "unknown model rejected at plan time",
			model:      "unknown-model-low",
			wantPlanOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plan, ok := resolveCursorACPParameterizedSelection(sessionResult, tc.model, tc.thinkingLevel)
			if ok != tc.wantPlanOK {
				t.Fatalf("resolveCursorACPParameterizedSelection(%q, %q) ok = %v, want %v (plan=%+v)",
					tc.model, tc.thinkingLevel, ok, tc.wantPlanOK, plan)
			}
			if !ok {
				return
			}
			if plan.BaseModelID != tc.wantBase {
				t.Fatalf("plan.BaseModelID = %q, want %q", plan.BaseModelID, tc.wantBase)
			}
			switchedRaw, hasCfg := modelConfigs[plan.BaseModelID]
			if !hasCfg {
				t.Fatalf("missing test fixture config for base model %q", plan.BaseModelID)
			}
			updates, err := plan.resolveParameterUpdates(json.RawMessage(switchedRaw))
			if (err != nil) != tc.wantParamErr {
				t.Fatalf("resolveParameterUpdates() err = %v, wantErr=%v (updates=%+v)", err, tc.wantParamErr, updates)
			}
			if err != nil {
				return
			}
			if !reflect.DeepEqual(updates, tc.wantUpdates) {
				t.Fatalf("resolveParameterUpdates() = %+v, want %+v", updates, tc.wantUpdates)
			}
		})
	}
}

func TestResolveParameterUpdatesRejectsMissingModelAndNonModelOptions(t *testing.T) {
	t.Parallel()

	t.Run("rejects switched response with missing model currentValue", func(t *testing.T) {
		plan := cursorACPModelPlan{
			Kind:        cursorSelectionFlatVariant,
			BaseModelID: "gpt-6.3-astra",
			Effort:      "low",
		}
		switched := json.RawMessage(`{"configOptions":[
			{"id":"model","category":"model","options":[{"value":"gpt-6.3-astra"}]},
			{"id":"reasoning","category":"thought_level","currentValue":"high","options":[{"value":"low"},{"value":"high"}]}
		]}`)
		if _, err := plan.resolveParameterUpdates(switched); err == nil {
			t.Fatal("expected error when model option has no currentValue")
		}
	})

	t.Run("rejects switched response missing model option completely", func(t *testing.T) {
		plan := cursorACPModelPlan{
			Kind:        cursorSelectionFlatVariant,
			BaseModelID: "gpt-6.3-astra",
			Effort:      "low",
		}
		switched := json.RawMessage(`{"configOptions":[
			{"id":"reasoning","category":"thought_level","currentValue":"high","options":[{"value":"low"},{"value":"high"}]}
		]}`)
		if _, err := plan.resolveParameterUpdates(switched); err == nil {
			t.Fatal("expected error when model option is absent")
		}
	})

	t.Run("rejects bracket plans targeting model, mode, or non-parameter category", func(t *testing.T) {
		switched := json.RawMessage(`{"configOptions":[
			{"id":"mode","category":"mode","currentValue":"agent","options":[{"value":"agent"},{"value":"plan"}]},
			{"id":"model","category":"model","currentValue":"gpt-6.3-astra","options":[{"value":"gpt-6.3-astra"},{"value":"grok-4.7"}]},
			{"id":"sandbox","category":"session","currentValue":"strict","options":[{"value":"strict"},{"value":"off"}]}
		]}`)
		for _, tc := range []struct {
			name string
			opt  cursorACPParamUpdate
		}{
			{name: "model id", opt: cursorACPParamUpdate{ConfigID: "model", Value: "grok-4.7"}},
			{name: "mode id", opt: cursorACPParamUpdate{ConfigID: "mode", Value: "plan"}},
			{name: "non-parameter category", opt: cursorACPParamUpdate{ConfigID: "sandbox", Value: "off"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				plan := cursorACPModelPlan{
					Kind:           cursorSelectionBracket,
					BaseModelID:    "gpt-6.3-astra",
					ExplicitParams: []cursorACPParamUpdate{tc.opt},
				}
				if _, err := plan.resolveParameterUpdates(switched); err == nil {
					t.Fatalf("expected error rejecting %s", tc.name)
				}
			})
		}
	})
}

func TestVerifyCursorACPFinalConfig(t *testing.T) {
	t.Parallel()

	expectedParams := []cursorACPParamUpdate{
		{ConfigID: "reasoning", Value: "low"},
		{ConfigID: "fast", Value: "true"},
	}

	t.Run("valid final snapshot passes", func(t *testing.T) {
		raw := json.RawMessage(`{"configOptions":[
			{"id":"model","currentValue":"gpt-6.3-astra"},
			{"id":"reasoning","currentValue":"low"},
			{"id":"fast","currentValue":"true"}
		]}`)
		if err := verifyCursorACPFinalConfig(raw, "gpt-6.3-astra", expectedParams); err != nil {
			t.Fatalf("verifyCursorACPFinalConfig() = %v, want nil", err)
		}
	})

	t.Run("missing model currentValue fails", func(t *testing.T) {
		raw := json.RawMessage(`{"configOptions":[
			{"id":"model"},
			{"id":"reasoning","currentValue":"low"},
			{"id":"fast","currentValue":"true"}
		]}`)
		if err := verifyCursorACPFinalConfig(raw, "gpt-6.3-astra", expectedParams); err == nil {
			t.Fatal("expected error when model currentValue is missing")
		}
	})

	t.Run("drifted model fails", func(t *testing.T) {
		raw := json.RawMessage(`{"configOptions":[
			{"id":"model","currentValue":"grok-4.7"},
			{"id":"reasoning","currentValue":"low"},
			{"id":"fast","currentValue":"true"}
		]}`)
		if err := verifyCursorACPFinalConfig(raw, "gpt-6.3-astra", expectedParams); err == nil {
			t.Fatal("expected error when final model drifted")
		}
	})

	t.Run("drifted earlier parameter fails", func(t *testing.T) {
		raw := json.RawMessage(`{"configOptions":[
			{"id":"model","currentValue":"gpt-6.3-astra"},
			{"id":"reasoning","currentValue":"high"},
			{"id":"fast","currentValue":"true"}
		]}`)
		if err := verifyCursorACPFinalConfig(raw, "gpt-6.3-astra", expectedParams); err == nil {
			t.Fatal("expected error when reasoning reverted to high")
		}
	})

	t.Run("missing parameter currentValue fails", func(t *testing.T) {
		raw := json.RawMessage(`{"configOptions":[
			{"id":"model","currentValue":"gpt-6.3-astra"},
			{"id":"reasoning"},
			{"id":"fast","currentValue":"true"}
		]}`)
		if err := verifyCursorACPFinalConfig(raw, "gpt-6.3-astra", expectedParams); err == nil {
			t.Fatal("expected error when parameter currentValue is missing")
		}
	})
}
