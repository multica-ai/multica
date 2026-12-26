package daemon

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/multica-ai/multica/server/pkg/agent"
)

func TestAmpSkillsIncludeHostedWithoutShadowingLocal(t *testing.T) {
	home := t.TempDir()
	redirectTestHome(t, home)
	writeTestLocalSkill(t, filepath.Join(home, ".config", "amp", "skills"), "local", map[string]string{"SKILL.md": "---\nname: local\ndescription: local skill\n---\n"})
	d := freshDaemon("http://unused.invalid")
	binary := fakeExecutable(t, "amp")
	d.cfg.Agents = map[string]AgentEntry{"amp": {Path: binary}}
	previous := discoverAmpPersonalSkills
	t.Cleanup(func() { discoverAmpPersonalSkills = previous })
	discoverAmpPersonalSkills = func(_ context.Context, cmd agent.Command) ([]agent.AmpHostedSkill, error) {
		if cmd.Path != binary {
			t.Fatalf("wrong command: %+v", cmd)
		}
		return []agent.AmpHostedSkill{{Name: "hosted", Description: "personal"}, {Name: "local"}}, nil
	}
	skills, supported, err := d.listLocalSkills(t.Context(), Runtime{ID: "test", Provider: "amp"})
	if err != nil || !supported || len(skills) != 2 {
		t.Fatalf("got %+v, %v, %v", skills, supported, err)
	}
	if skills[0].Name != "hosted" || skills[0].Root != "hosted" || skills[0].CanDisable || skills[1].Name != "local" || skills[1].Root == "hosted" {
		t.Fatalf("wrong inventory: %+v", skills)
	}
	discoverAmpPersonalSkills = func(context.Context, agent.Command) ([]agent.AmpHostedSkill, error) {
		return nil, errors.New("unavailable")
	}
	if _, _, err := d.listLocalSkills(t.Context(), Runtime{ID: "test", Provider: "amp"}); err == nil {
		t.Fatal("discovery failure was hidden")
	}
}

func TestAmpSkillsUseSelectedProfileAndFailIfUnavailable(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	d := freshDaemon("http://unused.invalid")
	rt := Runtime{ID: "amp-profile", Provider: "amp", ProfileID: "profile"}
	d.runtimeIndex = map[string]Runtime{rt.ID: rt}
	d.profileLaunchSpecs = map[string]profileLaunchSpec{rt.ProfileID: {path: "/custom/amp", fixedArgs: nil}}
	previous := discoverAmpPersonalSkills
	t.Cleanup(func() { discoverAmpPersonalSkills = previous })
	discoverAmpPersonalSkills = func(_ context.Context, cmd agent.Command) ([]agent.AmpHostedSkill, error) {
		if cmd.Path != "/custom/amp" {
			t.Fatalf("wrong command: %+v", cmd)
		}
		return []agent.AmpHostedSkill{{Name: "personal"}}, nil
	}
	skills, supported, err := d.listLocalSkills(t.Context(), rt)
	if err != nil || !supported || len(skills) != 1 || skills[0].Name != "personal" {
		t.Fatalf("got %+v, %v, %v", skills, supported, err)
	}
	delete(d.profileLaunchSpecs, rt.ProfileID)
	if _, _, err := d.listLocalSkills(t.Context(), rt); err == nil {
		t.Fatal("missing profile fell back to default command")
	}
}
