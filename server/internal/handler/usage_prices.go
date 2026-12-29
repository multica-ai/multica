package handler

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/multica-ai/multica/server/internal/metrics"
)

const (
	maxUsagePriceBatch      = 200
	maxUsagePriceFieldBytes = 256
	maxUsagePriceBodyBytes  = 128 << 10
)

type usagePriceQuery struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

type usagePricesRequest struct {
	Models []usagePriceQuery `json:"models"`
}

// usagePriceTier mirrors the per-million-token USD rate shape consumed by the
// web and desktop usage calculators.
type usagePriceTier struct {
	Input      float64 `json:"input"`
	Output     float64 `json:"output"`
	CacheRead  float64 `json:"cache_read"`
	CacheWrite float64 `json:"cache_write"`
}

type usagePriceResult struct {
	Provider string          `json:"provider"`
	Model    string          `json:"model"`
	Price    *usagePriceTier `json:"price"`
}

type usagePricesResponse struct {
	Prices []usagePriceResult `json:"prices"`
}

// GetUsagePrices resolves per-million-token USD rates for a batch of
// (provider, model) pairs from the server's canonical pricing table.
//
// Read-only and user-scoped (requires sign-in, not workspace context): rates
// are global model catalog data, not workspace state. Unknown or blank models
// return price: null so callers can distinguish "no server rate" from a
// failed or in-flight lookup.
func (h *Handler) GetUsagePrices(w http.ResponseWriter, r *http.Request) {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxUsagePriceBodyBytes))
	var req usagePricesRequest
	if err := decoder.Decode(&req); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if len(req.Models) > maxUsagePriceBatch {
		writeError(w, http.StatusBadRequest, "too many models in one request (max 200)")
		return
	}

	results := make([]usagePriceResult, len(req.Models))
	for i, item := range req.Models {
		if len(item.Provider) > maxUsagePriceFieldBytes || len(item.Model) > maxUsagePriceFieldBytes {
			writeError(w, http.StatusBadRequest, "provider and model must be at most 256 bytes")
			return
		}
		res := usagePriceResult{
			Provider: item.Provider,
			Model:    item.Model,
		}
		if strings.TrimSpace(item.Model) != "" {
			if p, ok := metrics.PriceForRuntimeModel(item.Provider, item.Model); ok {
				res.Price = &usagePriceTier{
					Input:      p.InputPerM,
					Output:     p.OutputPerM,
					CacheRead:  p.CacheReadPerM,
					CacheWrite: p.CacheWritePerM,
				}
			}
		}
		results[i] = res
	}

	writeJSON(w, http.StatusOK, usagePricesResponse{Prices: results})
}
