package service

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// legacyLarkWrite matches a statement that adds or changes a row of one of the
// lark tables channel_installation replaced in migration 124 (#4412).
var legacyLarkWrite = regexp.MustCompile(`(?i)\b(insert\s+into|update)\s+(only\s+)?(lark_installation|lark_binding_token|lark_chat_session_binding|lark_inbound_audit|lark_inbound_message_dedup|lark_user_binding|lark_outbound_card_message)\b`)

// TestNoCodeWritesLegacyLarkTables pins the premise the agent and task delete
// paths rely on for the legacy lark tables (MUL-11575): nothing writes them,
// so their rows predate system agents (migration 163) and no write can race a
// delete. deleteSystemAgents therefore leaves lark_installation.agent_id
// alone, and a task delete need not fence lark_outbound_card_message.task_id.
// Deletes are fine: workspace teardown and the chat delete clear old rows.
// If this fails, the new writer must take FOR KEY SHARE on its parent, and a
// system agent's installation must be deleted with the agent.
func TestNoCodeWritesLegacyLarkTables(t *testing.T) {
	root := filepath.Join("..", "..")
	for _, dir := range []string{"pkg/db/queries", "internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			if !strings.HasSuffix(path, ".sql") && !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			// internal/testutil is linked only into tests. Its cleanup statements
			// null these tables' parent columns the way the dropped keys did.
			if strings.Contains(filepath.ToSlash(path), "internal/testutil/") {
				return nil
			}
			source, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for _, match := range legacyLarkWrite.FindAllString(string(source), -1) {
				t.Errorf("%s writes a legacy lark table: %q", path, match)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
