package agent

import (
	"context"
	"fmt"
	"os"
	"testing"
)

func liveCatalogEnabled() bool { return os.Getenv("MULTICA_LIVE_CATALOG") == "1" }

// TestLiveCommandCodeCatalog is an opt-in probe against the real endpoint.
// Run with: MULTICA_LIVE_CATALOG=1 go test ./pkg/agent/ -run TestLiveCommandCodeCatalog -v
func TestLiveCommandCodeCatalog(t *testing.T) {
	if testing.Short() {
		t.Skip("short mode")
	}
	if !liveCatalogEnabled() {
		t.Skip("set MULTICA_LIVE_CATALOG=1 to hit the real catalog endpoint")
	}
	models := fetchCommandCodeModels(context.Background())
	if len(models) == 0 {
		t.Fatal("live catalog returned no models")
	}
	fmt.Printf("live models: %d\n", len(models))
	withEfforts := 0
	for _, m := range models {
		if m.Thinking != nil {
			withEfforts++
		}
	}
	fmt.Printf("models advertising efforts: %d\n", withEfforts)
	for _, id := range []string{"deepseek/deepseek-v4.1-flash", "deepseek/deepseek-v4-pro"} {
		for _, m := range models {
			if m.ID != id {
				continue
			}
			var vals []string
			if m.Thinking != nil {
				for _, l := range m.Thinking.SupportedLevels {
					vals = append(vals, l.Value)
				}
			}
			fmt.Printf("  %s => %v\n", id, vals)
		}
	}
	if withEfforts == 0 {
		t.Fatal("no model advertised efforts; the mapping regressed")
	}
}
