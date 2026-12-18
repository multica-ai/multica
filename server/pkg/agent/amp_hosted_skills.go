package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

// AmpHostedSkill is metadata returned by Amp for an effective personal skill.
type AmpHostedSkill struct {
	Name        string
	Description string
}

// DiscoverAmpPersonalSkills asks Amp for its effective user-level inventory.
// A separate working directory avoids including skills belonging to the
// daemon's current project. No model request is made.
func DiscoverAmpPersonalSkills(ctx context.Context, runtimeCmd Command) ([]AmpHostedSkill, error) {
	dir, err := os.MkdirTemp("", "multica-amp-skills-*")
	if err != nil {
		return nil, fmt.Errorf("create Amp skill probe directory: %w", err)
	}
	defer os.RemoveAll(dir)
	runCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := runtimeCmd.exec(runCtx, "skills", "list", "--json")
	cmd.Dir = dir
	cmd.Env = replaceEnvValue(os.Environ(), "AMP_SKIP_UPDATE_CHECK", "1")
	cmd.Stdin = bytes.NewReader(nil)
	const maxInventorySize = 8 << 20
	var output cappedAmpInventory
	cmd.Stdout = &output
	cmd.Stderr = io.Discard // Amp diagnostics may contain credentials or private paths.
	hideAgentWindow(cmd)
	if err := runOwned(cmd, runtimeCmd.logger); err != nil {
		if runCtx.Err() != nil {
			return nil, fmt.Errorf("Amp skill discovery: %w", runCtx.Err())
		}
		return nil, errors.New("Amp skill discovery failed")
	}
	if output.overflow {
		return nil, fmt.Errorf("Amp skill inventory exceeds %d bytes", maxInventorySize)
	}
	return parseAmpPersonalSkills(output.buffer.Bytes())
}

type cappedAmpInventory struct {
	buffer   bytes.Buffer
	overflow bool
}

func (b *cappedAmpInventory) Write(p []byte) (int, error) {
	const maxInventorySize = 8 << 20
	if b.buffer.Len()+len(p) > maxInventorySize {
		b.overflow = true
		return len(p), nil
	}
	return b.buffer.Write(p)
}

func parseAmpPersonalSkills(data []byte) ([]AmpHostedSkill, error) {
	var inventory struct {
		Skills *[]struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Source      string `json:"source"`
		} `json:"skills"`
		Errors []json.RawMessage `json:"errors"`
	}
	if err := json.Unmarshal(data, &inventory); err != nil || inventory.Skills == nil {
		return nil, errors.New("Amp returned an invalid skill inventory")
	}
	if len(inventory.Errors) != 0 {
		return nil, errors.New("Amp reported an error discovering skills")
	}
	result := make([]AmpHostedSkill, 0)
	seen := make(map[string]bool)
	for _, skill := range *inventory.Skills {
		if skill.Source != "global-user" {
			continue
		}
		if skill.Name == "" || seen[skill.Name] {
			return nil, errors.New("Amp returned an invalid personal skill name")
		}
		seen[skill.Name] = true
		result = append(result, AmpHostedSkill{Name: skill.Name, Description: skill.Description})
	}
	return result, nil
}
