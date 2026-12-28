package service

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/plugincontract"
)

func testPluginInstallationID(t *testing.T) pgtype.UUID {
	t.Helper()
	id, err := util.ParseUUID("11111111-2222-3333-4444-555555555555")
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestPluginEntityTableNameIsNamespaced(t *testing.T) {
	id := testPluginInstallationID(t)
	first := pluginEntityTableName(id, "test_case")
	second := pluginEntityTableName(id, "bug")
	if !strings.HasPrefix(first, pluginEntityTablePrefix) {
		t.Fatalf("table name %q lacks prefix", first)
	}
	if first == second {
		t.Fatal("different entities share a table name")
	}
	if err := validatePluginEntityIdentifier(first); err != nil {
		t.Fatalf("generated name rejected: %v", err)
	}
}

func TestPluginEntitySchemaCompatibility(t *testing.T) {
	existing := pluginEntitySchemaRow{
		EntityKey: "test_case",
		Fields: []plugincontract.EntityField{
			{Key: "title", Type: "string", Required: true, Index: true},
			{Key: "issue_id", Type: "reference", RefType: "issue"},
		},
	}
	okTests := [][]plugincontract.EntityField{
		{
			{Key: "title", Type: "string", Required: true, Index: true},
			{Key: "issue_id", Type: "reference", RefType: "issue"},
			{Key: "notes", Type: "string", Index: true},
		},
	}
	for _, fields := range okTests {
		if err := checkPluginEntityCompatibility(existing, fields); err != nil {
			t.Fatalf("expected compatible upgrade, got %v", err)
		}
	}
	badTests := []struct {
		name   string
		fields []plugincontract.EntityField
	}{
		{
			name: "removed field",
			fields: []plugincontract.EntityField{
				{Key: "title", Type: "string", Required: true},
			},
		},
		{
			name: "retyped field",
			fields: []plugincontract.EntityField{
				{Key: "title", Type: "number", Required: true},
				{Key: "issue_id", Type: "reference", RefType: "issue"},
			},
		},
		{
			name: "new required field",
			fields: []plugincontract.EntityField{
				{Key: "title", Type: "string", Required: true},
				{Key: "issue_id", Type: "reference", RefType: "issue"},
				{Key: "priority", Type: "string", Required: true},
			},
		},
		{
			name: "tightened required",
			fields: []plugincontract.EntityField{
				{Key: "title", Type: "string", Required: true},
				{Key: "issue_id", Type: "reference", RefType: "issue", Required: true},
			},
		},
	}
	for _, tt := range badTests {
		t.Run(tt.name, func(t *testing.T) {
			if err := checkPluginEntityCompatibility(existing, tt.fields); err == nil {
				t.Fatal("expected incompatible upgrade to be refused")
			}
		})
	}
}

func TestPluginEntityIdentifierValidation(t *testing.T) {
	for _, bad := range []string{"", "plugin_data_x; DROP TABLE issue", "a-b", strings.Repeat("a", 64), "Upper"} {
		if err := validatePluginEntityIdentifier(bad); err == nil {
			t.Fatalf("expected identifier %q to be rejected", bad)
		}
	}
}

func TestPluginAgentInstructionsToolContract(t *testing.T) {
	got := pluginAgentInstructions(plugincontract.AgentContribution{
		Instructions: "Triage incoming bugs.",
		Tools:        []string{"classify", "link_issue"},
	})
	if !strings.Contains(got, "Allowed plugin tools: classify, link_issue") {
		t.Fatalf("instructions missing tool contract: %q", got)
	}
}
