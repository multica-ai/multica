package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// ToolReadLogEnv names the local JSONL file a daemon-managed task uses to
// record metadata about every read the agent's CLI makes. The daemon sets it
// per task and reports the parsed records with the run's context receipt.
// Only metadata is recorded — command label, argument digest, byte counts and
// duration; response bodies never leave the process.
const ToolReadLogEnv = "MULTICA_TOOL_READ_LOG"

// ToolReadRecord is one line in the tool-read JSONL log. It is also the wire
// shape sent to the server with the context receipt.
type ToolReadRecord struct {
	Command        string `json:"command"`
	ArgsDigest     string `json:"args_digest,omitempty"`
	ResultBytes    int64  `json:"result_bytes"`
	Truncated      bool   `json:"truncated,omitempty"`
	DurationMS     int64  `json:"duration_ms"`
	MCPToolCount   int    `json:"mcp_tool_count,omitempty"`
	MCPSchemaBytes int    `json:"mcp_schema_bytes,omitempty"`
}

var toolReadLogMu sync.Mutex

// RecordToolRead appends one record to the task's tool-read log, when one is
// configured. Best effort: logging must never fail the command the agent ran.
func RecordToolRead(record ToolReadRecord) {
	path := strings.TrimSpace(os.Getenv(ToolReadLogEnv))
	if path == "" {
		return
	}
	line, err := json.Marshal(record)
	if err != nil {
		return
	}
	line = append(line, '\n')
	toolReadLogMu.Lock()
	defer toolReadLogMu.Unlock()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	_, _ = f.Write(line)
	_ = f.Close()
}

// recordHTTPRead writes a tool-read record for one successful GET request.
func (c *APIClient) recordHTTPRead(path string, resultBytes int, header http.Header, started time.Time) {
	if strings.TrimSpace(os.Getenv(ToolReadLogEnv)) == "" {
		return
	}
	command := c.Command
	if command == "" {
		command = toolReadCommandForPath(path)
	}
	sum := sha256.Sum256([]byte(http.MethodGet + " " + path))
	RecordToolRead(ToolReadRecord{
		Command:     command,
		ArgsDigest:  hex.EncodeToString(sum[:6]),
		ResultBytes: int64(resultBytes),
		Truncated:   header.Get("X-Comments-Truncated") == "true" || header.Get("X-Comments-Budget-Truncated") == "true",
		DurationMS:  time.Since(started).Milliseconds(),
	})
}

// toolReadCommandForPath labels a request when the client has no command name
// (tests or direct APIClient use). Keep IDs/slugs out of the label.
func toolReadCommandForPath(path string) string {
	p, _, _ := strings.Cut(path, "?")
	switch {
	case p == "/api/issues":
		return "issue list"
	case strings.HasPrefix(p, "/api/issues/"):
		rest := strings.TrimPrefix(p, "/api/issues/")
		switch {
		case strings.HasSuffix(rest, "/comments"):
			return "issue comment list"
		case rest != "" && !strings.Contains(rest, "/"):
			return "issue get"
		}
	}
	return "http get"
}
