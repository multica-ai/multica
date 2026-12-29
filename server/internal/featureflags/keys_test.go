package featureflags

import (
	"context"
	"fmt"
	"strconv"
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

// The Projects workbench has no off switch: clients always receive
// new_project=true, a leftover FF_NEW_PROJECT is ignored, and multica_v1 keeps
// following its own rule.
func TestNewProjectCompatIsAlwaysPublished(t *testing.T) {
	for _, leftover := range []string{"", "false", "true"} {
		for _, v1 := range []bool{false, true} {
			t.Run(fmt.Sprintf("FF_NEW_PROJECT=%q multica_v1=%v", leftover, v1), func(t *testing.T) {
				t.Setenv("FF_NEW_PROJECT", leftover)
				t.Setenv("FF_MULTICA_V1", strconv.FormatBool(v1))
				svc := featureflag.NewService(featureflag.NewEnvProvider(featureflag.EnvOverridePrefix))
				flags := EvaluateWorkspaceFlags(context.Background(), svc)
				if !flags[NewProjectCompat] || flags[MulticaV1] != v1 {
					t.Fatalf("EvaluateWorkspaceFlags = %+v, want new_project=true multica_v1=%v", flags, v1)
				}
			})
		}
	}
	if flags := EvaluateWorkspaceFlags(context.Background(), nil); !flags[NewProjectCompat] || flags[MulticaV1] {
		t.Fatalf("EvaluateWorkspaceFlags(no flag service) = %+v, want only new_project", flags)
	}
}
