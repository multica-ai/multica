package agent

import (
	"context"
	"regexp"
	"strings"
	"time"
)

func discoverQwenModels(ctx context.Context, runtimeCmd Command) (Catalog, error) {
	if runtimeCmd.Path == "" {
		runtimeCmd.Path = "qwen"
	}
	fallback := Catalog{Models: []Model{}, Fallback: true}
	probe, cleanup, err := runtimeCmd.withProbeDirectory()
	if err != nil {
		return fallback, nil
	}
	defer cleanup()
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	run := func(flag string) ([]byte, error) {
		cmd, _, _ := probe.execVia(runCtx, chooseQwenInvocation, probe.Path, []string{flag}, probe.logger)
		hideAgentWindow(cmd)
		return outputOwned(cmd, probe.logger)
	}
	help, err := run("--help")
	if err != nil || !qwenListModelsFlag.Match(help) {
		// Older CLIs still support the default and manual entry.
		return fallback, nil
	}
	out, err := run("--list-models")
	if err != nil {
		return fallback, nil
	}
	catalog, ok := parseQwenModelList(string(out))
	if !ok {
		return fallback, nil
	}
	return catalog, nil
}

var (
	qwenListModelsFlag = regexp.MustCompile(`(?m)^[ \t]+--list-models(?:[ \t]|$)`)
	qwenModelRow       = regexp.MustCompile(`^(.+?)\s+\(([^()\s]+)\)$`)
)

// Qwen prints a MODEL column with display names and, for configured
// providers, a parenthesized selection ID. The CLI does not identify a default.
func parseQwenModelList(output string) (Catalog, bool) {
	catalog := Catalog{Models: []Model{}}
	seen := make(map[string]bool)
	header := false
	for _, raw := range strings.Split(output, "\n") {
		line := strings.TrimSpace(raw)
		if !header {
			header = line == "MODEL"
			continue
		}
		if line == "" {
			continue
		}
		id, label := line, line
		if match := qwenModelRow.FindStringSubmatch(line); match != nil {
			label, id = match[1], match[2]
		}
		if len(strings.Fields(id)) != 1 {
			return Catalog{}, false
		}
		if !seen[id] {
			catalog.Models = append(catalog.Models, Model{ID: id, Label: label})
			seen[id] = true
		}
	}
	return catalog, header
}
