package qq

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/util"
)

// This file implements the official QQ bot QR binding protocol used by
// @tencent-connect/qqbot-connector and the QQ OpenClaw onboarding page:
//
//  1. POST {portal}/lite/create_bind_task with a locally generated AES-256 key
//     returns a task_id.
//  2. The user scans {portal}/qqbot/openclaw/connect.html?task_id=… in mobile
//     QQ and authorizes one of their bots.
//  3. POST {portal}/lite/poll_bind_result returns the bot AppID and an
//     AES-256-GCM-encrypted AppSecret. The key never leaves this process.

const (
	// DefaultPortalBase is the QQ management portal that issues bind tasks.
	DefaultPortalBase = "https://q.qq.com"
	// DefaultScanTTL is how long a QR code/session is kept locally. The
	// platform can expire it earlier (status 3).
	DefaultScanTTL = 5 * time.Minute
	// DefaultScanPollInterval is the cadence the frontend polls at.
	DefaultScanPollInterval = 2 * time.Second

	maxScanResponseBytes = 256 << 10
	maxQRSessions        = 256
)

var (
	// ErrScanSessionNotFound means the session is unknown, expired and swept,
	// or belongs to another user/workspace/agent.
	ErrScanSessionNotFound = errors.New("qq: scan session not found")
	// ErrScanUnavailable means the portal refused to create a bind task.
	ErrScanUnavailable = errors.New("qq: scan binding unavailable")
)

// scanInstaller is the credential write path, satisfied by *InstallService.
type scanInstaller interface {
	Register(ctx context.Context, p RegisterParams) (dbInstallation, error)
}

// dbInstallation is the narrow result the QR service needs from a successful
// install. *InstallService returns db.ChannelInstallation, which is adapted
// below so tests can supply a fake without a database.
type dbInstallation struct {
	ID          pgtype.UUID
	WorkspaceID pgtype.UUID
}

// installAdapter hides the generated DB row behind dbInstallation.
type installAdapter struct{ svc *InstallService }

func (a installAdapter) Register(ctx context.Context, p RegisterParams) (dbInstallation, error) {
	row, err := a.svc.Register(ctx, p)
	if err != nil {
		return dbInstallation{}, err
	}
	return dbInstallation{ID: row.ID, WorkspaceID: row.WorkspaceID}, nil
}

// QrSessionView is the begin response the dialog renders.
type QrSessionView struct {
	SessionID           string `json:"session_id"`
	QRCodeURL           string `json:"qr_code_url"`
	ExpiresInSeconds    int    `json:"expires_in_seconds"`
	PollIntervalSeconds int    `json:"poll_interval_seconds"`
}

// QrStatusView is one poll result.
type QrStatusView struct {
	Status         string `json:"status"`
	InstallationID string `json:"installation_id,omitempty"`
	ErrorReason    string `json:"error_reason,omitempty"`
	ErrorMessage   string `json:"error_message,omitempty"`
	// WebhookURL is filled by the HTTP layer after a successful install; the
	// service has no opinion about the deployment's public API origin.
	WebhookURL      string `json:"webhook_url,omitempty"`
	NewInstallation bool   `json:"-"`
}

type qrSession struct {
	id              string
	workspaceID     pgtype.UUID
	agentID         pgtype.UUID
	initiatorUserID pgtype.UUID
	taskID          string
	key             []byte
	expiresAt       time.Time
	status          string
	errorReason     string
	errorMessage    string
	installationID  pgtype.UUID
	polling         bool
}

// QrServiceConfig configures the QR binding flow.
type QrServiceConfig struct {
	Installer  *InstallService
	HTTPClient *http.Client
	// PortalBase overrides https://q.qq.com for tests.
	PortalBase string
	Logger     *slog.Logger
}

// QrService keeps bind-task state in memory. The AES key and task id are
// process-local on purpose: they are the material that decrypts the AppSecret,
// and a QR dialog is a short, interactive flow. A multi-replica deployment
// needs sticky routing or a shared session store; the dialog surfaces a lost
// session as "generate a new code".
type QrService struct {
	install      scanInstaller
	http         *http.Client
	portalBase   string
	logger       *slog.Logger
	ttl          time.Duration
	pollInterval time.Duration
	now          func() time.Time

	mu       sync.Mutex
	sessions map[string]*qrSession
}

// NewQrService builds the QR binding service.
func NewQrService(cfg QrServiceConfig) *QrService {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	base := strings.TrimRight(strings.TrimSpace(cfg.PortalBase), "/")
	if base == "" {
		base = DefaultPortalBase
	}
	var installer scanInstaller
	if cfg.Installer != nil {
		installer = installAdapter{svc: cfg.Installer}
	}
	return newQrService(installer, client, base, logger, time.Now)
}

