//go:build unix

package agent

import (
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeOpencodeACPOutputScript answers one ACP prompt with either a small or
// oversize text chunk, or with no text/tool/usage at all.
func fakeOpencodeACPOutputScript() string {
	return `#!/bin/sh
if [ "$1" = "export" ] || [ "$1" = "session" ]; then
  printf '%s' '{"info":{"id":"ses_fake"},"messages":[]}'
  exit 0
fi
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/^{"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true,"mcpCapabilities":{"http":true,"sse":false}}}}\n' "$id" ;;
    *'"method":"session/new"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses_fake","configOptions":[]}}\n' "$id" ;;
    *'"method":"session/prompt"'*)
      if [ "$FAKE_MODE" != "silent" ]; then
        python3 - "$FAKE_MODE" <<'PY'
import json, sys
mode = sys.argv[1]
text = "界" * 200000 if mode == "large" else "small answer"
print(json.dumps({"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_fake","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":text}}}}))
PY
      fi
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$id" ;;
  esac
done
`
}

func TestOpencodeACPOutputSizesAndMissingOutput(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	bin := filepath.Join(dir, "opencode")
	writeTestExecutable(t, bin, []byte(fakeOpencodeACPOutputScript()))
	for _, tc := range []struct {
		mode string
		want string
		fail bool
	}{
		{mode: "small", want: "small answer"},
		{mode: "large", want: strings.Repeat("界", 200000)},
		{mode: "silent", fail: true},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			t.Parallel()
			backend, err := New("opencode", Config{
				ExecutablePath: bin,
				CLIVersion:     "opencode v2.2.0",
				BuiltinRuntime: true,
				Logger:         slog.Default(),
				Env:            map[string]string{"FAKE_MODE": tc.mode},
			})
			if err != nil {
				t.Fatalf("new opencode backend: %v", err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			session, err := backend.Execute(ctx, "answer", ExecOptions{Cwd: t.TempDir(), Timeout: 20 * time.Second})
			if err != nil {
				t.Fatalf("execute: %v", err)
			}
			for range session.Messages {
			}
			res := <-session.Result
			if tc.fail {
				if res.Status == "completed" || !strings.Contains(res.Error, "provider produced nothing") || res.Output != "" {
					t.Fatalf("missing output masqueraded as success: %+v", res)
				}
				return
			}
			if res.Status != "completed" || res.Output != tc.want {
				t.Fatalf("status=%q output bytes=%d error=%q, want completed with %d bytes", res.Status, len(res.Output), res.Error, len(tc.want))
			}
		})
	}
}
