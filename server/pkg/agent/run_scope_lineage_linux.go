//go:build linux

package agent

// Linux lets a process read the environment of every process its user owns,
// so the marker proves what the run started; see run_scope_lineage_darwin.go
// for why macOS needs more.
func trackRunScopeLineage(*runScope) {}

func runScopeLineageOf(int, uint64) *runScope { return nil }

func flushRunScopeLineage() {}
