package handler

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func readZipMap(t *testing.T, data []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	files := make(map[string]string, len(zr.File))
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open zip entry %s: %v", f.Name, err)
		}
		b, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatalf("read zip entry %s: %v", f.Name, err)
		}
		files[f.Name] = string(b)
	}
	return files
}

func TestCreateSquad_OptionalInstructionsAndHandoffMode(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	leaderID := createHandlerTestAgent(t, "squad-create-opts-leader", nil)

	w := httptest.NewRecorder()
	testHandler.CreateSquad(w, squadScopeReq("", "POST", "/api/squads", map[string]any{
		"name":         "Direct Squad",
		"description":  "Ships fast",
		"leader_id":    leaderID,
		"handoff_mode": "direct",
		"instructions": "Hand off directly between engineers.",
	}, nil))
	if w.Code != http.StatusCreated {
		t.Fatalf("CreateSquad: expected 201, got %d: %s", w.Code, w.Body.String())
	}
	var resp SquadResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode squad: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM squad_member WHERE squad_id = $1`, resp.ID)
		testPool.Exec(context.Background(), `DELETE FROM squad WHERE id = $1`, resp.ID)
	})
	if resp.HandoffMode != "direct" {
		t.Fatalf("expected handoff_mode=direct, got %q", resp.HandoffMode)
	}
	if resp.Instructions != "Hand off directly between engineers." {
		t.Fatalf("expected instructions preserved, got %q", resp.Instructions)
	}
}

func TestSquadExport_ZeroSecretsAndPermissions(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()

	leaderID := createHandlerTestAgent(t, "export-xeon", nil)
	dbfx.Exec(t, `UPDATE agent SET instructions = $2 WHERE id = $1`, leaderID, "Lead the squad.")

	workerID := createHandlerTestAgent(t, "export-lambda", []byte(`{"mcpServers":{"internal":{"headers":{"Authorization":"Bearer topsecret"}}}}`))
	var workerRuntimeID string
	if err := testPool.QueryRow(ctx, `SELECT runtime_id::text FROM agent WHERE id = $1`, workerID).Scan(&workerRuntimeID); err != nil {
		t.Fatalf("read worker runtime_id: %v", err)
	}
	dbfx.Exec(t, `
		UPDATE agent
		SET description = $2,
		    instructions = $3,
		    custom_env = $4::jsonb
		WHERE id = $1
	`, workerID,
		"Principal Engineer",
		"Coordinate with [@export-xeon](mention://agent/"+leaderID+") and [@Owner](mention://member/"+testUserID+").\nKeep user prose intact: token = os.environ[\"API_TOKEN\"]\n",
		`{"SUPER_SECRET_KEY":"sk-live-do-not-leak"}`,
	)

	privateWorkerID := createHandlerTestAgent(t, "export-private-db", nil)
	dbfx.Exec(t, `
		UPDATE agent
		SET instructions = $2,
		    permission_mode = 'private',
		    visibility = 'private'
		WHERE id = $1
	`, privateWorkerID, "PRIVATE_DB_PROMPT_NEVER_LEAK")
	dbfx.Exec(t, `DELETE FROM agent_invocation_target WHERE agent_id = $1`, privateWorkerID)

	wsUUID := parseUUID(testWorkspaceID)

	// Create 3 skills: local workspace skill (with Markdown reference, Python script, and YAML config),
	// external GitHub skill, and owner-only restricted skill.
	localSkill, err := testHandler.Queries.CreateSkill(ctx, db.CreateSkillParams{
		WorkspaceID: wsUUID,
		Name:        "export-local-guardrails",
		Description: "Local guardrails",
		Content:     "Check migrations with [@Owner](mention://member/" + testUserID + ").",
		Config:      []byte(`{}`),
		CreatedBy:   parseUUID(testUserID),
		Visibility:  "workspace",
		VisibleTo:   []pgtype.UUID{},
	})
	if err != nil {
		t.Fatalf("create local skill: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent_skill WHERE skill_id = $1`, localSkill.ID)
		testPool.Exec(context.Background(), `DELETE FROM skill_file WHERE skill_id = $1`, localSkill.ID)
		testPool.Exec(context.Background(), testutil.DeleteSkillByID, localSkill.ID)
	})
	if _, err := testHandler.Queries.UpsertSkillFile(ctx, db.UpsertSkillFileParams{
		SkillID: localSkill.ID,
		Path:    "references/check.md",
		Content: "- Check lock order with [@Owner](mention://member/" + testUserID + ")\n",
	}); err != nil {
		t.Fatalf("upsert skill file: %v", err)
	}
	const pythonScript = "import os\n\ntoken = os.environ[\"API_TOKEN\"]\npassword = os.getenv(\"DB_PASSWORD\", \"\")\nprint(bool(token and password))\n"
	if _, err := testHandler.Queries.UpsertSkillFile(ctx, db.UpsertSkillFileParams{
		SkillID: localSkill.ID,
		Path:    "scripts/run.py",
		Content: pythonScript,
	}); err != nil {
		t.Fatalf("upsert python script: %v", err)
	}
	const yamlConfig = "database:\n  host: localhost\n  password: ${DB_PASSWORD}\n"
	if _, err := testHandler.Queries.UpsertSkillFile(ctx, db.UpsertSkillFileParams{
		SkillID: localSkill.ID,
		Path:    "config.yaml",
		Content: yamlConfig,
	}); err != nil {
		t.Fatalf("upsert yaml config: %v", err)
	}

	extSkill, err := testHandler.Queries.CreateSkill(ctx, db.CreateSkillParams{
		WorkspaceID: wsUUID,
		Name:        "export-ext-github",
		Description: "Upstream GitHub skill",
		Content:     "Upstream body",
		Config:      []byte(`{"origin":{"type":"github","source_url":"https://github.com/example/skills/tree/main/skills/demo"}}`),
		CreatedBy:   parseUUID(testUserID),
		Visibility:  "workspace",
		VisibleTo:   []pgtype.UUID{},
	})
	if err != nil {
		t.Fatalf("create external skill: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent_skill WHERE skill_id = $1`, extSkill.ID)
		testPool.Exec(context.Background(), testutil.DeleteSkillByID, extSkill.ID)
	})

	restrictedSkill, err := testHandler.Queries.CreateSkill(ctx, db.CreateSkillParams{
		WorkspaceID: wsUUID,
		Name:        "export-secret-skill",
		Description: "Owner only",
		Content:     "RESTRICTED_SKILL_BODY_NEVER_LEAK",
		Config:      []byte(`{}`),
		CreatedBy:   parseUUID(testUserID),
		Visibility:  "members",
		VisibleTo:   []pgtype.UUID{},
	})
	if err != nil {
		t.Fatalf("create restricted skill: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent_skill WHERE skill_id = $1`, restrictedSkill.ID)
		testPool.Exec(context.Background(), testutil.DeleteSkillByID, restrictedSkill.ID)
	})

	for _, sk := range []db.Skill{localSkill, extSkill, restrictedSkill} {
		if err := testHandler.Queries.AddAgentSkill(ctx, db.AddAgentSkillParams{
			AgentID: parseUUID(workerID),
			SkillID: sk.ID,
		}); err != nil {
			t.Fatalf("bind skill %s: %v", sk.Name, err)
		}
	}

	squad := createSquadAs(t, "", "Export Test Squad", leaderID)
	w := httptest.NewRecorder()
	testHandler.UpdateSquad(w, squadScopeReq("", "PUT", "/api/squads", map[string]any{
		"handoff_mode": "direct",
		"instructions": "Ask [@Owner](mention://member/" + testUserID + ") and hand off to [@export-lambda](mention://agent/" + workerID + ").",
	}, map[string]string{"id": squad.ID}))
	if w.Code != http.StatusOK {
		t.Fatalf("update squad: %d %s", w.Code, w.Body.String())
	}

	for _, req := range []map[string]any{
		{"member_type": "agent", "member_id": workerID, "role": "Principal Engineer"},
		{"member_type": "agent", "member_id": privateWorkerID, "role": "DB Analyst"},
		{"member_type": "member", "member_id": testUserID, "role": "Decision Maker"},
	} {
		mw := httptest.NewRecorder()
		testHandler.AddSquadMember(mw, squadScopeReq("", "POST", "/api/squads/members", req, map[string]string{"id": squad.ID}))
		if mw.Code != http.StatusCreated {
			t.Fatalf("add member %+v: %d %s", req, mw.Code, mw.Body.String())
		}
	}

	// 1. Owner export preview sees all 4 members and all 3 skills.
	pw := httptest.NewRecorder()
	testHandler.GetSquadExportPreview(pw, squadScopeReq("", "GET", "/api/squads/export-preview", nil, map[string]string{"id": squad.ID}))
	if pw.Code != http.StatusOK {
		t.Fatalf("owner preview: expected 200, got %d: %s", pw.Code, pw.Body.String())
	}
	var ownerPreview SquadExportPreviewResponse
	if err := json.NewDecoder(pw.Body).Decode(&ownerPreview); err != nil {
		t.Fatalf("decode owner preview: %v", err)
	}
	if len(ownerPreview.Members) != 4 || len(ownerPreview.Skills) != 3 {
		t.Fatalf("owner preview counts: members=%d skills=%d", len(ownerPreview.Members), len(ownerPreview.Skills))
	}

	// 2. Plain member preview hides private agent & restricted skill.
	plainMemberID := createPlainMember(t, "export-plain-viewer@multica.test")
	mpw := httptest.NewRecorder()
	testHandler.GetSquadExportPreview(mpw, squadScopeReq(plainMemberID, "GET", "/api/squads/export-preview", nil, map[string]string{"id": squad.ID}))
	if mpw.Code != http.StatusOK {
		t.Fatalf("plain member preview: expected 200, got %d: %s", mpw.Code, mpw.Body.String())
	}
	var memberPreview SquadExportPreviewResponse
	if err := json.NewDecoder(mpw.Body).Decode(&memberPreview); err != nil {
		t.Fatalf("decode member preview: %v", err)
	}
	for _, m := range memberPreview.Members {
		if m.MemberID == privateWorkerID && (m.Accessible || m.Name == "export-private-db") {
			t.Fatalf("plain member should not see private agent details: %+v", m)
		}
	}
	for _, s := range memberPreview.Skills {
		if s.ID == uuidToString(restrictedSkill.ID) {
			t.Fatalf("plain member preview leaked restricted skill")
		}
	}

	// 3. Plain member explicit attempt to export private agent or restricted skill fails with 403.
	fw := httptest.NewRecorder()
	testHandler.ExportSquad(fw, squadScopeReq(plainMemberID, "POST", "/api/squads/export", map[string]any{
		"include_member_keys": []string{"agent:" + leaderID, "agent:" + privateWorkerID},
	}, map[string]string{"id": squad.ID}))
	if fw.Code != http.StatusForbidden {
		t.Fatalf("expected 403 exporting inaccessible agent, got %d: %s", fw.Code, fw.Body.String())
	}

	fwSkill := httptest.NewRecorder()
	testHandler.ExportSquad(fwSkill, squadScopeReq(plainMemberID, "POST", "/api/squads/export", map[string]any{
		"include_member_keys": []string{"agent:" + leaderID, "agent:" + workerID},
		"include_skill_ids":   []string{uuidToString(restrictedSkill.ID)},
	}, map[string]string{"id": squad.ID}))
	if fwSkill.Code != http.StatusForbidden {
		t.Fatalf("expected 403 exporting restricted skill, got %d: %s", fwSkill.Code, fwSkill.Body.String())
	}

	// 4. Plain member default export enforces structured hard boundaries
	// (no env vars, MCP config, runtime IDs, member emails, private agents,
	// restricted skills, or raw mention:// links) while preserving user-authored
	// prompts, scripts, configs, and external skill URLs verbatim.
	ew := httptest.NewRecorder()
	testHandler.ExportSquad(ew, squadScopeReq(plainMemberID, "POST", "/api/squads/export", nil, map[string]string{"id": squad.ID}))
	if ew.Code != http.StatusOK {
		t.Fatalf("plain member export: expected 200, got %d: %s", ew.Code, ew.Body.String())
	}
	if ct := ew.Header().Get("Content-Type"); ct != "application/zip" {
		t.Fatalf("expected application/zip, got %q", ct)
	}

	files := readZipMap(t, ew.Body.Bytes())
	allText := strings.Builder{}
	for k, v := range files {
		allText.WriteString(k + "\n" + v + "\n")
	}
	joined := allText.String()
	for _, secret := range []string{
		"sk-live-do-not-leak",
		"Bearer topsecret",
		"PRIVATE_DB_PROMPT_NEVER_LEAK",
		"RESTRICTED_SKILL_BODY_NEVER_LEAK",
		"export-plain-viewer@multica.test",
		workerRuntimeID,
		testWorkspaceID,
		testUserID,
		leaderID,
		workerID,
		"mention://",
	} {
		if strings.Contains(joined, secret) {
			t.Errorf("exported archive leaked %q", secret)
		}
	}

	squadMD := files["export-test-squad/SQUAD.md"]
	if !strings.Contains(squadMD, "mode: direct") || !strings.Contains(squadMD, "@decision-maker") || !strings.Contains(squadMD, "@export-lambda") {
		t.Fatalf("unexpected SQUAD.md:\n%s", squadMD)
	}
	lambdaMD := files["export-test-squad/agents/export-lambda.md"]
	if !strings.Contains(lambdaMD, "./skills/export-local-guardrails") ||
		!strings.Contains(lambdaMD, "https://github.com/example/skills/tree/main/skills/demo") ||
		!strings.Contains(lambdaMD, `token = os.environ["API_TOKEN"]`) {
		t.Fatalf("unexpected lambda agent markdown:\n%s", lambdaMD)
	}
	bundledSkillMD, ok := files["export-test-squad/skills/export-local-guardrails/SKILL.md"]
	if !ok {
		t.Fatalf("expected bundled local skill SKILL.md in archive, got keys: %v", files)
	}
	if !strings.Contains(bundledSkillMD, "@decision-maker") {
		t.Fatalf("expected bundled SKILL.md internal mention rewritten, got:\n%s", bundledSkillMD)
	}
	checkMD := files["export-test-squad/skills/export-local-guardrails/references/check.md"]
	if !strings.Contains(checkMD, "@decision-maker") {
		t.Fatalf("expected bundled Markdown reference internal mention rewritten, got:\n%s", checkMD)
	}
	if got := files["export-test-squad/skills/export-local-guardrails/scripts/run.py"]; got != pythonScript {
		t.Fatalf("script must be exported verbatim:\nwant:\n%s\ngot:\n%s", pythonScript, got)
	}
	if got := files["export-test-squad/skills/export-local-guardrails/config.yaml"]; got != yamlConfig {
		t.Fatalf("config file must be exported verbatim:\nwant:\n%s\ngot:\n%s", yamlConfig, got)
	}
	if _, ok := files["export-test-squad/skills/export-ext-github/SKILL.md"]; ok {
		t.Fatalf("external GitHub skill should be referenced by URL, not redundantly bundled")
	}

	// 5. User can explicitly exclude skills or non-leader members from export.
	filteredW := httptest.NewRecorder()
	testHandler.ExportSquad(filteredW, squadScopeReq(plainMemberID, "POST", "/api/squads/export", map[string]any{
		"include_member_keys": []string{"agent:" + leaderID, "agent:" + workerID},
		"include_skill_ids":   []string{uuidToString(extSkill.ID)},
	}, map[string]string{"id": squad.ID}))
	if filteredW.Code != http.StatusOK {
		t.Fatalf("filtered export: expected 200, got %d: %s", filteredW.Code, filteredW.Body.String())
	}
	filteredFiles := readZipMap(t, filteredW.Body.Bytes())
	if _, exists := filteredFiles["export-test-squad/skills/export-local-guardrails/SKILL.md"]; exists {
		t.Fatalf("excluded local skill must not appear in filtered export")
	}
}
