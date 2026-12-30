package handler

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/entitlement"
	"github.com/multica-ai/multica/server/internal/entitlement/entitlementtest"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// ── Setup helpers ───────────────────────────────────────────────────────────

const testSigningSecret = "this-is-a-test-secret-32-chars-x"

func setSigningSecretViaHandler(t *testing.T, apID, triggerID, secret string) {
	t.Helper()
	w := httptest.NewRecorder()
	req := newRequest("PUT", fmt.Sprintf("/api/autopilots/%s/triggers/%s/signing-secret", apID, triggerID), map[string]any{
		"signing_secret": secret,
	})
	req = withURLParams(req, "id", apID, "triggerId", triggerID)
	testHandler.SetAutopilotTriggerSigningSecret(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("set signing secret: %d body=%s", w.Code, w.Body.String())
	}
}

func setTriggerProvider(t *testing.T, triggerID, provider string) {
	t.Helper()
	if _, err := testPool.Exec(context.Background(),
		`UPDATE autopilot_trigger SET provider = $1 WHERE id = $2`, provider, triggerID); err != nil {
		t.Fatalf("set provider: %v", err)
	}
}

func signBody(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func installWebhookAcknowledgementFailure(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	suffix := time.Now().UnixNano()
	functionName := fmt.Sprintf("webhook_ack_fail_fn_%d", suffix)
	triggerName := fmt.Sprintf("webhook_ack_fail_%d", suffix)
	t.Cleanup(func() {
		if err := testutil.ExecDDL(ctx, testPool, fmt.Sprintf(`DROP TRIGGER IF EXISTS %s ON webhook_delivery`, triggerName)); err != nil {
			t.Errorf("drop acknowledgement failure trigger: %v", err)
		}
		testPool.Exec(ctx, fmt.Sprintf(`DROP FUNCTION IF EXISTS %s()`, functionName))
	})

	if _, err := testPool.Exec(ctx, fmt.Sprintf(`
CREATE FUNCTION %s() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
	IF NEW.event = 'test.ack_failure' AND NEW.response_status = 200 THEN
		RAISE EXCEPTION 'forced webhook acknowledgement metadata failure';
	END IF;
	RETURN NEW;
END;
$$;
`, functionName)); err != nil {
		t.Fatalf("install acknowledgement failure function: %v", err)
	}
	if err := testutil.ExecDDL(ctx, testPool, fmt.Sprintf(`
CREATE TRIGGER %s
BEFORE UPDATE ON webhook_delivery
FOR EACH ROW EXECUTE FUNCTION %s();
`, triggerName, functionName)); err != nil {
		t.Fatalf("install acknowledgement failure trigger: %v", err)
	}
}

// listDeliveries calls ListAutopilotDeliveries and decodes the body.
func listDeliveries(t *testing.T, apID string) []map[string]any {
	t.Helper()
	w := httptest.NewRecorder()
	req := newRequest("GET", "/api/autopilots/"+apID+"/deliveries", nil)
	req = withURLParam(req, "id", apID)
	testHandler.ListAutopilotDeliveries(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("list deliveries: %d body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		Deliveries []map[string]any `json:"deliveries"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return resp.Deliveries
}

// ── Tests ───────────────────────────────────────────────────────────────────

func TestWebhookHandler_PersistsDeliveryOnAccept(t *testing.T) {
	agentID := createWebhookTestAgent(t, "DeliveryPersist Agent")
	apID := createWebhookTestAutopilot(t, agentID, "active", "run_only")
	trig := createWebhookTriggerViaHandler(t, apID)

	w := postWebhook(t, *trig.WebhookToken, map[string]any{"hello": "world"}, nil)
	processQueuedWebhookDelivery(t, requireAcceptedWebhookResponse(t, w))

	deliveries := listDeliveries(t, apID)
	if len(deliveries) != 1 {
		t.Fatalf("expected 1 delivery, got %d", len(deliveries))
	}
	d := deliveries[0]
	if d["status"] != "dispatched" {
		t.Fatalf("delivery status: %v", d["status"])
	}
	if d["autopilot_run_id"] == nil {
		t.Fatal("delivery should link to run")
	}
	if got := int(d["response_status"].(float64)); got != http.StatusOK {
		t.Fatalf("terminal delivery must retain ingress 200 acknowledgement, got %d", got)
	}
	if got := int(d["dispatch_attempts"].(float64)); got != 1 {
		t.Fatalf("expected one worker dispatch attempt, got %d", got)
	}
	if d["signature_status"] != "not_required" {
		t.Fatalf("expected signature_status=not_required, got %v", d["signature_status"])
	}
}

func TestWebhookHandler_AcknowledgementMetadataFailureStillReturns200(t *testing.T) {
	agentID := createWebhookTestAgent(t, "AckMetadataFailure Agent")
	apID := createWebhookTestAutopilot(t, agentID, "active", "run_only")
	trig := createWebhookTriggerViaHandler(t, apID)
	installWebhookAcknowledgementFailure(t)

	w := postWebhook(t, *trig.WebhookToken, map[string]any{"event": "test.ack_failure"}, map[string]string{
		"Idempotency-Key": "ack-metadata-failure",
	})
	deliveryID := requireAcceptedWebhookResponse(t, w)
	delivery, err := testHandler.Queries.GetWebhookDelivery(context.Background(), parseUUID(deliveryID))
	if err != nil {
		t.Fatalf("load durably queued delivery: %v", err)
	}
	if delivery.ResponseStatus.Valid || delivery.ResponseBody.Valid {
		t.Fatalf("forced acknowledgement metadata write unexpectedly succeeded: %#v", delivery)
	}

	completed := processQueuedWebhookDelivery(t, deliveryID)
	if completed.Status != deliveryStatusDispatched || !completed.AutopilotRunID.Valid {
		t.Fatalf("durable delivery did not dispatch after metadata failure: status=%s run=%v", completed.Status, completed.AutopilotRunID.Valid)
	}
}

func TestWebhookHandler_DedupeViaIdempotencyKey(t *testing.T) {
	agentID := createWebhookTestAgent(t, "DeliveryIdem Agent")
	apID := createWebhookTestAutopilot(t, agentID, "active", "run_only")
	trig := createWebhookTriggerViaHandler(t, apID)

	body := map[string]any{"event": "demo.x", "eventPayload": map[string]any{"k": "v"}}
	headers := map[string]string{"Idempotency-Key": "demo-key-1"}

	w1 := postWebhook(t, *trig.WebhookToken, body, headers)
	firstDeliveryID := requireAcceptedWebhookResponse(t, w1)
	var r1 map[string]any
	if err := json.Unmarshal(w1.Body.Bytes(), &r1); err != nil {
		t.Fatalf("decode first response: %v", err)
	}
	firstRunID, ok := r1["run_id"].(string)
	if !ok || firstRunID == "" {
		t.Fatalf("first response missing run_id: %s", w1.Body.String())
	}

	// Retry before the worker processes the queued delivery. The admitted run
	// must already be discoverable so the duplicate returns the same run_id.
	w2 := postWebhook(t, *trig.WebhookToken, body, headers)
	if w2.Code != http.StatusOK {
		t.Fatalf("second: %d body=%s", w2.Code, w2.Body.String())
	}
	var r2 map[string]any
	json.Unmarshal(w2.Body.Bytes(), &r2)
	if r2["status"] != "duplicate" {
		t.Fatalf("expected duplicate, got %v body=%s", r2["status"], w2.Body.String())
	}
	if r2["delivery_id"] != firstDeliveryID {
		t.Fatalf("duplicate delivery_id mismatch: %v != %v", r2["delivery_id"], firstDeliveryID)
	}
	if r2["run_id"] != firstRunID {
		t.Fatalf("duplicate run_id mismatch: %v != %v", r2["run_id"], firstRunID)
	}
	firstDelivery := processQueuedWebhookDelivery(t, firstDeliveryID)
	if got := uuidToString(firstDelivery.AutopilotRunID); got != firstRunID {
		t.Fatalf("processed delivery run_id mismatch: %v != %v", got, firstRunID)
	}

	// Only one delivery should exist; attempt_count must be 2.
	deliveries := listDeliveries(t, apID)
	if len(deliveries) != 1 {
		t.Fatalf("expected 1 delivery (dedupe), got %d", len(deliveries))
	}
	if int(deliveries[0]["attempt_count"].(float64)) != 2 {
		t.Fatalf("attempt_count: %v", deliveries[0]["attempt_count"])
	}
}

func TestWebhookDeliveryWorker_DistinctDeliveriesCreateSameTitleIssues(t *testing.T) {
	agentID := createWebhookTestAgent(t, "MR review agent")
	apID := createWebhookTestAutopilot(t, agentID, "active", "create_issue")
	trig := createWebhookTriggerViaHandler(t, apID)
	seen := make(map[pgtype.UUID]bool)
	for _, event := range []struct {
		iid    int
		action string
		key    string
	}{
		{658, "update", "mr-658"},
		{704, "open", "mr-704"},
		{704, "open", ""},
		{704, "open", ""},
	} {
		body := map[string]any{"object_kind": "merge_request", "object_attributes": map[string]any{"iid": event.iid, "action": event.action}}
		headers := map[string]string{"X-Gitlab-Event": "Merge Request Hook"}
		if event.key != "" {
			headers["Idempotency-Key"] = event.key
		}
		w := postWebhook(t, *trig.WebhookToken, body, headers)
		delivery := processQueuedWebhookDelivery(t, requireAcceptedWebhookResponse(t, w))
		run, err := testHandler.Queries.GetAutopilotRun(context.Background(), delivery.AutopilotRunID)
		if err != nil || !run.IssueID.Valid || seen[run.IssueID] {
			t.Fatalf("MR !%d %s (key %q): issue=%v status=%s reason=%s err=%v", event.iid, event.action, event.key, run.IssueID, run.Status, run.ReasonCode.String, err)
		}
		seen[run.IssueID] = true
		dbfx.Cleanup(t, testutil.DeleteIssueByID, run.IssueID)
		dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), run.IssueID)
	}
}

func TestWebhookHandler_DedupeViaGitHubDelivery(t *testing.T) {
	agentID := createWebhookTestAgent(t, "DeliveryGH Agent")
	apID := createWebhookTestAutopilot(t, agentID, "active", "run_only")
	trig := createWebhookTriggerViaHandler(t, apID)
	setTriggerProvider(t, trig.ID, "github")

	body := map[string]any{"action": "opened"}
	headers := map[string]string{
		"X-GitHub-Event":    "pull_request",
		"X-GitHub-Delivery": "abc-123",
	}

	w1 := postWebhook(t, *trig.WebhookToken, body, headers)
	processQueuedWebhookDelivery(t, requireAcceptedWebhookResponse(t, w1))

	w2 := postWebhook(t, *trig.WebhookToken, body, headers)
	var r2 map[string]any
	json.Unmarshal(w2.Body.Bytes(), &r2)
	if r2["status"] != "duplicate" {
		t.Fatalf("expected duplicate, got %v", r2["status"])
	}

	deliveries := listDeliveries(t, apID)
	if len(deliveries) != 1 {
		t.Fatalf("expected 1 delivery, got %d", len(deliveries))
	}
	if deliveries[0]["dedupe_source"] != "x-github-delivery" {
		t.Fatalf("dedupe_source: %v", deliveries[0]["dedupe_source"])
	}
}

func TestWebhookHandler_InvalidSignatureReturns401AndPersistsRejected(t *testing.T) {
	agentID := createWebhookTestAgent(t, "SigInvalid Agent")
	apID := createWebhookTestAutopilot(t, agentID, "active", "run_only")
	trig := createWebhookTriggerViaHandler(t, apID)
	setSigningSecretViaHandler(t, apID, trig.ID, testSigningSecret)

	body := map[string]any{"hello": "world"}
	w := postWebhook(t, *trig.WebhookToken, body, map[string]string{
		"X-Hub-Signature-256": "sha256=deadbeef",
	})
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d body=%s", w.Code, w.Body.String())
	}
	var resp map[string]any
	json.Unmarshal(w.Body.Bytes(), &resp)
	if resp["status"] != "rejected" {
		t.Fatalf("status: %v", resp["status"])
	}
	if resp["delivery_id"] == nil {
		t.Fatal("delivery_id should be present on rejected response")
	}

	deliveries := listDeliveries(t, apID)
	if len(deliveries) != 1 {
		t.Fatalf("expected 1 delivery, got %d", len(deliveries))
	}
	if deliveries[0]["status"] != "rejected" {
		t.Fatalf("expected rejected, got %v", deliveries[0]["status"])
	}
	if deliveries[0]["signature_status"] != "invalid" {
		t.Fatalf("expected signature_status=invalid, got %v", deliveries[0]["signature_status"])
	}
	if deliveries[0]["autopilot_run_id"] != nil {
		t.Fatal("rejected delivery must not link to a run")
	}
}

