package contentscreen

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// screenAuth is the bearer token the tests configure for the external screen.
var screenAuth = join("unit", "-", "test", "-", "auth")

var quietLogger = slog.New(slog.NewTextHandler(io.Discard, nil))

// externalServer answers like an external screen: it upper-cases every
// occurrence of "internal-codename" to show it ran, and records what it got.
type externalServer struct {
	*httptest.Server
	calls   atomic.Int32
	lastReq atomic.Value // httpRequest
	auth    atomic.Value // string
	status  atomic.Int32
	reply   atomic.Value // func(httpRequest) any, optional override
	delay   time.Duration
}

func newExternal(t *testing.T) *externalServer {
	t.Helper()
	e := &externalServer{}
	e.status.Store(http.StatusOK)
	e.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.calls.Add(1)
		e.auth.Store(r.Header.Get("Authorization"))
		var req httpRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		e.lastReq.Store(req)
		if e.delay > 0 {
			select {
			case <-time.After(e.delay):
			case <-r.Context().Done():
				return
			}
		}
		if s := int(e.status.Load()); s != http.StatusOK {
			http.Error(w, "nope", s)
			return
		}
		if f, ok := e.reply.Load().(func(httpRequest) any); ok {
			_ = json.NewEncoder(w).Encode(f(req))
			return
		}
		out := make([]string, len(req.Texts))
		for i, t := range req.Texts {
			out[i] = strings.ReplaceAll(t, "internal-codename", "[hidden]")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"texts": out})
	}))
	t.Cleanup(e.Close)
	return e
}

func newPipeline(t *testing.T, url string, failOpen bool, timeout time.Duration) *Pipeline {
	t.Helper()
	ext, err := NewHTTP(HTTPConfig{URL: url, Token: screenAuth, Timeout: timeout})
	if err != nil {
		t.Fatal(err)
	}
	return &Pipeline{External: ext, FailOpen: failOpen, Logger: quietLogger}
}

func TestPipelineRunsBuiltinThenExternal(t *testing.T) {
	ext := newExternal(t)
	p := newPipeline(t, ext.URL, false, time.Second)
	token := fakeGitHubToken()
	in := "see " + token + " for internal-codename"
	res, err := p.Screen(context.Background(), Request{
		Kind: KindIssueDescription, WorkspaceID: "ws-1", AuthorType: "member", AuthorID: "u-1",
		Texts: []string{in, ""},
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.ReplaceAll(redacted(in), "internal-codename", "[hidden]"); res.Texts[0] != want || res.Texts[1] != "" {
		t.Fatalf("got %q", res.Texts)
	}
	if res.Redactions != 2 {
		t.Fatalf("redactions = %d, want 2 (one built-in, one external)", res.Redactions)
	}
	got := ext.lastReq.Load().(httpRequest)
	if strings.Contains(got.Texts[0], token) {
		t.Fatal("the external screen received a credential the built-in screen knows")
	}
	if got.Kind != KindIssueDescription || got.WorkspaceID != "ws-1" || got.AuthorType != "member" || got.AuthorID != "u-1" || len(got.Texts) != 2 {
		t.Fatalf("external request = %+v", got)
	}
	if auth := ext.auth.Load().(string); auth != "Bearer "+screenAuth {
		t.Fatalf("authorization header = %q", auth)
	}
}

// Comments are secret scanning's: the built-in screen leaves them as
// written, and only the external screen sees them.
func TestPipelineLeavesCommentsToSecretScanning(t *testing.T) {
	token := fakeGitHubToken()
	in := "see " + token + " for internal-codename"

	builtinOnly := &Pipeline{Logger: quietLogger}
	res, err := builtinOnly.Screen(context.Background(), Request{Kind: KindComment, Texts: []string{in}})
	if err != nil || res.Texts[0] != in || res.Redactions != 0 {
		t.Fatalf("built-in screen changed a comment: %q (%d), %v", res.Texts, res.Redactions, err)
	}

	ext := newExternal(t)
	res, err = newPipeline(t, ext.URL, false, time.Second).Screen(context.Background(), Request{Kind: KindComment, Texts: []string{in}})
	if err != nil {
		t.Fatal(err)
	}
	if want := "see " + token + " for [hidden]"; res.Texts[0] != want || res.Redactions != 1 {
		t.Fatalf("got %q (%d)", res.Texts[0], res.Redactions)
	}
	if got := ext.lastReq.Load().(httpRequest); got.Kind != KindComment {
		t.Fatalf("external request kind = %q", got.Kind)
	}
}

func TestPipelineSkipsExternalForEmptyTexts(t *testing.T) {
	ext := newExternal(t)
	p := newPipeline(t, ext.URL, false, time.Second)
	if _, err := p.Screen(context.Background(), Request{Texts: []string{"", ""}}); err != nil {
		t.Fatal(err)
	}
	if ext.calls.Load() != 0 {
		t.Fatal("external screen called for empty texts")
	}
}

func TestPipelineFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(e *externalServer)
	}{
		{"server error", func(e *externalServer) { e.status.Store(http.StatusInternalServerError) }},
		{"wrong text count", func(e *externalServer) {
			e.reply.Store(func(httpRequest) any { return map[string]any{"texts": []string{}} })
		}},
		{"not json", func(e *externalServer) {
			e.reply.Store(func(httpRequest) any { return "texts" })
		}},
		{"nul byte", func(e *externalServer) {
			e.reply.Store(func(r httpRequest) any { return map[string]any{"texts": []string{"a\x00b"}} })
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ext := newExternal(t)
			tc.setup(ext)
			p := newPipeline(t, ext.URL, false, time.Second)
			_, err := p.Screen(context.Background(), Request{Kind: KindChatMessage, Texts: []string{"hello"}})
			if !errors.Is(err, ErrUnavailable) {
				t.Fatalf("err = %v, want ErrUnavailable", err)
			}
		})
	}
}

