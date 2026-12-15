package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// A supporting-file write is a change to the skill: it must bump the skill's
// updated_at and announce a slim skill:updated payload (omitting SKILL.md body
// and supporting-file contents so clients refetch on demand without bloating
// realtime broadcasts).
func TestSkillFileWritesPublishSkillUpdated(t *testing.T) {
	skillID := insertHandlerTestSkill(t, "skill-file-events", "body")

	var mu sync.Mutex
	var updates []map[string]any
	testHandler.Bus.Subscribe(protocol.EventSkillUpdated, func(e events.Event) {
		payload, ok := e.Payload.(map[string]any)
		if !ok {
			return
		}
		skill, ok := payload["skill"].(SkillSummaryResponse)
		if !ok || skill.ID != skillID {
			return
		}
		mu.Lock()
		updates = append(updates, payload)
		mu.Unlock()
	})
	lastUpdate := func() (map[string]any, int) {
		mu.Lock()
		defer mu.Unlock()
		if len(updates) == 0 {
			return nil, 0
		}
		return updates[len(updates)-1], len(updates)
	}
	updatedAt := func() time.Time {
		var ts time.Time
		if err := testPool.QueryRow(context.Background(),
			`SELECT updated_at FROM skill WHERE id = $1`, skillID).Scan(&ts); err != nil {
			t.Fatalf("read updated_at: %v", err)
		}
		return ts
	}

	before := updatedAt()

	w := httptest.NewRecorder()
	req := newRequest("PUT", "/api/skills/"+skillID+"/files", map[string]any{
		"path":    "notes/a.md",
		"content": "alpha",
	})
	req = withURLParam(req, "id", skillID)
	testHandler.UpsertSkillFile(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("UpsertSkillFile: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var createdFile SkillFileResponse
	if err := json.Unmarshal(w.Body.Bytes(), &createdFile); err != nil {
		t.Fatalf("decode UpsertSkillFile response: %v", err)
	}
	if createdFile.ID == "" {
		t.Fatal("UpsertSkillFile returned empty file id")
	}

	got, n := lastUpdate()
	if n != 1 {
		t.Fatalf("expected 1 skill:updated after upsert, got %d", n)
	}
	if got["skill_id"] != skillID {
		t.Fatalf("upsert event skill_id = %v, want %s", got["skill_id"], skillID)
	}
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal upsert event: %v", err)
	}
	if strings.Contains(string(raw), `"content"`) || strings.Contains(string(raw), `"files"`) {
		t.Fatalf("skill:updated payload should omit content and files, got %s", string(raw))
	}
	afterUpsert := updatedAt()
	if !afterUpsert.After(before) {
		t.Fatalf("upsert did not bump skill.updated_at: before %v, after %v", before, afterUpsert)
	}

	w = httptest.NewRecorder()
	req = newRequest("DELETE", "/api/skills/"+skillID+"/files/"+createdFile.ID, nil)
	req = withURLParams(req, "id", skillID, "fileId", createdFile.ID)
	testHandler.DeleteSkillFile(w, req)
	if w.Code != http.StatusNoContent {
		t.Fatalf("DeleteSkillFile: expected 204, got %d: %s", w.Code, w.Body.String())
	}

	got, n = lastUpdate()
	if n != 2 {
		t.Fatalf("expected 2 skill:updated after delete, got %d", n)
	}
	if got["skill_id"] != skillID {
		t.Fatalf("delete event skill_id = %v, want %s", got["skill_id"], skillID)
	}
	if !updatedAt().After(afterUpsert) {
		t.Fatal("delete did not bump skill.updated_at")
	}
}

func TestSkillRealtimeEventsOmitContentAndFiles(t *testing.T) {
	largeBody := strings.Repeat("skill-body-", 2048)
	largeFile := strings.Repeat("supporting-file-", 2048)

	var mu sync.Mutex
	var captured []events.Event
	capture := func(e events.Event) {
		mu.Lock()
		captured = append(captured, e)
		mu.Unlock()
	}
	testHandler.Bus.Subscribe(protocol.EventSkillCreated, capture)
	testHandler.Bus.Subscribe(protocol.EventSkillUpdated, capture)

	w := httptest.NewRecorder()
	createReq := newRequest("POST", "/api/skills", map[string]any{
		"name":        "slim-broadcast-skill",
		"description": "compact summary check",
		"content":     largeBody,
		"files": []map[string]any{
			{"path": "ref/large.md", "content": largeFile},
		},
	})
	testHandler.CreateSkill(w, createReq)
	if w.Code != http.StatusCreated {
		t.Fatalf("CreateSkill: expected 201, got %d: %s", w.Code, w.Body.String())
	}
	var created SkillWithFilesResponse
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode CreateSkill: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM skill WHERE id = $1`, created.ID)
	})

	w = httptest.NewRecorder()
	updateReq := withURLParam(newRequest("PUT", "/api/skills/"+created.ID, map[string]any{
		"description": "updated summary",
		"content":     largeBody + "-v2",
	}), "id", created.ID)
	testHandler.UpdateSkill(w, updateReq)
	if w.Code != http.StatusOK {
		t.Fatalf("UpdateSkill: expected 200, got %d: %s", w.Code, w.Body.String())
	}

	mu.Lock()
	defer mu.Unlock()
	var sawCreated, sawUpdated bool
	for _, ev := range captured {
		payload, ok := ev.Payload.(map[string]any)
		if !ok || payload["skill_id"] != created.ID {
			continue
		}
		if _, ok := payload["skill"].(SkillSummaryResponse); !ok {
			t.Fatalf("%s event skill field has type %T, want SkillSummaryResponse", ev.Type, payload["skill"])
		}
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal %s event: %v", ev.Type, err)
		}
		if strings.Contains(string(raw), "skill-body-") || strings.Contains(string(raw), "supporting-file-") {
			t.Fatalf("%s event leaked skill or file content (%d bytes)", ev.Type, len(raw))
		}
		if strings.Contains(string(raw), `"content"`) || strings.Contains(string(raw), `"files"`) {
			t.Fatalf("%s event included content/files keys: %s", ev.Type, string(raw))
		}
		if ev.Type == protocol.EventSkillCreated {
			sawCreated = true
		}
		if ev.Type == protocol.EventSkillUpdated {
			sawUpdated = true
		}
	}
	if !sawCreated || !sawUpdated {
		t.Fatalf("expected both skill:created (%v) and skill:updated (%v) for %s", sawCreated, sawUpdated, created.ID)
	}
}

func TestTouchSkillWorkspaceScope(t *testing.T) {
	ctx := context.Background()
	skillID := dbfx.Insert(t, "skill", testutil.Cols{
		"workspace_id": testWorkspaceID,
		"created_by":   testUserID,
		"name":         "touch-skill-workspace-scope",
		"updated_at":   testutil.Raw("now() - interval '1 hour'"),
	})
	otherWorkspaceID := dbfx.Workspace(t, "Other skill workspace", "touch-skill-other-"+skillID)
	original, err := testHandler.Queries.GetSkill(ctx, parseUUID(skillID))
	if err != nil {
		t.Fatal(err)
	}

	_, err = testHandler.Queries.TouchSkill(ctx, db.TouchSkillParams{
		ID:          original.ID,
		WorkspaceID: parseUUID(otherWorkspaceID),
	})
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("touch from another workspace: got %v, want no rows", err)
	}
	unchanged, err := testHandler.Queries.GetSkill(ctx, original.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !unchanged.UpdatedAt.Time.Equal(original.UpdatedAt.Time) {
		t.Fatal("touch from another workspace changed the skill timestamp")
	}

	updated, err := testHandler.Queries.TouchSkill(ctx, db.TouchSkillParams{
		ID:          original.ID,
		WorkspaceID: original.WorkspaceID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !updated.UpdatedAt.Time.After(original.UpdatedAt.Time) {
		t.Fatal("touch from the owning workspace did not update the skill timestamp")
	}
}

func TestSkillFileWritesReturnNotFoundAfterSkillDeleted(t *testing.T) {
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		t.Run(method, func(t *testing.T) {
			skillID := dbfx.Insert(t, "skill", testutil.Cols{
				"workspace_id": testWorkspaceID,
				"created_by":   testUserID,
				"name":         "deleted-before-file-write-" + method,
			})
			fileID := dbfx.Insert(t, "skill_file", testutil.Cols{
				"skill_id": skillID,
				"path":     "notes.md",
				"content":  "original",
			})

			h := *testHandler
			h.Bus = events.New()
			updates := 0
			h.Bus.Subscribe(protocol.EventSkillUpdated, func(events.Event) { updates++ })
			deleted := false
			h.TxStarter = hookedTxStarter{base: testHandler.TxStarter, hook: func() error {
				dbfx.Exec(t, `DELETE FROM skill_file WHERE skill_id = $1`, skillID)
				dbfx.Exec(t, `DELETE FROM skill WHERE id = $1 AND workspace_id = $2`, skillID, testWorkspaceID)
				deleted = true
				return nil
			}}

			handler := h.UpsertSkillFile
			path := "/api/skills/" + skillID + "/files"
			if method == http.MethodDelete {
				handler = h.DeleteSkillFile
				path += "/" + fileID
			}
			req := newRequest(method, path, map[string]any{"path": "notes.md", "content": "changed"})
			req = testutil.WithURLParams(req, "id", skillID, "fileId", fileID)
			testutil.Call(t, handler, req).Want(http.StatusNotFound)
			if !deleted {
				t.Fatal("request did not reach the post-authorization deletion hook")
			}
			if updates != 0 {
				t.Fatalf("deleted skill published %d updates, want none", updates)
			}
		})
	}
}
