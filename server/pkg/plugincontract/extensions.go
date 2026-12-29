package plugincontract

import (
	"fmt"
	"strings"
)

// Extension contract for workspace page surfaces, host-managed structured
// entities, and plugin-owned agent entities. Everything new lives in this file
// so the existing v1 manifest contract stays a small, stable surface to merge
// against upstream releases.

const (
	// SurfacePage occupies the workspace main content area at a dedicated route
	// with a sidebar entry contributed by the host.
	SurfacePage = "page"

	// ScopeDataRead and ScopeDataWrite gate /v1/data/{entity} on host-managed
	// plugin entity tables. There is no raw SQL scope.
	ScopeDataRead  = "data:read"
	ScopeDataWrite = "data:write"

	EntityFieldString    = "string"
	EntityFieldNumber    = "number"
	EntityFieldBool      = "bool"
	EntityFieldDatetime  = "datetime"
	EntityFieldReference = "reference"

	EntityRefIssue  = "issue"
	EntityRefTask   = "task"
	EntityRefAgent  = "agent"
	EntityRefMember = "member"

	MaxPluginEntities = 16
	MaxEntityFields   = 32
)

// AgentContribution declares a workspace-scoped agent owned by this plugin
// installation. Its identity is `plugin:<plugin_key>:<key>` in agent.system_key,
// which keeps the agent namespace disjoint from user-created agents without a
// second lifecycle table.
type AgentContribution struct {
	Key            string `json:"key"`
	Name           string `json:"name"`
	Description    string `json:"description,omitempty"`
	Instructions   string `json:"instructions"`
	Model          string `json:"model,omitempty"`
	PermissionMode string `json:"permission_mode,omitempty"`
	// Tools optionally narrows which of this plugin's agent hooks the agent can
	// invoke. Empty means all agent-trigger hooks declared by the same plugin.
	Tools []string `json:"tools,omitempty"`
}

// EntityContribution declares a host-managed structured table for one plugin
// installation. The host creates an isolated physical table and exposes
// parameterized CRUD at /v1/data/{entity}; the plugin never receives SQL or
// database credentials.
type EntityContribution struct {
	Key    string        `json:"key"`
	Name   string        `json:"name"`
	Fields []EntityField `json:"fields"`
}

// EntityField is one typed, validated column of a plugin entity. `reference`
// fields are checked against a core table in the same workspace on write.
type EntityField struct {
	Key      string `json:"key"`
	Type     string `json:"type"`
	Required bool   `json:"required,omitempty"`
	Index    bool   `json:"index,omitempty"`
	RefType  string `json:"ref_type,omitempty"`
}

