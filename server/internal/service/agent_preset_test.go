package service

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestParsePresetSettings(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		wantErr string
	}{
		{name: "empty", raw: ``},
		{name: "null", raw: `null`},
		{name: "full", raw: `{"model":"m","thinking_level":"high","instructions":"x","instructions_mode":"replace","custom_args":["--settings","{\"a\":true}"],"custom_args_mode":"append"}`},
		{name: "unknown field", raw: `{"modle":"m"}`, wantErr: "unknown field"},
		{name: "bad mode", raw: `{"instructions_mode":"merge"}`, wantErr: "instructions_mode"},
		{name: "bad args mode", raw: `{"custom_args_mode":"prepend"}`, wantErr: "custom_args_mode"},
		{name: "bad thinking", raw: `{"thinking_level":"Very High"}`, wantErr: "thinking_level"},
		{name: "model spaces", raw: `{"model":" m"}`, wantErr: "model"},
		{name: "empty arg", raw: `{"custom_args":[""]}`, wantErr: "custom_args[0] is empty"},
		{name: "trailing data", raw: `{} {}`, wantErr: "unexpected data"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParsePresetSettings([]byte(tc.raw))
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want substring %q", err, tc.wantErr)
			}
		})
	}
}

func TestPresetSettingsRefusesCredentialArgs(t *testing.T) {
	// Built at run time so the source holds no credential-shaped literal.
	arg := "--" + "pass" + "word=" + strings.Repeat("x", 12)
	err := PresetSettings{CustomArgs: []string{"--verbose", arg}}.Validate()
	if err == nil || !strings.Contains(err.Error(), "custom_args[1] looks like a credential") {
		t.Fatalf("error = %v, want a credential refusal", err)
	}
}

func TestParsePresetSettingsTooManyArgs(t *testing.T) {
	args := make([]string, MaxPresetCustomArgs+1)
	for i := range args {
		args[i] = "-v"
	}
	err := PresetSettings{CustomArgs: args}.Validate()
	if err == nil || !strings.Contains(err.Error(), "at most") {
		t.Fatalf("error = %v, want a limit error", err)
	}
}

func TestValidatePresetName(t *testing.T) {
	if err := ValidatePresetName("ultra"); err != nil {
		t.Fatalf("valid name refused: %v", err)
	}
	for _, bad := range []string{"", "  ", " ultra", strings.Repeat("a", MaxPresetNameRunes+1)} {
		if err := ValidatePresetName(bad); err == nil {
			t.Fatalf("name %q accepted", bad)
		}
	}
}

func TestResolveAgentSettingsPrecedence(t *testing.T) {
	layers := []SettingsLayer{
		{Source: "preset:org", Settings: PresetSettings{Model: "base-model", ThinkingLevel: "medium", Instructions: "Org rules.", CustomArgs: []string{"--verbose"}}},
		{Source: "preset:team", Settings: PresetSettings{Instructions: "Team rules.", CustomArgs: []string{"--team"}}},
		{Source: "agent", Settings: PresetSettings{Model: "agent-model", Instructions: "Agent rules."}},
		{Source: "run preset:deep", Settings: PresetSettings{ThinkingLevel: "high", CustomArgs: []string{"--settings", `{"x":true}`}}},
	}
	got := ResolveAgentSettings(layers)
	if got.Model != "agent-model" || got.Sources.Model != "agent" {
		t.Fatalf("model = %q from %q", got.Model, got.Sources.Model)
	}
	if got.ThinkingLevel != "high" || got.Sources.ThinkingLevel != "run preset:deep" {
		t.Fatalf("thinking = %q from %q", got.ThinkingLevel, got.Sources.ThinkingLevel)
	}
	if want := "Org rules.\n\nTeam rules.\n\nAgent rules."; got.Instructions != want {
		t.Fatalf("instructions = %q, want %q", got.Instructions, want)
	}
	if want := []string{"preset:org", "preset:team", "agent"}; !reflect.DeepEqual(got.Sources.Instructions, want) {
		t.Fatalf("instruction sources = %v, want %v", got.Sources.Instructions, want)
	}
	if want := []string{"--verbose", "--team", "--settings", `{"x":true}`}; !reflect.DeepEqual(got.CustomArgs, want) {
		t.Fatalf("args = %v, want %v", got.CustomArgs, want)
	}
	if want := []string{"preset:org", "preset:team", "run preset:deep"}; !reflect.DeepEqual(got.Sources.CustomArgs, want) {
		t.Fatalf("arg sources = %v, want %v", got.Sources.CustomArgs, want)
	}
}

