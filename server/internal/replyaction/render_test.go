package replyaction

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRenderFallback(t *testing.T) {
	actions := []Action{
		{Type: TypeSetStatus, Status: "done"},
		{Type: TypeMarkDuplicate, DuplicateOfIssueID: "id-1", DuplicateOfIdentifier: "MUL-842"},
		{Type: TypeSetPriority, Priority: "high"},
		{Type: TypeAssign},
		{Type: TypeResolveThread},
	}
	got := RenderFallback("Ready.", actions)
	for _, want := range []string{
		"Ready.\n\n**Suggested actions**",
		"- Mark as Done",
		"- Mark as duplicate of MUL-842",
		"- Set priority to High",
		"- Unassign",
		"- Resolve thread",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("RenderFallback missing %q in:\n%s", want, got)
		}
	}

	if unchanged := RenderFallback("Ready.", nil); unchanged != "Ready." {
		t.Fatalf("empty actions modified content: %q", unchanged)
	}
}

func TestFilterActions(t *testing.T) {
	raw, err := json.Marshal([]Action{
		{Type: TypeMarkDuplicate, DuplicateOfIssueID: "priv-1", DuplicateOfIdentifier: "PRIV-1"},
		{Type: TypeSetPriority, Priority: "high"},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	kept, encoded, changed := FilterActions(raw, func(id string) bool { return id != "priv-1" })
	if !changed || len(kept) != 1 || kept[0].Type != TypeSetPriority || len(encoded) == 0 {
		t.Fatalf("unexpected filter result: kept=%+v changed=%v encoded=%s", kept, changed, encoded)
	}

	// Stripping the only action returns nil/nil.
	onlyDup, _ := json.Marshal([]Action{{Type: TypeMarkDuplicate, DuplicateOfIssueID: "priv-1", DuplicateOfIdentifier: "PRIV-1"}})
	kept, encoded, changed = FilterActions(onlyDup, func(string) bool { return false })
	if !changed || len(kept) != 0 || encoded != nil {
		t.Fatalf("expected all stripped, got kept=%+v encoded=%s changed=%v", kept, encoded, changed)
	}
}
