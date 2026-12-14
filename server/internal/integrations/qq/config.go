// Package qq connects QQ's official bot platform (QQ 机器人开放平台) to
// Multica channels.
//
// The adapter receives events through the platform's HTTPS callback (webhook)
// and replies through the v2 OpenAPI. It uses AppID + AppSecret credentials
// issued by q.qq.com; the secret is stored encrypted at rest and is also the
// Ed25519 seed the callback signature is checked against.
package qq

import (
	"encoding/base64"
	"encoding/json"
	"errors"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
)

// TypeQQ is the durable channel discriminator for the QQ bot adapter.
const TypeQQ channel.Type = "qq"

const (
	// DefaultAPIBase is the production OpenAPI host.
	DefaultAPIBase = "https://api.sgroup.qq.com"
	// DefaultTokenURL issues the AccessToken used by every OpenAPI call.
	DefaultTokenURL = "https://bots.qq.com/app/getAppAccessToken"

	// MaxWebhookBodyBytes bounds a callback body. QQ events carry text and
	// attachment URLs, not file bytes.
	MaxWebhookBodyBytes = 1 << 20
)

var (
	// ErrProtocol marks a malformed provider request or response.
	ErrProtocol = errors.New("qq: invalid provider response")
	// ErrAccess means the installation no longer addresses the requested chat
	// (revoked, rebound, or a different bot).
	ErrAccess = errors.New("qq: installation cannot access this chat")
	// ErrNoCredentials means the installation row has no usable AppSecret.
	ErrNoCredentials = errors.New("qq: installation credentials unavailable")
)

type installConfig struct {
	AppID              string `json:"app_id"`
	AppSecretEncrypted string `json:"app_secret_encrypted"`
	BotName            string `json:"bot_name,omitempty"`
}

type credentials struct {
	AppID     string
	AppSecret string
	BotName   string
}

type publicConfig struct {
	AppID   string
	BotName string
}

// DecodePublicConfig returns the non-secret fields the management UI renders.
func DecodePublicConfig(raw json.RawMessage) publicConfig {
	var cfg installConfig
	_ = json.Unmarshal(raw, &cfg)
	return publicConfig{AppID: cfg.AppID, BotName: cfg.BotName}
}

func decodeCredentials(raw json.RawMessage, box *secretbox.Box) (credentials, error) {
	var cfg installConfig
	if box == nil || json.Unmarshal(raw, &cfg) != nil || cfg.AppID == "" || cfg.AppSecretEncrypted == "" {
		return credentials{}, ErrNoCredentials
	}
	sealed, err := base64.StdEncoding.DecodeString(cfg.AppSecretEncrypted)
	if err != nil {
		return credentials{}, ErrProtocol
	}
	plain, err := box.Open(sealed)
	if err != nil {
		return credentials{}, err
	}
	if len(plain) == 0 {
		return credentials{}, ErrNoCredentials
	}
	return credentials{AppID: cfg.AppID, AppSecret: string(plain), BotName: cfg.BotName}, nil
}

// PublicConfig is exported only for tests that need to assert the decoded row.
type PublicConfig = publicConfig
