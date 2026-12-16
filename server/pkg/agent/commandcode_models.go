package agent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
)

// commandCodeCatalogEndpoint is Command Code's live model catalog.
//
// The CLI keeps this URL in its own bundle (`/provider/v1/models?view=client`)
// and reads it the same way: fetch, cache, and treat the cached copy as the
// source of truth for what `/model` and `--effort` accept. Multica reads the
// same endpoint instead of the CLI's on-disk cache, because the cache path is
// keyed by an endpoint hash and schema version that only the CLI knows, and a
// stale or foreign cache would silently describe a different account's catalog.
//
// The response is unauthenticated today. A 401/403 is treated as "no catalog"
// rather than an error the caller must handle: an empty catalog leaves manual
// model entry available, which is exactly the pre-discovery behaviour.
const commandCodeCatalogEndpoint = "https://api.commandcode.ai/provider/v1/models?view=client"

// commandCodeCatalogSchemaVersion is the only catalog schema this parser
// understands. A newer schema may rename or restructure fields, and guessing
// past that would attach wrong efforts to the wrong models - a failure that
// only surfaces as a rejected launch. An unrecognised schema returns an empty
// catalog instead, so the provider degrades to manual entry.
const commandCodeCatalogSchemaVersion = 1

// commandCodeCatalogTimeout bounds one catalog fetch. The endpoint answers in
// well under a second on a normal link; the ceiling exists so a black-holed
// connection cannot stall a daemon's skill/model refresh.
const commandCodeCatalogTimeout = 10 * time.Second

// commandCodeHTTPClient is a package var so tests can substitute a transport.
var commandCodeHTTPClient = &http.Client{Timeout: commandCodeCatalogTimeout}

// commandCodeCatalogPayload is the subset of the catalog response Multica
// consumes. Fields it does not use are deliberately absent: the parser is the
// contract, so a field appearing upstream cannot silently change behaviour.
type commandCodeCatalogPayload struct {
	SchemaVersion int                      `json:"schemaVersion"`
	Data          []commandCodeCatalogItem `json:"data"`
}

type commandCodeCatalogItem struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	ReasoningEfforts []string `json:"reasoningEfforts"`
	Display          struct {
		Label string `json:"label"`
		Group string `json:"group"`
	} `json:"display"`
}

// discoverCommandCodeModels fetches Command Code's live model catalog and maps
// each entry onto a Model, including the per-model reasoning-effort list that
// decides whether the effort picker appears for that model.
//
// Every failure mode returns an empty catalog and a nil error. Discovery is a
// UI affordance here, not a gate: a provider whose catalog cannot be read must
// still accept manual model entry, and re-reporting a network blip as an error
// would only add noise to a daemon refresh loop.
func discoverCommandCodeModels(ctx context.Context, _ Command) (Catalog, error) {
	models := fetchCommandCodeModels(ctx)
	if len(models) == 0 {
		return Catalog{Models: []Model{}}, nil
	}
	return Catalog{Models: models}, nil
}

func fetchCommandCodeModels(ctx context.Context) []Model {
	fetchCtx, cancel := context.WithTimeout(ctx, commandCodeCatalogTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, commandCodeCatalogEndpoint, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Accept", "application/json")

	resp, err := commandCodeHTTPClient.Do(req)
	if err != nil {
		return nil
	}
	defer func() {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		return nil
	}

	// A bound keeps a misbehaving endpoint from filling memory in a daemon that
	// refreshes on a timer. 4 MiB is ~50x the current payload.
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil
	}
	return parseCommandCodeCatalog(raw)
}

// parseCommandCodeCatalog turns a catalog response into Models. An unreadable
// schema version yields no models rather than a best-effort guess.
func parseCommandCodeCatalog(raw []byte) []Model {
	var payload commandCodeCatalogPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil
	}
	if payload.SchemaVersion != commandCodeCatalogSchemaVersion {
		return nil
	}

	models := make([]Model, 0, len(payload.Data))
	for _, item := range payload.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			continue
		}
		label := strings.TrimSpace(item.Display.Label)
		if label == "" {
			label = strings.TrimSpace(item.Name)
		}
		if label == "" {
			label = id
		}
		models = append(models, Model{
			ID:       id,
			Label:    label,
			Provider: strings.TrimSpace(item.Display.Group),
			Thinking: commandCodeThinking(item.ReasoningEfforts),
		})
	}
	return models
}

// commandCodeThinking maps a model's `reasoningEfforts` onto the picker.
//
// An absent or empty list means the model exposes no effort dial, so Thinking
// stays nil and the UI hides the control. That is the honest reading: the CLI
// validates `--effort` against exactly this list, and a level the model does not
// declare is rejected at launch (verified against cmdc: `--effort medium` fails
// for a model declaring only off/low/high/max).
func commandCodeThinking(efforts []string) *ModelThinking {
	levels := make([]ThinkingLevel, 0, len(efforts))
	seen := make(map[string]bool, len(efforts))
	for _, effort := range efforts {
		value := strings.TrimSpace(effort)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		levels = append(levels, ThinkingLevel{
			Value: value,
			Label: commandCodeEffortLabel(value),
		})
	}
	if len(levels) == 0 {
		return nil
	}
	return &ModelThinking{SupportedLevels: levels}
}

func commandCodeEffortLabel(value string) string {
	if value == "" {
		return value
	}
	return strings.ToUpper(value[:1]) + value[1:]
}
