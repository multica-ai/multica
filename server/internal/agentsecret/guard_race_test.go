//go:build race

package agentsecret

// Match the test binary's race mode so packages.Load reuses the warm -race
// build cache instead of compiling a second non-race copy of the module.
var guardBuildFlags = []string{"-race"}
