package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/agentsecret"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Agent presets are named layers of agent settings. A preset may extend one
// parent preset; an agent may inherit from one base preset; an issue or a chat
// session may select a run preset, which applies only when the agent that
// claims the run allows it. Every run resolves its settings the same way, in
// one place:
//
//	base preset chain (root first) → the agent's own settings → run preset chain
//
// Merge rules, per field:
//   - model, thinking_level: the last layer that sets a non-empty value wins.
//   - instructions: each layer's text is appended to what came before
//     (separated by a blank line). A layer whose instructions_mode is
//     "replace" discards what came before, even when its own text is empty.
//   - custom_args: each layer's list is appended. custom_args_mode "replace"
//     discards what came before, even when its own list is empty.
//
// The agent's own layer always appends and never clears: an empty agent field
// means "inherit". Presets hold no secrets; a launch argument that looks like
// a credential is refused, so credentials stay on the agent, where they are
// sealed and redacted.

const (
	PresetModeAppend  = "append"
	PresetModeReplace = "replace"

	// MaxPresetDepth bounds a preset chain (the preset plus its ancestors).
	MaxPresetDepth = 8

	MaxPresetNameRunes         = 100
	MaxPresetDescriptionRunes  = 1000
	MaxPresetModelRunes        = 200
	MaxPresetInstructionsRunes = 100000
	MaxPresetCustomArgs        = 64
	MaxPresetCustomArgRunes    = 4096
)

// Source labels reported by ResolveAgentSettings.
const (
	SettingsSourceAgent = "agent"
)

var thinkingLevelTokenRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// ErrPresetCycle is returned when a preset's parent chain loops back on itself.
var ErrPresetCycle = errors.New("preset parent chain contains a cycle")

// ErrPresetTooDeep is returned when a preset chain exceeds MaxPresetDepth.
var ErrPresetTooDeep = fmt.Errorf("preset chain is deeper than %d presets", MaxPresetDepth)

// ErrPresetMissing is returned when a preset in a chain no longer exists.
var ErrPresetMissing = errors.New("preset chain references a preset that does not exist")

// PresetSettings is the settings document stored on a preset.
type PresetSettings struct {
	Model            string   `json:"model,omitempty"`
	ThinkingLevel    string   `json:"thinking_level,omitempty"`
	Instructions     string   `json:"instructions,omitempty"`
	InstructionsMode string   `json:"instructions_mode,omitempty"`
	CustomArgs       []string `json:"custom_args,omitempty"`
	CustomArgsMode   string   `json:"custom_args_mode,omitempty"`
}

// ParsePresetSettings decodes and validates a settings document. Unknown
// fields are refused so a typo cannot silently do nothing. An empty or null
// document is an empty layer.
func ParsePresetSettings(raw []byte) (PresetSettings, error) {
	var s PresetSettings
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return s, nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return PresetSettings{}, fmt.Errorf("settings: %w", err)
	}
	if dec.More() {
		return PresetSettings{}, errors.New("settings: unexpected data after the settings object")
	}
	return s, s.Validate()
}

// Validate checks the document and normalizes nothing; callers store what
// they validated.
func (s PresetSettings) Validate() error {
	if strings.TrimSpace(s.Model) != s.Model {
		return errors.New("settings.model must not have leading or trailing spaces")
	}
	if utf8.RuneCountInString(s.Model) > MaxPresetModelRunes {
		return fmt.Errorf("settings.model must be at most %d characters", MaxPresetModelRunes)
	}
	if s.ThinkingLevel != "" && !thinkingLevelTokenRe.MatchString(s.ThinkingLevel) {
		return fmt.Errorf("settings.thinking_level %q is not a valid level (lowercase letters, digits, - and _)", s.ThinkingLevel)
	}
	if utf8.RuneCountInString(s.Instructions) > MaxPresetInstructionsRunes {
		return fmt.Errorf("settings.instructions must be at most %d characters", MaxPresetInstructionsRunes)
	}
	if !validPresetMode(s.InstructionsMode) {
		return fmt.Errorf("settings.instructions_mode must be %q or %q", PresetModeAppend, PresetModeReplace)
	}
	if !validPresetMode(s.CustomArgsMode) {
		return fmt.Errorf("settings.custom_args_mode must be %q or %q", PresetModeAppend, PresetModeReplace)
	}
	if len(s.CustomArgs) > MaxPresetCustomArgs {
		return fmt.Errorf("settings.custom_args may hold at most %d arguments", MaxPresetCustomArgs)
	}
	for i, arg := range s.CustomArgs {
		if arg == "" {
			return fmt.Errorf("settings.custom_args[%d] is empty", i)
		}
		if utf8.RuneCountInString(arg) > MaxPresetCustomArgRunes {
			return fmt.Errorf("settings.custom_args[%d] must be at most %d characters", i, MaxPresetCustomArgRunes)
		}
	}
	if i := agentsecret.FirstSecretArg(s.CustomArgs); i >= 0 {
		return fmt.Errorf("settings.custom_args[%d] looks like a credential; presets are shared and unsealed, so keep credentials in the agent's own custom args or env", i)
	}
	return nil
}

func validPresetMode(mode string) bool {
	return mode == "" || mode == PresetModeAppend || mode == PresetModeReplace
}

// ValidatePresetName checks a preset name.
func ValidatePresetName(name string) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("name is required")
	}
	if strings.TrimSpace(name) != name {
		return errors.New("name must not have leading or trailing spaces")
	}
	if utf8.RuneCountInString(name) > MaxPresetNameRunes {
		return fmt.Errorf("name must be at most %d characters", MaxPresetNameRunes)
	}
	return nil
}

