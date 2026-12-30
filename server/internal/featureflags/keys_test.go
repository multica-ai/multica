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
	if NewProjectEnabled(context.Background(), svc) {
		t.Fatal("expected FF_MULTICA_V1=true to leave new_project off")
	}
	if !ProjectWorkbenchEnabled(context.Background(), svc) {
		t.Fatal("expected FF_MULTICA_V1=true to enable project workbench")
	}
}

func TestNewProjectEnvOverride(t *testing.T) {
	t.Setenv("FF_NEW_PROJECT", "true")
	svc := featureflag.NewService(featureflag.NewEnvProvider(featureflag.EnvOverridePrefix))
	if !NewProjectEnabled(context.Background(), svc) {
		t.Fatal("expected FF_NEW_PROJECT=true to enable new_project")
	}
	if MulticaV1Enabled(context.Background(), svc) {
		t.Fatal("expected FF_NEW_PROJECT=true to keep multica_v1 off")
	}
	if !ProjectWorkbenchEnabled(context.Background(), svc) {
		t.Fatal("expected FF_NEW_PROJECT=true to enable project workbench")
	}
}

func TestNewProjectAndMulticaV1Matrix(t *testing.T) {
	cases := []struct {
		name           string
		newProject     bool
		multicaV1      bool
		wantWorkbench  bool
		wantWireV1     bool
		wantWireNewPrj bool
	}{
		{
			name:           "both off",
			newProject:     false,
			multicaV1:      false,
			wantWorkbench:  false,
			wantWireV1:     false,
			wantWireNewPrj: false,
		},
		{
			name:           "new_project only keeps multica_v1 false on wire",
			newProject:     true,
			multicaV1:      false,
			wantWorkbench:  true,
			wantWireV1:     false,
			wantWireNewPrj: true,
		},
		{
			name:           "multica_v1 only keeps new_project false on wire",
			newProject:     false,
			multicaV1:      true,
			wantWorkbench:  true,
			wantWireV1:     true,
			wantWireNewPrj: false,
		},
		{
			name:           "both on",
			newProject:     true,
			multicaV1:      true,
			wantWorkbench:  true,
			wantWireV1:     true,
			wantWireNewPrj: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			provider := featureflag.NewStaticProvider()
			if tc.newProject {
				provider.Set(NewProject, featureflag.Rule{
					Default: false,
					AllowBy: "workspace_id",
					Allow:   []string{"ws-target"},
				})
			}
			if tc.multicaV1 {
				provider.Set(MulticaV1, featureflag.Rule{
					Default: false,
					AllowBy: "workspace_id",
					Allow:   []string{"ws-target"},
				})
			}
			svc := featureflag.NewService(provider)

			targetCtx := featureflag.WithEvalContext(context.Background(), featureflag.EvalContext{
				WorkspaceID: "ws-target",
			})
			otherCtx := featureflag.WithEvalContext(context.Background(), featureflag.EvalContext{
				WorkspaceID: "ws-other",
			})

			if got := ProjectWorkbenchEnabled(targetCtx, svc); got != tc.wantWorkbench {
				t.Fatalf("ProjectWorkbenchEnabled(target) = %v, want %v", got, tc.wantWorkbench)
			}
			if ProjectWorkbenchEnabled(otherCtx, svc) {
				t.Fatal("ProjectWorkbenchEnabled(other) = true, want false")
			}

			flags := EvaluateWorkspaceFlags(targetCtx, svc)
			if flags[MulticaV1] != tc.wantWireV1 || flags[NewProject] != tc.wantWireNewPrj {
				t.Fatalf("EvaluateWorkspaceFlags(target) = %+v, want multica_v1=%v new_project=%v",
					flags, tc.wantWireV1, tc.wantWireNewPrj)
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
