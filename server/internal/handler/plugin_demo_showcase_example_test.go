package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
	"github.com/multica-ai/multica/server/pkg/plugincontract"
)

// examples/plugins/demo-showcase, driven end to end — the same discipline as
// plugin_example_test.go: install the REAL manifest from the repository, not a
// fixture written next to the assertions, so the example cannot rot silently.
//
// demo-showcase is the everything-at-once example: both shipped surface types,
// storage in both scopes, a host-managed entity, a manual/ui hook with a
// callback, and a comment.created event hook. One install exercises the whole
// extension surface, and the lifecycle walk (configure → upgrade → disable →
// uninstall) is what this file pins: the promises the product makes about
// pruning and cleanup, made against the artifact an author actually copies.

func demoShowcaseRepoDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs(filepath.Join("..", "..", "..", "examples", "plugins", "demo-showcase"))
	if err != nil {
		t.Fatalf("resolve the example plugin dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, plugincontract.ManifestFilename)); err != nil {
		t.Fatalf("the example plugin is missing: %v", err)
	}
	return dir
}

// stageDemoShowcase copies the example into a temp MULTICA_PLUGIN_DIR and
// repoints its hook endpoints (and the net: scope that authorises them) at the
// running test server. Unlike deploy-sentinel the demo declares ONE endpoint
// host for both hooks, so the rewrite produces no duplicate scopes.
func stageDemoShowcase(t *testing.T, hook *httptest.Server) (string, string) {
	t.Helper()
	source := demoShowcaseRepoDir(t)
	root := t.TempDir()
	staged := filepath.Join(root, "demo-showcase")

	if err := os.CopyFS(staged, os.DirFS(source)); err != nil {
		t.Fatalf("stage the example: %v", err)
	}

	manifestPath := filepath.Join(staged, plugincontract.ManifestFilename)
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read the example manifest: %v", err)
	}
	rewritten := strings.NewReplacer(
		"https://127.0.0.1.sslip.io:8443", hook.URL,
		"net:127.0.0.1.sslip.io", "net:"+hostOf(t, hook.URL),
	).Replace(string(raw))
	if err := os.WriteFile(manifestPath, []byte(rewritten), 0o644); err != nil {
		t.Fatalf("write the staged manifest: %v", err)
	}
	return root, rewritten
}

// installDemoShowcase publishes the staged example and installs it with exactly
// the scopes the manifest declares — the same exact-consent the real flow
// enforces. The service overrides mirror what a real deployment supplies.
func installDemoShowcase(t *testing.T, hook *httptest.Server) (root, installationID, manifest string) {
	t.Helper()
	withPluginsV1Flag(t, testHandler, true)
	root, manifest = stageDemoShowcase(t, hook)

	plugins := testHandler.PluginService
	previous := *plugins
	plugins.LocalDir = root
	plugins.Host = plugincontract.HostCapabilities()
	plugins.DevOrigins = []string{hook.URL}
	plugins.HookClient = hook.Client()
	box, err := secretbox.New(bytes.Repeat([]byte{9}, 32))
	if err != nil {
		t.Fatalf("secretbox.New: %v", err)
	}
	plugins.Secrets = box
	plugins.DeploymentKey = bytes.Repeat([]byte{3}, 32)
	plugins.Callbacks = service.NewCallbackTokens()
	plugins.CallbackBaseURL = "https://plugin-api.multica.test/v1"
	t.Cleanup(func() { *plugins = previous })

	versionID := publishLocalPlugin(t, "demo-showcase")
	var parsed struct {
		Scopes []string `json:"scopes"`
	}
	if err := json.Unmarshal([]byte(manifest), &parsed); err != nil {
		t.Fatalf("parse the staged manifest: %v", err)
	}
	body, _ := json.Marshal(map[string]any{
		"version_id":     versionID,
		"granted_scopes": parsed.Scopes,
	})
	recorder := httptest.NewRecorder()
	testHandler.InstallPlugin(recorder, pluginHandlerRequest(http.MethodPost, "/plugins", body, map[string]string{"id": testWorkspaceID}))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("install demo-showcase: status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	var installed struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &installed); err != nil {
		t.Fatalf("decode installation: %v", err)
	}
	t.Cleanup(func() {
		cleanup := httptest.NewRecorder()
		testHandler.UninstallPlugin(cleanup, pluginHandlerRequest(http.MethodDelete, "/plugins", nil,
			map[string]string{"id": testWorkspaceID, "installationId": installed.ID}))
	})
	return root, installed.ID, manifest
}