func TestPipelineTimeoutFailsClosed(t *testing.T) {
	ext := newExternal(t)
	ext.delay = 2 * time.Second
	p := newPipeline(t, ext.URL, false, 50*time.Millisecond)
	start := time.Now()
	_, err := p.Screen(context.Background(), Request{Texts: []string{"hello"}})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("timeout not applied")
	}
}

func TestPipelineUnreachableFailsClosed(t *testing.T) {
	ext := newExternal(t)
	url := ext.URL
	ext.Close()
	p := newPipeline(t, url, false, time.Second)
	if _, err := p.Screen(context.Background(), Request{Texts: []string{"hello"}}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
}

func TestPipelineFailOpenKeepsBuiltinResult(t *testing.T) {
	ext := newExternal(t)
	ext.status.Store(http.StatusServiceUnavailable)
	p := newPipeline(t, ext.URL, true, time.Second)
	in := "x " + fakeGitHubToken() + " internal-codename"
	res, err := p.Screen(context.Background(), Request{Kind: KindChatMessage, Texts: []string{in}})
	if err != nil {
		t.Fatalf("fail-open returned %v", err)
	}
	if want := redacted(in); res.Texts[0] != want || res.Redactions != 1 {
		t.Fatalf("got %q (%d)", res.Texts[0], res.Redactions)
	}
}

func TestHTTPUsesReportedRedactionCount(t *testing.T) {
	ext := newExternal(t)
	ext.reply.Store(func(r httpRequest) any {
		return map[string]any{"texts": []string{"a", "b"}, "redactions": 5}
	})
	h, err := NewHTTP(HTTPConfig{URL: ext.URL})
	if err != nil {
		t.Fatal(err)
	}
	res, err := h.Screen(context.Background(), Request{Texts: []string{"a", "c"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Redactions != 5 {
		t.Fatalf("redactions = %d, want 5", res.Redactions)
	}
}

func TestApply(t *testing.T) {
	token := fakeGitHubToken()
	a, b := "first "+token, "second"
	var skipped *string
	if err := Apply(context.Background(), &Pipeline{Logger: quietLogger}, Request{Kind: KindIssueDescription}, &a, skipped, &b); err != nil {
		t.Fatal(err)
	}
	if a != redacted("first "+token) || a == "first "+token || b != "second" {
		t.Fatalf("got %q, %q", a, b)
	}

	// Screening off: a nil Screener changes nothing.
	c := "keep " + token
	if err := Apply(context.Background(), nil, Request{}, &c); err != nil || c != "keep "+token {
		t.Fatalf("nil screener changed the text: %q, %v", c, err)
	}

	// A failed screen leaves the text as it was.
	ext := newExternal(t)
	ext.status.Store(http.StatusBadGateway)
	d := "keep " + token
	err := Apply(context.Background(), newPipeline(t, ext.URL, false, time.Second), Request{}, &d)
	if !errors.Is(err, ErrUnavailable) || d != "keep "+token {
		t.Fatalf("got %q, %v", d, err)
	}
}

func env(vars map[string]string) func(string) string {
	return func(k string) string { return vars[k] }
}

func TestFromEnv(t *testing.T) {
	t.Run("off by default", func(t *testing.T) {
		s, err := FromEnv(env(nil))
		if err != nil || s != nil {
			t.Fatalf("got %v, %v; want nil screener", s, err)
		}
	})
	t.Run("built-in only", func(t *testing.T) {
		s, err := FromEnv(env(map[string]string{EnvEnabled: "true"}))
		if err != nil {
			t.Fatal(err)
		}
		p, ok := s.(*Pipeline)
		if !ok || p.External != nil || p.FailOpen {
			t.Fatalf("got %#v", s)
		}
	})
	t.Run("url implies enabled", func(t *testing.T) {
		s, err := FromEnv(env(map[string]string{EnvURL: "https://screen.example.com/v1", EnvTimeout: "750ms", EnvFailOpen: "true"}))
		if err != nil {
			t.Fatal(err)
		}
		p, ok := s.(*Pipeline)
		if !ok || p.External == nil || !p.FailOpen {
			t.Fatalf("got %#v", s)
		}
		if h := p.External.(*HTTP); h.timeout != 750*time.Millisecond {
			t.Fatalf("timeout = %v", h.timeout)
		}
	})
	for name, vars := range map[string]map[string]string{
		"bad bool":    {EnvEnabled: "yes please"},
		"bad timeout": {EnvURL: "https://screen.example.com", EnvTimeout: "soon"},
		"bad url":     {EnvURL: "ftp://screen.example.com"},
	} {
		t.Run(name+" refuses writes", func(t *testing.T) {
			s, err := FromEnv(env(vars))
			if err == nil || s == nil {
				t.Fatalf("got %v, %v; want an error and a refusing screener", s, err)
			}
			if _, err := s.Screen(context.Background(), Request{Texts: []string{"x"}}); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("screen err = %v, want ErrUnavailable", err)
			}
		})
	}
}
