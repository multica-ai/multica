package featureflags

import (
	"context"
	"testing"

	"github.com/multica-ai/multica/server/pkg/featureflag"
)

func TestProjectWorkbenchV0WorkspaceTargeting(t *testing.T) {
	provider := featureflag.NewStaticProvider()
	provider.Set(ProjectWorkbenchV0, featureflag.Rule{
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

	if !ProjectWorkbenchV0Enabled(dogfoodCtx, svc) {
		t.Fatal("expected project_workbench_v0 enabled for allowlisted workspace")
	}
	if ProjectWorkbenchV0Enabled(externalCtx, svc) {
		t.Fatal("expected project_workbench_v0 disabled for non-allowlisted workspace")
	}
	if ProjectWorkbenchV0Enabled(context.Background(), svc) {
		t.Fatal("expected project_workbench_v0 disabled when eval context is absent")
	}

	dogfoodFlags := EvaluateWorkspaceFlags(dogfoodCtx, svc)
	if !dogfoodFlags[ProjectWorkbenchV0] {
		t.Fatalf("EvaluateWorkspaceFlags(dogfood) = %+v, want true", dogfoodFlags)
	}
	externalFlags := EvaluateWorkspaceFlags(externalCtx, svc)
	if externalFlags[ProjectWorkbenchV0] {
		t.Fatalf("EvaluateWorkspaceFlags(external) = %+v, want false", externalFlags)
	}
}
