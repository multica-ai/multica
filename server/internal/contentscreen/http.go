package contentscreen

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

// HTTPConfig configures the external screen.
type HTTPConfig struct {
	URL     string
	Token   string
	Timeout time.Duration
	// Client defaults to a client with no timeout of its own; Timeout bounds
	// each call through its context.
	Client *http.Client
}

// HTTP calls an external screen over HTTP. It POSTs
//
//	{"texts": ["..."], "kind": "comment", "workspace_id": "...", "author_type": "member", "author_id": "..."}
//
// and expects 200 with
//
//	{"texts": ["..."], "redactions": 1}
//
// where texts has one entry per request text, in order. redactions is
// optional; without it, each changed text counts as one. Any other answer,
// and no answer within the timeout, is an error wrapping ErrUnavailable.
type HTTP struct {
	url     string
	token   string
	timeout time.Duration
	client  *http.Client
}

// maxResponseOverhead is what a response may add to the size of the request
// it answers: JSON escaping of the returned texts and the envelope.
const maxResponseOverhead = 1 << 20

// NewHTTP validates cfg and builds the external screen.
func NewHTTP(cfg HTTPConfig) (*HTTP, error) {
	if err := validEndpoint(cfg.URL); err != nil {
		return nil, err
	}
	h := &HTTP{url: cfg.URL, token: cfg.Token, timeout: cfg.Timeout, client: cfg.Client}
	if h.timeout <= 0 {
		h.timeout = DefaultTimeout
	}
	if h.client == nil {
		h.client = &http.Client{}
	}
	return h, nil
}

type httpRequest struct {
	Texts       []string `json:"texts"`
	Kind        Kind     `json:"kind"`
	WorkspaceID string   `json:"workspace_id,omitempty"`
	AuthorType  string   `json:"author_type,omitempty"`
	AuthorID    string   `json:"author_id,omitempty"`
}

type httpResponse struct {
	Texts      []string `json:"texts"`
	Redactions *int     `json:"redactions"`
}

func (h *HTTP) Screen(ctx context.Context, req Request) (Result, error) {
	body, err := json.Marshal(httpRequest{
		Texts: req.Texts, Kind: req.Kind, WorkspaceID: req.WorkspaceID,
		AuthorType: req.AuthorType, AuthorID: req.AuthorID,
	})
	if err != nil {
		return Result{}, h.fail("encode request: %v", err)
	}
	ctx, cancel := context.WithTimeout(ctx, h.timeout)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, h.url, bytes.NewReader(body))
	if err != nil {
		return Result{}, h.fail("build request: %v", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	if h.token != "" {
		httpReq.Header.Set("Authorization", "Bearer "+h.token)
	}
	resp, err := h.client.Do(httpReq)
	if err != nil {
		return Result{}, h.fail("call: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return Result{}, h.fail("status %d", resp.StatusCode)
	}
	limit := int64(len(body))*2 + maxResponseOverhead
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return Result{}, h.fail("read response: %v", err)
	}
	if int64(len(raw)) > limit {
		return Result{}, h.fail("response larger than %d bytes", limit)
	}
	var out httpResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return Result{}, h.fail("decode response: %v", err)
	}
	if len(out.Texts) != len(req.Texts) {
		return Result{}, h.fail("response has %d texts for %d", len(out.Texts), len(req.Texts))
	}
	changed := 0
	for i, t := range out.Texts {
		// The text goes straight to a PostgreSQL TEXT column.
		if !utf8.ValidString(t) || strings.ContainsRune(t, 0) {
			return Result{}, h.fail("response text %d is not valid UTF-8 text", i)
		}
		if t != req.Texts[i] {
			changed++
		}
	}
	res := Result{Texts: out.Texts, Redactions: changed}
	if out.Redactions != nil && *out.Redactions >= 0 {
		res.Redactions = *out.Redactions
	}
	return res, nil
}

// fail wraps ErrUnavailable. The message never carries the text screened.
func (h *HTTP) fail(format string, args ...any) error {
	return fmt.Errorf("%w: external screen: %s", ErrUnavailable, fmt.Sprintf(format, args...))
}