func TestWebhookHandler_MissingSignatureReturns401WhenSecretSet(t *testing.T) {
	agentID := createWebhookTestAgent(t, "SigMissing Agent")
	apID := createWebhookTestAutopilot(t, agentID, "active", "run_only")
	trig := createWebhookTriggerViaHandler(t, apID)
	setSigningSecretViaHandler(t, apID, trig.ID, testSigningSecret)

	w := postWebhook(t, *trig.WebhookToken, map[string]any{"hello": "world"}, nil)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d body=%s", w.Code, w.Body.String())
	}
	var resp map[string]any
	json.Unmarshal(w.Body.Bytes(), &resp)
	if resp["reason"] != "missing_signature" {
		t.Fatalf("reason: %v", resp["reason"])
	}
	deliveries := listDeliveries(t, apID)
	if len(deliveries) != 1 || deliveries[0]["signature_status"] != "missing" {
		t.Fatalf("delivery missing-signature state: %#v", deliveries)
	}
}

func TestWebhookHandler_ValidSignatureDispatches(t *testing.T) {
	agentID := createWebhookTestAgent(t, "SigValid Agent")
	apID := createWebhookTestAutopilot(t, agentID, "active", "run_only")
	trig := createWebhookTriggerViaHandler(t, apID)
	setSigningSecretViaHandler(t, apID, trig.ID, testSigningSecret)

	bodyBytes := []byte(`{"hello":"world"}`)
	sig := signBody(testSigningSecret, bodyBytes)

	w := postWebhook(t, *trig.WebhookToken, bodyBytes, map[string]string{
		"X-Hub-Signature-256": sig,
	})
	processQueuedWebhookDelivery(t, requireAcceptedWebhookResponse(t, w))
	deliveries := listDeliveries(t, apID)
	if len(deliveries) != 1 {
		t.Fatalf("expected 1 delivery, got %d", len(deliveries))
	}
	if deliveries[0]["signature_status"] != "valid" {
		t.Fatalf("signature_status: %v", deliveries[0]["signature_status"])
	}
}

func TestSigningSecretNotEchoedInTriggerResponse(t *testing.T) {
	agentID := createWebhookTestAgent(t, "SigEcho Agent")
	apID := createWebhookTestAutopilot(t, agentID, "active", "run_only")
	trig := createWebhookTriggerViaHandler(t, apID)
	setSigningSecretViaHandler(t, apID, trig.ID, testSigningSecret)

	// GET the autopilot — trigger response embedded.
	w := httptest.NewRecorder()
	req := newRequest("GET", "/api/autopilots/"+apID, nil)
	req = withURLParam(req, "id", apID)
	testHandler.GetAutopilot(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("get autopilot: %d", w.Code)
	}
	if bytes.Contains(w.Body.Bytes(), []byte(testSigningSecret)) {
		t.Fatalf("signing secret leaked in trigger response: %s", w.Body.String())
	}
	if !bytes.Contains(w.Body.Bytes(), []byte(`"has_signing_secret":true`)) {
		t.Fatalf("has_signing_secret should be true: %s", w.Body.String())
	}
	if !bytes.Contains(w.Body.Bytes(), []byte(`"signing_secret_hint":"`+testSigningSecret[len(testSigningSecret)-4:]+`"`)) {
		t.Fatalf("hint should be last 4 chars: %s", w.Body.String())
	}
}

func TestSigningSecret_MinLengthEnforced(t *testing.T) {
	agentID := createWebhookTestAgent(t, "SigMinLen Agent")
	apID := createWebhookTestAutopilot(t, agentID, "active", "run_only")
	trig := createWebhookTriggerViaHandler(t, apID)

	w := httptest.NewRecorder()
	req := newRequest("PUT", "/api/autopilots/"+apID+"/triggers/"+trig.ID+"/signing-secret", map[string]any{
		"signing_secret": "short",
	})
	req = withURLParams(req, "id", apID, "triggerId", trig.ID)
	testHandler.SetAutopilotTriggerSigningSecret(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for short secret, got %d body=%s", w.Code, w.Body.String())
	}
}

func TestSigningSecret_EmptyClearsSecret(t *testing.T) {
	agentID := createWebhookTestAgent(t, "SigClear Agent")
	apID := createWebhookTestAutopilot(t, agentID, "active", "run_only")
	trig := createWebhookTriggerViaHandler(t, apID)
	setSigningSecretViaHandler(t, apID, trig.ID, testSigningSecret)

	// Now clear with empty string.
	w := httptest.NewRecorder()
	req := newRequest("PUT", "/api/autopilots/"+apID+"/triggers/"+trig.ID+"/signing-secret", map[string]any{
		"signing_secret": "",
	})
	req = withURLParams(req, "id", apID, "triggerId", trig.ID)
	testHandler.SetAutopilotTriggerSigningSecret(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("clear secret: %d body=%s", w.Code, w.Body.String())
	}
	// Unsigned request should now go through (back to not_required).
	post := postWebhook(t, *trig.WebhookToken, map[string]any{"x": 1}, nil)
	requireAcceptedWebhookResponse(t, post)
}

