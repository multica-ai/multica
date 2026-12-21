package squadpack

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestRenderAndPackZip_DeterministicOpenStandard(t *testing.T) {
	bp := Blueprint{
		Name:        "JSquad",
		Description: "Plan -> Build -> Review -> Merge squad",
		HandoffMode: "direct",
		Avatar:      "emoji:⚡",
		Instructions: SanitizeInstructions(
			"Coordinate with [@Xeon](mention://agent/agent-xeon), [@Lambda](mention://agent/agent-lambda), "+
				"[@Jiayuan](mention://member/user-jiayuan), [@OtherHuman](mention://member/user-other), "+
				"[Runbook](mention://doc/doc-123), [MUL-42](mention://issue/iss-42), and [$pr-review](slash://skill/sk-1).",
			SanitizeContext{
				SquadID:   "sq-1",
				SquadName: "JSquad",
				AgentHandles: map[string]string{
					"agent-xeon":   "xeon",
					"agent-lambda": "lambda",
				},
				HumanHandles: map[string]string{
					"user-jiayuan": "decision-maker",
				},
			},
		),
		Members: []Member{
			{
				Kind:         "agent",
				Handle:       "xeon",
				Role:         "Squad Leader",
				Leader:       true,
				Name:         "Xeon",
				Description:  "Orchestrates work",
				Avatar:       "https://private.example.com/avatar.png", // must be stripped
				Instructions: "Dispatch tasks to @lambda.",
			},
			{
				Kind:         "agent",
				Handle:       "lambda",
				Role:         "Principal Engineer",
				Name:         "Lambda",
				Description:  "Builds and reviews",
				Avatar:       "emoji:🚀",
				Instructions: "Follow skills and ship clean code.",
				ConversationStarters: []ConversationStarter{
					{Label: "Review PR", Prompt: "Review the latest PR"},
				},
				Skills: []string{
					"./skills/safe-change-guardrails",
					"https://github.com/benjitaylor/skills/tree/main/skills/stageshow",
				},
			},
			{
				Kind:   "human",
				Handle: "decision-maker",
				Role:   "Decision Maker",
			},
		},
		Skills: []BundledSkill{
			{
				Slug:        "safe-change-guardrails",
				Name:        "safe-change-guardrails",
				Description: "Production safety checklist",
				Content:     "# Guardrails\n\nCheck migrations carefully.",
				Files: []SkillFile{
					{Path: "references/checklist.md", Content: "- Verify rollbacks\n"},
					{Path: "SKILL.md", Content: "duplicate must be skipped"},
					{Path: "../escape.txt", Content: "unsafe path must be skipped"},
					{Path: "bin/raw.dat", Content: "bad\x00binary"},
				},
			},
		},
	}

	z1, err := PackZip(bp)
	if err != nil {
		t.Fatalf("PackZip failed: %v", err)
	}
	z2, err := PackZip(bp)
	if err != nil {
		t.Fatalf("second PackZip failed: %v", err)
	}
	if !bytes.Equal(z1, z2) {
		t.Fatalf("PackZip output is not deterministic")
	}

	dir := t.TempDir()
	if err := UnpackZipToDir(z1, dir); err != nil {
		t.Fatalf("UnpackZipToDir failed: %v", err)
	}

	squadRaw, err := os.ReadFile(filepath.Join(dir, "jsquad", "SQUAD.md"))
	if err != nil {
		t.Fatalf("read SQUAD.md: %v", err)
	}
	squadText := string(squadRaw)

	// Verify zero workspace UUIDs or private human names leaked.
	for _, forbidden := range []string{"agent-xeon", "agent-lambda", "user-jiayuan", "user-other", "OtherHuman", "doc-123", "iss-42", "sk-1", "mention://", "slash://"} {
		if strings.Contains(squadText, forbidden) {
			t.Errorf("SQUAD.md leaked %q:\n%s", forbidden, squadText)
		}
	}
	// Verify portable rewrites.
	for _, want := range []string{"@xeon", "@lambda", "@decision-maker", "@member", "Runbook", "MUL-42", "$pr-review"} {
		if !strings.Contains(squadText, want) {
			t.Errorf("SQUAD.md missing expected portable token %q:\n%s", want, squadText)
		}
	}

	// Verify SQUAD.md YAML frontmatter parses cleanly.
	parts := strings.SplitN(squadText, "---\n", 3)
	if len(parts) < 3 {
		t.Fatalf("expected YAML frontmatter in SQUAD.md:\n%s", squadText)
	}
	var fm squadFrontmatter
	if err := yaml.Unmarshal([]byte(parts[1]), &fm); err != nil {
		t.Fatalf("parse SQUAD.md frontmatter: %v", err)
	}
	if fm.Name != "JSquad" || fm.Mode != "direct" || fm.Avatar != "emoji:⚡" || len(fm.Members) != 3 {
		t.Fatalf("unexpected SQUAD.md frontmatter: %+v", fm)
	}
	if !fm.Members[0].Leader || fm.Members[0].Agent != "./agents/xeon.md" || fm.Members[2].Human != "decision-maker" {
		t.Fatalf("unexpected members manifest: %+v", fm.Members)
	}

	// Verify agent files: non-emoji URL stripped, emoji preserved, skills listed.
	xeonRaw, err := os.ReadFile(filepath.Join(dir, "jsquad", "agents", "xeon.md"))
	if err != nil {
		t.Fatalf("read xeon.md: %v", err)
	}
	if strings.Contains(string(xeonRaw), "private.example.com") {
		t.Fatalf("xeon.md leaked non-emoji avatar URL:\n%s", string(xeonRaw))
	}

	lambdaRaw, err := os.ReadFile(filepath.Join(dir, "jsquad", "agents", "lambda.md"))
	if err != nil {
		t.Fatalf("read lambda.md: %v", err)
	}
	lambdaParts := strings.SplitN(string(lambdaRaw), "---\n", 3)
	if len(lambdaParts) < 3 {
		t.Fatalf("expected frontmatter in lambda.md:\n%s", string(lambdaRaw))
	}
	var afm agentFrontmatter
	if err := yaml.Unmarshal([]byte(lambdaParts[1]), &afm); err != nil {
		t.Fatalf("parse lambda.md frontmatter: %v", err)
	}
	if afm.Avatar != "emoji:🚀" ||
		len(afm.Skills) != 2 ||
		afm.Skills[0] != "./skills/safe-change-guardrails" ||
		afm.Skills[1] != "https://github.com/benjitaylor/skills/tree/main/skills/stageshow" ||
		len(afm.ConversationStarters) != 1 {
		t.Fatalf("unexpected lambda.md frontmatter: %+v", afm)
	}

	// Verify bundled skill has synthesized frontmatter + safe supporting file only.
	skillRaw, err := os.ReadFile(filepath.Join(dir, "jsquad", "skills", "safe-change-guardrails", "SKILL.md"))
	if err != nil {
		t.Fatalf("read bundled SKILL.md: %v", err)
	}
	if !strings.HasPrefix(string(skillRaw), "---\nname: safe-change-guardrails\n") {
		t.Fatalf("bundled SKILL.md missing frontmatter:\n%s", string(skillRaw))
	}
	if _, err := os.Stat(filepath.Join(dir, "jsquad", "skills", "safe-change-guardrails", "references", "checklist.md")); err != nil {
		t.Fatalf("expected supporting file checklist.md: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "jsquad", "skills", "safe-change-guardrails", "bin", "raw.dat")); err == nil {
		t.Fatalf("binary supporting file should have been skipped")
	}
}

func TestUnpackZipToDir_RejectsZipSlip(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	fw, err := zw.Create("../evil.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write([]byte("pwned"))
	_ = zw.Close()

	dir := t.TempDir()
	if err := UnpackZipToDir(buf.Bytes(), dir); err == nil {
		t.Fatalf("expected zip-slip archive to be rejected")
	}
}

func TestAllocateSlug_Deduplicates(t *testing.T) {
	used := map[string]struct{}{}
	a := AllocateSlug(used, "Principal Engineer", "member")
	b := AllocateSlug(used, "Principal Engineer", "member")
	c := AllocateSlug(used, "中文名称", "agent")
	d := AllocateSlug(used, "中文名称", "agent")
	if a != "principal-engineer" || b != "principal-engineer-2" || c != "agent" || d != "agent-2" {
		t.Fatalf("unexpected slugs: %q, %q, %q, %q", a, b, c, d)
	}
}
