package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/squadpack"
)

func TestSquadCreateAndUpdateInstructionsFileFlags(t *testing.T) {
	const leaderID = "11111111-1111-4111-8111-111111111111"
	const squadID = "22222222-2222-4222-8222-222222222222"

	var gotCreate map[string]any
	var gotUpdate map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/squads":
			_ = json.NewDecoder(r.Body).Decode(&gotCreate)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": squadID, "name": gotCreate["name"]})
		case r.Method == http.MethodPut && r.URL.Path == "/api/squads/"+squadID:
			_ = json.NewDecoder(r.Body).Decode(&gotUpdate)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": squadID, "name": "JSquad"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	rulesPath := filepath.Join(dir, "rules.md")
	rulesBody := "## Direct Rules\n\nLine with `backticks` and \"quotes\" and 中文.\n"
	if err := os.WriteFile(rulesPath, []byte(rulesBody), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_TOKEN", "test-token")
	t.Setenv("MULTICA_WORKSPACE_ID", "33333333-3333-4333-8333-333333333333")

	rootCmd.SetArgs([]string{
		"squad", "create",
		"--name", "JSquad",
		"--leader", leaderID,
		"--handoff-mode", "direct",
		"--instructions-file", rulesPath,
		"--output", "json",
	})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("squad create --instructions-file: %v", err)
	}
	if gotCreate["handoff_mode"] != "direct" || gotCreate["instructions"] != rulesBody {
		t.Fatalf("unexpected squad create payload: %+v", gotCreate)
	}

	// Reset changed flags on squadCreateCmd/squadUpdateCmd and test update.
	_ = squadUpdateCmd.Flags().Set("instructions", "")
	squadUpdateCmd.Flags().Lookup("instructions").Changed = false
	rootCmd.SetArgs([]string{
		"squad", "update", squadID,
		"--instructions-file", rulesPath,
		"--output", "json",
	})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("squad update --instructions-file: %v", err)
	}
	if gotUpdate["instructions"] != rulesBody {
		t.Fatalf("unexpected squad update payload: %+v", gotUpdate)
	}
}

func TestSquadExportCLI_ArchiveAndDirectory(t *testing.T) {
	const squadID = "44444444-4444-4444-8444-444444444444"
	archiveBytes, err := squadpack.PackZip(squadpack.Blueprint{
		Name:         "JSquad",
		HandoffMode:  "direct",
		Instructions: "Ship cleanly.",
		Members: []squadpack.Member{
			{Kind: "agent", Handle: "xeon", Name: "Xeon", Role: "Leader", Leader: true, Instructions: "Lead."},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	var gotExportBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/squads/"+squadID+"/export-preview":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"members": []map[string]any{
					{"key": "agent:a1", "member_id": "a1", "name": "Xeon", "role": "Leader", "is_leader": true, "accessible": true},
					{"key": "agent:a2", "member_id": "a2", "name": "DB-Boy", "role": "DB", "is_leader": false, "accessible": true},
				},
				"skills": []map[string]any{
					{"id": "s1", "name": "public-skill"},
					{"id": "s2", "name": "internal-skill"},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/squads/"+squadID+"/export":
			_ = json.NewDecoder(r.Body).Decode(&gotExportBody)
			w.Header().Set("Content-Type", "application/zip")
			w.Header().Set("Content-Disposition", `attachment; filename="jsquad.squad"`)
			_, _ = w.Write(archiveBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_TOKEN", "test-token")
	t.Setenv("MULTICA_WORKSPACE_ID", "33333333-3333-4333-8333-333333333333")

	tmp := t.TempDir()
	outFile := filepath.Join(tmp, "out.squad")
	_ = squadExportCmd.Flags().Set("dir", "")
	squadExportCmd.Flags().Lookup("dir").Changed = false
	rootCmd.SetArgs([]string{
		"squad", "export", squadID,
		"--out", outFile,
		"--exclude-member", "DB-Boy",
		"--exclude-skill", "internal-skill",
		"--output", "json",
	})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("squad export --out: %v", err)
	}
	written, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatalf("read exported file: %v", err)
	}
	if !bytes.Equal(written, archiveBytes) {
		t.Fatalf("exported archive bytes mismatch")
	}
	keys, _ := gotExportBody["include_member_keys"].([]any)
	skills, _ := gotExportBody["include_skill_ids"].([]any)
	if len(keys) != 1 || keys[0] != "agent:a1" {
		t.Fatalf("expected DB-Boy excluded, got include_member_keys=%+v", keys)
	}
	if len(skills) != 1 || skills[0] != "s1" {
		t.Fatalf("expected internal-skill excluded, got include_skill_ids=%+v", skills)
	}

	// Test --dir unpacked export.
	outDir := filepath.Join(tmp, "unpacked")
	_ = squadExportCmd.Flags().Set("out", "")
	squadExportCmd.Flags().Lookup("out").Changed = false
	_ = squadExportCmd.Flags().Set("exclude-member", "")
	_ = squadExportCmd.Flags().Set("exclude-skill", "")
	rootCmd.SetArgs([]string{
		"squad", "export", squadID,
		"--dir", outDir,
		"--output", "json",
	})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("squad export --dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outDir, "jsquad", "SQUAD.md")); err != nil {
		t.Fatalf("expected unpacked SQUAD.md: %v", err)
	}
}

func TestSkillImportDir_PacksAndUploads(t *testing.T) {
	skillDir := filepath.Join(t.TempDir(), "my-guardrails")
	if err := os.MkdirAll(filepath.Join(skillDir, "references"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: my-guardrails\n---\n\nCheck everything.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "references", "checklist.md"), []byte("- Item 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var uploadedZip []byte
	var gotConflict string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/skills/import" {
			if err := r.ParseMultipartForm(16 << 20); err != nil {
				t.Errorf("parse multipart: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			gotConflict = r.FormValue("on_conflict")
			f, _, err := r.FormFile("file")
			if err != nil {
				t.Errorf("missing file: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			defer f.Close()
			uploadedZip, _ = io.ReadAll(f)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "created",
				"skill":  map[string]any{"id": "sk-1", "name": "my-guardrails"},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_TOKEN", "test-token")
	t.Setenv("MULTICA_WORKSPACE_ID", "33333333-3333-4333-8333-333333333333")

	_ = skillImportCmd.Flags().Set("url", "")
	_ = skillImportCmd.Flags().Set("file", "")
	rootCmd.SetArgs([]string{
		"skill", "import",
		"--dir", skillDir,
		"--on-conflict", "skip",
		"--output", "json",
	})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("skill import --dir: %v", err)
	}
	if gotConflict != "skip" {
		t.Fatalf("expected on_conflict=skip, got %q", gotConflict)
	}
	zr, err := zip.NewReader(bytes.NewReader(uploadedZip), int64(len(uploadedZip)))
	if err != nil {
		t.Fatalf("uploaded file is not valid zip: %v", err)
	}
	foundSkillMD, foundRef := false, false
	for _, f := range zr.File {
		if strings.HasSuffix(f.Name, "/SKILL.md") {
			foundSkillMD = true
		}
		if strings.HasSuffix(f.Name, "/references/checklist.md") {
			foundRef = true
		}
	}
	if !foundSkillMD || !foundRef {
		t.Fatalf("uploaded skill zip missing expected files (skillMD=%v, ref=%v)", foundSkillMD, foundRef)
	}
}
