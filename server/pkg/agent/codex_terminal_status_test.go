//go:build unix

package agent

import (
	"strings"
	"testing"
	"time"
)

func TestCodexTerminalStatusAfterProgress(t *testing.T) {
	for _, tc := range []struct{ name, status, want string }{
		{"completed", `,"status":"completed"`, "completed"},
		{"interrupted", `,"status":"interrupted"`, "aborted"},
		{"failed", `,"status":"failed"`, "failed"},
		{"missing", "", "failed"},
		{"in progress", `,"status":"inProgress"`, "failed"},
		{"unknown", `,"status":"unexpected"`, "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeFakeCodexAppServer(t, `
read line
echo '{"jsonrpc":"2.0","id":1,"result":{}}'
read line
read line
echo '{"jsonrpc":"2.0","id":2,"result":{"thread":{"id":"thr"}}}'
read line
echo '{"jsonrpc":"2.0","id":3,"result":{}}'
echo '{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"thr","turn":{"id":"turn"}}}'
echo '{"jsonrpc":"2.0","method":"item/completed","params":{"threadId":"thr","turnId":"turn","item":{"type":"agentMessage","id":"msg","text":"Checking the build","phase":"commentary"}}}'
echo '{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"thr","turn":{"id":"turn"`+tc.status+`}}}'
`)
			result, _ := executeFakeCodexCollectingMessages(t, path, ExecOptions{Timeout: 5 * time.Second}, 10*time.Second)
			if result.Status != tc.want || result.Output != "" || (tc.want == "failed" && strings.TrimSpace(result.Error) == "") {
				t.Fatalf("status=%q output=%q error=%q, want %s with no output", result.Status, result.Output, result.Error, tc.want)
			}
		})
	}
}