// configureDemoShowcase fills the host-rendered form: one plain string and one
// secret, which is the demo's config contract.
func configureDemoShowcase(t *testing.T, installationID string) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"values": map[string]any{
		"summary_template": "Acceptance summary for {issue}: {note}",
		"notify_key":       "notify-secret",
	}})
	recorder := httptest.NewRecorder()
	testHandler.ConfigurePlugin(recorder, pluginHandlerRequest(http.MethodPut, "/config", body,
		map[string]string{"id": testWorkspaceID, "installationId": installationID}))
	if recorder.Code != http.StatusOK {
		t.Fatalf("configure: status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	// The secret must not come back in any form — this is the exact surface a
	// consent-screen rerun or a settings read would show.
	if strings.Contains(recorder.Body.String(), "notify-secret") {
		t.Fatalf("configure response leaked the secret value: %s", recorder.Body.String())
	}
	var configured struct {
		Config            map[string]any `json:"config"`
		ConfiguredSecrets []string       `json:"configured_secrets"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &configured); err != nil {
		t.Fatalf("decode configured installation: %v", err)
	}
	if configured.Config["summary_template"] != "Acceptance summary for {issue}: {note}" {
		t.Fatalf("plain config value was not stored: %v", configured.Config)
	}
	if _, present := configured.Config["notify_key"]; present {
		t.Fatalf("secret value was stored in config: %v", configured.Config)
	}
	if len(configured.ConfiguredSecrets) != 1 || configured.ConfiguredSecrets[0] != "notify_key" {
		t.Fatalf("configured secrets = %v, want [notify_key]", configured.ConfiguredSecrets)
	}
}

// The manual/ui hook, round trip: the host signs the request, the plugin's own
// server verifies it, uses the per-invocation callback token WHILE it is valid
// to post the template-filled summary comment, and the answer comes back.
// After the call returns the same token is dead — that is the whole
// callback-token contract, exercised through the real manifest's
// generate_summary hook.
func TestDemoShowcaseHookRoundTripSignsCallsAndRevokesCallbacks(t *testing.T) {
	var seenSignature, seenTimestamp, seenHook, seenTrigger string
	var seenConfig map[string]any
	var callbackStatus int

	hook := quietServer(t, func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			HookKey       string         `json:"hook_key"`
			Trigger       string         `json:"trigger"`
			IssueID       string         `json:"issue_id"`
			Config        map[string]any `json:"config"`
			CallbackToken string         `json:"callback_token"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		seenSignature = r.Header.Get("X-Multica-Signature")
		seenTimestamp = r.Header.Get("X-Multica-Timestamp")
		seenHook, seenTrigger, seenConfig = payload.HookKey, payload.Trigger, payload.Config

		// The callback happens INSIDE the invocation, where the token still
		// works. A plugin's own server has no session; the token is the whole
		// credential, and the write must land before the hook answers.
		recorder := httptest.NewRecorder()
		testHandler.CreatePluginComment(recorder, callbackRequest(payload.CallbackToken, http.MethodPost,
			"/v1/issues/"+payload.IssueID+"/comments",
			map[string]any{"content": "Acceptance summary for the issue, filled from the configured template"},
			map[string]string{"issue_ref": payload.IssueID}))
		callbackStatus = recorder.Code

		w.Header().Set("Content-Type", "application/json")
		// Built with json.Marshal rather than string interpolation: the
		// template's own quotes must not terminate a JSON string.
		response, _ := json.Marshal(map[string]any{
			"summary":     fmt.Sprintf("filled from %v", payload.Config["summary_template"]),
			"config_keys": []string{"summary_template"},
		})
		_, _ = w.Write(response)
	})

	_, installationID, _ := installDemoShowcase(t, hook)
	configureDemoShowcase(t, installationID)
	issueID := createTestIssue(t, "Demo Showcase echo", "todo", "none")

	input := json.RawMessage(`{"note":"hello from the callback"}`)
	recorder := httptest.NewRecorder()
	testHandler.InvokePluginHook(recorder, invokeHookRequest(installationID, "generate_summary",
		map[string]any{"trigger": "ui", "issue_id": issueID, "input": input}))
	if recorder.Code != http.StatusOK {
		t.Fatalf("invoke generate_summary: status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	var result struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil || result.Status != "ok" {
		t.Fatalf("hook result status = %q (err %v), want ok", result.Status, err)
	}

	if seenHook != "generate_summary" || seenTrigger != "ui" {
		t.Fatalf("the plugin saw hook=%q trigger=%q", seenHook, seenTrigger)
	}
	if seenSignature == "" || seenTimestamp == "" {
		t.Fatal("the request reached the plugin unsigned")
	}
	if seenConfig["summary_template"] != "Acceptance summary for {issue}: {note}" {
		t.Fatalf("non-secret config did not reach the hook: %v", seenConfig)
	}
	// Structural, not behavioural: a secret-typed value lives in a different
	// table and never reaches installation.Config. Asserted for the day
	// somebody merges those tables.
	if _, leaked := seenConfig["notify_key"]; leaked {
		t.Fatal("a secret config value was sent to the hook endpoint")
	}
	if callbackStatus != http.StatusCreated {
		t.Fatalf("callback comment status = %d, want 201", callbackStatus)
	}
	comment := latestComment(t, issueID)
	if comment.AuthorType != "member" || uuidToString(comment.AuthorID) != testUserID {
		t.Fatalf("callback wrote as %s/%s, want the triggering member: a ui hook stays that person's", comment.AuthorType, uuidToString(comment.AuthorID))
	}
	if uuidToString(comment.ViaPluginID) != installationID {
		t.Fatalf("via_plugin_id = %s, want %s", uuidToString(comment.ViaPluginID), installationID)
	}

	// Revocation: the token died when the invocation returned. A leaked token
	// buys a few minutes of nothing, not standing access.
	recorder = httptest.NewRecorder()
	testHandler.CreatePluginComment(recorder, callbackRequest("reused-token", http.MethodPost,
		"/v1/issues/"+issueID+"/comments",
		map[string]any{"content": "after the invocation"},
		map[string]string{"issue_ref": issueID}))
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("a callback token answered after its invocation: status=%d body=%s", recorder.Code, recorder.Body.String())
	}
}

