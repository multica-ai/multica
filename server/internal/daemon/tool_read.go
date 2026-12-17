package daemon

import (
	"bufio"
	"encoding/json"
	"os"
	"strings"
)

// toolReadLogFileName is the per-task JSONL file the CLI appends read metadata
// to (MULTICA_TOOL_READ_LOG points at it inside the task temp dir). The daemon
// reads it once at the end of the run and reports it with the context receipt.
const toolReadLogFileName = "tool_reads.jsonl"

const (
	// Defensive bounds for a file written by the agent's CLI invocations.
	maxToolReadLogBytes   = 1 << 20
	maxToolReadLogRecords = 2000
	maxToolReadCommandLen = 128
	maxToolReadDigestLen  = 64
)

// TaskToolRead is one read's metadata in the receipt wire shape: which command
// read, a digest of its arguments, how many bytes came back, whether the
// server marked it truncated, and how long it took. Content never leaves the
// task machine.
type TaskToolRead struct {
	Command     string `json:"command"`
	ArgsDigest  string `json:"args_digest,omitempty"`
	ResultBytes int64  `json:"result_bytes"`
	Truncated   bool   `json:"truncated,omitempty"`
	DurationMS  int64  `json:"duration_ms"`
}

// taskToolReadLogEntry is one JSONL line written by the CLI. MCP tool-schema
// measurements share the file and carry the two extra fields below.
type taskToolReadLogEntry struct {
	TaskToolRead
	MCPToolCount   int `json:"mcp_tool_count,omitempty"`
	MCPSchemaBytes int `json:"mcp_schema_bytes,omitempty"`
}

// readTaskToolReadLog reads the JSONL log best-effort. Invalid lines are
// skipped; the record count and total file bytes are bounded. MCP schema
// measurements are returned separately as the largest observed list (a
// repeated tools/list for the same server must not double-count).
func readTaskToolReadLog(path string) (reads []TaskToolRead, mcpToolCount, mcpSchemaBytes int) {
	if strings.TrimSpace(path) == "" {
		return nil, 0, 0
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, 0
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	buf := make([]byte, 0, 64<<10)
	scanner.Buffer(buf, 64<<10)
	readBytes := 0
	for scanner.Scan() {
		line := scanner.Bytes()
		readBytes += len(line)
		if readBytes > maxToolReadLogBytes || len(reads) >= maxToolReadLogRecords {
			break
		}
		var entry taskToolReadLogEntry
		if json.Unmarshal(line, &entry) != nil {
			continue
		}
		entry.Command = strings.TrimSpace(entry.Command)
		if entry.Command == "" {
			continue
		}
		if len(entry.Command) > maxToolReadCommandLen {
			entry.Command = entry.Command[:maxToolReadCommandLen]
		}
		if len(entry.ArgsDigest) > maxToolReadDigestLen {
			entry.ArgsDigest = entry.ArgsDigest[:maxToolReadDigestLen]
		}
		if entry.ResultBytes < 0 {
			entry.ResultBytes = 0
		}
		if entry.DurationMS < 0 {
			entry.DurationMS = 0
		}
		if entry.MCPToolCount > mcpToolCount {
			mcpToolCount = entry.MCPToolCount
		}
		if entry.MCPSchemaBytes > mcpSchemaBytes {
			mcpSchemaBytes = entry.MCPSchemaBytes
		}
		reads = append(reads, entry.TaskToolRead)
	}
	return reads, mcpToolCount, mcpSchemaBytes
}

// applyTaskToolReads returns a copy of receipt with the run's tool reads and
// MCP schema measurements attached.
func applyTaskToolReads(receipt ContextReceipt, reads []TaskToolRead, mcpToolCount, mcpSchemaBytes int) ContextReceipt {
	receipt.ToolReads = reads
	receipt.MCPToolCount = mcpToolCount
	receipt.MCPSchemaBytes = mcpSchemaBytes
	return receipt
}
