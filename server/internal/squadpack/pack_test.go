package squadpack

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/multica-ai/multica/server/internal/skill"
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

func TestSanitizeInstructions_RewritesInternalLinksAndPreservesUserText(t *testing.T) {
	const (
		sqID    = "22222222-2222-4222-8222-222222222222"
		agentID = "33333333-3333-4333-8333-333333333333"
		humanID = "44444444-4444-4444-8444-444444444444"
		otherID = "55555555-5555-4555-8555-555555555555"
	)
	ctx := SanitizeContext{
		SquadID:   sqID,
		SquadName: "JSquad",
		AgentHandles: map[string]string{
			agentID: "lambda",
		},
		HumanHandles: map[string]string{
			humanID: "decision-maker",
		},
	}

	raw := strings.Join([]string{
		"Route PRs to [@Lambda](mention://agent/" + agentID + "), ask [@Owner](mention://member/" + humanID + "), and ignore [@Other](mention://member/" + otherID + ").",
		"Squad link: [@JSquad](mention://squad/" + sqID + ") · Skill: [/review](slash://skill/" + otherID + ").",
		`Code snippet: token = os.environ["API_TOKEN"]`,
	}, "\n")

	out := SanitizeInstructions(raw, ctx)

	for _, forbidden := range []string{
		"mention://",
		"slash://",
		agentID,
		humanID,
		sqID,
		otherID,
		"@Other",
	} {
		if strings.Contains(out, forbidden) {
			t.Errorf("SanitizeInstructions leaked internal link token %q:\n%s", forbidden, out)
		}
	}

	for _, keep := range []string{
		"@lambda",
		"@decision-maker",
		"@member",
		"JSquad",
		"$review",
		`token = os.environ["API_TOKEN"]`,
	} {
		if !strings.Contains(out, keep) {
			t.Errorf("SanitizeInstructions missing expected token %q:\n%s", keep, out)
		}
	}

	if !IsProseFilePath("references/guide.md") || !IsProseFilePath("notes.txt") {
		t.Fatalf("expected .md and .txt to be classified as prose files")
	}
	if IsProseFilePath("scripts/run.py") || IsProseFilePath("config.yaml") {
		t.Fatalf("expected script and config files to stay verbatim")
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

func TestRenderFiles_PreservesNamelessSkillFrontmatter(t *testing.T) {
	t.Parallel()

	renderSkill := func(sk BundledSkill) (string, map[string]any, string) {
		t.Helper()
		entries, err := RenderFiles(Blueprint{Name: "TestSquad", Skills: []BundledSkill{sk}})
		if err != nil {
			t.Fatalf("RenderFiles failed: %v", err)
		}
		for _, e := range entries {
			if strings.HasSuffix(e.Path, "/SKILL.md") {
				parts, ok := splitSkillFrontmatter(e.Content)
				var fm map[string]any
				if !ok || yaml.Unmarshal([]byte(parts.fmRaw), &fm) != nil {
					t.Fatalf("invalid frontmatter:\n%q", e.Content)
				}
				var body string
				if nl := strings.IndexByte(parts.closeAndBody, '\n'); nl >= 0 {
					body = parts.closeAndBody[nl+1:]
				}
				return e.Content, fm, body
			}
		}
		t.Fatalf("SKILL.md not found")
		return "", nil, ""
	}

	t.Run("exact byte-for-byte preservation", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			label    string
			name     string
			desc     string
			content  string
			want     string
			wantDesc string
			wantTail string
		}{
			{
				label:    "indented code block body and comments untouched",
				name:     "Deploy: Prod",
				desc:     "Fallback",
				content:  "---\n# keep comment\ndescription: Keep existing\ndisable-model-invocation: true\nallowed-tools:\n  - Read\n  - Grep\nuser-invocable: false\n---\n\n    code line\n    second\n\n---\n\nMore\n",
				want:     "---\nname: 'Deploy: Prod'\n# keep comment\ndescription: Keep existing\ndisable-model-invocation: true\nallowed-tools:\n  - Read\n  - Grep\nuser-invocable: false\n---\n\n    code line\n    second\n\n---\n\nMore\n",
				wantDesc: "Keep existing",
			},
			{
				label:    "tail literal keep chomping preserved on fast path",
				name:     "tail-fast",
				desc:     "",
				content:  "---\ndisable-model-invocation: true\ntail: |+\n  line\n\n\n---\n\n    code line\n    second\n",
				want:     "---\nname: tail-fast\ndisable-model-invocation: true\ntail: |+\n  line\n\n\n---\n\n    code line\n    second\n",
				wantTail: "line\n\n\n",
			},
			{
				label:    "tail literal keep chomping preserved on node rewrite",
				name:     "tail-rewrite",
				desc:     "",
				content:  "---\nname: \"\"\ndisable-model-invocation: true\ntail: |+\n  line\n\n\n---\n\n    code line\n    second\n",
				want:     "---\nname: tail-rewrite\ndisable-model-invocation: true\ntail: |+\n  line\n\n\n---\n\n    code line\n    second\n",
				wantTail: "line\n\n\n",
			},
			{
				label:    "CRLF fast path preserves CRLF and indented body",
				name:     "crlf-fast",
				desc:     "Filled desc",
				content:  "---\r\ndisable-model-invocation: true\r\ntail: |+\r\n  line\r\n\r\n\r\n---\r\n\r\n    code line\r\n    second\r\n",
				want:     "---\r\nname: crlf-fast\r\ndescription: Filled desc\r\ndisable-model-invocation: true\r\ntail: |+\r\n  line\r\n\r\n\r\n---\r\n\r\n    code line\r\n    second\r\n",
				wantDesc: "Filled desc",
				wantTail: "line\n\n\n",
			},
			{
				label:    "CRLF node rewrite preserves CRLF and adds CRLF at EOF",
				name:     "null-name",
				desc:     "Filled desc",
				content:  "---\r\nname: null\r\ndisable-model-invocation: true\r\n---\r\n# Body",
				want:     "---\r\ndescription: Filled desc\r\nname: null-name\r\ndisable-model-invocation: true\r\n---\r\n# Body\r\n",
				wantDesc: "Filled desc",
			},
			{
				label:    "CRLF node rewrite preserves tail keep chomping and indented body",
				name:     "crlf-rewrite",
				desc:     "",
				content:  "---\r\nname: \"\"\r\ndisable-model-invocation: true\r\ntail: |+\r\n  line\r\n\r\n\r\n---\r\n\r\n    code line\r\n    second\r\n",
				want:     "---\r\nname: crlf-rewrite\r\ndisable-model-invocation: true\r\ntail: |+\r\n  line\r\n\r\n\r\n---\r\n\r\n    code line\r\n    second\r\n",
				wantTail: "line\n\n\n",
			},
			{
				label:    "quoted empty EOF preserves closing delimiter and appends LF",
				name:     "eof-skill",
				desc:     "Filled at EOF",
				content:  "---\n\"name\": \"\"\ndescription:\ndisable-model-invocation: true\n---",
				want:     "---\n\"name\": eof-skill\ndescription: Filled at EOF\ndisable-model-invocation: true\n---\n",
				wantDesc: "Filled at EOF",
			},
			{
				label:   "trailing-space close and body horizontal rule preserved verbatim",
				name:    "trail-skill",
				desc:    "",
				content: "---\ndisable-model-invocation: true\n--- \n\n    code line\n\n---\n\nPart 2\n",
				want:    "---\nname: trail-skill\ndisable-model-invocation: true\n--- \n\n    code line\n\n---\n\nPart 2\n",
			},
			{
				label:    "merge key inherited description is not overwritten",
				name:     "merge-keep",
				desc:     "Fallback",
				content:  "---\n<<: {description: Keep}\ndisable-model-invocation: true\n---\n\n    code line\n",
				want:     "---\nname: merge-keep\n<<: {description: Keep}\ndisable-model-invocation: true\n---\n\n    code line\n",
				wantDesc: "Keep",
			},
			{
				label:    "merge key empty description still receives fallback",
				name:     "merge-empty",
				desc:     "Fallback",
				content:  "---\n<<: {description: \"\"}\ndisable-model-invocation: true\n---\n# Body\n",
				want:     "---\nname: merge-empty\ndescription: Fallback\n<<: {description: \"\"}\ndisable-model-invocation: true\n---\n# Body\n",
				wantDesc: "Fallback",
			},
			{
				label:    "anchored non-empty description kept verbatim",
				name:     "anchor-desc",
				desc:     "Fallback",
				content:  "---\ndescription: &d Keep me\nsummary: *d\ndisable-model-invocation: true\n---\n# Keep\n",
				want:     "---\nname: anchor-desc\ndescription: &d Keep me\nsummary: *d\ndisable-model-invocation: true\n---\n# Keep\n",
				wantDesc: "Keep me",
			},
		}

		for _, tc := range cases {
			t.Run(tc.label, func(t *testing.T) {
				out, fm, _ := renderSkill(BundledSkill{Slug: "s", Name: tc.name, Description: tc.desc, Content: tc.content})
				if out != tc.want {
					t.Fatalf("output mismatch:\ngot:  %q\nwant: %q", out, tc.want)
				}
				if gotName, gotDesc := skill.ParseSkillFrontmatter(out); gotName != tc.name || gotDesc != tc.wantDesc {
					t.Fatalf("ParseSkillFrontmatter = (%q, %q), want (%q, %q)", gotName, gotDesc, tc.name, tc.wantDesc)
				}
				if fm["disable-model-invocation"] != true {
					t.Fatalf("disable-model-invocation lost: %#v", fm)
				}
				if tc.wantTail != "" && fm["tail"] != tc.wantTail {
					t.Fatalf("tail = %q, want %q", fm["tail"], tc.wantTail)
				}
				if strings.HasPrefix(tc.content, "---\r\n") && strings.Contains(strings.ReplaceAll(out, "\r\n", ""), "\n") {
					t.Fatalf("CRLF file gained bare LF: %q", out)
				}
				if second := ensureSkillFrontmatter(out, tc.name, tc.desc); second != out {
					t.Fatalf("not idempotent:\nfirst:  %q\nsecond: %q", out, second)
				}
			})
		}
	})

	t.Run("node rewrite edge cases including anchors aliases merge and styles", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			label    string
			name     string
			desc     string
			content  string
			wantDesc string
			wantBody string
			check    func(t *testing.T, out string, fm map[string]any)
		}{
			{
				label:    "anchored empty name expands alias and keeps policy",
				name:     "anchored-name",
				desc:     "",
				content:  "---\nname: &a \"\"\nref: *a\ndisable-model-invocation: true\n---\n\n    code line\n",
				wantBody: "\n    code line\n",
				check: func(t *testing.T, out string, fm map[string]any) {
					if fm["ref"] != "" {
						t.Fatalf("ref = %#v, want empty string", fm["ref"])
					}
					if strings.Count(out, "---\n") != 2 {
						t.Fatalf("expected single frontmatter header:\n%q", out)
					}
				},
			},
			{
				label:    "aliased empty name keeps anchor target and policy",
				name:     "aliased-name",
				desc:     "",
				content:  "---\nbase: &a \"\"\nname: *a\ndisable-model-invocation: true\n---\n\n    code line\n",
				wantBody: "\n    code line\n",
				check: func(t *testing.T, out string, fm map[string]any) {
					if fm["base"] != "" {
						t.Fatalf("base = %#v, want empty string", fm["base"])
					}
					if strings.Count(out, "---\n") != 2 {
						t.Fatalf("expected single frontmatter header:\n%q", out)
					}
				},
			},
			{
				label:    "anchored empty description expands alias when filled",
				name:     "anchored-desc",
				desc:     "Filled desc",
				content:  "---\ndescription: &d \"\"\nref: *d\ndisable-model-invocation: true\n---\n# Body\n",
				wantDesc: "Filled desc",
				wantBody: "# Body\n",
				check: func(t *testing.T, out string, fm map[string]any) {
					if fm["ref"] != "" {
						t.Fatalf("ref = %#v, want empty string", fm["ref"])
					}
				},
			},
			{
				label:    "anchored null name expands alias to nil and keeps policy",
				name:     "anchored-null",
				desc:     "",
				content:  "---\nname: &a null\nref: *a\ndisable-model-invocation: true\n---\n# Body\n",
				wantBody: "# Body\n",
				check: func(t *testing.T, out string, fm map[string]any) {
					v, exists := fm["ref"]
					if !exists || v != nil {
						t.Fatalf("ref = (%#v, exists=%v), want (nil, true)", v, exists)
					}
				},
			},
			{
				label:    "aliased empty description keeps anchor target when filled",
				name:     "aliased-desc",
				desc:     "Filled desc",
				content:  "---\nbase: &d \"\"\ndescription: *d\ndisable-model-invocation: true\n---\n# Body\n",
				wantDesc: "Filled desc",
				wantBody: "# Body\n",
				check: func(t *testing.T, out string, fm map[string]any) {
					if fm["base"] != "" {
						t.Fatalf("base = %#v, want empty string", fm["base"])
					}
				},
			},
			{
				label:    "nested aliases of anchored empty name stay empty",
				name:     "nested-anchor",
				desc:     "",
				content:  "---\nname: &a \"\"\nmeta:\n  ref: *a\nitems: [*a]\ndisable-model-invocation: true\n---\n# Body\n",
				wantBody: "# Body\n",
				check: func(t *testing.T, out string, fm map[string]any) {
					meta, _ := fm["meta"].(map[string]any)
					items, _ := fm["items"].([]any)
					if meta["ref"] != "" || len(items) != 1 || items[0] != "" {
						t.Fatalf("nested aliases mutated: %#v", fm)
					}
				},
			},
			{
				label:    "merge key via anchor preserves description during anchored name rewrite",
				name:     "merge-anchor-rewrite",
				desc:     "Fallback",
				content:  "---\ndefaults: &defs\n  description: Keep\n<<: *defs\nname: &a \"\"\nref: *a\ndisable-model-invocation: true\n---\n# Body\n",
				wantDesc: "Keep",
				wantBody: "# Body\n",
				check: func(t *testing.T, out string, fm map[string]any) {
					if fm["ref"] != "" {
						t.Fatalf("ref = %#v, want empty string", fm["ref"])
					}
				},
			},
			{
				label:    "merge key inherited description preserved on node rewrite",
				name:     "merge-rewrite",
				desc:     "Fallback",
				content:  "---\n<<: {description: Keep}\nname: \"\"\ndisable-model-invocation: true\n---\n# Body\n",
				wantDesc: "Keep",
				wantBody: "# Body\n",
			},
			{
				label:    "flow mapping converted cleanly with body preserved",
				name:     "flow-skill",
				desc:     "",
				content:  "---\n{description: Flow desc, disable-model-invocation: true}\n---\n\n    # Flow\n",
				wantDesc: "Flow desc",
				wantBody: "\n    # Flow\n",
				check: func(t *testing.T, out string, fm map[string]any) {
					if !strings.HasPrefix(out, "---\nname:") {
						t.Fatalf("expected block-style name first:\n%q", out)
					}
				},
			},
			{
				label:    "indented block mapping falls back to node rewrite",
				name:     "indented-skill",
				desc:     "",
				content:  "---\n  description: Indented\n  disable-model-invocation: true\n---\n\n    code\n",
				wantDesc: "Indented",
				wantBody: "\n    code\n",
			},
			{
				label:    "special YAML values in name and description round-trip",
				name:     "true",
				desc:     "line1\n---\nline2: \"quoted\"",
				content:  "---\ndisable-model-invocation: true\n---\n# Body\n",
				wantDesc: "line1\n---\nline2: \"quoted\"",
				wantBody: "# Body\n",
			},
		}

		for _, tc := range cases {
			t.Run(tc.label, func(t *testing.T) {
				out, fm, body := renderSkill(BundledSkill{Slug: "s", Name: tc.name, Description: tc.desc, Content: tc.content})
				if gotName, gotDesc := skill.ParseSkillFrontmatter(out); gotName != tc.name || gotDesc != tc.wantDesc {
					t.Fatalf("ParseSkillFrontmatter = (%q, %q), want (%q, %q)\n%s", gotName, gotDesc, tc.name, tc.wantDesc, out)
				}
				if fm["disable-model-invocation"] != true {
					t.Fatalf("disable-model-invocation lost: %#v", fm)
				}
				if body != tc.wantBody {
					t.Fatalf("body = %q, want %q", body, tc.wantBody)
				}
				if tc.check != nil {
					tc.check(t, out, fm)
				}
				if second := ensureSkillFrontmatter(out, tc.name, tc.desc); second != out {
					t.Fatalf("not idempotent:\nfirst:  %q\nsecond: %q", out, second)
				}
			})
		}
	})

	t.Run("named and plain skills match baseline verbatim", func(t *testing.T) {
		t.Parallel()
		named := "---\nname: author-name\ndisable-model-invocation: true\n---\n\n    # Keep\n"
		if got, _, _ := renderSkill(BundledSkill{Slug: "s", Name: "other", Content: named}); got != named {
			t.Fatalf("named skill mutated:\ngot:  %q\nwant: %q", got, named)
		}
		namedNoEOF := "---\nname: author-name\n---\n# Keep"
		if got, _, _ := renderSkill(BundledSkill{Slug: "s", Name: "other", Content: namedNoEOF}); got != namedNoEOF+"\n" {
			t.Fatalf("named skill without trailing newline mismatch:\ngot:  %q\nwant: %q", got, namedNoEOF+"\n")
		}
		plain := "# Plain Skill\n\nBody text.\n"
		wantPlain := "---\nname: plain-skill\ndescription: Plain desc\n---\n\n# Plain Skill\n\nBody text.\n"
		if got, _, _ := renderSkill(BundledSkill{Slug: "s", Name: "plain-skill", Description: "Plain desc", Content: plain}); got != wantPlain {
			t.Fatalf("plain skill mismatch:\ngot:  %q\nwant: %q", got, wantPlain)
		}
	})

	t.Run("unmergeable frontmatter falls back safely", func(t *testing.T) {
		t.Parallel()
		for _, raw := range []string{
			"---\n---\nnote: keep in body\n---\nmore\n",
			"---\n---   \nnote: keep in body\n---\nmore\n",
			"---\ndisable-model-invocation: true\n...\n# Part 1\n---\nPart 2\n",
			"---\ndisable-model-invocation: true\n--- # end\n# Part 1\n---\nPart 2\n",
			"---\ndescription: unclosed\n# Body\n",
			"---\ndisable-model-invocation: [unclosed\n---\n# Body\n",
			"---\ndisable-model-invocation: true\ndisable-model-invocation: false\n---\n# Body\n",
			"---\n- item1\n- item2\n---\n# Body\n",
			"---\njust a scalar\n---\n# Body\n",
		} {
			out, fm, body := renderSkill(BundledSkill{Slug: "fb", Name: "fb", Description: "d", Content: raw})
			if fm["name"] != "fb" || fm["note"] != nil || fm["disable-model-invocation"] != nil || !strings.Contains(body, strings.TrimSpace(raw)) {
				t.Fatalf("unexpected fallback for %q:\n%s", raw, out)
			}
		}
	})
}
