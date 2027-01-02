package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCursorSessionTransportRoundTrip(t *testing.T) {
	dir := t.TempDir()
	if got := readCursorSessionTransport(dir, "ses-1"); got != "" {
		t.Fatalf("unknown id = %q, want empty", got)
	}
	recordCursorSessionTransport(dir, "ses-1", cursorTransportACP)
	recordCursorSessionTransport(dir, "ses-2", cursorTransportPrint)
	recordCursorSessionTransport(dir, "ses-1", cursorTransportPrint) // overwrite wins
	if got := readCursorSessionTransport(dir, "ses-1"); got != cursorTransportPrint {
		t.Fatalf("ses-1 = %q, want print (latest record wins)", got)
	}
	if got := readCursorSessionTransport(dir, "ses-2"); got != cursorTransportPrint {
		t.Fatalf("ses-2 = %q, want print", got)
	}
	// The file is advisory: a corrupt body degrades to unknown, never an error.
	path := cursorSessionTransportPath(dir)
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := readCursorSessionTransport(dir, "ses-1"); got != "" {
		t.Fatalf("corrupt file = %q, want empty (advisory)", got)
	}
	recordCursorSessionTransport(dir, "ses-3", cursorTransportACP)
	if got := readCursorSessionTransport(dir, "ses-3"); got != cursorTransportACP {
		t.Fatalf("recovery write = %q, want acp", got)
	}
}

func TestCursorSessionTransportCapTruncates(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < cursorSessionTransportMaxIDs+50; i++ {
		id := filepath.Base(t.TempDir()) + "-ses"
		recordCursorSessionTransport(dir, id, cursorTransportACP)
	}
	path := cursorSessionTransportPath(dir)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	table := readCursorSessionTransportTable(path)
	if len(table) > cursorSessionTransportMaxIDs {
		t.Fatalf("table holds %d ids, want the cap to truncate", len(table))
	}
	if len(data) == 0 {
		t.Fatal("empty state file")
	}
}
