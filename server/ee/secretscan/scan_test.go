package secretscan

import (
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/redact"
)

func TestStripByFingerprintsLegacyAWSSecretKey(t *testing.T) {
	t.Parallel()
	salt := []byte("0123456789abcdef0123456789abcdef")
	k64a := strings.Join([]string{"wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", "TAIL11112222333344445555"}, "")
	k64aSamePrefix := strings.Join([]string{"wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", "DIFF99998888777766665555"}, "")
	k64b := strings.Join([]string{"zKbmrYVuoGFNJ/L8NEOH/cQySgjDZOTHERSECRET", "KEEP66667777888899990000"}, "")
	ghTok := strings.Join([]string{"ghp_", "7Hq2LmZx9VbR4tKp1sWcY8nDf3GjU6aE0oQi"}, "")

	// New findings hash the full key, so keys sharing a 40-char prefix stay distinct.
	fA := findingsOf(salt, redact.Find("AWS_SECRET_ACCESS_KEY="+k64a))
	fSamePrefix := findingsOf(salt, redact.Find("AWS_SECRET_ACCESS_KEY="+k64aSamePrefix))
	legacyFP := fingerprint(salt, redact.Match{Rule: redact.RuleAWSSecretKey, Value: k64a[:40]})
	if len(fA) != 1 || len(fSamePrefix) != 1 {
		t.Fatalf("findings = %+v / %+v, want 1 each", fA, fSamePrefix)
	}
	if fA[0].fingerprint == legacyFP || fA[0].fingerprint == fSamePrefix[0].fingerprint {
		t.Fatalf("new finding did not hash full value: full=%q samePrefix=%q legacy=%q", fA[0].fingerprint, fSamePrefix[0].fingerprint, legacyFP)
	}

	// Stripping by the legacy 40-char fingerprint masks the full >40-char key
	// while leaving unselected secrets in the same text untouched.
	body := "AWS_SECRET_ACCESS_KEY=" + k64a + " AWS_SECRET_ACCESS_KEY=" + k64b + " " + ghTok
	got := stripByFingerprints(salt, map[string]bool{legacyFP: true})(body, 0)
	want := "AWS_SECRET_ACCESS_KEY=[REDACTED AWS SECRET] AWS_SECRET_ACCESS_KEY=" + k64b + " " + ghTok
	if got != want {
		t.Fatalf("stripByFingerprints(legacy) = %q, want %q", got, want)
	}
	if strings.Contains(got, k64a[:40]) || strings.Contains(got, k64a[40:]) {
		t.Fatalf("legacy strip left part of k64a: %q", got)
	}

	// Stripping by the full fingerprint continues to match only that key.
	gotFull := stripByFingerprints(salt, map[string]bool{fA[0].fingerprint: true})(body, 0)
	if gotFull != want {
		t.Fatalf("stripByFingerprints(full) = %q, want %q", gotFull, want)
	}
}
