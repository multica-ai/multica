package agent

import (
	"log/slog"
	"reflect"
	"testing"
)

func TestLumoArgsPutOptionsBeforeACP(t *testing.T) {
	t.Parallel()
	cfg := Config{Logger: slog.Default()}
	got := buildLumoArgs(" lumo-max ", []string{"--no-sync"}, []string{"--mode", "auto-edit", "--privacy"}, cfg)
	want := []string{"--model", "lumo-max", "--no-sync", "--mode", "auto-edit", "--privacy", "acp"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("buildLumoArgs = %q, want %q", got, want)
	}
}

func TestLumoArgsWithoutModel(t *testing.T) {
	t.Parallel()
	got := buildLumoArgs("", nil, nil, Config{Logger: slog.Default()})
	if want := []string{"acp"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("buildLumoArgs = %q, want %q", got, want)
	}
}

func TestLumoArgsDropDaemonOwnedFlags(t *testing.T) {
	t.Parallel()
	custom := []string{
		"acp", "login",
		"-p", "--print", "--output", "json",
		"-m", "other", "--model=other",
		"-C", "/elsewhere",
		"-c", "-r", "abc", "--fork-session",
		"-h", "--help",
		"--provider", "openrouter",
	}
	got := buildLumoArgs("lumo-max", nil, custom, Config{Logger: slog.Default()})
	want := []string{"--model", "lumo-max", "--provider", "openrouter", "acp"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("buildLumoArgs = %q, want %q", got, want)
	}
}

func TestLumoValidateCustomArgsRejectsModel(t *testing.T) {
	t.Parallel()
	if err := ValidateCustomArgs("lumo", []string{"--model", "lumo-max"}); err == nil {
		t.Fatal("ValidateCustomArgs accepted --model, which the daemon sets from the agent's model")
	}
	if err := ValidateCustomArgs("lumo", []string{"--mode", "auto-edit", "--privacy"}); err != nil {
		t.Fatalf("ValidateCustomArgs rejected user-owned options: %v", err)
	}
}

func TestParseLumoModels(t *testing.T) {
	t.Parallel()
	got := parseLumoModels([]byte(`[
		{"id": "lumo-max", "name": "Lumo Max", "aliases": ["max"]},
		{"id": "lumo-lite"},
		{"id": "lumo-max", "name": "duplicate"},
		{"name": "no id"}
	]`))
	want := []Model{
		{ID: "lumo-max", Label: "Lumo Max", Provider: "lumo"},
		{ID: "lumo-lite", Label: "lumo-lite", Provider: "lumo"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseLumoModels = %+v, want %+v", got, want)
	}
}

func TestParseLumoModelsEmptyAndInvalid(t *testing.T) {
	t.Parallel()
	if got := parseLumoModels([]byte(`[]`)); len(got) != 0 {
		t.Fatalf("parseLumoModels([]) = %+v, want none", got)
	}
	if got := parseLumoModels([]byte("not json")); got != nil {
		t.Fatalf("parseLumoModels(invalid) = %+v, want nil", got)
	}
}

func TestLumoLoadSessionSupported(t *testing.T) {
	t.Parallel()
	if !lumoLoadSessionSupported([]byte(`{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}`)) {
		t.Fatal("loadSession=true must enable resume")
	}
	if lumoLoadSessionSupported([]byte(`{"protocolVersion":1,"agentCapabilities":{}}`)) {
		t.Fatal("a missing loadSession capability must not enable resume")
	}
}

func TestLumoModelSelectionIsSupported(t *testing.T) {
	t.Parallel()
	if !ModelSelectionSupported("lumo") {
		t.Fatal("Lumo Code applies a picked model through --model")
	}
}
