package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// StoredDocument is what GET /internal/collab/{docs|issues}/{id} returns.
type StoredDocument struct {
	WorkspaceID    string  `json:"workspace_id"`
	Title          string  `json:"title"`
	Content        string  `json:"content"`
	Revision       int64   `json:"revision"`
	YState         *string `json:"ystate"`
	YStateRevision *int64  `json:"ystate_revision"`
}

type StoreRequest struct {
	BaseRevision  int64        `json:"base_revision"`
	Content       string       `json:"content"`
	YState        string       `json:"ystate"`
	Contributors  []ActorRef   `json:"contributors"`
	Title         *string      `json:"title,omitempty"`
	Message       string       `json:"message,omitempty"`
	Action        string       `json:"action,omitempty"`
	ActionRef     *int64       `json:"action_ref,omitempty"`
	TaskID        string       `json:"task_id,omitempty"`
	StateOnly     bool         `json:"state_only,omitempty"`
	SeenMentions  []string     `json:"seen_mentions,omitempty"`
	Live          *bool        `json:"live,omitempty"`
}

type ActorRef struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

type StoreResult struct {
	Status   string // stored | conflict | gone | too_large
	Revision int64
	Title    string
	Mentions []string
	Content  string
}

type APIError struct {
	Status int
	Body   string
}

func (e *APIError) Error() string { return fmt.Sprintf("api %d: %s", e.Status, e.Body) }

// API is the client for the Go API's internal collaboration endpoints,
// the same ones apps/collab calls.
type API struct {
	base   string
	secret string
	http   *http.Client
}

func NewAPI(base, secret string) *API {
	return &API{base: base, secret: secret, http: &http.Client{Timeout: 15 * time.Second}}
}

func (a *API) path(kind, id string) string {
	seg := "docs"
	if kind == "issue" {
		seg = "issues"
	}
	return a.base + "/internal/collab/" + seg + "/" + url.PathEscape(id)
}

func (a *API) do(ctx context.Context, method, u string, body any) (*http.Response, []byte, error) {
	var r io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, nil, err
		}
		r = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, r)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Collab-Secret", a.secret)
	resp, err := a.http.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	return resp, data, err
}

func (a *API) Load(ctx context.Context, kind, id string) (*StoredDocument, error) {
	resp, data, err := a.do(ctx, http.MethodGet, a.path(kind, id), nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &APIError{Status: resp.StatusCode, Body: string(data)}
	}
	var d StoredDocument
	return &d, json.Unmarshal(data, &d)
}

func (a *API) Store(ctx context.Context, kind, id string, body StoreRequest) (StoreResult, error) {
	resp, data, err := a.do(ctx, http.MethodPost, a.path(kind, id)+"/store", body)
	if err != nil {
		return StoreResult{}, err
	}
	switch resp.StatusCode {
	case http.StatusNotFound:
		return StoreResult{Status: "gone"}, nil
	case http.StatusConflict:
		var c struct {
			Revision int64  `json:"revision"`
			Content  string `json:"content"`
		}
		_ = json.Unmarshal(data, &c)
		return StoreResult{Status: "conflict", Revision: c.Revision, Content: c.Content}, nil
	case http.StatusOK:
		var s struct {
			Revision int64    `json:"revision"`
			Title    string   `json:"title"`
			Mentions []string `json:"mentions"`
		}
		_ = json.Unmarshal(data, &s)
		return StoreResult{Status: "stored", Revision: s.Revision, Title: s.Title, Mentions: s.Mentions}, nil
	}
	return StoreResult{}, &APIError{Status: resp.StatusCode, Body: string(data)}
}
