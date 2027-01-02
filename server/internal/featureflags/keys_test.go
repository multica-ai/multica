package featureflags

import (
	"context"
	"testing"

	"github.com/multica-ai/multica/server/pkg/featureflag"
)

func TestMulticaV1WorkspaceTargeting(t *testing.T) {
	provider := featureflag.NewStaticProvider()
	provider.Set(MulticaV1, featureflag.Rule{
		Default: false,
		AllowBy: "workspace_id",
		Allow:   []string{"ws-dogfood"},
	})
	svc := featureflag.NewService(provider)

	dogfoodCtx := featureflag.WithEvalContext(context.Background(), featureflag.EvalContext{
		WorkspaceID: "ws-dogfood",
	})
	externalCtx := featureflag.WithEvalContext(context.Background(), featureflag.EvalContext{
		WorkspaceID: "ws-external",
	})

	if !MulticaV1Enabled(dogfoodCtx, svc) {
		t.Fatal("expected multica_v1 enabled for allowlisted workspace")
	}
	if MulticaV1Enabled(externalCtx, svc) {
		t.Fatal("expected multica_v1 disabled for non-allowlisted workspace")
	}
	if MulticaV1Enabled(context.Background(), svc) {
		t.Fatal("expected multica_v1 disabled when eval context is absent")
	}

	dogfoodFlags := EvaluateWorkspaceFlags(dogfoodCtx, svc)
	if !dogfoodFlags[MulticaV1] {
		t.Fatalf("EvaluateWorkspaceFlags(dogfood) = %+v, want true", dogfoodFlags)
	}
	externalFlags := EvaluateWorkspaceFlags(externalCtx, svc)
	if externalFlags[MulticaV1] {
		t.Fatalf("EvaluateWorkspaceFlags(external) = %+v, want false", externalFlags)
	}
}

func TestMulticaV1EnvOverride(t *testing.T) {
	t.Setenv("FF_MULTICA_V1", "true")
	svc := featureflag.NewService(featureflag.NewEnvProvider(featureflag.EnvOverridePrefix))
	if !MulticaV1Enabled(context.Background(), svc) {
		t.Fatal("expected FF_MULTICA_V1=true to enable multica_v1")
	}
}

// Clients from v0.18.0 on show the new Projects only when a workspace says
// new_project=true, so the key must stay on whatever the flags say, and must
// not turn multica_v1 on with it (MUL-12655).
func TestNewProjectIsAlwaysPublished(t *testing.T) {
	staticV1 := func(on bool) *featureflag.Service {
		provider := featureflag.NewStaticProvider()
		provider.Set(MulticaV1, featureflag.Rule{Default: on})
		provider.Set("new_project", featureflag.Rule{Default: false})
		return featureflag.NewService(provider)
	}
	t.Setenv("FF_NEW_PROJECT", "false")
	t.Setenv("FF_MULTICA_V1", "false")

	for _, tc := range []struct {
		name   string
		flags  *featureflag.Service
		wantV1 bool
	}{
		{name: "no flag service", flags: nil},
		{name: "FF_NEW_PROJECT=false", flags: featureflag.NewService(featureflag.NewEnvProvider(featureflag.EnvOverridePrefix))},
		{name: "rule off", flags: staticV1(false)},
		{name: "rule off, multica_v1 on", flags: staticV1(true), wantV1: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := EvaluateWorkspaceFlags(context.Background(), tc.flags)
			if on, published := got["new_project"]; !published || !on {
				t.Fatalf("workspace flags = %+v, want new_project=true", got)
			}
			if got[MulticaV1] != tc.wantV1 {
				t.Fatalf("workspace flags = %+v, want multica_v1=%v", got, tc.wantV1)
			}
		})
	}
}

func TestMinimalRuntimeBriefEnvOverride(t *testing.T) {
	svc := featureflag.NewService(featureflag.NewEnvProvider(featureflag.EnvOverridePrefix))
	if MinimalRuntimeBriefEnabled(context.Background(), svc) {
		t.Fatal("expected minimal_runtime_brief off by default")
	}
	if MinimalRuntimeBriefEnabled(context.Background(), nil) {
		t.Fatal("expected minimal_runtime_brief off without a flag service")
	}

	t.Setenv("FF_MINIMAL_RUNTIME_BRIEF", "true")
	if !MinimalRuntimeBriefEnabled(context.Background(), svc) {
		t.Fatal("expected FF_MINIMAL_RUNTIME_BRIEF=true to enable minimal_runtime_brief")
	}
	if !EvaluateFrontendPublicFlags(context.Background(), svc)[MinimalRuntimeBrief] {
		t.Fatal("expected minimal_runtime_brief published to clients once enabled")
	}
}

func TestLayoutAndInboxOverrides(t *testing.T) {
	provider := featureflag.NewStaticProvider()
	svc := featureflag.NewService(provider)
	ctx := featureflag.WithEvalContext(t.Context(), featureflag.EvalContext{WorkspaceID: "alpha", UserID: "member"})
	provider.Set(MulticaV1, featureflag.Rule{AllowBy: "workspace_id", Allow: []string{"alpha"}})
	for _, key := range []string{NewLayout, NewInbox} {
		if _, ok := EvaluateWorkspaceFlags(ctx, svc)[key]; ok {
			t.Fatalf("unset %s must be omitted", key)
		}
	}
	provider.Set(NewLayout, featureflag.Rule{AllowBy: "workspace_id", Allow: []string{"beta"}})
	provider.Set(NewInbox, featureflag.Rule{Default: true, DenyBy: "workspace_id", Deny: []string{"beta"}})
	for _, tc := range []struct {
		ws                   string
		trial, layout, inbox bool
	}{
		{"alpha", true, false, true},
		{"beta", false, true, false},
	} {
		flags := EvaluateWorkspaceFlags(featureflag.WithEvalContext(ctx, featureflag.EvalContext{WorkspaceID: tc.ws}), svc)
		for key, want := range map[string]bool{MulticaV1: tc.trial, NewLayout: tc.layout, NewInbox: tc.inbox, newProjectCompat: true} {
			if got, ok := flags[key]; !ok || got != want {
				t.Fatalf("%s: %v, want %s=%t", tc.ws, flags, key, want)
			}
		}
	}
	t.Setenv("FF_NEW_INBOX", "off")
	t.Setenv("FF_NEW_LAYOUT", "on")
	env := featureflag.NewService(featureflag.NewEnvProvider(featureflag.EnvOverridePrefix))
	flags := EvaluateWorkspaceFlags(ctx, env)
	if inbox, ok := flags[NewInbox]; !ok || inbox || !flags[NewLayout] {
		t.Fatalf("env overrides: %v", flags)
	}
	for _, key := range []string{NewLayout, NewInbox} {
		if _, ok := EvaluateFrontendPublicFlags(ctx, env)[key]; ok {
			t.Fatalf("public config leaked %s", key)
		}
	}
}
