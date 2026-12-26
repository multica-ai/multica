package replyaction

import (
	"strings"
	"testing"
)

func TestNormalizeValid(t *testing.T) {
	id := "0196a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"
	out, err := Normalize([]Action{
		{Type: TypeSetStatus, Status: " done "},
		{Type: TypeMarkDuplicate, DuplicateOfIssueID: id, DuplicateOfIdentifier: "SPOOF-999"},
		{Type: TypeResolveThread},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(out) != 3 {
		t.Fatalf("got %d actions, want 3", len(out))
	}
	if out[0].Status != "done" {
		t.Fatalf("status = %q, want done", out[0].Status)
	}
	if out[1].DuplicateOfIdentifier != "" {
		t.Fatalf("expected client-supplied identifier to be stripped, got %q", out[1].DuplicateOfIdentifier)
	}
}

func TestNormalizeAssignAndPriority(t *testing.T) {
	uid := "0196a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"
	out, err := Normalize([]Action{
		{Type: TypeAssign, AssigneeType: "member", AssigneeID: uid},
		{Type: TypeAssign}, // unassign
		{Type: TypeSetPriority, Priority: "HIGH"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out[2].Priority != "high" {
		t.Fatalf("priority = %q, want high", out[2].Priority)
	}
}

func TestNormalizeRejectsInvalid(t *testing.T) {
	uid := "0196a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"
	cases := []struct {
		name    string
		actions []Action
		wantErr string
	}{
		{"empty", nil, "at least one action"},
		{"too_many", []Action{
			{Type: TypeSetStatus, Status: "done"},
			{Type: TypeSetStatus, Status: "cancelled"},
			{Type: TypeSetPriority, Priority: "high"},
			{Type: TypeResolveThread},
		}, "at most 3"},
		{"unknown_type", []Action{{Type: "delete_issue"}}, "unsupported action"},
		{"missing_status", []Action{{Type: TypeSetStatus}}, "status is required"},
		{"stray_field_status", []Action{{Type: TypeSetStatus, Status: "done", Priority: "high"}}, "unexpected fields"},
		{"bad_dup_uuid", []Action{{Type: TypeMarkDuplicate, DuplicateOfIssueID: "MUL-1"}}, "valid UUID"},
		{"half_assign", []Action{{Type: TypeAssign, AssigneeType: "member"}}, "both be set or both empty"},
		{"bad_assign_type", []Action{{Type: TypeAssign, AssigneeType: "bot", AssigneeID: uid}}, "must be member, agent, or squad"},
		{"bad_priority", []Action{{Type: TypeSetPriority, Priority: "critical"}}, "must be one of"},
		{"duplicate_action", []Action{
			{Type: TypeSetStatus, Status: "done"},
			{Type: TypeSetStatus, Status: "done"},
		}, "duplicate action"},
		{"stray_resolve_field", []Action{{Type: TypeResolveThread, Status: "done"}}, "unexpected fields"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Normalize(tc.actions)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want substring %q", err, tc.wantErr)
			}
		})
	}
}
