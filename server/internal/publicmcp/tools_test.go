package publicmcp

import (
	"encoding/json"
	"testing"

	"github.com/multica-ai/multica/server/internal/auth"
)

// The tool list is sent on every MCP session setup, so its size is a fixed
// token cost for every agent regardless of which tools it calls. Keep the
// descriptions concise and make any growth deliberate.
func TestToolSchemaSizeBudget(t *testing.T) {
	measure := func(t *testing.T, scopes []string) int {
		t.Helper()
		payload, err := json.Marshal(map[string]any{"tools": toolsForScopes(scopes)})
		if err != nil {
			t.Fatalf("marshal tools: %v", err)
		}
		return len(payload)
	}

	if got, budget := measure(t, []string{auth.PATScopeMCPRead}), 6500; got > budget {
		t.Errorf("read-only tool schema is %d bytes, budget %d; trim descriptions or justify raising the budget", got, budget)
	}
	if got, budget := measure(t, []string{auth.PATScopeMCPRead, auth.PATScopeMCPWrite}), 12500; got > budget {
		t.Errorf("write tool schema is %d bytes, budget %d; trim descriptions or justify raising the budget", got, budget)
	}
}

func TestToolDescriptionsStayShort(t *testing.T) {
	const maxDescriptionBytes = 360
	for _, spec := range allToolSpecs {
		desc, _ := spec.definition["description"].(string)
		if desc == "" {
			t.Errorf("tool %q has no description", spec.name)
			continue
		}
		if len(desc) > maxDescriptionBytes {
			t.Errorf("tool %q description is %d bytes, max %d", spec.name, len(desc), maxDescriptionBytes)
		}
	}
}
