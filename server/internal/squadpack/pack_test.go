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

func TestSanitizeText_ScrubsEmailsUUIDsSecretsAndURLCredentials(t *testing.T) {
	const (
		wsID      = "11111111-1111-4111-8111-111111111111"
		sqID      = "22222222-2222-4222-8222-222222222222"
		agentID   = "33333333-3333-4333-8333-333333333333"
		humanID   = "44444444-4444-4444-8444-444444444444"
		otherUUID = "55555555-5555-4555-8555-555555555555"
		runtimeID = "66666666-6666-4666-8666-666666666666"
	)
	ctx := SanitizeContext{
		WorkspaceID: wsID,
		SquadID:     sqID,
		SquadName:   "JSquad",
		AgentHandles: map[string]string{
			agentID: "lambda",
		},
		HumanHandles: map[string]string{
			humanID: "decision-maker",
		},
		MemberEmails: map[string]string{
			"owner@localhost":        "decision-maker",
			"teammate@internal.corp": "",
		},
		RuntimeIDs: map[string]struct{}{
			runtimeID: {},
		},
		KnownIDs: map[string]struct{}{
			wsID:      {},
			sqID:      {},
			agentID:   {},
			humanID:   {},
			otherUUID: {},
			runtimeID: {},
		},
	}

	raw := strings.Join([]string{
		"Workspace " + wsID + " squad " + sqID + " agent " + agentID + " runtime " + runtimeID + " other " + otherUUID + ".",
		"Contact owner@localhost or teammate@internal.corp or external@example.org.",
		"Clone git@github.com:multica-ai/multica.git or browse https://github.com/multica-ai/multica.",
		"Bad creds: https://user:secretpass@github.com/org/repo and https://api.example.com/hook?token=tok123&mode=fast#access_token=frag999.",
		"Token ghp_1234567890abcdefghijklmnopqrstuvwxyzABCD and escaped ghp\\_abcdefghijklmnopqrstuvwxyz1234567890ABCD.",
		"Plaintext creds: DB_PASSWORD=plain-db-secret-987 and password: plain-yaml-secret-654 and `API_KEY=\"plain-quoted-321\"`.",
		"JWT Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjMifQ.sig_val_1234567890.",
		`Safe code example: token = os.environ["API_TOKEN"] and password: ${DB_PASSWORD}`,
		"Link [@Owner](mention://member/" + humanID + ") and [/review](slash://skill/" + otherUUID + ").",
	}, "\n")

	out := SanitizeText(raw, ctx)

	for _, forbidden := range []string{
		wsID,
		sqID,
		agentID,
		humanID,
		otherUUID,
		runtimeID,
		"owner@localhost",
		"teammate@internal.corp",
		"external@example.org",
		"secretpass",
		"tok123",
		"frag999",
		"ghp_1234567890",
		"ghp\\_abcdefghij",
		"abcdefghijklmnopqrstuvwxyz1234567890ABCD",
		"plain-db-secret-987",
		"plain-yaml-secret-654",
		"plain-quoted-321",
		"eyJhbGciOiJIUzI1NiJ9",
		"mention://",
		"slash://",
	} {
		if strings.Contains(out, forbidden) {
			t.Errorf("SanitizeText leaked %q:\n%s", forbidden, out)
		}
	}

	for _, keep := range []string{
		"<workspace-id>",
		"<squad-id>",
		"<runtime-id>",
		"@lambda",
		"@decision-maker",
		"<redacted-id>",
		"[REDACTED_EMAIL]",
		"DB_PASSWORD=[REDACTED CREDENTIAL]",
		"password: [REDACTED CREDENTIAL]",
		"`API_KEY=\"[REDACTED CREDENTIAL]\"`",
		"git@github.com:multica-ai/multica.git",
		"https://github.com/multica-ai/multica",
		`token = os.environ["API_TOKEN"]`,
		"password: ${DB_PASSWORD}",
		"$review",
	} {
		if !strings.Contains(out, keep) {
			t.Errorf("SanitizeText missing expected token %q:\n%s", keep, out)
		}
	}
}

