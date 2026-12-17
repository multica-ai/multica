package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadTaskToolReadLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tool_reads.jsonl")
	content := `{"command":"issue get","args_digest":"abc123","result_bytes":120,"duration_ms":15}
{"command":"issue comment list","args_digest":"def456","result_bytes":900,"truncated":true,"duration_ms":40}
not-json
{"command":"","result_bytes":1}
{"command":"mcp tools/list","result_bytes":500,"mcp_tool_count":14,"mcp_schema_bytes":6592,"duration_ms":3}
{"command":"issue get","args_digest":"abc123","result_bytes":-5,"duration_ms":-2}
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	reads, mcpTools, mcpSchema := readTaskToolReadLog(path)
	if len(reads) != 4 {
		t.Fatalf("reads = %d, want 4 (%+v)", len(reads), reads)
	}
	if reads[0].Command != "issue get" || reads[0].ResultBytes != 120 || reads[0].DurationMS != 15 {
		t.Fatalf("first read = %+v", reads[0])
	}
	if !reads[1].Truncated {
		t.Fatal("second read truncated = false, want true")
	}
	if reads[3].ResultBytes != 0 || reads[3].DurationMS != 0 {
		t.Fatalf("negative values not clamped: %+v", reads[3])
	}
	if mcpTools != 14 || mcpSchema != 6592 {
		t.Fatalf("mcp = (%d, %d), want (14, 6592)", mcpTools, mcpSchema)
	}

	reads, mcpTools, mcpSchema = readTaskToolReadLog(filepath.Join(t.TempDir(), "missing.jsonl"))
	if len(reads) != 0 || mcpTools != 0 || mcpSchema != 0 {
		t.Fatalf("missing file = (%d, %d, %d), want zeros", len(reads), mcpTools, mcpSchema)
	}
}

func TestApplyTaskToolReads(t *testing.T) {
	receipt := ContextReceipt{Runtime: "claude", BriefBytes: 100}
	reads := []TaskToolRead{{Command: "issue get", ResultBytes: 42}}
	got := applyTaskToolReads(receipt, reads, 14, 6592)
	if len(got.ToolReads) != 1 || got.ToolReads[0].Command != "issue get" {
		t.Fatalf("tool reads = %+v", got.ToolReads)
	}
	if got.MCPToolCount != 14 || got.MCPSchemaBytes != 6592 || got.Runtime != "claude" {
		t.Fatalf("receipt = %+v", got)
	}
	if len(receipt.ToolReads) != 0 {
		t.Fatal("applyTaskToolReads mutated its input receipt")
	}
}

func TestTaskMulticaEnvironmentSetsToolReadLog(t *testing.T) {
	dir := t.TempDir()
	env := taskMulticaEnvironment(Task{ID: "task-1", WorkspaceID: "ws-1", AgentID: "agent-1"}, "claude", "Agent", "mat_tok", "/cfg", "/ws", "http://server", 0, 0, dir)
	want := filepath.Join(dir, toolReadLogFileName)
	if got := env["MULTICA_TOOL_READ_LOG"]; got != want {
		t.Fatalf("MULTICA_TOOL_READ_LOG = %q, want %q", got, want)
	}
}