// ValidateExtensions checks the contributions added on top of the v1 manifest.
// It is called at the end of Manifest.Validate so one wire contract governs
// preview, publish, and install.
func ValidateExtensions(m Manifest) error {
	agentHookKeys := map[string]bool{}
	for _, hook := range m.Contributes.Hooks {
		for _, trigger := range hook.Triggers {
			if trigger == TriggerAgent {
				agentHookKeys[hook.Key] = true
			}
		}
	}
	agentKeys := map[string]bool{}
	for index, agent := range m.Contributes.Agents {
		field := fmt.Sprintf("contributes.agents[%d]", index)
		if !contributionKeyPattern.MatchString(agent.Key) {
			return fmt.Errorf("%s.key is invalid", field)
		}
		if agentKeys[agent.Key] {
			return fmt.Errorf("duplicate agent key %q", agent.Key)
		}
		agentKeys[agent.Key] = true
		if err := validateDisplayText(field+".name", agent.Name, 160); err != nil {
			return err
		}
		if len(agent.Description) > 2000 || strings.ContainsAny(agent.Description, "\r") {
			return fmt.Errorf("%s.description must be single-line and at most 2000 bytes", field)
		}
		if strings.TrimSpace(agent.Instructions) == "" || len(agent.Instructions) > 8000 {
			return fmt.Errorf("%s.instructions must be non-empty and at most 8000 bytes", field)
		}
		if len(agent.Model) > 128 || strings.ContainsAny(agent.Model, "\r\n") {
			return fmt.Errorf("%s.model must be a single-line model name of at most 128 bytes", field)
		}
		if agent.PermissionMode != "" && agent.PermissionMode != "public_to" {
			return fmt.Errorf("%s.permission_mode must be public_to (workspace members can invoke the agent)", field)
		}
		if len(agent.Tools) > 32 {
			return fmt.Errorf("%s.tools must not exceed 32 entries", field)
		}
		toolSeen := map[string]bool{}
		for _, tool := range agent.Tools {
			if !agentHookKeys[tool] {
				return fmt.Errorf("%s.tools references %q, which is not an agent-trigger hook of this plugin", field, tool)
			}
			if toolSeen[tool] {
				return fmt.Errorf("%s.tools contains duplicate value %q", field, tool)
			}
			toolSeen[tool] = true
		}
	}
	if len(m.Contributes.Entities) > MaxPluginEntities {
		return fmt.Errorf("contributes.entities must not exceed %d entries", MaxPluginEntities)
	}
	entityKeys := map[string]bool{}
	for index, entity := range m.Contributes.Entities {
		field := fmt.Sprintf("contributes.entities[%d]", index)
		if !contributionKeyPattern.MatchString(entity.Key) {
			return fmt.Errorf("%s.key is invalid", field)
		}
		if len(entity.Key) > 30 {
			return fmt.Errorf("%s.key must be at most 30 bytes to fit a generated table name", field)
		}
		if entityKeys[entity.Key] {
			return fmt.Errorf("duplicate entity key %q", entity.Key)
		}
		entityKeys[entity.Key] = true
		if err := validateDisplayText(field+".name", entity.Name, 160); err != nil {
			return err
		}
		if len(entity.Fields) == 0 || len(entity.Fields) > MaxEntityFields {
			return fmt.Errorf("%s.fields must contain between 1 and %d entries", field, MaxEntityFields)
		}
		fieldKeys := map[string]bool{}
		for fieldIndex, item := range entity.Fields {
			itemField := fmt.Sprintf("%s.fields[%d]", field, fieldIndex)
			if !contributionKeyPattern.MatchString(item.Key) {
				return fmt.Errorf("%s.key is invalid", itemField)
			}
			if IsReservedEntityField(item.Key) {
				return fmt.Errorf("%s.key %q is reserved for host-managed columns", itemField, item.Key)
			}
			if fieldKeys[item.Key] {
				return fmt.Errorf("%s contains duplicate field %q", field, item.Key)
			}
			fieldKeys[item.Key] = true
			switch item.Type {
			case EntityFieldString, EntityFieldNumber, EntityFieldBool, EntityFieldDatetime:
				if item.RefType != "" {
					return fmt.Errorf("%s.ref_type is only valid for reference fields", itemField)
				}
			case EntityFieldReference:
				switch item.RefType {
				case EntityRefIssue, EntityRefTask, EntityRefAgent, EntityRefMember:
				default:
					return fmt.Errorf("%s.ref_type must be one of issue, task, agent, member", itemField)
				}
			default:
				return fmt.Errorf("%s.type is unsupported: %q", itemField, item.Type)
			}
		}
	}
	return nil
}

// IsReservedEntityField reports whether a field name collides with the columns
// the host owns on every generated plugin entity table.
func IsReservedEntityField(key string) bool {
	switch key {
	case "id", "workspace_id", "created_by", "created_at", "updated_at":
		return true
	default:
		return false
	}
}

// PageSurfaces returns the `page` surfaces declared by a manifest.
func (m Manifest) PageSurfaces() []Surface {
	pages := make([]Surface, 0)
	for _, surface := range m.Contributes.Surfaces {
		if surface.Type == SurfacePage {
			pages = append(pages, surface)
		}
	}
	return pages
}

// EntityByKey finds one declared entity contribution.
func (m Manifest) EntityByKey(key string) (EntityContribution, bool) {
	for _, entity := range m.Contributes.Entities {
		if entity.Key == key {
			return entity, true
		}
	}
	return EntityContribution{}, false
}

// AgentByKey finds one declared agent contribution.
func (m Manifest) AgentByKey(key string) (AgentContribution, bool) {
	for _, agent := range m.Contributes.Agents {
		if agent.Key == key {
			return agent, true
		}
	}
	return AgentContribution{}, false
}

// PluginAgentSystemKey is the deterministic namespace for a plugin-owned
// agent. `kind = 'system'` plus this key keeps it out of the user-agent list
// filters while remaining resolvable by the ordinary task dispatch path.
func PluginAgentSystemKey(pluginKey, agentKey string) string {
	return "plugin:" + pluginKey + ":" + agentKey
}