func TestInspectUnsafeFileContent_PreservesSafeScriptsAndBlocksSecrets(t *testing.T) {
	const (
		wsID      = "11111111-1111-4111-8111-111111111111"
		runtimeID = "66666666-6666-4666-8666-666666666666"
	)
	ctx := SanitizeContext{
		WorkspaceID: wsID,
		MemberEmails: map[string]string{
			"dev@localhost": "",
		},
		RuntimeIDs: map[string]struct{}{
			runtimeID: {},
		},
		KnownIDs: map[string]struct{}{
			wsID:      {},
			runtimeID: {},
		},
	}

	if !IsProseFilePath("references/guide.md") || !IsProseFilePath("notes.txt") {
		t.Fatalf("expected .md and .txt to be classified as prose files")
	}
	if IsProseFilePath("scripts/run.py") || IsProseFilePath("scripts/deploy.sh") || IsProseFilePath("config.json") {
		t.Fatalf("expected code/config files to NOT be classified as prose files")
	}

	safeScript := "import os\n\ntoken = os.environ[\"API_TOKEN\"]\npassword = os.getenv(\"DB_PASSWORD\", \"\")\napi_key = process.env.API_KEY if False else \"\"\nprint(bool(token and password and api_key))\n"
	if reason, unsafe := InspectUnsafeFileContent(safeScript, ctx); unsafe {
		t.Fatalf("expected safe python script to pass untouched, got unsafe reason: %q", reason)
	}
	safeConfig := "database:\n  host: localhost\n  password: ${DB_PASSWORD}\n  api_key: \"\"\n"
	if reason, unsafe := InspectUnsafeFileContent(safeConfig, ctx); unsafe {
		t.Fatalf("expected safe config.yaml using env var ref to pass untouched, got unsafe reason: %q", reason)
	}

	unsafeCases := []struct {
		name    string
		content string
	}{
		{"raw github token", `token = "ghp_1234567890abcdefghijklmnopqrstuvwxyzABCD"`},
		{"escaped github token", `token = "ghp\_1234567890abcdefghijklmnopqrstuvwxyzABCD"`},
		{"yaml plaintext password", "database:\n  password: super-secret-yaml-pass\n"},
		{"env plaintext db password", "DB_PASSWORD=super-secret-env-pass\n"},
		{"script quoted password literal", `password = "super-secret-script-pass"`},
		{"bound runtime uuid", `RUNTIME_ID = "` + runtimeID + `"`},
		{"workspace uuid", `WS_ID = "` + wsID + `"`},
		{"member email", `OWNER = "dev@localhost"`},
		{"credential url", `URL = "https://user:pass@internal.example/hook?token=abc"`},
		{"internal mention", `DOC = "[@Owner](mention://member/44444444-4444-4444-8444-444444444444)"`},
	}
	for _, tc := range unsafeCases {
		if _, unsafe := InspectUnsafeFileContent(tc.content, ctx); !unsafe {
			t.Errorf("expected case %q to be blocked as unsafe", tc.name)
		}
	}
}

func TestValidateExternalSkillURL_RejectsCredentialsAndQuery(t *testing.T) {
	valid := []string{
		"https://github.com/anthropics/skills/tree/main/skills/skill-creator",
		"https://skills.sh/owner/repo/skill",
		"https://clawhub.ai/owner/skill",
	}
	for _, u := range valid {
		if _, err := ValidateExternalSkillURL(u); err != nil {
			t.Errorf("expected %q valid, got error: %v", u, err)
		}
	}

	invalid := []string{
		"",
		"https://ghp_1234567890abcdefghijklmnopqrstuvwxyzABCD@github.com/org/repo",
		"https://user:pass@github.com/org/repo",
		"https://github.com/org/repo?token=secret123",
		"https://github.com/org/repo#token=secret123",
		"ftp://github.com/org/repo",
	}
	for _, u := range invalid {
		if _, err := ValidateExternalSkillURL(u); err == nil {
			t.Errorf("expected %q to be rejected", u)
		}
	}

	// RenderFiles must also fail closed when a member carries an unsafe URL.
	_, err := RenderFiles(Blueprint{
		Name: "Unsafe",
		Members: []Member{
			{
				Kind:   "agent",
				Handle: "lead",
				Name:   "Lead",
				Leader: true,
				Skills: []string{"https://github.com/org/repo?token=secret"},
			},
		},
	})
	if err == nil {
		t.Fatalf("expected RenderFiles to reject credential-bearing external skill URL")
	}
}

func TestUnpackZipToDir_RejectsNonEmptySquadDir(t *testing.T) {
	twoMembersZip, err := PackZip(Blueprint{
		Name:        "JSquad",
		HandoffMode: "direct",
		Members: []Member{
			{Kind: "agent", Handle: "xeon", Name: "Xeon", Leader: true, Instructions: "Lead."},
			{Kind: "agent", Handle: "lambda", Name: "Lambda", Instructions: "Build."},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	oneMemberZip, err := PackZip(Blueprint{
		Name:        "JSquad",
		HandoffMode: "direct",
		Members: []Member{
			{Kind: "agent", Handle: "xeon", Name: "Xeon", Leader: true, Instructions: "Lead only."},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	outDir := t.TempDir()
	if err := UnpackZipToDir(twoMembersZip, outDir); err != nil {
		t.Fatalf("first UnpackZipToDir failed: %v", err)
	}
	userNote := filepath.Join(outDir, "jsquad", "README-user.md")
	if err := os.WriteFile(userNote, []byte("keep me"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Re-exporting into the same non-empty target directory must fail and preserve existing files.
	if err := UnpackZipToDir(oneMemberZip, outDir); err == nil {
		t.Fatalf("expected second UnpackZipToDir into non-empty squad dir to fail")
	}
	if _, err := os.Stat(filepath.Join(outDir, "jsquad", "agents", "lambda.md")); err != nil {
		t.Fatalf("existing files should be untouched on refused export: %v", err)
	}
	if data, err := os.ReadFile(userNote); err != nil || string(data) != "keep me" {
		t.Fatalf("user file should be preserved on refused export")
	}

	// Exporting into a fresh empty directory succeeds with only the single member.
	freshDir := t.TempDir()
	if err := UnpackZipToDir(oneMemberZip, freshDir); err != nil {
		t.Fatalf("UnpackZipToDir into empty dir failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(freshDir, "jsquad", "agents", "lambda.md")); !os.IsNotExist(err) {
		t.Fatalf("fresh export should not contain excluded member lambda.md")
	}
}
