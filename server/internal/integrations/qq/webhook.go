package qq

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// WebhookHandler is the public QQ callback endpoint. It resolves the bot by
// X-Bot-Appid, verifies the Ed25519 signature with that installation's
// AppSecret, and funnels message events into the shared channel router.
type WebhookHandler struct {
	q       *db.Queries
	box     *secretbox.Box
	handler channel.InboundHandler
	logger  *slog.Logger
}

type WebhookConfig struct {
	Queries *db.Queries
	Box     *secretbox.Box
	Handler channel.InboundHandler
	Logger  *slog.Logger
}

func NewWebhookHandler(cfg WebhookConfig) *WebhookHandler {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &WebhookHandler{q: cfg.Queries, box: cfg.Box, handler: cfg.Handler, logger: logger}
}

type webhookAck struct {
	Op int `json:"op"`
	D  int `json:"d"`
}

// ServeHTTP implements the callback contract:
//   - op 13: answer the callback-URL challenge with the signed plain_token.
//   - op 0: normalize a message event and ACK. d=1 asks the platform to retry,
//     so infrastructure failures are not silently lost.
func (w *WebhookHandler) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	if w.q == nil || w.box == nil || w.handler == nil {
		writeQQError(rw, http.StatusServiceUnavailable, "qq webhook not configured")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, MaxWebhookBodyBytes+1))
	if err != nil {
		writeQQError(rw, http.StatusBadRequest, "invalid request body")
		return
	}
	if len(body) > MaxWebhookBodyBytes {
		writeQQError(rw, http.StatusRequestEntityTooLarge, "request body too large")
		return
	}
	appID := strings.TrimSpace(r.Header.Get(AppIDHeader))
	if appID == "" {
		appID = strings.TrimSpace(r.Header.Get("X-Bot-AppId"))
	}
	if appID == "" {
		writeQQError(rw, http.StatusUnauthorized, "missing bot app id")
		return
	}
	inst, err := w.q.GetChannelInstallationByAppID(r.Context(), db.GetChannelInstallationByAppIDParams{
		ChannelType: string(TypeQQ),
		AppID:       appID,
	})
	if err != nil {
		writeQQError(rw, http.StatusUnauthorized, "unknown bot app id")
		return
	}
	creds, err := decodeCredentials(inst.Config, w.box)
	if err != nil {
		writeQQError(rw, http.StatusUnauthorized, "bot credentials unavailable")
		return
	}
	if !VerifyCallback(creds.AppSecret, r.Header, body) {
		writeQQError(rw, http.StatusUnauthorized, "invalid callback signature")
		return
	}

	var payload callbackPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		writeQQError(rw, http.StatusBadRequest, "invalid callback payload")
		return
	}
	if payload.Op == callbackOpValidation {
		var validation struct {
			PlainToken string `json:"plain_token"`
			EventTS    string `json:"event_ts"`
		}
		if err := json.Unmarshal(payload.D, &validation); err != nil || validation.PlainToken == "" || validation.EventTS == "" {
			writeQQError(rw, http.StatusBadRequest, "invalid callback validation payload")
			return
		}
		response, err := BuildValidationResponse(creds.AppSecret, validation.EventTS, validation.PlainToken)
		if err != nil {
			writeQQError(rw, http.StatusInternalServerError, "could not sign callback validation")
			return
		}
		writeQQJSON(rw, http.StatusOK, response)
		return
	}
	if payload.Op != callbackOpDispatch {
		writeQQJSON(rw, http.StatusOK, webhookAck{Op: 12})
		return
	}
	if payload.T != eventC2CMessage && payload.T != eventGroupAt {
		writeQQJSON(rw, http.StatusOK, webhookAck{Op: 12})
		return
	}
	var event messageEvent
	if err := json.Unmarshal(payload.D, &event); err != nil {
		writeQQError(rw, http.StatusBadRequest, "invalid message event")
		return
	}
	msg, ok := normalizeMessage(appID, payload.T, event)
	if !ok {
		writeQQJSON(rw, http.StatusOK, webhookAck{Op: 12})
		return
	}
	if payload.ID != "" {
		msg.EventID = payload.ID
	}
	// Use a detached context: the callback ACK is cheap, but a cancelled
	// request must not abort the durable write half-way if the platform hangs
	// up while we are still processing. The deadline keeps a stuck database
	// from holding the callback open forever.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 30*time.Second)
	defer cancel()
	if err := w.handler(ctx, msg); err != nil {
		w.logger.Error("qq webhook: inbound handling failed", "event_id", msg.EventID, "error", err)
		writeQQJSON(rw, http.StatusOK, webhookAck{Op: 12, D: 1})
		return
	}
	writeQQJSON(rw, http.StatusOK, webhookAck{Op: 12})
}

func writeQQJSON(rw http.ResponseWriter, status int, payload any) {
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(status)
	_ = json.NewEncoder(rw).Encode(payload)
}

func writeQQError(rw http.ResponseWriter, status int, message string) {
	writeQQJSON(rw, status, map[string]string{"error": message})
}