// The lifecycle walk, on the real manifest: install → configure → write state
// in every scope the plugin owns → upgrade (secret pruned) → disable (every
// surface 403) → uninstall (nothing left, entity table dropped).
func TestDemoShowcaseLifecyclePrunesOnUpgradeAndClearsOnUninstall(t *testing.T) {
	hook := quietServer(t, func(http.ResponseWriter, *http.Request) {})
	root, installationID, manifest := installDemoShowcase(t, hook)
	configureDemoShowcase(t, installationID)
	params := map[string]string{"id": testWorkspaceID, "installationId": installationID}

	// State in every scope the demo owns, so the uninstall assertions below are
	// about real rows rather than vacuous counts.
	putStorage(t, installationID, "user", "note-demo-issue", "per-member note")
	putStorage(t, installationID, "workspace", "discussion-demo-issue", "3")
	createRecord := func() string {
		recorder := httptest.NewRecorder()
		testHandler.CreatePluginData(recorder, pluginActionRequest(http.MethodPost, "/v1/data/checklist_item", installationID,
			map[string]any{"name": "Regression pass", "required_check": true, "ref_kind": "issue"},
			map[string]string{"entity": "checklist_item"}))
		if recorder.Code != http.StatusCreated {
			t.Fatalf("create entity record: status=%d body=%s", recorder.Code, recorder.Body.String())
		}
		var created struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(recorder.Body.Bytes(), &created); err != nil || created.ID == "" {
			t.Fatalf("decode created record: %v (body %s)", err, recorder.Body.String())
		}
		return created.ID
	}
	recordID := createRecord()

	// PATCH updates only the fields present and reads back through GET — the
	// full CRUD the console page performs, asserted through the same routes.
	recorder := httptest.NewRecorder()
	testHandler.PatchPluginData(recorder, pluginActionRequest(http.MethodPatch, "/v1/data/checklist_item/"+recordID, installationID,
		map[string]any{"required_check": false}, map[string]string{"entity": "checklist_item", "record_id": recordID}))
	if recorder.Code != http.StatusOK {
		t.Fatalf("patch entity record: status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	recorder = httptest.NewRecorder()
	testHandler.GetPluginData(recorder, pluginActionRequest(http.MethodGet, "/v1/data/checklist_item/"+recordID, installationID, nil,
		map[string]string{"entity": "checklist_item", "record_id": recordID}))
	if recorder.Code != http.StatusOK {
		t.Fatalf("get entity record: status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	var record struct {
		Name          string `json:"name"`
		RequiredCheck bool   `json:"required_check"`
		RefKind       string `json:"ref_kind"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &record); err != nil {
		t.Fatalf("decode patched record: %v", err)
	}
	if record.Name != "Regression pass" || record.RequiredCheck || record.RefKind != "issue" {
		t.Fatalf("PATCH changed more than the patched field, or did not persist: %+v", record)
	}

	var entityTable string
	if err := testPool.QueryRow(context.Background(),
		`SELECT table_name FROM plugin_entity_schema WHERE installation_id = $1 AND entity_key = 'checklist_item'`,
		installationID).Scan(&entityTable); err != nil {
		t.Fatalf("load the entity table name: %v", err)
	}

	// Upgrade: v0.2.0 drops the notify_key secret field. Its ciphertext goes
	// with it — nothing can reach a secret whose field no longer exists.
	upgraded := strings.Replace(manifest, `"version": "0.1.0"`, `"version": "0.2.0"`, 1)
	upgraded = strings.Replace(upgraded, `,
    "notify_key": {
      "type": "secret",
      "label": "Notify key",
      "description": "A pretend credential for the assistant's notification channel. Stored write-only: never echoed back, never rendered in a surface, never sent to a hook endpoint."
    }`, "", 1)
	if !strings.Contains(upgraded, `"version": "0.2.0"`) || strings.Contains(upgraded, "notify_key") {
		t.Fatal("the upgrade manifest was not rewritten; the prune assertions below would mean nothing")
	}
	if err := os.WriteFile(filepath.Join(root, "demo-showcase", plugincontract.ManifestFilename), []byte(upgraded), 0o644); err != nil {
		t.Fatalf("write the upgraded manifest: %v", err)
	}
	var parsed struct {
		Scopes []string `json:"scopes"`
	}
	if err := json.Unmarshal([]byte(upgraded), &parsed); err != nil {
		t.Fatalf("parse the upgraded manifest: %v", err)
	}
	upgradeVersionID := publishLocalPlugin(t, "demo-showcase")
	upgrade, _ := json.Marshal(map[string]any{
		"version_id":     upgradeVersionID,
		"granted_scopes": parsed.Scopes,
	})
	recorder = httptest.NewRecorder()
	testHandler.InstallPlugin(recorder, pluginHandlerRequest(http.MethodPost, "/plugins", upgrade, map[string]string{"id": testWorkspaceID}))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("upgrade: status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), `"configured_secrets":[]`) {
		t.Fatalf("upgrade left an unreachable secret: %s", recorder.Body.String())
	}
	var secretRows int
	if err := testPool.QueryRow(context.Background(),
		`SELECT COUNT(*) FROM plugin_secret WHERE installation_id = $1`, installationID).Scan(&secretRows); err != nil {
		t.Fatalf("count secrets: %v", err)
	}
	if secretRows != 0 {
		t.Fatalf("upgrade left %d secret rows behind", secretRows)
	}

	// Disable: the installation answers 403 everywhere, while every row stays
	// put for a re-enable. This is what "disabled" is defined to mean.
	recorder = httptest.NewRecorder()
	testHandler.DisablePlugin(recorder, pluginHandlerRequest(http.MethodPost, "/plugins/disable", nil, params))
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"enabled":false`) {
		t.Fatalf("disable status=%d body=%s", recorder.Code, recorder.Body.String())
	}

	recorder = httptest.NewRecorder()
	testHandler.InvokePluginHook(recorder, invokeHookRequest(installationID, "generate_summary",
		map[string]any{"trigger": "ui", "issue_id": "11111111-1111-1111-1111-111111111111", "input": json.RawMessage(`{}`)}))
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("hook invocation on a disabled installation: status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	recorder = httptest.NewRecorder()
	testHandler.GetPluginIssue(recorder, pluginActionRequest(http.MethodGet, "/v1/issues/x", installationID, nil,
		map[string]string{"issue_ref": "11111111-1111-1111-1111-111111111111"}))
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("Action API read on a disabled installation: status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	recorder = httptest.NewRecorder()
	testHandler.PutPluginStorage(recorder, pluginActionRequest(http.MethodPut, "/v1/storage/user/note-demo-issue", installationID,
		map[string]any{"value": "nope"}, map[string]string{"scope": "user", "key": "note-demo-issue"}))
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("storage write on a disabled installation: status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	recorder = httptest.NewRecorder()
	testHandler.CreatePluginData(recorder, pluginActionRequest(http.MethodPost, "/v1/data/checklist_item", installationID,
		map[string]any{"name": "nope"}, map[string]string{"entity": "checklist_item"}))
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("entity write on a disabled installation: status=%d body=%s", recorder.Code, recorder.Body.String())
	}

	// Uninstall: one transaction takes everything, including the physical
	// entity table. Any row left behind would silently reattach to a reinstall.
	recorder = httptest.NewRecorder()
	testHandler.UninstallPlugin(recorder, pluginHandlerRequest(http.MethodDelete, "/plugins", nil, params))
	if recorder.Code != http.StatusNoContent {
		t.Fatalf("uninstall status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	var leftover int
	if err := testPool.QueryRow(context.Background(), `
		SELECT (SELECT COUNT(*) FROM plugin_storage WHERE installation_id = $1)
		     + (SELECT COUNT(*) FROM plugin_secret WHERE installation_id = $1)
		     + (SELECT COUNT(*) FROM plugin_invocation WHERE installation_id = $1)
		     + (SELECT COUNT(*) FROM skill WHERE plugin_installation_id = $1)
		     + (SELECT COUNT(*) FROM plugin_entity_schema WHERE installation_id = $1)
		     + (SELECT COUNT(*) FROM plugin_installation WHERE id = $1)`,
		installationID).Scan(&leftover); err != nil {
		t.Fatalf("count leftover rows: %v", err)
	}
	if leftover != 0 {
		t.Fatalf("uninstall left %d rows behind across storage, secrets, invocations, skills, entity schemas and the installation", leftover)
	}
	var entityTableGone bool
	if err := testPool.QueryRow(context.Background(),
		`SELECT to_regclass($1) IS NULL`, entityTable).Scan(&entityTableGone); err != nil {
		t.Fatalf("check the dropped entity table: %v", err)
	}
	if !entityTableGone {
		t.Fatalf("uninstall left the entity table %s behind", entityTable)
	}
}

// putStorage writes through the Action API handler, so the rows the uninstall
// assertions count were created the way the product creates them.
func putStorage(t *testing.T, installationID, scope, key, value string) {
	t.Helper()
	recorder := httptest.NewRecorder()
	testHandler.PutPluginStorage(recorder, pluginActionRequest(http.MethodPut, "/v1/storage/"+scope+"/"+key, installationID,
		map[string]any{"value": value}, map[string]string{"scope": scope, "key": key}))
	if recorder.Code != http.StatusNoContent {
		t.Fatalf("put storage %s/%s: status=%d body=%s", scope, key, recorder.Code, recorder.Body.String())
	}
}
