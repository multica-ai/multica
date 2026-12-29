package daemon

import (
	"bytes"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"
)

// A failed startup closes the health listener before the daemon context is
// cancelled; that is a shutdown, not a server error.
func TestServeHealthDoesNotWarnWhenListenerIsClosed(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	d := &Daemon{logger: slog.New(slog.NewTextHandler(&logs, nil))}
	ln.Close()
	d.serveHealth(t.Context(), ln, time.Now())
	if strings.Contains(logs.String(), "health server error") {
		t.Fatalf("closing the listener logged a server error:\n%s", logs.String())
	}
}
