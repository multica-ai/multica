package handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/agentconfig"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/agent"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func validateAgentMaxConcurrentTasks(value int32) error {
	if err := agentconfig.ValidateMaxConcurrentTasks(value); err != nil {
		return fmt.Errorf("max_concurrent_tasks %w", err)
	}
	return nil
}

func defaultAndValidateAgentMaxConcurrentTasks(rawFields map[string]json.RawMessage, value *int32) error {
	raw, provided := rawFields["max_concurrent_tasks"]
	if !provided || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		*value = agentconfig.DefaultMaxConcurrentTasks
		return nil
	}
	return validateAgentMaxConcurrentTasks(*value)
}

func fallbackTupleKey(runtimeID, model, thinking, tier string) string {
	return runtimeID + "|" + model + "|" + thinking + "|" + tier
}

func (h *Handler) validateAndNormalizeFallbackRuntimes(
	r *http.Request,
	wsUUID pgtype.UUID,
	member db.Member,
	ownerID pgtype.UUID,
	primaryRuntimeID string,
	primaryModel, primaryThinking, primaryTier string,
	raw []service.FallbackRuntimeConfig,
) ([]byte, int, string) {
	if len(raw) > service.MaxFallbackRuntimes {
		return nil, http.StatusBadRequest, fmt.Sprintf("fallback_runtimes supports at most %d entries", service.MaxFallbackRuntimes)
	}
	if len(raw) == 0 {
		return []byte("[]"), 0, ""
	}

	seen := map[string]bool{}
	if primaryRuntimeID != "" {
		seen[fallbackTupleKey(primaryRuntimeID, strings.TrimSpace(primaryModel), strings.TrimSpace(primaryThinking), strings.TrimSpace(primaryTier))] = true
	}

	normalized := make([]service.FallbackRuntimeConfig, 0, len(raw))
	for i, item := range raw {
		ridStr := strings.TrimSpace(item.RuntimeID)
		if ridStr == "" {
			return nil, http.StatusBadRequest, fmt.Sprintf("fallback_runtimes[%d].runtime_id is required", i)
		}
		ruid, uuidErr := util.ParseUUID(ridStr)
		if uuidErr != nil || !ruid.Valid {
			return nil, http.StatusBadRequest, fmt.Sprintf("fallback_runtimes[%d].runtime_id must be a valid UUID", i)
		}
		runtime, err := h.Queries.GetAgentRuntimeForWorkspace(r.Context(), db.GetAgentRuntimeForWorkspaceParams{
			ID:          ruid,
			WorkspaceID: wsUUID,
		})
		if err != nil {
			return nil, http.StatusBadRequest, fmt.Sprintf("fallback_runtimes[%d].runtime_id is invalid", i)
		}
		if !h.canUseRuntimeForAgent(r, member, runtime) {
			return nil, http.StatusForbidden, "this runtime is private; ask its owner to grant you access before adding it as a fallback"
		}
		if runtime.Visibility == "private" && !service.RuntimeAllowsUser(runtime, ownerID) {
			return nil, http.StatusForbidden, "the agent owner does not have access to this fallback runtime"
		}

		var model, thinking, tier string
		if item.Model != nil {
			model = strings.TrimSpace(*item.Model)
		}
		if item.ThinkingLevel != nil {
			thinking = strings.TrimSpace(*item.ThinkingLevel)
		}
		if item.ServiceTier != nil {
			tier = strings.TrimSpace(*item.ServiceTier)
		}

		if !agent.IsKnownThinkingValue(runtime.Provider, thinking) {
			return nil, http.StatusBadRequest, thinkingLevelRejection(runtime.Provider, thinking)
		}
		if thinking != "" {
			switch h.acpThinkingDecision(r.Context(), runtime.Provider, runtime.ID, model, thinking) {
			case acpEffortAbsent:
				return nil, http.StatusBadRequest, thinkingCapabilityRejection(runtime.Provider)
			case acpEffortUnknown:
				return nil, http.StatusBadRequest, thinkingCapabilityUnknownRejection(runtime.Provider)
			}
		}
		if agent.ThinkingLevelRejectedWithoutModel(runtime.Provider) && thinking != "" && model == "" {
			return nil, http.StatusBadRequest, thinkingNeedsExplicitModelRejection(runtime.Provider)
		}
		if !agent.IsKnownServiceTier(runtime.Provider, tier) {
			return nil, http.StatusBadRequest, fmt.Sprintf("service_tier %q is not a recognised value for runtime %q", tier, runtime.Provider)
		}

		canonID := uuidToString(runtime.ID)
		key := fallbackTupleKey(canonID, model, thinking, tier)
		if seen[key] {
			return nil, http.StatusBadRequest, "fallback_runtimes must not contain duplicates or match the primary runtime configuration"
		}
		seen[key] = true

		entry := service.FallbackRuntimeConfig{RuntimeID: canonID}
		if model != "" {
			m := model
			entry.Model = &m
		}
		if thinking != "" {
			t := thinking
			entry.ThinkingLevel = &t
		}
		if tier != "" {
			st := tier
			entry.ServiceTier = &st
		}
		normalized = append(normalized, entry)
	}

	encoded, err := json.Marshal(normalized)
	if err != nil {
		return nil, http.StatusInternalServerError, "failed to encode fallback_runtimes"
	}
	return encoded, 0, ""
}
