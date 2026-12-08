package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"

	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/multica-ai/multica/server/internal/cloudclient"
	"github.com/multica-ai/multica/server/internal/logger"
)

const maxCloudRequestBodySize = 1 << 20

type cloudProxyOptions struct {
	withUserID bool
	withQuery  bool
	withBody   bool
}

// proxyCloud forwards a request to multica-cloud through the shared cloud
// client. Cloud Billing and workspace subscription handlers use it.
func (h *Handler) proxyCloud(w http.ResponseWriter, r *http.Request, method, path string, opts cloudProxyOptions) {
	if h.CloudClient == nil || !h.CloudClient.Enabled() {
		writeFeatureDisabled(w, "cloud_runtime_not_configured", "Multica Cloud is not configured")
		return
	}

	var userID string
	if opts.withUserID {
		var ok bool
		userID, ok = requireUserID(w, r)
		if !ok {
			return
		}
	}

	var body []byte
	if opts.withBody {
		var ok bool
		body, ok = readCloudJSONBody(w, r)
		if !ok {
			return
		}
	}

	var query url.Values
	if opts.withQuery {
		query = r.URL.Query()
	}

	resp, err := h.CloudClient.Do(r.Context(), cloudclient.Request{
		Method:    method,
		Path:      path,
		Query:     query,
		Body:      body,
		UserID:    userID,
		RequestID: cloudRequestID(r),
	})
	if err != nil {
		writeCloudError(w, r, err)
		return
	}
	writeCloudUserResponse(w, r, resp)
}

func readCloudJSONBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxCloudRequestBodySize)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body is too large")
			return nil, false
		}
		writeError(w, http.StatusBadRequest, "invalid request body")
		return nil, false
	}
	if len(bytes.TrimSpace(data)) == 0 {
		writeError(w, http.StatusBadRequest, "request body is required")
		return nil, false
	}
	var raw json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return nil, false
	}
	return data, true
}

func cloudRequestID(r *http.Request) string {
	if id := r.Header.Get("X-Request-ID"); id != "" {
		return id
	}
	return chimw.GetReqID(r.Context())
}

// writeCloudUserResponse relays Cloud's answer to a signed-in user's request.
// Cloud answers these routes with 401 only when it rejects this server's own
// credentials (the service token), which says nothing about the user's
// session; relayed as is, clients would sign every user out.
func writeCloudUserResponse(w http.ResponseWriter, r *http.Request, resp *cloudclient.Response) {
	if resp.StatusCode == http.StatusUnauthorized {
		slog.Error("multica cloud rejected this server's credentials; check MULTICA_CLOUD_SERVICE_TOKEN",
			append(logger.RequestAttrs(r), "cloud_request_id", resp.Header.Get("X-Request-ID"))...)
		writeError(w, http.StatusBadGateway, "Multica Cloud request failed")
		return
	}
	writeCloudResponse(w, resp)
}

func writeCloudResponse(w http.ResponseWriter, resp *cloudclient.Response) {
	if requestID := resp.Header.Get("X-Request-ID"); requestID != "" {
		w.Header().Set("X-Request-ID", requestID)
	}
	body := bytes.TrimSpace(resp.Body)
	if len(body) == 0 {
		w.WriteHeader(resp.StatusCode)
		return
	}
	if json.Valid(body) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		w.Write(body)
		return
	}
	writeJSON(w, resp.StatusCode, map[string]string{"error": string(body)})
}

// The cloud_runtime_* error codes predate the cloud client's name; the web
// billing page and installed clients match on them, so they stay as is.
func writeCloudError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, cloudclient.ErrDisabled):
		writeFeatureDisabled(w, "cloud_runtime_not_configured", "Multica Cloud is not configured")
	case errors.Is(err, cloudclient.ErrInvalidBaseURL):
		writeErrorCode(w, http.StatusInternalServerError, "cloud_runtime_misconfigured", "Multica Cloud is misconfigured")
	case errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusGatewayTimeout, "Multica Cloud request timed out")
	default:
		slog.Warn("cloud request failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusBadGateway, "Multica Cloud request failed")
	}
}
