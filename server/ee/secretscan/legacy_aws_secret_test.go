package secretscan

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/redact"
)

func TestLegacyAWSSecretFindingCanBeRedactedAndCleanedOnEdit(t *testing.T) {
	k64a := asm("wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", "TAIL11112222333344445555")
	k64b := asm("zKbmrYVuoGFNJ/L8NEOH/cQySgjDZOTHERSECRET", "KEEP66667777888899990000")

	saltOf := func(t *testing.T, e env) []byte {
		t.Helper()
		var salt []byte
		e.fx.QueryRow(t, `SELECT salt FROM secret_scan_setting WHERE workspace_id = $1`, e.workspaceID).Scan(&salt)
		return salt
	}
	statusByID := func(t *testing.T, e env, findingID string) string {
		t.Helper()
		var status string
		e.fx.QueryRow(t, `SELECT status FROM secret_finding WHERE id = $1`, findingID).Scan(&status)
		return status
	}

	t.Run("manual redact replaces full value and leaves unselected secrets untouched", func(t *testing.T) {
		e := newEnv(t)
		body := "AWS_SECRET_ACCESS_KEY=" + k64a + " AWS_SECRET_ACCESS_KEY=" + k64b + " " + githubToken
		c := e.comment(t, e.authorID, body)
		e.fx.Insert(t, "inbox_item", testutil.Cols{
			"workspace_id": e.workspaceID, "recipient_type": "member", "recipient_id": e.ownerID,
			"type": "new_comment", "issue_id": e.issueID, "title": "New comment",
			"body": body, "details": fmt.Sprintf(`{"comment_id":"%s"}`, c.ID),
		})

		salt := saltOf(t, e)
		fullFPa := fingerprint(salt, redact.Match{Rule: redact.RuleAWSSecretKey, Value: k64a})
		legacyFPa := fingerprint(salt, redact.Match{Rule: redact.RuleAWSSecretKey, Value: k64a[:40]})

		findings := e.issueFindings(t, e.authorID)
		if len(findings) != 3 {
			t.Fatalf("findings = %+v, want 3", findings)
		}
		var targetID string
		var otherIDs []string
		for _, f := range findings {
			if f.Fingerprint == fullFPa {
				targetID = f.ID
			} else {
				otherIDs = append(otherIDs, f.ID)
			}
		}
		if targetID == "" || len(otherIDs) != 2 {
			t.Fatalf("expected new finding to use full fingerprint %q; got %+v", fullFPa, findings)
		}

		// Simulate a finding recorded before the rule widened past 40 chars.
		e.fx.Exec(t, `UPDATE secret_finding SET fingerprint = $1 WHERE id = $2`, legacyFPa, targetID)

		testutil.Call(t, testService.Redact, e.request(e.authorID, http.MethodPost, "/api/secret-scan/findings/redact",
			map[string]any{"finding_ids": []string{targetID}})).Want(http.StatusOK)

		want := "AWS_SECRET_ACCESS_KEY=[REDACTED AWS SECRET] AWS_SECRET_ACCESS_KEY=" + k64b + " " + githubToken
		if got := e.content(t, c.ID); got != want {
			t.Fatalf("comment = %q, want %q", got, want)
		}
		var inboxBody string
		e.fx.QueryRow(t, `SELECT body FROM inbox_item WHERE details->>'comment_id' = $1`, c.ID).Scan(&inboxBody)
		if inboxBody != want {
			t.Fatalf("inbox body = %q, want %q", inboxBody, want)
		}
		if got := statusByID(t, e, targetID); got != StatusRedacted {
			t.Fatalf("target finding status = %q, want %q", got, StatusRedacted)
		}
		for _, id := range otherIDs {
			if got := statusByID(t, e, id); got != StatusOpen {
				t.Fatalf("unselected finding %s status = %q, want %q", id, got, StatusOpen)
			}
		}
	})

	t.Run("editing out older finding cleans notification copies and keeps other secrets", func(t *testing.T) {
		e := newEnv(t)
		body := "AWS_SECRET_ACCESS_KEY=" + k64a + " " + githubToken
		c := e.comment(t, e.authorID, body)
		e.fx.Insert(t, "inbox_item", testutil.Cols{
			"workspace_id": e.workspaceID, "recipient_type": "member", "recipient_id": e.ownerID,
			"type": "new_comment", "issue_id": e.issueID, "title": "New comment",
			"body": body, "details": fmt.Sprintf(`{"comment_id":"%s"}`, c.ID),
		})

		salt := saltOf(t, e)
		fullFPa := fingerprint(salt, redact.Match{Rule: redact.RuleAWSSecretKey, Value: k64a})
		legacyFPa := fingerprint(salt, redact.Match{Rule: redact.RuleAWSSecretKey, Value: k64a[:40]})

		var awsFindingID, ghFindingID string
		for _, f := range e.issueFindings(t, e.authorID) {
			switch f.Fingerprint {
			case fullFPa:
				awsFindingID = f.ID
			default:
				ghFindingID = f.ID
			}
		}
		if awsFindingID == "" || ghFindingID == "" {
			t.Fatalf("expected aws + github findings, got aws=%q gh=%q", awsFindingID, ghFindingID)
		}
		e.fx.Exec(t, `UPDATE secret_finding SET fingerprint = $1 WHERE id = $2`, legacyFPa, awsFindingID)

		e.edit(t, e.authorID, c.ID, "rotated aws key, still using "+githubToken)

		var inboxBody string
		e.fx.QueryRow(t, `SELECT body FROM inbox_item WHERE details->>'comment_id' = $1`, c.ID).Scan(&inboxBody)
		wantInbox := "AWS_SECRET_ACCESS_KEY=[REDACTED AWS SECRET] " + githubToken
		if inboxBody != wantInbox {
			t.Fatalf("inbox body after edit = %q, want %q", inboxBody, wantInbox)
		}
		if got := statusByID(t, e, awsFindingID); got != StatusResolved {
			t.Fatalf("aws finding status after edit = %q, want %q", got, StatusResolved)
		}
		if got := statusByID(t, e, ghFindingID); got != StatusOpen {
			t.Fatalf("github finding status after edit = %q, want %q", got, StatusOpen)
		}
	})

	t.Run("editing comment while keeping the same long key resolves older finding and leaves new one open", func(t *testing.T) {
		e := newEnv(t)
		c := e.comment(t, e.authorID, "before AWS_SECRET_ACCESS_KEY="+k64a)

		salt := saltOf(t, e)
		fullFPa := fingerprint(salt, redact.Match{Rule: redact.RuleAWSSecretKey, Value: k64a})
		legacyFPa := fingerprint(salt, redact.Match{Rule: redact.RuleAWSSecretKey, Value: k64a[:40]})

		findings := e.issueFindings(t, e.authorID)
		if len(findings) != 1 || findings[0].Fingerprint != fullFPa {
			t.Fatalf("initial findings = %+v, want single full finding %q", findings, fullFPa)
		}
		legacyID := findings[0].ID
		e.fx.Exec(t, `UPDATE secret_finding SET fingerprint = $1 WHERE id = $2`, legacyFPa, legacyID)

		e.edit(t, e.authorID, c.ID, "after AWS_SECRET_ACCESS_KEY="+k64a)

		if got := statusByID(t, e, legacyID); got != StatusResolved {
			t.Fatalf("legacy finding status after edit = %q, want %q", got, StatusResolved)
		}
		after := e.issueFindings(t, e.authorID)
		if len(after) != 1 || after[0].Fingerprint != fullFPa || after[0].ID == legacyID {
			t.Fatalf("open findings after edit = %+v, want only new full finding %q", after, fullFPa)
		}
		if got := statusByID(t, e, after[0].ID); got != StatusOpen {
			t.Fatalf("new finding status after edit = %q, want %q", got, StatusOpen)
		}
	})
}
