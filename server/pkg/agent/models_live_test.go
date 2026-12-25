package agent

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// countingModelProbe is a stand-in agent CLI whose list-models answer is a file
// the test rewrites between calls, and which counts its real probes in a file.
// A test can therefore change the catalog and see whether the next call
// noticed, without waiting for a cache window to expire.
type countingModelProbe struct {
	t     *testing.T
	dir   string
	fake  string
	reply string
}

func newCountingModelProbe(t *testing.T) *countingModelProbe {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}
	probe := &countingModelProbe{t: t, dir: t.TempDir()}
	probe.reply = filepath.Join(probe.dir, "reply")
	probe.fake = filepath.Join(probe.dir, "claude")
	probe.SetReply("model-a")
	writeTestExecutable(t, probe.fake, []byte("#!/bin/sh\n"+
		"if [ \"$1\" != \"--print\" ]; then echo '2.1.358 (Claude Code)'; exit 0; fi\n"+
		"cat > /dev/null\n"+
		"echo x >> '"+filepath.Join(probe.dir, "probes")+"'\n"+
		"cat '"+probe.reply+"'\n"))
	return probe
}

// SetReply makes the stand-in answer list_models with models, one row each.
func (p *countingModelProbe) SetReply(models ...string) {
	p.t.Helper()
	reply := `{"type":"control_response","response":{"subtype":"success","request_id":"multica-list-models","response":{"models":[`
	for i, model := range models {
		if i > 0 {
			reply += ","
		}
		reply += `{"value":"` + model + `","resolvedModel":"` + model + `","displayName":"` + model + `"}`
	}
	reply += `]}}}` + "\n"
	if err := os.WriteFile(p.reply, []byte(reply), 0o600); err != nil {
		p.t.Fatalf("write reply: %v", err)
	}
}

// Probes reports how many list-models round trips the stand-in has served.
// Version and help probes are not counted: they are what the static fallback
// runs, not the catalog read being tested.
func (p *countingModelProbe) Probes() int {
	p.t.Helper()
	data, err := os.ReadFile(filepath.Join(p.dir, "probes"))
	if err != nil {
		return 0
	}
	return len(splitNonEmptyLines(string(data)))
}

func liveCatalogIDs(c Catalog) []string {
	ids := make([]string, 0, len(c.Models))
	for _, m := range c.Models {
		ids = append(ids, m.ID)
	}
	return ids
}

// forgetModelCache removes a memo entry and waits for any background refresh
// holding it to finish, so a test never races another test's goroutine.
func forgetModelCache(t *testing.T, key string) {
	t.Helper()
	modelCacheMu.Lock()
	delete(modelCache, key)
	modelCacheMu.Unlock()
	waitLifecycleRefreshIdle(t, key)
	modelCacheMu.Lock()
	delete(modelCache, key)
	modelCacheMu.Unlock()
}

// TestListModelsLiveSeesCatalogChangedInsideFreshWindow is the regression for
// the model picker's refresh action. The server asks the daemon for a live
// answer, but the daemon served every list request from its memo, so a catalog
// that changed inside the memo's fresh window stayed invisible until the
// window expired.
func TestListModelsLiveSeesCatalogChangedInsideFreshWindow(t *testing.T) {
	probe := newCountingModelProbe(t)
	cmd := NewCommand(probe.fake, nil)
	key := discoveryCacheKey("claude", cmd)
	t.Cleanup(func() { forgetModelCache(t, key) })

	cached, err := ListModels(t.Context(), "claude", cmd)
	if err != nil || len(cached.Models) != 1 || cached.Models[0].ID != "model-a" {
		t.Fatalf("ListModels = %+v, %v", cached, err)
	}

	probe.SetReply("model-a", "model-b")
	live, err := ListModelsLive(t.Context(), "claude", cmd)
	if err != nil {
		t.Fatalf("ListModelsLive: %v", err)
	}
	if got := liveCatalogIDs(live); len(got) != 2 || got[0] != "model-a" || got[1] != "model-b" {
		t.Fatalf("ListModelsLive = %v, want the changed catalog [model-a model-b]", got)
	}

	// A live read that succeeded refreshes the memo, so the cached path serves
	// the new catalog too instead of answering from the pre-change snapshot.
	cached, err = ListModels(t.Context(), "claude", cmd)
	if err != nil || len(cached.Models) != 2 {
		t.Fatalf("ListModels after a live read = %+v, %v, want the refreshed catalog", cached, err)
	}
	if got := probe.Probes(); got != 2 {
		t.Fatalf("probed %d times, want 2: one per uncached read", got)
	}
}

// TestListModelsLiveFallsBackToLastVerifiedCatalog covers a live read whose
// discovery fails. Reporting the provider's static stand-in instead would tell
// the server to hold its older snapshot, so the last verified answer is served
// unflagged and the server accepts it as current.
func TestListModelsLiveFallsBackToLastVerifiedCatalog(t *testing.T) {
	probe := newCountingModelProbe(t)
	cmd := NewCommand(probe.fake, nil)
	key := discoveryCacheKey("claude", cmd)
	t.Cleanup(func() { forgetModelCache(t, key) })

	if _, err := ListModels(t.Context(), "claude", cmd); err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	// A reply that is not a control response fails discovery without being
	// remembered as an unsupported CLI, unlike the unsupported-subtype answer.
	if err := os.WriteFile(probe.reply, []byte("garbage that is not a control response\n"), 0o600); err != nil {
		t.Fatalf("write reply: %v", err)
	}

	live, err := ListModelsLive(t.Context(), "claude", cmd)
	if err != nil {
		t.Fatalf("ListModelsLive: %v", err)
	}
	if got := liveCatalogIDs(live); len(got) != 1 || got[0] != "model-a" {
		t.Fatalf("ListModelsLive = %v, want the last verified catalog [model-a]", got)
	}
	if live.Fallback {
		t.Errorf("a last verified catalog must not be flagged Fallback: the server would keep its older snapshot instead of accepting it, got %+v", live)
	}
}

// TestListModelsLiveWithoutVerifiedCatalogUsesProviderAnswer covers a runtime
// whose memo is empty when the live read fails: there is no previous catalog
// to serve, so the provider's own fallback answer is returned.
func TestListModelsLiveWithoutVerifiedCatalogUsesProviderAnswer(t *testing.T) {
	probe := newCountingModelProbe(t)
	cmd := NewCommand(probe.fake, nil)
	key := discoveryCacheKey("claude", cmd)
	t.Cleanup(func() { forgetModelCache(t, key) })
	if err := os.WriteFile(probe.reply, []byte("garbage that is not a control response\n"), 0o600); err != nil {
		t.Fatalf("write reply: %v", err)
	}

	live, err := ListModelsLive(t.Context(), "claude", cmd)
	if err != nil {
		t.Fatalf("ListModelsLive: %v", err)
	}
	if !live.Fallback || len(live.Models) != len(claudeStaticModels()) {
		t.Fatalf("ListModelsLive = %+v, want the static catalog flagged Fallback", live)
	}
}
