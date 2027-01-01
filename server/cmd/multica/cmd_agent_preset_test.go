package main

import (
	"reflect"
	"testing"

	"github.com/spf13/cobra"
)

func newPresetFlagsCmd(t *testing.T, args ...string) *cobra.Command {
	t.Helper()
	cmd := &cobra.Command{Use: "test"}
	for _, name := range []string{"name", "description", "parent", "model", "thinking-level", "instructions", "instructions-file", "instructions-mode", "custom-args", "custom-args-mode", "settings-file"} {
		cmd.Flags().String(name, "", "")
	}
	if err := cmd.Flags().Parse(args); err != nil {
		t.Fatalf("parse flags: %v", err)
	}
	return cmd
}

func TestPresetBodyFromFlagsKeepsUnsetFields(t *testing.T) {
	parent := "parent-id"
	current := cliPreset{
		ID:          "p1",
		Name:        "ultra",
		Description: "deep runs",
		ParentID:    &parent,
		Settings: map[string]any{
			"model":       "m1",
			"custom_args": []any{"--a"},
		},
	}
	cmd := newPresetFlagsCmd(t, "--thinking-level", "max", "--model", "", "--custom-args", `["--settings","{\"x\":true}"]`)
	body, err := presetBodyFromFlags(cmd, current)
	if err != nil {
		t.Fatalf("body: %v", err)
	}
	if body["name"] != "ultra" || body["description"] != "deep runs" || body["parent_id"] != "parent-id" {
		t.Fatalf("identity fields changed: %v", body)
	}
	settings := body["settings"].(map[string]any)
	if _, ok := settings["model"]; ok {
		t.Fatalf("--model \"\" should clear model: %v", settings)
	}
	if settings["thinking_level"] != "max" {
		t.Fatalf("thinking_level = %v", settings["thinking_level"])
	}
	if !reflect.DeepEqual(settings["custom_args"], []string{"--settings", `{"x":true}`}) {
		t.Fatalf("custom_args = %#v", settings["custom_args"])
	}
	// The current preset's settings map is not mutated.
	if current.Settings["model"] != "m1" {
		t.Fatalf("current settings mutated: %v", current.Settings)
	}
}

func TestPresetBodyFromFlagsClearsParentAndRejectsBadArgs(t *testing.T) {
	parent := "parent-id"
	body, err := presetBodyFromFlags(newPresetFlagsCmd(t, "--parent", ""), cliPreset{Name: "x", ParentID: &parent})
	if err != nil {
		t.Fatalf("body: %v", err)
	}
	if _, ok := body["parent_id"]; ok {
		t.Fatalf("--parent \"\" should clear the parent: %v", body)
	}
	if _, err := presetBodyFromFlags(newPresetFlagsCmd(t, "--custom-args", `--not-json`), cliPreset{Name: "x"}); err == nil {
		t.Fatal("expected an error for --custom-args that is not a JSON array")
	}
	if _, err := presetBodyFromFlags(newPresetFlagsCmd(t, "--instructions", "a", "--instructions-file", "f.md"), cliPreset{Name: "x"}); err == nil {
		t.Fatal("expected an error for --instructions with --instructions-file")
	}
}
