package sharecrm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

var (
	ErrInvalidAppID         = errors.New("sharecrm: appId is required")
	ErrInvalidAppSecret     = errors.New("sharecrm: appSecret is required")
	ErrInvalidGatewayURL    = errors.New("sharecrm: gateway base URL must be a valid http or https URL")
	ErrCredentialValidation = errors.New("sharecrm: could not validate credentials")
)

// RegisterBYOParams are the inputs for a bring-your-own Gateway install.
type RegisterBYOParams struct {
	WorkspaceID    pgtype.UUID
	AgentID        pgtype.UUID
	InitiatorID    pgtype.UUID
	AppID          string
	AppSecret      string
	GatewayBaseURL string // optional; empty → DefaultGatewayBaseURL
}

func validateGatewayBaseURL(raw string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return DefaultGatewayBaseURL, nil
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", ErrInvalidGatewayURL
	}
	if !strings.EqualFold(parsed.Scheme, "http") && !strings.EqualFold(parsed.Scheme, "https") {
		return "", ErrInvalidGatewayURL
	}
	return strings.TrimRight(parsed.String(), "/"), nil
}

// RegisterBYO validates credentials live, encrypts the secret, and persists.
func (s *InstallService) RegisterBYO(ctx context.Context, p RegisterBYOParams) (db.ChannelInstallation, error) {
	appID := strings.TrimSpace(p.AppID)
	appSecret := strings.TrimSpace(p.AppSecret)
	if appID == "" {
		return db.ChannelInstallation{}, ErrInvalidAppID
	}
	if appSecret == "" {
		return db.ChannelInstallation{}, ErrInvalidAppSecret
	}
	baseURL, err := validateGatewayBaseURL(p.GatewayBaseURL)
	if err != nil {
		return db.ChannelInstallation{}, err
	}

	validationCtx, cancel := context.WithTimeout(ctx, s.validationTimeout)
	defer cancel()
	if _, _, err := FetchAccessToken(validationCtx, s.httpClient, baseURL, appID, appSecret); err != nil {
		return db.ChannelInstallation{}, fmt.Errorf("%w: %v", ErrCredentialValidation, err)
	}

	sealedSecret, err := s.box.Seal([]byte(appSecret))
	if err != nil {
		return db.ChannelInstallation{}, fmt.Errorf("encrypt sharecrm app secret: %w", err)
	}
	cfg := installConfig{
		AppID:              appID,
		AppSecretEncrypted: base64.StdEncoding.EncodeToString(sealedSecret),
	}
	if baseURL != DefaultGatewayBaseURL {
		cfg.GatewayBaseURL = baseURL
	}
	cfgJSON, err := json.Marshal(cfg)
	if err != nil {
		return db.ChannelInstallation{}, fmt.Errorf("encode sharecrm installation config: %w", err)
	}

	return s.persistInstall(ctx, installPersist{
		wsID:        p.WorkspaceID,
		agentID:     p.AgentID,
		installerID: p.InitiatorID,
		appIDKey:    appID,
		configJSON:  cfgJSON,
	})
}
