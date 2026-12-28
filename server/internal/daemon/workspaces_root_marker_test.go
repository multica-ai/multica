package daemon

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

// The root marker makes the CLI refuse every command a person runs under
// workspaces_root. A daemon that never got as far as running tasks must not
// leave it behind in what may be the user's own directory (#13819).
func TestFailedStartLeavesNoWorkspacesRootMarker(t *testing.T) {
	for _, tc := range []struct{ name, token string }{
		{"not logged in", ""},
		{"server refuses the token", "mul_test"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			t.Setenv("TMPDIR", t.TempDir())
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusUnauthorized)
			}))
			t.Cleanup(server.Close)
			if tc.token != "" {
				if err := cli.SaveCLIConfig(cli.CLIConfig{Token: tc.token, ServerURL: server.URL}); err != nil {
					t.Fatal(err)
				}
			}
			root := filepath.Join(t.TempDir(), "root")
			d := New(Config{ServerBaseURL: server.URL, WorkspacesRoot: root}, captureLogger(&bytes.Buffer{}))
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if err := d.RunWithHealthListener(ctx, ln); err == nil {
				t.Fatal("daemon started; want a startup failure")
			}
			marker := filepath.Join(root, execenv.TaskContextMarkerRelPath)
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Fatalf("stat %s = %v, want no marker after a failed start", marker, err)
			}
		})
	}
}
