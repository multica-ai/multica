package agent

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

func TestACPErrorDataDetail(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		data string
		want string
	}{
		{name: "absent", data: ``, want: ``},
		{name: "null", data: `null`, want: ``},
		{name: "string unquoted", data: `"No session found with id"`, want: `No session found with id`},
		{name: "object without _meta kept verbatim", data: `{"reason":"limit","remaining":0}`, want: `{"reason":"limit","remaining":0}`},
		{name: "array kept verbatim", data: `["a","b"]`, want: `["a","b"]`},
		{name: "only _meta renders nothing", data: `{"_meta":{"quota":{"total_credits":"12"}}}`, want: ``},
		{name: "_meta dropped beside other members", data: `{"_meta":{"quota":{"total_credits":"12"}},"reason":"limit"}`, want: `{"reason":"limit"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := acpErrorDataDetail(json.RawMessage(tc.data)); got != tc.want {
				t.Errorf("acpErrorDataDetail(%s) = %q, want %q", tc.data, got, tc.want)
			}
		})
	}
}

// Qoder attaches account usage as `data._meta.quota` to every JSON-RPC error.
// Copied into the error text, the "quota"/"credits" keys made the classifier
// label an unrelated failure (an empty assistant completion, HTTP 500) as
// quota exhaustion (GH #12221). A real quota message must still classify as
// quota when the same usage block rides along.
func TestACPErrorDropsUsageMetadataBeforeClassification(t *testing.T) {
	t.Parallel()

	const usage = `{"_meta":{"quota":{"total_credits":"12","credits_by_model":{"ultimate":"3"}}}}`
	for _, tc := range []struct {
		name    string
		code    int
		message string
		wantErr string
		want    taskfailure.Reason
	}{
		{
			name:    "empty completion",
			code:    500,
			message: "Empty assistant completion: model ended the turn without answer text or a tool call (reason=no_visible_content, transport=qoder-remote-chat, contentBlockCount=0, reasoningBlockCount=0, textCharacterCount=0, serverRequestId=)",
			wantErr: "session/prompt: Empty assistant completion: model ended the turn without answer text or a tool call (reason=no_visible_content, transport=qoder-remote-chat, contentBlockCount=0, reasoningBlockCount=0, textCharacterCount=0, serverRequestId=) (code=500)",
			want:    taskfailure.ReasonAgentProviderServerError,
		},
		{
			name:    "real quota beside usage metadata",
			code:    402,
			message: "quota exceeded",
			wantErr: "session/prompt: quota exceeded (code=402)",
			want:    taskfailure.ReasonAgentProviderQuotaLimit,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &hermesClient{pending: make(map[int]*pendingRPC)}
			pr := &pendingRPC{ch: make(chan rpcResult, 1), method: "session/prompt"}
			c.pending[9] = pr

			msg, _ := json.Marshal(tc.message)
			c.handleLine(fmt.Sprintf(`{"jsonrpc":"2.0","id":9,"error":{"code":%d,"message":%s,"data":%s}}`, tc.code, msg, usage))

			res := <-pr.ch
			if res.err == nil {
				t.Fatal("expected error")
			}
			if got := res.err.Error(); got != tc.wantErr {
				t.Errorf("error: got %q, want %q", got, tc.wantErr)
			}
			// Same wrapping qoder.go applies before the daemon reports the failure.
			if got := taskfailure.Classify(fmt.Sprintf("qoder session/prompt failed: %v", res.err)); got != tc.want {
				t.Errorf("Classify = %s, want %s", got, tc.want)
			}
		})
	}
}
