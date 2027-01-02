package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

// Cursor sessions can live in two independent stores: the ACP transport's
// session store and the print transport's own history. A recorded session id
// only resumes in the store that created it — the ACP load of a
// print-created id is refused while the print resume of the same id restores
// the full history, and the print resume of an ACP-created id silently
// starts an empty session (all three verified against the real CLI). The
// backend therefore records, per conversation
// workdir, which transport created each id, and the resume path routes on
// that record instead of probing stores it cannot read.
//
// The state file lives under the conversation's workdir (stable across
// turns of one chat, collected with it) and is advisory: a missing or
// corrupt file downgrades the id to "unknown", which still resumes — first
// through the ACP transport, then through print — so a lost record costs a
// detour, never a conversation.
const (
	cursorTransportACP   = "acp"
	cursorTransportPrint = "print"

	cursorSessionTransportDir  = ".multica"
	cursorSessionTransportFile = "cursor-session-transports.json"
	// Beyond this many ids the file is truncated on the next write. A chat
	// accumulates ids at the pace of CLI version churn and /new resets — a
	// few dozen over months — so the cap only bounds pathological growth and
	// its cost (falling back to the unknown route) is a detour, not a loss.
	cursorSessionTransportMaxIDs = 1024
)

var cursorSessionTransportMu sync.Mutex

func cursorSessionTransportPath(cwd string) string {
	if cwd == "" {
		return ""
	}
	return filepath.Join(cwd, cursorSessionTransportDir, cursorSessionTransportFile)
}

// recordCursorSessionTransport notes that id was created by (or now lives
// in) the given transport's store. Best-effort: failures are logged nowhere
// and leave the previous record, and the next resume falls back to the
// unknown route.
func recordCursorSessionTransport(cwd, id, transport string) {
	if cwd == "" || id == "" || transport == "" {
		return
	}
	path := cursorSessionTransportPath(cwd)
	if path == "" {
		return
	}
	cursorSessionTransportMu.Lock()
	defer cursorSessionTransportMu.Unlock()

	table := readCursorSessionTransportTable(path)
	if table[id] == transport {
		return
	}
	table[id] = transport
	if len(table) > cursorSessionTransportMaxIDs {
		// Drop arbitrary entries down to the cap: map iteration order is
		// random, which is fine — every dropped id merely resumes via the
		// unknown route.
		for k := range table {
			if len(table) <= cursorSessionTransportMaxIDs/2 {
				break
			}
			delete(table, k)
		}
	}

	data, err := json.Marshal(table)
	if err != nil {
		return
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, path)
}

// readCursorSessionTransport returns the transport that created id ("acp",
// "print") or "" when unknown. Callers route unknown ids through the ACP
// transport first and then print, which restores every real store and
// degrades to a disclosed rebuild when neither has the history.
func readCursorSessionTransport(cwd, id string) string {
	if cwd == "" || id == "" {
		return ""
	}
	path := cursorSessionTransportPath(cwd)
	if path == "" {
		return ""
	}
	cursorSessionTransportMu.Lock()
	defer cursorSessionTransportMu.Unlock()
	table := readCursorSessionTransportTable(path)
	return table[id]
}

func readCursorSessionTransportTable(path string) map[string]string {
	table := map[string]string{}
	data, err := os.ReadFile(path)
	if err != nil {
		return table
	}
	_ = json.Unmarshal(data, &table)
	return table
}
