package main

import (
	"bytes"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/realtime"
	"github.com/multica-ai/multica/server/pkg/featureflag"
)

func TestConnectedAppsProviderGates(t *testing.T) {
	t.Setenv("MULTICA_PUBLIC_URL", "https://multica.example.test")
	t.Setenv("MULTICA_APP_URL", "")
	t.Setenv("FRONTEND_ORIGIN", "")
	t.Setenv("COMPOSIO_STATE_SECRET", "")
	t.Setenv("COMPOSIO_CALLBACK_BASE_URL", "")
	t.Setenv("COMPOSIO_BASE_URL", "")
	t.Setenv("MULTICA_APPS_SECRET_KEY_PREVIOUS", "")
	t.Setenv("JWT_SECRET", "test-apps-signing-secret")
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
	for _, tc := range []struct {
		name, flag, appsKey, composioKey, unset string
		lark, composio                          bool
	}{
		{"native only", "true", key, "", "", true, false},
		{"neither", "true", "", "", "", false, false},
		{"invalid apps key", "true", "invalid", "", "", false, false},
		{"Composio only", "true", "", "test-key", "", false, true},
		{"both", "true", key, "test-key", "", true, true},
		{"flag off", "false", key, "test-key", "", false, false},
		{"missing signing secret", "true", key, "", "JWT_SECRET", false, false},
		{"missing public URL", "true", key, "", "MULTICA_PUBLIC_URL", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("FF_COMPOSIO_MCP_APPS", tc.flag)
			t.Setenv("MULTICA_APPS_SECRET_KEY", tc.appsKey)
			t.Setenv("COMPOSIO_API_KEY", tc.composioKey)
			if tc.unset != "" {
				t.Setenv(tc.unset, "")
			}
			flags := featureflag.NewService(featureflag.NewEnvProvider(featureflag.EnvOverridePrefix))
			router, h := NewRouterWithOptions(testPool, realtime.NewHub(), events.New(), analytics.NoopClient{}, nil, RouterOptions{FeatureFlags: flags})
			get := func(path string) *httptest.ResponseRecorder {
				req := httptest.NewRequest(http.MethodGet, path, nil)
				req.Header.Set("Authorization", "Bearer "+testToken)
				req.Header.Set("X-Workspace-ID", testWorkspaceID)
				w := httptest.NewRecorder()
				router.ServeHTTP(w, req)
				return w
			}
			want := http.StatusForbidden
			if tc.lark {
				want = http.StatusOK
			}
			w := get("/api/apps/lark/domains")
			if w.Code != want || (!tc.lark && !bytes.Contains(w.Body.Bytes(), []byte("apps_not_configured"))) {
				t.Errorf("Lark domains = %d, want %d: %s", w.Code, want, w.Body.String())
			}
			// Existing web and desktop clients hide all apps on a disabled
			// toolkit catalog. A native-only server has zero Composio tools.
			if !tc.composio {
				w := get("/api/integrations/composio/toolkits")
				if w.Code != want || (tc.lark && string(bytes.TrimSpace(w.Body.Bytes())) != "[]") {
					t.Errorf("toolkit catalog = %d: %s, want %d and no tools", w.Code, w.Body.String(), want)
				}
			}
			if (h.Composio != nil) != tc.composio {
				t.Errorf("Composio configured = %v, want %v", h.Composio != nil, tc.composio)
			}
			if (h.TaskService.Composio != nil) != (tc.lark || tc.composio) {
				t.Errorf("task overlay configured = %v, want %v", h.TaskService.Composio != nil, tc.lark || tc.composio)
			}
		})
	}
}