func newQrService(install scanInstaller, client *http.Client, portalBase string, logger *slog.Logger, now func() time.Time) *QrService {
	if logger == nil {
		logger = slog.Default()
	}
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	return &QrService{
		install:      install,
		http:         client,
		portalBase:   strings.TrimRight(portalBase, "/"),
		logger:       logger,
		ttl:          DefaultScanTTL,
		pollInterval: DefaultScanPollInterval,
		now:          now,
		sessions:     make(map[string]*qrSession),
	}
}

// Begin creates a bind task and returns the QR URL to render.
func (s *QrService) Begin(ctx context.Context, workspaceID, agentID, initiatorUserID pgtype.UUID) (QrSessionView, error) {
	if s.install == nil {
		return QrSessionView{}, ErrScanUnavailable
	}
	key, err := randomScanKey()
	if err != nil {
		return QrSessionView{}, fmt.Errorf("generate bind key: %w", err)
	}
	var created struct {
		TaskID string `json:"task_id"`
	}
	if err := s.portalRequest(ctx, "/lite/create_bind_task", map[string]string{
		"key": base64.StdEncoding.EncodeToString(key),
	}, &created); err != nil {
		return QrSessionView{}, err
	}
	if created.TaskID == "" {
		return QrSessionView{}, fmt.Errorf("%w: missing task_id", ErrScanUnavailable)
	}
	sessionID, err := randomSessionID()
	if err != nil {
		return QrSessionView{}, err
	}
	now := s.now()
	s.mu.Lock()
	s.pruneLocked(now)
	session := &qrSession{
		id:              sessionID,
		workspaceID:     workspaceID,
		agentID:         agentID,
		initiatorUserID: initiatorUserID,
		taskID:          created.TaskID,
		key:             key,
		expiresAt:       now.Add(s.ttl),
		status:          "pending",
	}
	s.sessions[sessionID] = session
	s.mu.Unlock()
	return QrSessionView{
		SessionID:           sessionID,
		QRCodeURL:           buildScanURL(s.portalBase, created.TaskID),
		ExpiresInSeconds:    int(s.ttl.Seconds()),
		PollIntervalSeconds: int(s.pollInterval.Seconds()),
	}, nil
}

// Poll asks the portal whether the QR has been scanned. The first completed
// poll installs the credentials and reports NewInstallation so the HTTP layer
// can publish exactly one realtime event.
func (s *QrService) Poll(ctx context.Context, sessionID string, workspaceID, agentID, initiatorUserID pgtype.UUID) (QrStatusView, error) {
	s.mu.Lock()
	session := s.sessions[sessionID]
	if session == nil || session.workspaceID != workspaceID || session.agentID != agentID || session.initiatorUserID != initiatorUserID {
		s.mu.Unlock()
		return QrStatusView{}, ErrScanSessionNotFound
	}
	if session.status == "pending" && !s.now().Before(session.expiresAt) {
		session.status = "expired"
		session.key = nil
	}
	if session.status != "pending" {
		view := session.view()
		s.mu.Unlock()
		return view, nil
	}
	if session.polling {
		s.mu.Unlock()
		return QrStatusView{Status: "pending"}, nil
	}
	session.polling = true
	taskID, key := session.taskID, append([]byte(nil), session.key...)
	workspace, agent, initiator := session.workspaceID, session.agentID, session.initiatorUserID
	s.mu.Unlock()

	view, err := s.pollPortal(ctx, taskID, key, workspace, agent, initiator)
	s.mu.Lock()
	defer s.mu.Unlock()
	session = s.sessions[sessionID]
	if session == nil {
		return QrStatusView{}, ErrScanSessionNotFound
	}
	session.polling = false
	if err != nil {
		return QrStatusView{}, err
	}
	newInstallation := false
	switch view.Status {
	case "success":
		session.status = "success"
		session.installationID = view.installationUUID
		session.key = nil
		newInstallation = true
	case "expired":
		session.status = "expired"
		session.key = nil
	case "error":
		session.status = "error"
		session.errorReason = view.ErrorReason
		session.errorMessage = view.ErrorMessage
		session.key = nil
	}
	result := session.view()
	result.NewInstallation = newInstallation
	return result, nil
}

