package util

import "testing"

func TestWorktreeSharedValidation(t *testing.T) {
	for _, bad := range []string{"", "/tmp", "../foo", "a/./b", "a//b", "A/.Git/hooks", `D:\x`, `\\host\share`, ".git./config", "a:ads", "a\x00b", "a\tb", "CON", "x/aux.txt", "%PATH%", "a & b", "foo*"} {
		if _, err := (&WorktreeShared{Paths: []string{bad}}).Normalize(); err == nil {
			t.Errorf("accepted path %q", bad)
		}
	}
	for _, policy := range []WorktreeShared{
		{Paths: []string{"web", "web/deps"}}, {Paths: []string{"deps"}, TTL: "-1h"}, {Paths: []string{"deps"}, TTL: "invalid"}, {Paths: []string{"deps"}, CopyBudget: &SharedCopyBudget{MaxEntries: -1}},
	} {
		if _, err := policy.Normalize(); err == nil {
			t.Errorf("accepted policy %+v", policy)
		}
	}
}