// SettingsLayer is one input to ResolveAgentSettings.
type SettingsLayer struct {
	// Source names the layer in the resolved output, for example
	// "preset:reviewer" or "agent".
	Source   string
	Settings PresetSettings
}

// ResolvedSettings is the effective configuration of one run, with the
// layer each value came from. Appended fields list every contributing layer in
// order.
type ResolvedSettings struct {
	Model         string   `json:"model"`
	ThinkingLevel string   `json:"thinking_level"`
	Instructions  string   `json:"instructions"`
	CustomArgs    []string `json:"custom_args"`
	Sources       Sources  `json:"sources"`
}

// Sources records where each resolved value came from. Empty means no layer
// set it (the runtime default applies).
type Sources struct {
	Model         string   `json:"model,omitempty"`
	ThinkingLevel string   `json:"thinking_level,omitempty"`
	Instructions  []string `json:"instructions"`
	CustomArgs    []string `json:"custom_args"`
}

// ResolveAgentSettings merges layers in order (first = lowest precedence).
func ResolveAgentSettings(layers []SettingsLayer) ResolvedSettings {
	out := ResolvedSettings{
		CustomArgs: []string{},
		Sources:    Sources{Instructions: []string{}, CustomArgs: []string{}},
	}
	for _, layer := range layers {
		s := layer.Settings
		if s.Model != "" {
			out.Model = s.Model
			out.Sources.Model = layer.Source
		}
		if s.ThinkingLevel != "" {
			out.ThinkingLevel = s.ThinkingLevel
			out.Sources.ThinkingLevel = layer.Source
		}
		if s.InstructionsMode == PresetModeReplace {
			out.Instructions = s.Instructions
			out.Sources.Instructions = []string{}
			if s.Instructions != "" {
				out.Sources.Instructions = append(out.Sources.Instructions, layer.Source)
			}
		} else if strings.TrimSpace(s.Instructions) != "" {
			if strings.TrimSpace(out.Instructions) == "" {
				out.Instructions = s.Instructions
			} else {
				out.Instructions = strings.TrimRight(out.Instructions, "\n") + "\n\n" + s.Instructions
			}
			out.Sources.Instructions = append(out.Sources.Instructions, layer.Source)
		}
		if s.CustomArgsMode == PresetModeReplace {
			out.CustomArgs = append([]string{}, s.CustomArgs...)
			out.Sources.CustomArgs = []string{}
			if len(s.CustomArgs) > 0 {
				out.Sources.CustomArgs = append(out.Sources.CustomArgs, layer.Source)
			}
		} else if len(s.CustomArgs) > 0 {
			out.CustomArgs = append(out.CustomArgs, s.CustomArgs...)
			out.Sources.CustomArgs = append(out.Sources.CustomArgs, layer.Source)
		}
	}
	return out
}

// AgentSettingsLayer is the agent's own layer: its model, thinking level,
// instructions and (already opened) custom args. It always appends.
func AgentSettingsLayer(a db.Agent, customArgs []string) SettingsLayer {
	return SettingsLayer{
		Source: SettingsSourceAgent,
		Settings: PresetSettings{
			Model:         strings.TrimSpace(a.Model.String),
			ThinkingLevel: strings.TrimSpace(a.ThinkingLevel.String),
			Instructions:  a.Instructions,
			CustomArgs:    customArgs,
		},
	}
}

// PresetGetter loads one preset of a workspace.
type PresetGetter interface {
	GetAgentPresetInWorkspace(ctx context.Context, arg db.GetAgentPresetInWorkspaceParams) (db.AgentPreset, error)
}

// LoadPresetChain returns the preset and its ancestors, root first. It fails
// on a cycle, a chain deeper than MaxPresetDepth, or a missing ancestor.
func LoadPresetChain(ctx context.Context, q PresetGetter, workspaceID, presetID pgtype.UUID) ([]db.AgentPreset, error) {
	var chain []db.AgentPreset
	seen := map[[16]byte]bool{}
	id := presetID
	for id.Valid {
		if seen[id.Bytes] {
			return nil, ErrPresetCycle
		}
		if len(chain) >= MaxPresetDepth {
			return nil, ErrPresetTooDeep
		}
		seen[id.Bytes] = true
		p, err := q.GetAgentPresetInWorkspace(ctx, db.GetAgentPresetInWorkspaceParams{ID: id, WorkspaceID: workspaceID})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, ErrPresetMissing
			}
			return nil, err
		}
		chain = append(chain, p)
		id = p.ParentID
	}
	// Reverse to root first.
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	return chain, nil
}

// PresetChainLayers turns a root-first chain into settings layers labelled
// prefix + preset name. A stored document that no longer parses is skipped
// rather than failing the run; writes validate, so this only guards against
// rows edited outside the API.
func PresetChainLayers(chain []db.AgentPreset, prefix string) []SettingsLayer {
	layers := make([]SettingsLayer, 0, len(chain))
	for _, p := range chain {
		s, err := ParsePresetSettings(p.Settings)
		if err != nil {
			continue
		}
		layers = append(layers, SettingsLayer{Source: prefix + p.Name, Settings: s})
	}
	return layers
}

// Source label prefixes for preset layers.
const (
	SettingsSourceBasePrefix = "preset:"
	SettingsSourceRunPrefix  = "run preset:"
)