func TestReplay_QueuesIdempotentDeliveryForDurableWorker(t *testing.T) {
	agentID := createWebhookTestAgent(t, "Replay Agent")
	apID := createWebhookTestAutopilot(t, agentID, "active", "run_only")
	trig := createWebhookTriggerViaHandler(t, apID)

	// Original delivery (with dedupe key) → accepted + dispatched.
	w := postWebhook(t, *trig.WebhookToken, map[string]any{"hello": "world"}, map[string]string{
		"Idempotency-Key": "replay-original",
	})
	originalID := requireAcceptedWebhookResponse(t, w)
	originalDelivery := processQueuedWebhookDelivery(t, originalID)
	originalRunID := uuidToString(originalDelivery.AutopilotRunID)

	// Replay the original.
	wr := httptest.NewRecorder()
	req := newRequest("POST", fmt.Sprintf("/api/autopilots/%s/deliveries/%s/replay", apID, originalID), nil)
	req.Header.Set("Idempotency-Key", "replay-request")
	req = withURLParams(req, "id", apID, "deliveryId", originalID)
	testHandler.ReplayAutopilotDelivery(wr, req)
	if wr.Code != http.StatusAccepted {
		t.Fatalf("replay: %d body=%s", wr.Code, wr.Body.String())
	}
	var replay map[string]any
	json.Unmarshal(wr.Body.Bytes(), &replay)
	if replay["id"] == originalID {
		t.Fatal("replay should create a NEW delivery, not return the original")
	}
	if replay["replayed_from_delivery_id"] != originalID {
		t.Fatalf("replayed_from_delivery_id: %v", replay["replayed_from_delivery_id"])
	}
	if replay["status"] != deliveryStatusQueued || replay["autopilot_run_id"] != nil {
		t.Fatalf("replay should be durably queued before worker dispatch: %#v", replay)
	}
	replayID := replay["id"].(string)
	replayedDelivery := processQueuedWebhookDelivery(t, replayID)
	if !replayedDelivery.AutopilotRunID.Valid {
		t.Fatal("worker should link the replay run")
	}
	if uuidToString(replayedDelivery.AutopilotRunID) == originalRunID {
		t.Fatal("replay should produce a NEW run, not reuse the original")
	}

	// Retrying the replay request with the same key returns the same delivery
	// and cannot enqueue or reserve a second run.
	retryRecorder := httptest.NewRecorder()
	retryReq := newRequest("POST", fmt.Sprintf("/api/autopilots/%s/deliveries/%s/replay", apID, originalID), nil)
	retryReq.Header.Set("Idempotency-Key", "replay-request")
	retryReq = withURLParams(retryReq, "id", apID, "deliveryId", originalID)
	testHandler.ReplayAutopilotDelivery(retryRecorder, retryReq)
	if retryRecorder.Code != http.StatusAccepted {
		t.Fatalf("replay retry: %d body=%s", retryRecorder.Code, retryRecorder.Body.String())
	}
	var retried map[string]any
	json.Unmarshal(retryRecorder.Body.Bytes(), &retried)
	if retried["id"] != replayID {
		t.Fatalf("replay retry id = %v, want %s", retried["id"], replayID)
	}

	deliveries := listDeliveries(t, apID)
	if len(deliveries) != 2 {
		t.Fatalf("expected 2 deliveries (original + replay), got %d", len(deliveries))
	}
}

func TestReplay_RejectsInvalidSignatureDelivery(t *testing.T) {
	agentID := createWebhookTestAgent(t, "ReplayReject Agent")
	apID := createWebhookTestAutopilot(t, agentID, "active", "run_only")
	trig := createWebhookTriggerViaHandler(t, apID)
	setSigningSecretViaHandler(t, apID, trig.ID, testSigningSecret)

	// Send an invalid-signature request → rejected delivery created.
	w := postWebhook(t, *trig.WebhookToken, map[string]any{"x": 1}, map[string]string{
		"X-Hub-Signature-256": "sha256=baadf00d",
	})
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("setup: expected 401, got %d", w.Code)
	}
	var rej map[string]any
	json.Unmarshal(w.Body.Bytes(), &rej)
	rejectedID := rej["delivery_id"].(string)

	// Replay the rejected delivery → 400.
	wr := httptest.NewRecorder()
	req := newRequest("POST", fmt.Sprintf("/api/autopilots/%s/deliveries/%s/replay", apID, rejectedID), nil)
	req = withURLParams(req, "id", apID, "deliveryId", rejectedID)
	testHandler.ReplayAutopilotDelivery(wr, req)
	if wr.Code != http.StatusBadRequest {
		t.Fatalf("replay of rejected: expected 400, got %d body=%s", wr.Code, wr.Body.String())
	}
}

func TestGetDelivery_ReturnsFullPayload(t *testing.T) {
	agentID := createWebhookTestAgent(t, "DeliveryDetail Agent")
	apID := createWebhookTestAutopilot(t, agentID, "active", "run_only")
	trig := createWebhookTriggerViaHandler(t, apID)

	w := postWebhook(t, *trig.WebhookToken, map[string]any{"event": "demo", "eventPayload": map[string]any{"answer": 42}}, nil)
	deliveryID := requireAcceptedWebhookResponse(t, w)

	// List response should NOT include raw_body / selected_headers.
	wList := httptest.NewRecorder()
	reqList := newRequest("GET", "/api/autopilots/"+apID+"/deliveries", nil)
	reqList = withURLParam(reqList, "id", apID)
	testHandler.ListAutopilotDeliveries(wList, reqList)
	if bytes.Contains(wList.Body.Bytes(), []byte(`"raw_body"`)) {
		t.Fatalf("list response should not include raw_body, body=%s", wList.Body.String())
	}

	// Detail response SHOULD include raw_body and selected_headers.
	wDetail := httptest.NewRecorder()
	reqDetail := newRequest("GET", "/api/autopilots/"+apID+"/deliveries/"+deliveryID, nil)
	reqDetail = withURLParams(reqDetail, "id", apID, "deliveryId", deliveryID)
	testHandler.GetAutopilotDelivery(wDetail, reqDetail)
	if wDetail.Code != http.StatusOK {
		t.Fatalf("detail: %d body=%s", wDetail.Code, wDetail.Body.String())
	}
	// raw_body is serialised as a JSON string (escaped); decode the response
	// and assert against the decoded payload so we don't rely on a brittle
	// substring search against the escaped form.
	var detail WebhookDeliveryResponse
	if err := json.Unmarshal(wDetail.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode detail: %v body=%s", err, wDetail.Body.String())
	}
	if detail.RawBody == nil {
		t.Fatalf("detail should include raw_body: %s", wDetail.Body.String())
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(*detail.RawBody), &raw); err != nil {
		t.Fatalf("raw_body should be valid JSON: %v body=%q", err, *detail.RawBody)
	}
	payload, ok := raw["eventPayload"].(map[string]any)
	if !ok {
		t.Fatalf("eventPayload missing or wrong type in raw_body: %#v", raw)
	}
	if v, ok := payload["answer"].(float64); !ok || v != 42 {
		t.Fatalf("raw_body eventPayload.answer should be 42, got %#v", payload["answer"])
	}
}

func TestGetDelivery_CrossAutopilotReturns404(t *testing.T) {
	// A delivery_id from one autopilot must not be readable via another
	// autopilot's URL — defense in depth even though both rows are in the
	// same workspace.
	agentID := createWebhookTestAgent(t, "CrossAP Agent")
	apA := createWebhookTestAutopilot(t, agentID, "active", "run_only")
	apB := createWebhookTestAutopilot(t, agentID, "active", "run_only")
	trig := createWebhookTriggerViaHandler(t, apA)

	w := postWebhook(t, *trig.WebhookToken, map[string]any{"x": 1}, nil)
	var seed map[string]any
	json.Unmarshal(w.Body.Bytes(), &seed)
	deliveryID := seed["delivery_id"].(string)

	// Try reading via the OTHER autopilot's URL.
	wDetail := httptest.NewRecorder()
	reqDetail := newRequest("GET", "/api/autopilots/"+apB+"/deliveries/"+deliveryID, nil)
	reqDetail = withURLParams(reqDetail, "id", apB, "deliveryId", deliveryID)
	testHandler.GetAutopilotDelivery(wDetail, reqDetail)
	if wDetail.Code != http.StatusNotFound {
		t.Fatalf("cross-autopilot GET: expected 404, got %d", wDetail.Code)
	}
}

func TestCreateAutopilotTrigger_RejectsUnknownProvider(t *testing.T) {
	agentID := createWebhookTestAgent(t, "ProviderInvalid Agent")
	apID := createWebhookTestAutopilot(t, agentID, "active", "run_only")

	w := httptest.NewRecorder()
	req := newRequest("POST", "/api/autopilots/"+apID+"/triggers", map[string]any{
		"kind":     "webhook",
		"provider": "stripe",
	})
	req = withURLParam(req, "id", apID)
	testHandler.CreateAutopilotTrigger(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown provider, got %d body=%s", w.Code, w.Body.String())
	}
}

