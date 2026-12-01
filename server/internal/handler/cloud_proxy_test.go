package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/cloudclient"
)

type fakeCloudProxy struct {
	enabled bool
	req     cloudclient.Request
	resp    *cloudclient.Response
	err     error
	called  bool
}

func (f *fakeCloudProxy) Enabled() bool {
	return f.enabled
}

func (f *fakeCloudProxy) Do(ctx context.Context, req cloudclient.Request) (*cloudclient.Response, error) {
	f.called = true
	f.req = req
	if f.err != nil {
		return nil, f.err
	}
	return f.resp, nil
}

func useCloudProxy(t *testing.T, proxy cloudProxy) {
	t.Helper()

	prevProxy := testHandler.CloudClient
	testHandler.CloudClient = proxy
	t.Cleanup(func() { testHandler.CloudClient = prevProxy })
}

func TestCloudProxyDisabledReturnsForbidden(t *testing.T) {
	useCloudProxy(t, &fakeCloudProxy{enabled: false})

	req := newRequest(http.MethodGet, "/api/cloud-billing/balance", nil)
	w := httptest.NewRecorder()

	testHandler.GetCloudBillingBalance(w, req)

	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	var body map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body["code"] != "cloud_runtime_not_configured" {
		t.Fatalf("unexpected disabled response: body=%v err=%v", body, err)
	}
}

func TestCloudProxyProxyForwardsQuery(t *testing.T) {
	proxy := &fakeCloudProxy{
		enabled: true,
		resp: &cloudclient.Response{
			StatusCode: http.StatusOK,
			Body:       []byte(`{"items":[]}`),
		},
	}
	useCloudProxy(t, proxy)

	req := newRequest(http.MethodGet, "/api/cloud-billing/transactions?page=2&page_size=20", nil)
	w := httptest.NewRecorder()

	testHandler.ListCloudBillingTransactions(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if !proxy.called {
		t.Fatal("cloud proxy was not called")
	}
	if proxy.req.Method != http.MethodGet || proxy.req.Path != "/api/v1/billing/transactions" {
		t.Fatalf("proxied request = %s %s", proxy.req.Method, proxy.req.Path)
	}
	if got := proxy.req.Query.Encode(); got != "page=2&page_size=20" {
		t.Fatalf("proxied query = %q", got)
	}
	if proxy.req.UserID != testUserID {
		t.Fatalf("proxied user id = %q, want %q", proxy.req.UserID, testUserID)
	}
}

func TestCloudProxyNonJSONResponseIsWrapped(t *testing.T) {
	proxy := &fakeCloudProxy{
		enabled: true,
		resp: &cloudclient.Response{
			StatusCode: http.StatusBadGateway,
			Body:       []byte("fleet failed\n"),
		},
	}
	useCloudProxy(t, proxy)

	req := newRequest(http.MethodGet, "/api/cloud-billing/balance", nil)
	w := httptest.NewRecorder()

	testHandler.GetCloudBillingBalance(w, req)

	if w.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content type = %q", ct)
	}
	if got := w.Body.String(); !strings.Contains(got, `"error":"fleet failed"`) {
		t.Fatalf("body = %s", got)
	}
}

func TestCloudProxyEmptyResponseKeepsStatus(t *testing.T) {
	proxy := &fakeCloudProxy{
		enabled: true,
		resp: &cloudclient.Response{
			StatusCode: http.StatusNoContent,
			Body:       nil,
		},
	}
	useCloudProxy(t, proxy)

	req := newRequest(http.MethodGet, "/api/cloud-billing/balance", nil)
	w := httptest.NewRecorder()

	testHandler.GetCloudBillingBalance(w, req)

	if w.Code != http.StatusNoContent {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if body := w.Body.String(); body != "" {
		t.Fatalf("body = %s", body)
	}
}

func TestCloudProxyProxyRejectsLargeBody(t *testing.T) {
	proxy := &fakeCloudProxy{
		enabled: true,
		resp: &cloudclient.Response{
			StatusCode: http.StatusCreated,
			Body:       []byte(`{}`),
		},
	}
	useCloudProxy(t, proxy)

	body := bytes.NewReader(bytes.Repeat([]byte("a"), maxCloudRequestBodySize+1))
	req := httptest.NewRequest(http.MethodPost, "/api/cloud-billing/checkout-sessions", body)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-User-ID", testUserID)
	w := httptest.NewRecorder()

	testHandler.CreateCloudBillingCheckoutSession(w, req)

	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if proxy.called {
		t.Fatal("cloud proxy should not be called")
	}
}
