package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

// renderBrief writes the runtime brief for a claimed task the way prepare
// does and returns the file bytes.
func renderBrief(t *testing.T, dir string, task Task) string {
	t.Helper()
	ctx := execenv.TaskContextForEnv{
		IssueID: task.IssueID, TriggerCommentID: task.TriggerCommentID,
		AgentID: "agent-1", AgentName: "Eve",
		AgentSkills: convertSkillsForEnv(task.Agent.Skills),
	}
	if _, err := execenv.InjectRuntimeConfig(dir, "claude", ctx); err != nil {
		t.Fatalf("inject runtime config: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "CLAUDE.md"))
	if err != nil {
		t.Fatalf("read brief: %v", err)
	}
	return string(data)
}

func assertEphemeralBriefUnchanged(t *testing.T, without, with Task) {
	t.Helper()
	// Claude embeds the absolute skill root. Reuse the path but require a fresh brief.
	dir := t.TempDir()
	want := renderBrief(t, dir, without)
	if err := os.Remove(filepath.Join(dir, "CLAUDE.md")); err != nil {
		t.Fatalf("remove baseline brief: %v", err)
	}
	if got := renderBrief(t, dir, with); got != want {
		t.Fatalf("ephemeral skill changed the cached brief:\nwithout: %q\nwith:    %q", want, got)
	}
}

const ephemeralTrigger = "[$deploy-check](slash://skill/skill-eph) please verify"

// TestEphemeralSkillKeepsBriefByteIdenticalInlinePath covers servers that
// send full skill bodies on the claim (legacy Skills path, MUL-11460): the
// ephemeral flag keeps the selection out of the cached brief (MUL-5377), and
// the per-turn prompt still names it.
func TestEphemeralSkillKeepsBriefByteIdenticalInlinePath(t *testing.T) {
	resident := makeResolvableSkillBundle("skill-res")
	eph := makeResolvableSkillBundle("skill-eph")
	eph.Name = "Deploy Check"
	eph.Ephemeral = true

	without := issueSkillTask("please verify")
	without.Agent = &AgentData{Skills: []SkillData{resident}}
	with := issueSkillTask(ephemeralTrigger)
	with.Agent = &AgentData{Skills: []SkillData{resident, eph}}

	assertEphemeralBriefUnchanged(t, without, with)
	assertPerTurnNamesEphemeral(t, with)
}

// TestEphemeralSkillKeepsBriefByteIdenticalRefPath covers slim claims: the
// flag rides the ref, survives the per-skill resolve and cache, and never
// sticks to the shared cached bundle.
func TestEphemeralSkillKeepsBriefByteIdenticalRefPath(t *testing.T) {
	bundles := map[string]SkillData{
		"skill-res": makeResolvableSkillBundle("skill-res"),
		"skill-eph": makeResolvableSkillBundleWith("skill-eph", "deploy body", "deploy rules"),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Skills []SkillRefData `json:"skills"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Skills) != 1 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		// The resolve endpoint never echoes the claim-scoped flag.
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"bundles": []SkillData{bundles[req.Skills[0].ID]}})
	}))
	defer srv.Close()
	d := &Daemon{client: NewClient(srv.URL), skillCache: NewSkillBundleCache(t.TempDir())}

	resRef := skillRefFromBundle(bundles["skill-res"])
	ephRef := skillRefFromBundle(bundles["skill-eph"])
	ephRef.Ephemeral = true

	claim := func(content string, refs ...SkillRefData) Task {
		t.Helper()
		task := issueSkillTask(content)
		task.ID, task.RuntimeID, task.WorkspaceID = "task-1", "rt-1", "ws-1"
		task.Agent = &AgentData{SkillRefs: refs}
		if err := d.ensureTaskSkillBundles(context.Background(), &task); err != nil {
			t.Fatalf("ensure skill bundles: %v", err)
		}
		return task
	}

	without := claim("please verify", resRef)
	with := claim(ephemeralTrigger, resRef, ephRef)
	if !with.Agent.Skills[1].Ephemeral || with.Agent.Skills[0].Ephemeral {
		t.Fatalf("ephemeral flag not carried from refs: %+v", with.Agent.Skills)
	}
	assertEphemeralBriefUnchanged(t, without, with)
	assertPerTurnNamesEphemeral(t, with)

	// A later task where the same skill is resident reuses the cached bundle
	// and must list it: the flag belongs to the earlier claim, not the cache.
	plainRef := ephRef
	plainRef.Ephemeral = false
	later := claim("please verify", resRef, plainRef)
	if later.Agent.Skills[1].Ephemeral {
		t.Fatal("ephemeral flag leaked into the shared bundle cache")
	}
	if brief := renderBrief(t, t.TempDir(), later); !strings.Contains(brief, "- **skill-eph**") {
		t.Fatalf("resident skill missing from brief: %q", brief)
	}
}

func assertPerTurnNamesEphemeral(t *testing.T, task Task) {
	t.Helper()
	dir := t.TempDir()
	dirs := make(map[string]string, len(task.Agent.Skills))
	for _, s := range task.Agent.Skills {
		dirs[s.ID] = filepath.Join(dir, strings.ToLower(strings.ReplaceAll(s.Name, " ", "-")))
	}
	prompt, invocation := buildRuntimePrompt(task, "codex", dirs)
	if !strings.Contains(prompt, "Explicitly selected skills:\n- "+filepath.Base(dirs["skill-eph"])+"\n") {
		t.Fatalf("per-turn prompt does not name the ephemeral skill: %s", prompt)
	}
	if invocation == nil || len(invocation.Skills) != 1 || invocation.Skills[0].Directory != dirs["skill-eph"] {
		t.Fatalf("ephemeral skill not invoked for this turn: %+v", invocation)
	}
}