func TestCreateAutopilotTrigger_AcceptsGitHubProvider(t *testing.T) {
	agentID := createWebhookTestAgent(t, "ProviderGH Agent")
	apID := createWebhookTestAutopilot(t, agentID, "active", "run_only")

	w := httptest.NewRecorder()
	req := newRequest("POST", "/api/autopilots/"+apID+"/triggers", map[string]any{
		"kind":     "webhook",
		"provider": "github",
	})
	req = withURLParam(req, "id", apID)
	testHandler.CreateAutopilotTrigger(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d body=%s", w.Code, w.Body.String())
	}
	var resp AutopilotTriggerResponse
	json.Unmarshal(w.Body.Bytes(), &resp)
	if resp.Provider == nil || *resp.Provider != "github" {
		t.Fatalf("provider: %v", resp.Provider)
	}
}

// run_only autopilots have no issue-title duplicate guard, so dedupe via
// the delivery layer is the only thing keeping a retried provider event
// from re-running the agent. This regression test pins that path
// explicitly — it's the largest concrete win over the v1 ingress flow.
func TestWebhookHandler_RunOnlyDedupeOnGitHubDelivery(t *testing.T) {
	agentID := createWebhookTestAgent(t, "RunOnlyDedupe Agent")
	apID := createWebhookTestAutopilot(t, agentID, "active", "run_only")
	trig := createWebhookTriggerViaHandler(t, apID)
	setTriggerProvider(t, trig.ID, "github")

	headers := map[string]string{
		"X-GitHub-Event":    "pull_request",
		"X-GitHub-Delivery": "pin-redelivery",
	}
	body := map[string]any{"action": "opened"}

	first := postWebhook(t, *trig.WebhookToken, body, headers)
	postWebhook(t, *trig.WebhookToken, body, headers)
	postWebhook(t, *trig.WebhookToken, body, headers)
	processQueuedWebhookDelivery(t, requireAcceptedWebhookResponse(t, first))

	// Count autopilot_run rows linked to this trigger.
	rows, err := testHandler.Queries.ListAutopilotRuns(context.Background(), db.ListAutopilotRunsParams{
		AutopilotID: parseUUID(apID),
		Limit:       50,
		Offset:      0,
	})
	if err != nil {
		t.Fatalf("list runs: %v", err)
	}
	runCount := 0
	for _, r := range rows {
		if r.TriggerID.Valid && uuidToString(r.TriggerID) == trig.ID {
			runCount++
		}
	}
	if runCount != 1 {
		t.Fatalf("expected exactly 1 run from 3 retried deliveries, got %d", runCount)
	}
	deliveries := listDeliveries(t, apID)
	if len(deliveries) != 1 || deliveries[0]["status"] != deliveryStatusDispatched {
		t.Fatalf("queued duplicate should be dispatched exactly once: %#v", deliveries)
	}
	if got := int(deliveries[0]["attempt_count"].(float64)); got != 3 {
		t.Fatalf("redeliveries should bump attempt_count to 3, got %d", got)
	}
}

func TestWebhookDeliveryWorker_PacedDeliveryWaitsWithoutRewrite(t *testing.T) {
	agentID := createWebhookTestAgent(t, "WorkerPacing Agent")
	apID := createWebhookTestAutopilot(t, agentID, "active", "run_only")
	trig := createWebhookTriggerViaHandler(t, apID)
	useWebhookDispatchSchedule(t, WebhookDispatchSchedule{Limit: 1, Window: time.Minute, MaxDelay: 5 * time.Minute})

	firstID := requireAcceptedWebhookResponse(t, postWebhook(t, *trig.WebhookToken, map[string]any{"n": 1}, map[string]string{
		"Idempotency-Key": "worker-pacing-1",
	}))
	secondID := requireAcceptedWebhookResponse(t, postWebhook(t, *trig.WebhookToken, map[string]any{"n": 2}, map[string]string{
		"Idempotency-Key": "worker-pacing-2",
	}))
	paced := requireDeliveryAvailableIn(t, secondID, time.Minute)

	if first := processQueuedWebhookDelivery(t, firstID); first.Status != deliveryStatusDispatched {
		t.Fatalf("first delivery: status=%s", first.Status)
	}
	// Drain whatever else is due; the paced delivery is not, so the worker
	// must go idle instead of claiming and deferring it (MUL-11679).
	for i := 0; ; i++ {
		worked, err := testHandler.WebhookDeliveryWorker.ProcessNext(context.Background())
		if err != nil {
			t.Fatalf("process: %v", err)
		}
		if !worked {
			break
		}
		if i == 20 {
			t.Fatal("worker never went idle")
		}
	}
	after, err := testHandler.Queries.GetWebhookDelivery(context.Background(), paced.ID)
	if err != nil {
		t.Fatalf("load paced delivery: %v", err)
	}
	if after.Status != deliveryStatusQueued || after.DispatchAttempts != 0 || after.LeaseToken.Valid ||
		!after.AvailableAt.Time.Equal(paced.AvailableAt.Time) {
		t.Fatalf("paced delivery was claimed or rewritten: before=%v after=%#v", paced.AvailableAt.Time, after)
	}

	var runCount, dispatchedRunCount int
	if err := testPool.QueryRow(context.Background(), `
		SELECT count(*), count(task_id)
		FROM autopilot_run
		WHERE webhook_delivery_id IN ($1, $2)
	`, firstID, secondID).Scan(&runCount, &dispatchedRunCount); err != nil {
		t.Fatalf("count paced runs: %v", err)
	}
	if runCount != 2 || dispatchedRunCount != 1 {
		t.Fatalf("pacing should admit both runs but dispatch only one: runs=%d dispatched=%d", runCount, dispatchedRunCount)
	}
}

func TestReplay_FullTriggerQueueReturns429(t *testing.T) {
	agentID := createWebhookTestAgent(t, "ReplayQueueFull Agent")
	apID := createWebhookTestAutopilot(t, agentID, "active", "run_only")
	trig := createWebhookTriggerViaHandler(t, apID)
	// Exactly one slot, taken by the original delivery.
	useWebhookDispatchSchedule(t, WebhookDispatchSchedule{Limit: 1, Window: time.Minute})
	originalID := requireAcceptedWebhookResponse(t, postWebhook(t, *trig.WebhookToken, map[string]any{"n": 1}, nil))
	processQueuedWebhookDelivery(t, originalID)

	w := httptest.NewRecorder()
	req := newRequest("POST", fmt.Sprintf("/api/autopilots/%s/deliveries/%s/replay", apID, originalID), nil)
	req = withURLParams(req, "id", apID, "deliveryId", originalID)
	testHandler.ReplayAutopilotDelivery(w, req)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("replay on a full queue: %d Retry-After=%q body=%s", w.Code, w.Header().Get("Retry-After"), w.Body.String())
	}
	if got := len(listDeliveries(t, apID)); got != 1 {
		t.Fatalf("refused replay must not persist a delivery, got %d rows", got)
	}
}

// meterWebhookRuns turns run metering on for the test workspace and returns a
// reader for the period's reserved and used counts.
func meterWebhookRuns(t *testing.T) func() (reserved, used int) {
	t.Helper()
	start := time.Now().UTC().Truncate(time.Second)
	end := start.Add(19 * time.Hour)
	limit := 100
	stub := entitlementtest.New()
	stub.Set(uuid.MustParse(testWorkspaceID), entitlement.GateAutopilotRuns, entitlement.Decision{
		Gate: entitlement.Gate{
			Action: entitlement.ActionEnforce, Limit: &limit,
			PeriodStart: &start, PeriodEnd: &end, ResetAt: &end,
		},
		PolicyRevision: 1, SubscriptionVersion: 1,
	})
	prior := testHandler.AutopilotService.Entitlements
	testHandler.AutopilotService.Entitlements = stub
	t.Cleanup(func() { testHandler.AutopilotService.Entitlements = prior })
	dbfx.Cleanup(t, `DELETE FROM autopilot_quota_period WHERE workspace_id = $1 AND period_end = $2`, testWorkspaceID, end)
	dbfx.Cleanup(t, `DELETE FROM autopilot_quota_reservation WHERE workspace_id = $1 AND period_end = $2`, testWorkspaceID, end)
	return func() (reserved, used int) {
		t.Helper()
		if err := testPool.QueryRow(context.Background(), `
			SELECT reserved_count, used_count FROM autopilot_quota_period
			WHERE workspace_id = $1 AND period_end = $2
		`, testWorkspaceID, end).Scan(&reserved, &used); err != nil {
			t.Fatalf("load quota period: %v", err)
		}
		return reserved, used
	}
}