func (s *QrService) pollPortal(ctx context.Context, taskID string, key []byte, workspace, agent, initiator pgtype.UUID) (pollView, error) {
	var result struct {
		Status           int             `json:"status"`
		BotAppID         json.RawMessage `json:"bot_appid"`
		BotEncryptSecret string          `json:"bot_encrypt_secret"`
		UserOpenID       string          `json:"user_openid"`
	}
	if err := s.portalRequest(ctx, "/lite/poll_bind_result", map[string]string{"task_id": taskID}, &result); err != nil {
		return pollView{}, err
	}
	switch result.Status {
	case 0, 1:
		return pollView{Status: "pending"}, nil
	case 3:
		return pollView{Status: "expired"}, nil
	case 2:
	default:
		return pollView{}, fmt.Errorf("%w: unknown bind status %d", ErrScanUnavailable, result.Status)
	}
	appID, err := decodeAppID(result.BotAppID)
	if err != nil || appID == "" || result.BotEncryptSecret == "" {
		return pollView{}, fmt.Errorf("%w: incomplete credential payload", ErrScanUnavailable)
	}
	secret, err := decryptScanSecret(result.BotEncryptSecret, key)
	if err != nil {
		return pollView{Status: "error", ErrorReason: "decrypt_failed"}, nil
	}
	installed, err := s.install.Register(ctx, RegisterParams{
		WorkspaceID: workspace,
		AgentID:     agent,
		InitiatorID: initiator,
		AppID:       appID,
		AppSecret:   secret,
	})
	if err != nil {
		reason := "install_failed"
		switch {
		case errors.Is(err, ErrCredentialsRejected):
			reason = "credentials_rejected"
		case errors.Is(err, ErrCredentialsUnverifiable):
			reason = "credentials_unverifiable"
		case errors.Is(err, ErrBotOwnedBySameWorkspace):
			reason = "installation_conflict"
		case errors.Is(err, ErrBotOwnedByArchivedAgent):
			reason = "installation_conflict"
		case errors.Is(err, ErrBotOwnedByAnotherWorkspace):
			reason = "installation_conflict"
		}
		return pollView{Status: "error", ErrorReason: reason, ErrorMessage: err.Error()}, nil
	}
	return pollView{Status: "success", installationUUID: installed.ID}, nil
}

type pollView struct {
	Status           string
	ErrorReason      string
	ErrorMessage     string
	installationUUID pgtype.UUID
}

func (s *qrSession) view() QrStatusView {
	view := QrStatusView{Status: s.status, ErrorReason: s.errorReason, ErrorMessage: s.errorMessage}
	if s.installationID.Valid {
		view.InstallationID = uuidString(s.installationID)
	}
	return view
}

func (s *QrService) pruneLocked(now time.Time) {
	for id, session := range s.sessions {
		if session.status != "pending" || now.After(session.expiresAt.Add(10*time.Minute)) {
			delete(s.sessions, id)
		}
	}
	// Bound memory under a burst: drop the pending session closest to expiry.
	for len(s.sessions) >= maxQRSessions {
		var oldestID string
		var oldest time.Time
		for id, session := range s.sessions {
			if oldestID == "" || session.expiresAt.Before(oldest) {
				oldestID, oldest = id, session.expiresAt
			}
		}
		if oldestID == "" {
			return
		}
		delete(s.sessions, oldestID)
	}
}

func (s *QrService) portalRequest(ctx context.Context, path string, payload any, out any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.portalBase+path, bytes.NewReader(body))
	if err != nil {
		return ErrScanUnavailable
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; Multica QQ bot connector)")
	resp, err := s.http.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrScanUnavailable, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxScanResponseBytes))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrScanUnavailable, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("%w: HTTP %d", ErrScanUnavailable, resp.StatusCode)
	}
	var envelope struct {
		Retcode int             `json:"retcode"`
		Msg     string          `json:"msg"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return fmt.Errorf("%w: invalid response", ErrScanUnavailable)
	}
	if envelope.Retcode != 0 {
		msg := envelope.Msg
		if msg == "" {
			msg = envelope.Message
		}
		return fmt.Errorf("%w: retcode %d: %s", ErrScanUnavailable, envelope.Retcode, msg)
	}
	if out != nil {
		if len(envelope.Data) == 0 || string(envelope.Data) == "null" {
			return fmt.Errorf("%w: missing data", ErrScanUnavailable)
		}
		if err := json.Unmarshal(envelope.Data, out); err != nil {
			return fmt.Errorf("%w: invalid data", ErrScanUnavailable)
		}
	}
	return nil
}

func buildScanURL(portalBase, taskID string) string {
	query := url.Values{}
	query.Set("task_id", taskID)
	query.Set("_wv", "2")
	query.Set("source", "multica")
	return strings.TrimRight(portalBase, "/") + "/qqbot/openclaw/connect.html?" + query.Encode()
}

func decodeAppID(raw json.RawMessage) (string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return strings.TrimSpace(text), nil
	}
	var number json.Number
	if err := json.Unmarshal(raw, &number); err != nil {
		return "", ErrProtocol
	}
	return number.String(), nil
}

func decryptScanSecret(encoded string, key []byte) (string, error) {
	if len(key) != 32 {
		return "", ErrProtocol
	}
	payload, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(payload) <= 28 {
		return "", ErrProtocol
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	plain, err := gcm.Open(nil, payload[:12], payload[12:], nil)
	if err != nil {
		return "", ErrProtocol
	}
	if len(plain) == 0 {
		return "", ErrProtocol
	}
	return string(plain), nil
}

func randomScanKey() ([]byte, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	return key, nil
}

func randomSessionID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	// UUID-like textual form; the value is opaque to clients.
	raw[6] = (raw[6] & 0x0f) | 0x40
	raw[8] = (raw[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", raw[0:4], raw[4:6], raw[6:8], raw[8:10], raw[10:16]), nil
}

func uuidString(id pgtype.UUID) string {
	return util.UUIDToString(id)
}