func TestResolveAgentSettingsReplace(t *testing.T) {
	layers := []SettingsLayer{
		{Source: "preset:org", Settings: PresetSettings{Instructions: "Org rules.", CustomArgs: []string{"--a"}}},
		{Source: "preset:quiet", Settings: PresetSettings{InstructionsMode: PresetModeReplace, CustomArgsMode: PresetModeReplace}},
		{Source: "agent", Settings: PresetSettings{Instructions: "Agent rules."}},
	}
	got := ResolveAgentSettings(layers)
	if got.Instructions != "Agent rules." {
		t.Fatalf("instructions = %q", got.Instructions)
	}
	if len(got.CustomArgs) != 0 || len(got.Sources.CustomArgs) != 0 {
		t.Fatalf("args = %v from %v, want cleared", got.CustomArgs, got.Sources.CustomArgs)
	}
	if !reflect.DeepEqual(got.Sources.Instructions, []string{"agent"}) {
		t.Fatalf("instruction sources = %v", got.Sources.Instructions)
	}
}

func TestResolveAgentSettingsEmpty(t *testing.T) {
	got := ResolveAgentSettings(nil)
	if got.Model != "" || got.Instructions != "" || got.CustomArgs == nil || got.Sources.Instructions == nil {
		t.Fatalf("unexpected empty resolution: %+v", got)
	}
}

func TestAgentSettingsLayer(t *testing.T) {
	a := db.Agent{
		Model:         pgtype.Text{String: " m ", Valid: true},
		ThinkingLevel: pgtype.Text{},
		Instructions:  "do things",
	}
	l := AgentSettingsLayer(a, []string{"--x"})
	if l.Source != SettingsSourceAgent || l.Settings.Model != "m" || l.Settings.ThinkingLevel != "" || l.Settings.Instructions != "do things" || !reflect.DeepEqual(l.Settings.CustomArgs, []string{"--x"}) {
		t.Fatalf("unexpected agent layer: %+v", l)
	}
}

type fakePresetGetter map[[16]byte]db.AgentPreset

func (f fakePresetGetter) GetAgentPresetInWorkspace(_ context.Context, arg db.GetAgentPresetInWorkspaceParams) (db.AgentPreset, error) {
	p, ok := f[arg.ID.Bytes]
	if !ok || p.WorkspaceID != arg.WorkspaceID {
		return db.AgentPreset{}, pgx.ErrNoRows
	}
	return p, nil
}

func presetUUID(b byte) pgtype.UUID {
	var u pgtype.UUID
	u.Bytes[15] = b
	u.Valid = true
	return u
}

func TestLoadPresetChain(t *testing.T) {
	ws := presetUUID(200)
	store := fakePresetGetter{}
	add := func(id, parent byte, name string) {
		p := db.AgentPreset{ID: presetUUID(id), WorkspaceID: ws, Name: name}
		if parent != 0 {
			p.ParentID = presetUUID(parent)
		}
		store[p.ID.Bytes] = p
	}
	add(1, 0, "root")
	add(2, 1, "mid")
	add(3, 2, "leaf")

	chain, err := LoadPresetChain(context.Background(), store, ws, presetUUID(3))
	if err != nil {
		t.Fatalf("load chain: %v", err)
	}
	var names []string
	for _, p := range chain {
		names = append(names, p.Name)
	}
	if !reflect.DeepEqual(names, []string{"root", "mid", "leaf"}) {
		t.Fatalf("chain = %v", names)
	}

	// Another workspace cannot read the chain.
	if _, err := LoadPresetChain(context.Background(), store, presetUUID(201), presetUUID(3)); !errors.Is(err, ErrPresetMissing) {
		t.Fatalf("cross-workspace load err = %v", err)
	}

	// Cycle.
	add(1, 3, "root")
	if _, err := LoadPresetChain(context.Background(), store, ws, presetUUID(3)); !errors.Is(err, ErrPresetCycle) {
		t.Fatalf("cycle err = %v", err)
	}

	// Too deep.
	deep := fakePresetGetter{}
	for i := byte(1); i <= MaxPresetDepth+1; i++ {
		p := db.AgentPreset{ID: presetUUID(i), WorkspaceID: ws, Name: "p"}
		if i > 1 {
			p.ParentID = presetUUID(i - 1)
		}
		deep[p.ID.Bytes] = p
	}
	if _, err := LoadPresetChain(context.Background(), deep, ws, presetUUID(MaxPresetDepth+1)); !errors.Is(err, ErrPresetTooDeep) {
		t.Fatalf("depth err = %v", err)
	}
}

func TestPresetChainLayersSkipsUnparsable(t *testing.T) {
	chain := []db.AgentPreset{
		{Name: "good", Settings: []byte(`{"model":"m"}`)},
		{Name: "bad", Settings: []byte(`{"unknown":1}`)},
	}
	layers := PresetChainLayers(chain, SettingsSourceBasePrefix)
	if len(layers) != 1 || layers[0].Source != "preset:good" || layers[0].Settings.Model != "m" {
		t.Fatalf("layers = %+v", layers)
	}
}