func execWebhookTestSQL(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := testPool.Exec(context.Background(), query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

func cleanupAutopilotWork(t *testing.T, apID string) {
	t.Helper()
	dbfx.Cleanup(t, testutil.DeleteIssuesWhere(`origin_id = $1`), apID)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id IN (SELECT id FROM issue WHERE origin_id = $1)`), apID)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`autopilot_run_id IN (SELECT id FROM autopilot_run WHERE autopilot_id = $1)`), apID)
}

func countAutopilotTasks(t *testing.T, apID string) int {
	t.Helper()
	var n int
	if err := testPool.QueryRow(context.Background(), `
		SELECT count(*) FROM agent_task_queue
		WHERE autopilot_run_id IN (SELECT id FROM autopilot_run WHERE autopilot_id = $1)
		   OR issue_id IN (SELECT id FROM issue WHERE origin_id = $1)
	`, apID).Scan(&n); err != nil {
		t.Fatalf("count tasks: %v", err)
	}
	return n
}

// Pausing, disabling, or archiving voids deliveries that were accepted earlier
// and are still queued; work that already started is left alone (MUL-11838).
func TestWebhookDeliveryWorker_IgnoresQueuedDeliveryOnceInactive(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct{ reason, deactivate, reactivate string }{
		{"trigger_disabled", `UPDATE autopilot_trigger SET enabled = false WHERE autopilot_id = $1`, `UPDATE autopilot_trigger SET enabled = true WHERE autopilot_id = $1`},
		{"autopilot_paused", `UPDATE autopilot SET status = 'paused' WHERE id = $1`, `UPDATE autopilot SET status = 'active' WHERE id = $1`},
		{"autopilot_archived", `UPDATE autopilot SET status = 'archived' WHERE id = $1`, `UPDATE autopilot SET status = 'active' WHERE id = $1`},
	} {
		for _, mode := range []string{"run_only", "create_issue"} {
			t.Run(tc.reason+"/"+mode, func(t *testing.T) {
				quota := meterWebhookRuns(t)
				agentID := createWebhookTestAgent(t, "WorkerInactive Agent")
				apID := createWebhookTestAutopilot(t, agentID, "active", mode)
				trig := createWebhookTriggerViaHandler(t, apID)
				cleanupAutopilotWork(t, apID)

				started := processQueuedWebhookDelivery(t, requireAcceptedWebhookResponse(t,
					postWebhook(t, *trig.WebhookToken, map[string]any{"n": 1}, nil)))
				startedRun, err := testHandler.Queries.GetAutopilotRun(ctx, started.AutopilotRunID)
				if err != nil || !startedRun.TaskID.Valid {
					t.Fatalf("first delivery did not start: run=%+v err=%v", startedRun, err)
				}
				queuedID := requireAcceptedWebhookResponse(t, postWebhook(t, *trig.WebhookToken, map[string]any{"n": 2}, nil))
				reservedBefore, usedBefore := quota()

				execWebhookTestSQL(t, tc.deactivate, apID)
				ignored := processQueuedWebhookDelivery(t, queuedID)
				if ignored.Status != deliveryStatusIgnored || ignored.Error.String != tc.reason || !ignored.AutopilotRunID.Valid {
					t.Fatalf("delivery: status=%s error=%q run=%v, want ignored/%s with its run", ignored.Status, ignored.Error.String, ignored.AutopilotRunID.Valid, tc.reason)
				}
				run, err := testHandler.Queries.GetAutopilotRun(ctx, ignored.AutopilotRunID)
				if err != nil {
					t.Fatalf("load ignored run: %v", err)
				}
				if run.Status != "skipped" || run.FailureReason.String != tc.reason || !run.CompletedAt.Valid || run.TaskID.Valid || run.IssueID.Valid {
					t.Fatalf("run = %+v, want skipped/%s without an issue or task", run, tc.reason)
				}
				var state string
				if err := testPool.QueryRow(ctx, `SELECT state FROM autopilot_quota_reservation WHERE id = $1`, run.QuotaReservationID).Scan(&state); err != nil || state != "released" {
					t.Fatalf("reservation state = %q err=%v, want released", state, err)
				}
				if reserved, used := quota(); reserved != reservedBefore-1 || used != usedBefore {
					t.Fatalf("quota reserved=%d used=%d, want %d and %d", reserved, used, reservedBefore-1, usedBefore)
				}
				if after, err := testHandler.Queries.GetAutopilotRun(ctx, startedRun.ID); err != nil || after.Status != startedRun.Status || after.TaskID != startedRun.TaskID {
					t.Fatalf("started run changed: before=%+v after=%+v err=%v", startedRun, after, err)
				}
				if n := countAutopilotTasks(t, apID); n != 1 {
					t.Fatalf("got %d tasks, want only the one started earlier", n)
				}

				execWebhookTestSQL(t, tc.reactivate, apID)
				w := httptest.NewRecorder()
				req := newRequest("POST", fmt.Sprintf("/api/autopilots/%s/deliveries/%s/replay", apID, queuedID), nil)
				testHandler.ReplayAutopilotDelivery(w, withURLParams(req, "id", apID, "deliveryId", queuedID))
				var replay WebhookDeliveryResponse
				if err := json.Unmarshal(w.Body.Bytes(), &replay); err != nil || w.Code != http.StatusAccepted {
					t.Fatalf("replay ignored delivery: %d body=%s", w.Code, w.Body.String())
				}
				if replayed := processQueuedWebhookDelivery(t, replay.ID); replayed.Status != deliveryStatusDispatched {
					t.Fatalf("replayed delivery status = %s, want dispatched", replayed.Status)
				}
				if n := countAutopilotTasks(t, apID); n != 2 {
					t.Fatalf("got %d tasks after replay, want 2", n)
				}
			})
		}
	}
}

// A crash can leave a delivery queued after dispatch began. Once the autopilot
// is paused, a task that exists keeps its run and a missing one stays missing.
func TestWebhookDeliveryWorker_PauseDuringDispatchCrashWindow(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, mode, crash, wantDelivery, wantRun string
		wantTasks                                int
	}{
		{"task committed but not linked", "run_only", `SELECT $1::uuid`, deliveryStatusDispatched, "running", 1},
		{"issue committed without a task", "create_issue", testutil.DeleteTasksWhere(`issue_id IN (SELECT id FROM issue WHERE origin_id = $1)`), deliveryStatusIgnored, "skipped", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agentID := createWebhookTestAgent(t, "WorkerPauseCrash Agent")
			apID := createWebhookTestAutopilot(t, agentID, "active", tc.mode)
			trig := createWebhookTriggerViaHandler(t, apID)
			cleanupAutopilotWork(t, apID)
			deliveryID := requireAcceptedWebhookResponse(t, postWebhook(t, *trig.WebhookToken, map[string]any{"n": 1}, nil))
			processQueuedWebhookDelivery(t, deliveryID)

			execWebhookTestSQL(t, tc.crash, apID)
			execWebhookTestSQL(t, `UPDATE autopilot_run SET task_id = NULL WHERE autopilot_id = $1`, apID)
			execWebhookTestSQL(t, `UPDATE webhook_delivery SET status = 'queued', autopilot_run_id = NULL WHERE id = $1`, deliveryID)
			execWebhookTestSQL(t, `UPDATE autopilot SET status = 'paused' WHERE id = $1`, apID)

			delivery := processQueuedWebhookDelivery(t, deliveryID)
			run, err := testHandler.Queries.GetAutopilotRun(ctx, delivery.AutopilotRunID)
			if err != nil {
				t.Fatalf("load run: %v", err)
			}
			tasks := countAutopilotTasks(t, apID)
			if delivery.Status != tc.wantDelivery || run.Status != tc.wantRun || tasks != tc.wantTasks || run.TaskID.Valid != (tc.wantTasks == 1) {
				t.Fatalf("delivery=%s run=%s linked=%v tasks=%d, want %s/%s/%d", delivery.Status, run.Status, run.TaskID.Valid, tasks, tc.wantDelivery, tc.wantRun, tc.wantTasks)
			}
		})
	}
}

func TestWebhookDeliveryWorker_IgnoreAfterLostLeaseWritesNothing(t *testing.T) {
	ctx := context.Background()
	quota := meterWebhookRuns(t)
	agentID := createWebhookTestAgent(t, "WorkerIgnoreLease Agent")
	apID := createWebhookTestAutopilot(t, agentID, "active", "run_only")
	trig := createWebhookTriggerViaHandler(t, apID)
	deliveryID := requireAcceptedWebhookResponse(t, postWebhook(t, *trig.WebhookToken, map[string]any{"n": 1}, nil))
	lease := `UPDATE webhook_delivery SET lease_token = gen_random_uuid(), lease_expires_at = now() + interval '2 minutes' WHERE id = $1`
	execWebhookTestSQL(t, lease, deliveryID)
	stale, err := testHandler.Queries.GetWebhookDelivery(ctx, parseUUID(deliveryID))
	if err != nil {
		t.Fatal(err)
	}
	execWebhookTestSQL(t, lease, deliveryID)
	admitted, err := testHandler.Queries.GetAutopilotRunByWebhookDelivery(ctx, stale.ID)
	if err != nil {
		t.Fatal(err)
	}

	if started, err := testHandler.WebhookDeliveryWorker.ignoreAdmitted(ctx, stale, admitted.ID, "autopilot_paused"); started || err != nil {
		t.Fatalf("stale ignore: started=%v err=%v, want a benign no-op", started, err)
	}
	run, err := testHandler.Queries.GetAutopilotRun(ctx, admitted.ID)
	if err != nil || run.Status != "running" {
		t.Fatalf("stale worker settled the run: run=%+v err=%v", run, err)
	}
	if reserved, used := quota(); reserved != 1 || used != 0 {
		t.Fatalf("quota reserved=%d used=%d, want 1 and 0", reserved, used)
	}
}

func TestWebhookDeliveryWorker_RecoversExpiredLeaseAndReusesRun(t *testing.T) {
	agentID := createWebhookTestAgent(t, "WorkerRecovery Agent")
	apID := createWebhookTestAutopilot(t, agentID, "active", "run_only")
	trig := createWebhookTriggerViaHandler(t, apID)

	post := postWebhook(t, *trig.WebhookToken, map[string]any{"event": "recovery"}, map[string]string{
		"Idempotency-Key": "worker-recovery",
	})
	deliveryID := requireAcceptedWebhookResponse(t, post)
	if _, err := testPool.Exec(context.Background(), `
		UPDATE webhook_delivery
		SET lease_token = gen_random_uuid(), lease_expires_at = now() - interval '1 second'
		WHERE id = $1
	`, deliveryID); err != nil {
		t.Fatalf("seed expired lease: %v", err)
	}

	first := processQueuedWebhookDelivery(t, deliveryID)
	if first.Status != deliveryStatusDispatched || !first.AutopilotRunID.Valid {
		t.Fatalf("expired lease was not recovered: status=%s run=%v", first.Status, first.AutopilotRunID.Valid)
	}
	firstRunID := uuidToString(first.AutopilotRunID)

	// Simulate a crash after the run/task side effect committed but before a
	// delivery terminal update was durable. Requeueing must reuse the run's
	// webhook_delivery_id anchor and must not create a second task.
	if _, err := testPool.Exec(context.Background(), `
		UPDATE webhook_delivery
		SET status = 'queued', autopilot_run_id = NULL, available_at = now(),
		    lease_token = NULL, lease_expires_at = NULL
		WHERE id = $1
	`, deliveryID); err != nil {
		t.Fatalf("requeue delivery: %v", err)
	}
	second := processQueuedWebhookDelivery(t, deliveryID)
	if got := uuidToString(second.AutopilotRunID); got != firstRunID {
		t.Fatalf("worker did not reuse idempotent run: got %s want %s", got, firstRunID)
	}

	var runCount, taskCount int
	if err := testPool.QueryRow(context.Background(), `
		SELECT count(*) FROM autopilot_run WHERE webhook_delivery_id = $1
	`, deliveryID).Scan(&runCount); err != nil {
		t.Fatalf("count runs: %v", err)
	}
	if err := testPool.QueryRow(context.Background(), `
		SELECT count(*) FROM agent_task_queue WHERE autopilot_run_id = $1
	`, firstRunID).Scan(&taskCount); err != nil {
		t.Fatalf("count tasks: %v", err)
	}
	if runCount != 1 || taskCount != 1 {
		t.Fatalf("recovery duplicated side effects: runs=%d tasks=%d", runCount, taskCount)
	}
}

func TestWebhookDeliveryWorker_LeaseOwnershipChangeIsBenign(t *testing.T) {
	agentID := createWebhookTestAgent(t, "WorkerLeaseChange Agent")
	apID := createWebhookTestAutopilot(t, agentID, "active", "run_only")
	trig := createWebhookTriggerViaHandler(t, apID)

	post := postWebhook(t, *trig.WebhookToken, map[string]any{"event": "lease-change"}, map[string]string{
		"Idempotency-Key": "worker-lease-change",
	})
	deliveryID := requireAcceptedWebhookResponse(t, post)
	if _, err := testPool.Exec(context.Background(), `
		UPDATE webhook_delivery
		SET lease_token = gen_random_uuid(), lease_expires_at = now() + interval '2 minutes'
		WHERE id = $1
	`, deliveryID); err != nil {
		t.Fatalf("seed first lease: %v", err)
	}
	staleClaim, err := testHandler.Queries.GetWebhookDelivery(context.Background(), parseUUID(deliveryID))
	if err != nil {
		t.Fatalf("load first lease: %v", err)
	}
	if _, err := testPool.Exec(context.Background(), `
		UPDATE webhook_delivery SET lease_token = gen_random_uuid() WHERE id = $1
	`, deliveryID); err != nil {
		t.Fatalf("replace lease owner: %v", err)
	}

	worker := NewWebhookDeliveryWorker(testHandler)
	if err := worker.complete(context.Background(), staleClaim, deliveryStatusDispatched, pgtype.UUID{}, ""); err != nil {
		t.Fatalf("stale complete should be benign: %v", err)
	}
	if err := worker.retryOrFail(context.Background(), staleClaim, fmt.Errorf("forced transient failure")); err != nil {
		t.Fatalf("stale retry should be benign: %v", err)
	}
	current, err := testHandler.Queries.GetWebhookDelivery(context.Background(), parseUUID(deliveryID))
	if err != nil {
		t.Fatalf("load current owner: %v", err)
	}
	if current.Status != deliveryStatusQueued || current.LeaseToken == staleClaim.LeaseToken {
		t.Fatalf("stale worker mutated the new owner's delivery: %#v", current)
	}
}

func TestWebhookDeliveryWorker_RunStopsBoundedPool(t *testing.T) {
	worker := NewWebhookDeliveryWorker(testHandler)
	ctx, cancel := context.WithCancel(context.Background())
	go worker.Run(ctx)
	cancel()
	if !worker.WaitWithTimeout(time.Second) {
		t.Fatal("bounded worker pool did not stop after cancellation")
	}
}

func TestWebhookDeliveryWorker_RepairsCreateIssueTaskCrashWindow(t *testing.T) {
	agentID := createWebhookTestAgent(t, "WorkerIssueRecovery Agent")
	apID := createWebhookTestAutopilot(t, agentID, "active", "create_issue")
	trig := createWebhookTriggerViaHandler(t, apID)

	post := postWebhook(t, *trig.WebhookToken, map[string]any{"event": "issue-recovery"}, map[string]string{
		"Idempotency-Key": "worker-issue-recovery",
	})
	deliveryID := requireAcceptedWebhookResponse(t, post)
	first := processQueuedWebhookDelivery(t, deliveryID)
	run, err := testHandler.Queries.GetAutopilotRun(context.Background(), first.AutopilotRunID)
	if err != nil || !run.IssueID.Valid {
		t.Fatalf("load create_issue run: run=%#v err=%v", run, err)
	}
	issueID := uuidToString(run.IssueID)
	t.Cleanup(func() {
		testPool.Exec(context.Background(), testutil.DeleteTasksWhere(`issue_id = $1`), issueID)
		testPool.Exec(context.Background(), testutil.DeleteIssueByID, issueID)
	})

	// Remove the task to model a process exit after the issue/run transaction
	// but before task enqueue, then make the delivery recoverable again.
	if _, err := testPool.Exec(context.Background(), testutil.DeleteTasksWhere(`issue_id = $1`), issueID); err != nil {
		t.Fatalf("remove issue task: %v", err)
	}
	if _, err := testPool.Exec(context.Background(), `
		UPDATE webhook_delivery
		SET status = 'queued', autopilot_run_id = NULL, available_at = now(),
		    lease_token = NULL, lease_expires_at = NULL
		WHERE id = $1
	`, deliveryID); err != nil {
		t.Fatalf("requeue delivery: %v", err)
	}
	second := processQueuedWebhookDelivery(t, deliveryID)
	if got := uuidToString(second.AutopilotRunID); got != uuidToString(first.AutopilotRunID) {
		t.Fatalf("repair should reuse run: got %s want %s", got, uuidToString(first.AutopilotRunID))
	}
	var taskCount int
	if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issueID).Scan(&taskCount); err != nil {
		t.Fatalf("count repaired task: %v", err)
	}
	if taskCount != 1 {
		t.Fatalf("expected one repaired issue task, got %d", taskCount)
	}
}

func TestWebhookDeliveryWorker_RedeliveryRepairsCommittedIssue(t *testing.T) {
	for _, scenario := range []string{"initial enqueue", "reclaim repair"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			agent := createWebhookTestAgent(t, "Redelivery Agent")
			ap := createWebhookTestAutopilot(t, agent, "active", "create_issue")
			trigger := createWebhookTriggerViaHandler(t, ap)
			post := func() string {
				return requireAcceptedWebhookResponse(t, postWebhook(t, *trigger.WebhookToken,
					map[string]any{"event": "redelivery"}, map[string]string{"Idempotency-Key": "redelivery"}))
			}
			exec := func(query string, args ...any) {
				t.Helper()
				if _, err := testPool.Exec(ctx, query, args...); err != nil {
					t.Fatal(err)
				}
			}
			t.Cleanup(func() {
				exec(testutil.DeleteTasksWhere(`issue_id IN (SELECT id FROM issue WHERE origin_id = $1)`), ap)
				exec(testutil.DeleteIssuesWhere(`origin_id = $1`), ap)
			})
			delivery := post()
			if scenario == "reclaim repair" {
				first := processQueuedWebhookDelivery(t, delivery)
				exec(testutil.DeleteTasksWhere(`issue_id = (SELECT issue_id FROM autopilot_run WHERE id = $1)`), first.AutopilotRunID)
				exec(`UPDATE autopilot_run SET task_id = NULL WHERE id = $1`, first.AutopilotRunID)
				exec(`UPDATE webhook_delivery SET status = 'queued' WHERE id = $1`, delivery)
			}

			// Fail only this agent's inserts, after the issue transaction commits.
			constraint := fmt.Sprintf("test_enqueue_%d", time.Now().UnixNano())
			ddl := func(sql string) {
				if err := testutil.ExecDDL(ctx, testPool, sql); err != nil {
					t.Fatal(err)
				}
			}
			ddl(fmt.Sprintf("ALTER TABLE agent_task_queue ADD CONSTRAINT %s CHECK (agent_id <> '%s') NOT VALID", constraint, agent))
			drop := "ALTER TABLE agent_task_queue DROP CONSTRAINT IF EXISTS " + constraint
			t.Cleanup(func() { ddl(drop) })
			failed := processQueuedWebhookDelivery(t, delivery)
			if failed.Status != "failed" {
				t.Fatalf("expected failed delivery, got %s", failed.Status)
			}
			before, err := testHandler.Queries.GetAutopilotRun(ctx, failed.AutopilotRunID)
			if err != nil || !before.IssueID.Valid {
				t.Fatalf("expected a committed issue, got run=%v err=%v", before, err)
			}
			ddl(drop)
			retry := processQueuedWebhookDelivery(t, post())
			if retry.Status != "dispatched" || retry.AutopilotRunID != before.ID {
				t.Fatalf("redelivery should dispatch original run %v, got %v", before.ID, retry)
			}
			original, err := testHandler.Queries.GetAutopilotRunByWebhookDelivery(ctx, failed.ID)
			if err != nil || original.ID != before.ID || original.IssueID != before.IssueID || !original.TaskID.Valid {
				t.Fatalf("original delivery lost its repaired run: run=%v err=%v", original, err)
			}
			var issues, tasks int
			err = testPool.QueryRow(ctx, `SELECT
				(SELECT count(*) FROM issue WHERE origin_id = $1),
				(SELECT count(*) FROM agent_task_queue WHERE issue_id = $2)`, ap, before.IssueID).Scan(&issues, &tasks)
			if err != nil || issues != 1 || tasks != 1 {
				t.Fatalf("expected one issue with one task, got issues=%d tasks=%d err=%v", issues, tasks, err)
			}
		})
	}
}

func TestWebhookDeliveryWorker_OverlappingWorkersReuseIssue(t *testing.T) {
	ctx := context.Background()
	agentID := createWebhookTestAgent(t, "Worker overlap agent")
	apID := createWebhookTestAutopilot(t, agentID, "active", "create_issue")
	trig := createWebhookTriggerViaHandler(t, apID)
	w := postWebhook(t, *trig.WebhookToken, map[string]any{"event": "overlap"}, nil)
	deliveryID := parseUUID(requireAcceptedWebhookResponse(t, w))
	ap, err := testHandler.Queries.GetAutopilot(ctx, parseUUID(apID))
	if err != nil {
		t.Fatal(err)
	}

	admitted, err := testHandler.Queries.GetAutopilotRunByWebhookDelivery(ctx, deliveryID)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT id FROM workspace WHERE id = $1 FOR UPDATE`, ap.WorkspaceID); err != nil {
		t.Fatal(err)
	}

	// The first worker holds the run lock while it waits for an issue number.
	// The second must wait for the first worker before reading the issue link.
	svc := *testHandler.AutopilotService
	svc.Bus = events.New()
	started := make(chan struct{}, 2)
	svc.Bus.Subscribe(protocol.EventAutopilotRunStart, func(events.Event) { started <- struct{}{} })
	done := make(chan error, 2)
	dispatch := func() {
		_, err := svc.DispatchAutopilotForWebhookDelivery(ctx, ap, parseUUID(trig.ID), nil, deliveryID)
		done <- err
	}
	go dispatch()
	waitForBlockedQuery(t, done, "IncrementIssueCounter")
	go dispatch()
	waitForBlockedQuery(t, done, "LockIssueDuplicateKey")
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	run, err := testHandler.Queries.GetAutopilotRun(ctx, admitted.ID)
	if err != nil || !run.IssueID.Valid || run.Status != "issue_created" {
		t.Fatalf("reclaimed delivery: run=%+v err=%v", run, err)
	}
	if len(started) != 1 {
		t.Fatalf("got %d run start events, want 1", len(started))
	}
	var count int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM issue WHERE origin_type = 'autopilot' AND origin_id = $1`, ap.ID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("reclaimed delivery: got %d issues, want 1, err=%v", count, err)
	}
	dbfx.Cleanup(t, testutil.DeleteIssueByID, run.IssueID)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), run.IssueID)
}

func TestWebhookHandler_InvalidSignatureCountsAgainstRateLimit(t *testing.T) {
	// Only requests classified as bad credentials consume the shared-IP debt
	// budget; valid traffic behind the same NAT does not.
	agentID := createWebhookTestAgent(t, "SigRateLimit Agent")
	apID := createWebhookTestAutopilot(t, agentID, "active", "run_only")
	trig := createWebhookTriggerViaHandler(t, apID)
	setSigningSecretViaHandler(t, apID, trig.ID, testSigningSecret)

	prev := testHandler.WebhookIPRateLimiter
	testHandler.WebhookIPRateLimiter = NewMemoryWebhookIPRateLimiter(WebhookRateLimit{Limit: 2, Window: 60_000_000_000})
	t.Cleanup(func() { testHandler.WebhookIPRateLimiter = prev })

	bad := map[string]string{"X-Hub-Signature-256": "sha256=baad"}
	for i := 0; i < 2; i++ {
		w := postWebhook(t, *trig.WebhookToken, map[string]any{"i": i}, bad)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("request %d: expected 401, got %d", i, w.Code)
		}
	}
	w := postWebhook(t, *trig.WebhookToken, map[string]any{"i": "third"}, bad)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("third request expected 429 (rate-limited despite bad sig), got %d", w.Code)
	}
	if w.Header().Get("Retry-After") == "" {
		t.Fatal("429 must include Retry-After")
	}
}

func TestWebhookHandler_IgnoredPathStillPersistsDelivery(t *testing.T) {
	// An ignored delivery (paused autopilot) must still leave a row so the
	// operator can see "yes the request arrived, here's why we did nothing".
	agentID := createWebhookTestAgent(t, "IgnoredPersist Agent")
	apID := createWebhookTestAutopilot(t, agentID, "paused", "run_only")
	trig := createWebhookTriggerViaHandler(t, apID)

	w := postWebhook(t, *trig.WebhookToken, map[string]any{"x": 1}, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	deliveries := listDeliveries(t, apID)
	if len(deliveries) != 1 {
		t.Fatalf("expected 1 delivery on paused autopilot, got %d", len(deliveries))
	}
	if deliveries[0]["status"] != "ignored" {
		t.Fatalf("status: %v", deliveries[0]["status"])
	}
}

// A `failed` delivery (e.g. transient dispatch error) must NOT permanently
// dedupe-block the provider's retry of the same event. GitHub keeps
// `X-GitHub-Delivery` stable across retries; if the unique index trapped
// the `failed` row, the second attempt would come back as `duplicate` and
// the event would be lost.
//
// The handler-level failure path is hard to force in tests (most reasons
// route through the admission check and produce a skipped run instead),
// so we exercise the partial unique index directly: insert a `failed`
// row, then a fresh `dispatched` row with the same dedupe_key — the
// index excludes both `rejected` and `failed`, so both INSERTs must
// succeed.
func TestWebhookDelivery_FailedRowDoesNotBlockDedupe(t *testing.T) {
	ctx := context.Background()
	agentID := createWebhookTestAgent(t, "FailedRetry Agent")
	apID := createWebhookTestAutopilot(t, agentID, "active", "run_only")
	trig := createWebhookTriggerViaHandler(t, apID)

	first, err := testHandler.Queries.CreateWebhookDelivery(ctx, db.CreateWebhookDeliveryParams{
		WorkspaceID:     parseUUID(testWorkspaceID),
		AutopilotID:     parseUUID(apID),
		TriggerID:       parseUUID(trig.ID),
		Provider:        "github",
		Event:           "github.pull_request",
		SignatureStatus: "not_required",
		Status:          "failed",
		SelectedHeaders: []byte("{}"),
		DedupeKey:       pgtype.Text{String: "retry-key", Valid: true},
		DedupeSource:    pgtype.Text{String: "x-github-delivery", Valid: true},
	})
	if err != nil {
		t.Fatalf("insert failed row: %v", err)
	}

	// Same dedupe_key, status=dispatched. Must succeed: the partial unique
	// index excludes both `rejected` and `failed`, so the prior `failed`
	// row does not consume the slot.
	second, err := testHandler.Queries.CreateWebhookDelivery(ctx, db.CreateWebhookDeliveryParams{
		WorkspaceID:     parseUUID(testWorkspaceID),
		AutopilotID:     parseUUID(apID),
		TriggerID:       parseUUID(trig.ID),
		Provider:        "github",
		Event:           "github.pull_request",
		SignatureStatus: "not_required",
		Status:          "dispatched",
		SelectedHeaders: []byte("{}"),
		DedupeKey:       pgtype.Text{String: "retry-key", Valid: true},
		DedupeSource:    pgtype.Text{String: "x-github-delivery", Valid: true},
	})
	if err != nil {
		t.Fatalf("retry insert blocked by stale failed row: %v", err)
	}
	if uuidToString(second.ID) == uuidToString(first.ID) {
		t.Fatal("retry should produce a fresh row, not reuse the failed one")
	}

	// And the dedupe lookup MUST prefer the non-terminal (dispatched) row,
	// not the stale `failed` one, so a third attempt collapses onto the
	// successful delivery rather than the failure.
	got, err := testHandler.Queries.GetWebhookDeliveryByTriggerAndDedupe(ctx,
		db.GetWebhookDeliveryByTriggerAndDedupeParams{
			TriggerID: parseUUID(trig.ID),
			DedupeKey: pgtype.Text{String: "retry-key", Valid: true},
		})
	if err != nil {
		t.Fatalf("lookup: %v", err)
	}
	if got.Status != "dispatched" {
		t.Fatalf("lookup should prefer non-terminal row, got status=%q (id=%s)",
			got.Status, uuidToString(got.ID))
	}
}

// Confirm a column-level write — sqlc params for narg('signing_secret')
// must allow nullable NULL to clear the column, not just non-NULL strings.
func TestSetSigningSecretParams_NullableWrite(t *testing.T) {
	agentID := createWebhookTestAgent(t, "SigSqlcNull Agent")
	apID := createWebhookTestAutopilot(t, agentID, "active", "run_only")
	trig := createWebhookTriggerViaHandler(t, apID)

	if _, err := testHandler.Queries.SetAutopilotTriggerSigningSecret(context.Background(),
		db.SetAutopilotTriggerSigningSecretParams{
			ID:            parseUUID(trig.ID),
			SigningSecret: pgtype.Text{}, // explicit NULL
		}); err != nil {
		t.Fatalf("sqlc NULL write: %v", err)
	}
}

// total counts every row for the autopilot, not just the returned page, so a
// paging client can tell when it has seen everything.
func TestListAutopilotDeliveriesAndRuns_TotalCountsAllRows(t *testing.T) {
	agentID := createWebhookTestAgent(t, "DeliveryTotal Agent")
	apID := createWebhookTestAutopilot(t, agentID, "active", "run_only")
	trig := createWebhookTriggerViaHandler(t, apID)

	for _, key := range []string{"total-1", "total-2"} {
		w := postWebhook(t, *trig.WebhookToken, map[string]any{"key": key}, map[string]string{"Idempotency-Key": key})
		if w.Code != http.StatusOK {
			t.Fatalf("post webhook %s: %d body=%s", key, w.Code, w.Body.String())
		}
	}

	for _, tc := range []struct {
		name string
		list func(http.ResponseWriter, *http.Request)
		key  string
	}{
		{"deliveries", testHandler.ListAutopilotDeliveries, "deliveries"},
		{"runs", testHandler.ListAutopilotRuns, "runs"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			req := newRequest("GET", "/api/autopilots/"+apID+"/"+tc.name+"?limit=1", nil)
			req = withURLParam(req, "id", apID)
			tc.list(w, req)
			if w.Code != http.StatusOK {
				t.Fatalf("list %s: %d body=%s", tc.name, w.Code, w.Body.String())
			}
			var resp map[string]json.RawMessage
			if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
				t.Fatalf("decode: %v", err)
			}
			var rows []map[string]any
			var total int
			if err := json.Unmarshal(resp[tc.key], &rows); err != nil {
				t.Fatalf("decode rows: %v", err)
			}
			if err := json.Unmarshal(resp["total"], &total); err != nil {
				t.Fatalf("decode total: %v", err)
			}
			if len(rows) != 1 || total != 2 {
				t.Fatalf("got %d rows, total %d; want 1 row, total 2", len(rows), total)
			}
		})
	}
}

func TestWebhookPullRequestIssueReuse(t *testing.T) {
	ctx := t.Context()
	agent := createWebhookTestAgent(t, "PR review")
	ap := createWebhookTestAutopilot(t, agent, "active", "create_issue")
	trigger := createWebhookTriggerWithFilters(t, ap, []WebhookEventFilter{{Event: "pull_request", ReusePRIssue: true}})
	setTriggerProvider(t, trigger.ID, "github")
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := testPool.Exec(context.Background(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		exec(testutil.DeleteTasksWhere(`issue_id IN (SELECT id FROM issue WHERE origin_id = $1)`), ap)
		exec(testutil.DeleteIssuesWhere(`origin_id = $1`), ap)
	})
	post := func(action string, repo, number, rev int) string {
		t.Helper()
		return requireAcceptedWebhookResponse(t, postWebhook(t, *trigger.WebhookToken, map[string]any{
			"action": action, "repository": map[string]int{"id": repo},
			"pull_request": map[string]any{"number": number, "head": map[string]string{"sha": fmt.Sprintf("%040x", rev)}},
		}, map[string]string{"X-GitHub-Event": "pull_request", "X-GitHub-Delivery": uuid.NewString()}))
	}
	process := func(delivery string) db.AutopilotRun {
		t.Helper()
		d := processQueuedWebhookDelivery(t, delivery)
		run, err := testHandler.Queries.GetAutopilotRun(ctx, d.AutopilotRunID)
		if err != nil || !run.IssueID.Valid || !run.TaskID.Valid {
			t.Fatalf("delivery %s: %s, run %s: %s (%v)", d.Status, d.Error.String, run.Status, run.FailureReason.String, err)
		}
		return run
	}
	first := process(post("opened", 1, 7, 1))
	second := post("synchronize", 1, 7, 2)
	if worked, err := testHandler.WebhookDeliveryWorker.ProcessNext(ctx); err != nil || !worked {
		t.Fatalf("defer: %v, %v", worked, err)
	}
	d, err := testHandler.Queries.GetWebhookDelivery(ctx, parseUUID(second))
	if err != nil || d.Status != "queued" || d.LeaseToken.Valid || d.DispatchAttempts != 0 || !d.AvailableAt.Time.After(d.ReceivedAt.Time) {
		t.Fatalf("expected deferred delivery, got %s: %v", d.Status, err)
	}
	for _, other := range []string{post("opened", 2, 7, 1), post("opened", 1, 8, 1)} {
		if process(other).IssueID == first.IssueID {
			t.Fatal("different PRs shared an issue")
		}
	}
	prev := first
	for rev := 2; rev <= 3; rev++ {
		exec(`UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE id=$1`, prev.TaskID)
		exec(`UPDATE autopilot_run SET status='completed',completed_at=now() WHERE id=$1`, prev.ID)
		delivery := second
		if rev == 2 {
			exec(`UPDATE webhook_delivery SET available_at=now() WHERE id=$1`, delivery)
		} else {
			delivery = post("synchronize", 1, 7, rev)
		}
		run := process(delivery)
		if run.IssueID != first.IssueID || run.TaskID == prev.TaskID || run.ID == prev.ID {
			t.Fatal("expected a fresh task and run on the original issue")
		}
		task, err := testHandler.Queries.GetAgentTask(ctx, run.TaskID)
		if err != nil || task.IssueID != first.IssueID || !bytes.Contains(task.Context, []byte(fmt.Sprintf("%040x", rev))) {
			t.Fatalf("wrong revision: %s (%v)", task.Context, err)
		}
		prev = run
	}

	// Two workers may both observe the first delivery for a previously unseen PR.
	// Exactly one may create an issue, the other must leave its delivery queued.
	left, right := post("synchronize", 3, 7, 1), post("synchronize", 3, 7, 2)
	results := make(chan error, 2)
	for range 2 {
		go func() {
			worked, err := testHandler.WebhookDeliveryWorker.ProcessNext(ctx)
			if !worked && err == nil {
				err = fmt.Errorf("worker found no delivery")
			}
			results <- err
		}()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	statuses := map[string]int{}
	for _, delivery := range []string{left, right} {
		row, err := testHandler.Queries.GetWebhookDelivery(ctx, parseUUID(delivery))
		if err != nil {
			t.Fatal(err)
		}
		statuses[row.Status]++
	}
	if statuses["dispatched"] != 1 || statuses["queued"] != 1 {
		t.Fatalf("concurrent deliveries: %v", statuses)
	}
}
