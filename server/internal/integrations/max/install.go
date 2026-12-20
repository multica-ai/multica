package max

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const TypeMax channel.Type = "max"

var (
	ErrInvalidBotToken     = errors.New("MAX bot token is required and must not contain whitespace")
	ErrCredentialsRejected = errors.New("MAX rejected the bot token")
	ErrProviderUnavailable = errors.New("could not verify the MAX bot or register its webhook")
	ErrWebhookConfigured   = errors.New("disconnect the bot's existing MAX webhook before connecting it to Multica")
	ErrConflict            = errors.New("disconnect the existing MAX installation before connecting this bot")
	ErrAccess              = errors.New("only a workspace owner or admin can manage MAX installations")
	ErrNotFound            = errors.New("MAX installation or agent not found")
	ErrInvalidWebhookURL   = errors.New("MAX requires a public HTTPS callback URL on port 443")
)

type PublicConfig struct {
	webhookGeneration string
	BotID             string `json:"app_id"`
	BotUsername       string `json:"bot_username"`
	WebhookURL        string `json:"webhook_url"`
	WebhookPending    bool   `json:"webhook_pending,omitempty"`
}

type installConfig struct {
	PublicConfig
	WebhookGeneration string `json:"webhook_generation"`
	Credentials       []byte `json:"credentials_encrypted"`
}

type credentials struct {
	Token         string `json:"token"`
	WebhookSecret string `json:"webhook_secret"`
}

func DecodePublicConfig(data []byte) PublicConfig {
	var out installConfig
	_ = json.Unmarshal(data, &out)
	out.PublicConfig.webhookGeneration = out.WebhookGeneration
	return out.PublicConfig
}

type InstallService struct {
	q           *db.Queries
	tx          engine.TxStarter
	box         *secretbox.Box
	webhookBase string
	apiBase     string
	client      *http.Client
}

func NewInstallService(q *db.Queries, tx engine.TxStarter, box *secretbox.Box, publicBaseURL string) (*InstallService, error) {
	if q == nil || tx == nil || box == nil {
		return nil, errors.New("MAX requires database access and credential encryption")
	}
	base, err := normalizeWebhookBase(publicBaseURL)
	if err != nil {
		return nil, err
	}
	return &InstallService{
		q: q, tx: tx, box: box, webhookBase: base, apiBase: providerBase,
		client: &http.Client{
			Timeout:       8 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

func normalizeWebhookBase(raw string) (string, error) {
	endpoint, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.User != nil ||
		endpoint.RawQuery != "" || endpoint.ForceQuery || endpoint.Fragment != "" || (endpoint.Port() != "" && endpoint.Port() != "443") {
		return "", ErrInvalidWebhookURL
	}
	endpoint.Host = strings.TrimSuffix(endpoint.Host, ":443")
	return strings.TrimRight(endpoint.String(), "/"), nil
}

func (s *InstallService) api(token string) *botAPI {
	return &botAPI{base: s.apiBase, token: token, client: s.client}
}

func (s *InstallService) credentials(row db.ChannelInstallation) (credentials, error) {
	var cfg installConfig
	var creds credentials
	if err := json.Unmarshal(row.Config, &cfg); err != nil {
		return creds, errors.New("invalid MAX config")
	}
	opened, err := s.box.OpenWithAAD(cfg.Credentials, []byte(cfg.BotID))
	if err != nil || json.Unmarshal(opened, &creds) != nil || creds.Token == "" || creds.WebhookSecret == "" {
		return credentials{}, errors.New("invalid encrypted MAX credentials")
	}
	return creds, nil
}

func (s *InstallService) get(ctx context.Context, id pgtype.UUID) (db.ChannelInstallation, error) {
	return s.q.GetChannelInstallation(ctx, db.GetChannelInstallationParams{ID: id, ChannelType: string(TypeMax)})
}

type RegisterParams struct {
	WorkspaceID pgtype.UUID
	AgentID     pgtype.UUID
	InitiatorID pgtype.UUID
	BotToken    string
}

func (s *InstallService) Register(ctx context.Context, p RegisterParams) (db.ChannelInstallation, error) {
	var empty db.ChannelInstallation
	token := strings.TrimSpace(p.BotToken)
	if token == "" || len(token) > 1024 || strings.ContainsAny(token, " \t\r\n") {
		return empty, ErrInvalidBotToken
	}
	if err := authorizeManager(ctx, s.q, p.WorkspaceID, p.InitiatorID); err != nil {
		return empty, err
	}
	api := s.api(token)
	me, err := api.me(ctx)
	if err != nil {
		return empty, providerInstallError(err)
	}
	if !me.IsBot || me.ID <= 0 || me.Username == "" {
		return empty, ErrCredentialsRejected
	}
	botID := strconv.FormatInt(me.ID, 10)

	tx, err := s.tx.Begin(ctx)
	if err != nil {
		return empty, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := s.q.WithTx(tx)
	if err := lockAgentInstalls(ctx, q, p.AgentID); err != nil {
		return empty, err
	}
	if err := lockBotInstalls(ctx, q, botID); err != nil {
		return empty, err
	}
	if err := authorizeManager(ctx, q, p.WorkspaceID, p.InitiatorID); err != nil {
		return empty, err
	}
	if _, err := q.LockAgentForTaskEnqueue(ctx, p.AgentID); errors.Is(err, pgx.ErrNoRows) {
		return empty, ErrNotFound
	} else if err != nil {
		return empty, err
	}
	agent, err := q.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{ID: p.AgentID, WorkspaceID: p.WorkspaceID})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && agent.ArchivedAt.Valid) {
		return empty, ErrNotFound
	}
	if err != nil {
		return empty, err
	}

	rows, err := q.ListChannelInstallationsByWorkspace(ctx, db.ListChannelInstallationsByWorkspaceParams{WorkspaceID: p.WorkspaceID, ChannelType: string(TypeMax)})
	if err != nil {
		return empty, err
	}
	var previous db.ChannelInstallation
	var ownURL string
	for _, row := range rows {
		if row.AgentID != p.AgentID {
			continue
		}
		previous = row
		info := DecodePublicConfig(row.Config)
		if info.BotID == botID {
			ownURL = info.WebhookURL
		}
		if row.Status == "active" && (info.BotID != botID || ownURL != s.webhookURL(row.ID)) {
			return empty, ErrConflict
		}
		break
	}

	owner, err := q.GetChannelInstallationSlotOwnerByAppID(ctx, db.GetChannelInstallationSlotOwnerByAppIDParams{ChannelType: string(TypeMax), AppID: botID})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return empty, err
	}
	if err == nil && owner.ID != previous.ID && owner.Status == "active" && owner.WorkspaceExists && owner.AgentExists {
		return empty, ErrConflict
	}
	if ownURL != "" && ownURL != s.webhookURL(previous.ID) {
		return empty, ErrConflict
	}
	if err := verifySubscriptionOwner(ctx, api, ownURL); err != nil {
		return empty, err
	}
	if _, err := q.ReclaimDeadChannelInstallationByAppID(ctx, db.ReclaimDeadChannelInstallationByAppIDParams{
		AppID: botID, ChannelType: string(TypeMax), WorkspaceID: p.WorkspaceID, AgentID: p.AgentID,
	}); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return empty, err
	}

	var webhookSecret string
	if ownURL != "" && previous.Status == "active" {
		old, err := s.credentials(previous)
		if err != nil {
			return empty, err
		}
		webhookSecret = old.WebhookSecret
	} else {
		var secret [32]byte
		if _, err := rand.Read(secret[:]); err != nil {
			return empty, err
		}
		webhookSecret = hex.EncodeToString(secret[:])
	}
	encoded, err := json.Marshal(credentials{Token: token, WebhookSecret: webhookSecret})
	if err != nil {
		return empty, err
	}
	encrypted, err := s.box.SealWithAAD(encoded, []byte(botID))
	if err != nil {
		return empty, err
	}

	generation := sha256.Sum256([]byte(webhookSecret))
	cfg := installConfig{PublicConfig: PublicConfig{
		BotID: botID, BotUsername: me.Username, WebhookURL: ownURL,
		WebhookPending: previous.Status != "active" || DecodePublicConfig(previous.Config).WebhookPending,
	}, Credentials: encrypted, WebhookGeneration: hex.EncodeToString(generation[:])}
	params := db.UpsertChannelInstallationParams{WorkspaceID: p.WorkspaceID, AgentID: p.AgentID, ChannelType: string(TypeMax), InstallerUserID: p.InitiatorID}
	params.Config, err = json.Marshal(cfg)
	if err != nil {
		return empty, err
	}
	row, err := q.UpsertChannelInstallation(ctx, params)
	if err != nil {
		return empty, err
	}
	callback := s.webhookURL(row.ID)
	if cfg.WebhookURL != callback {
		cfg.WebhookURL = callback
		params.Config, err = json.Marshal(cfg)
		if err != nil {
			return empty, err
		}
		row, err = q.UpsertChannelInstallation(ctx, params)
		if err != nil {
			return empty, err
		}
	}
	if previous.ID.Valid && DecodePublicConfig(previous.Config).BotID != botID {
		if _, err := q.ClearChannelInstallationBotScopedRows(ctx, previous.ID); err != nil {
			return empty, err
		}
	}

	// Commit the callback URL and its encrypted secret before calling MAX.
	// A retry can then identify and repair our own subscription even after a
	// process exit or an ambiguous provider response.
	if err := s.commitInstallation(ctx, tx, row); err != nil {
		return empty, err
	}
	return s.activate(ctx, row)
}

func verifySubscriptionOwner(ctx context.Context, api *botAPI, ownURL string) error {
	subscriptions, err := api.subscriptions(ctx)
	if err != nil {
		return providerInstallError(err)
	}
	for _, sub := range subscriptions {
		if ownURL == "" || sub.URL != ownURL {
			return ErrWebhookConfigured
		}
	}
	return nil
}

func (s *InstallService) activate(ctx context.Context, intent db.ChannelInstallation) (db.ChannelInstallation, error) {
	var empty db.ChannelInstallation
	tx, err := s.tx.Begin(ctx)
	if err != nil {
		return empty, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := s.q.WithTx(tx)
	if err := lockAgentInstalls(ctx, q, intent.AgentID); err != nil {
		return empty, err
	}
	expected := DecodePublicConfig(intent.Config)
	if err := lockBotInstalls(ctx, q, expected.BotID); err != nil {
		return empty, err
	}
	row, err := q.GetChannelInstallation(ctx, db.GetChannelInstallationParams{ID: intent.ID, ChannelType: string(TypeMax)})
	if err != nil {
		return empty, err
	}
	if row.Status != "active" || !bytes.Equal(row.Config, intent.Config) {
		return empty, ErrConflict
	}
	if err := authorizeManager(ctx, q, row.WorkspaceID, row.InstallerUserID); err != nil {
		return empty, err
	}
	creds, err := s.credentials(row)
	if err != nil {
		return empty, err
	}
	api := s.api(creds.Token)
	if err := verifySubscriptionOwner(ctx, api, expected.WebhookURL); err != nil {
		return empty, err
	}
	if err := api.subscribe(ctx, expected.WebhookURL, creds.WebhookSecret); err != nil {
		return empty, providerInstallError(err)
	}

	var cfg installConfig
	if err := json.Unmarshal(row.Config, &cfg); err != nil {
		return empty, err
	}
	cfg.WebhookPending = false
	encoded, err := json.Marshal(cfg)
	if err != nil {
		return empty, err
	}
	row, err = q.UpsertChannelInstallation(ctx, db.UpsertChannelInstallationParams{
		WorkspaceID: row.WorkspaceID, AgentID: row.AgentID, ChannelType: string(TypeMax), InstallerUserID: row.InstallerUserID, Config: encoded,
	})
	if err != nil {
		return empty, err
	}
	if err := s.commitInstallation(ctx, tx, row); err != nil {
		return empty, err
	}
	return row, nil
}

func (s *InstallService) commitInstallation(ctx context.Context, tx pgx.Tx, expected db.ChannelInstallation) error {
	err := tx.Commit(ctx)
	if err == nil {
		return nil
	}
	// A disconnected client can observe a commit error after PostgreSQL
	// committed. Re-read using a new connection before reporting failure.
	check, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Second)
	defer cancel()
	current, readErr := s.get(check, expected.ID)
	if readErr == nil && current.Status == expected.Status && current.InstallerUserID == expected.InstallerUserID &&
		bytes.Equal(current.Config, expected.Config) {
		return nil
	}
	return err
}

func (s *InstallService) webhookURL(id pgtype.UUID) string {
	return s.webhookBase + "/api/integrations/max/" + util.UUIDToString(id) + "/webhook"
}

func providerInstallError(err error) error {
	var status httpStatusError
	if errors.As(err, &status) && (status == http.StatusUnauthorized || status == http.StatusForbidden) {
		return ErrCredentialsRejected
	}
	return ErrProviderUnavailable
}

func authorizeManager(ctx context.Context, q *db.Queries, workspaceID, actorID pgtype.UUID) error {
	member, err := q.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{WorkspaceID: workspaceID, UserID: actorID})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrAccess
	}
	if err != nil {
		return err
	}
	if member.Role != "owner" && member.Role != "admin" {
		return ErrAccess
	}
	return nil
}

func lockAgentInstalls(ctx context.Context, q *db.Queries, agentID pgtype.UUID) error {
	return q.LockChannelInstallationAppIDSlot(ctx, db.LockChannelInstallationAppIDSlotParams{ChannelType: "max:agent", AppID: util.UUIDToString(agentID)})
}

func lockBotInstalls(ctx context.Context, q *db.Queries, botID string) error {
	return q.LockChannelInstallationAppIDSlot(ctx, db.LockChannelInstallationAppIDSlotParams{ChannelType: string(TypeMax), AppID: botID})
}

func (s *InstallService) List(ctx context.Context, workspaceID pgtype.UUID) ([]db.ChannelInstallation, error) {
	return s.q.ListChannelInstallationsByWorkspace(ctx, db.ListChannelInstallationsByWorkspaceParams{WorkspaceID: workspaceID, ChannelType: string(TypeMax)})
}

// lockActive protects a provider call against a concurrent revoke/reconnect.
func (s *InstallService) lockActive(ctx context.Context, id pgtype.UUID, botID string) (pgx.Tx, db.ChannelInstallation, error) {
	tx, err := s.tx.Begin(ctx)
	if err != nil {
		return nil, db.ChannelInstallation{}, err
	}
	q := s.q.WithTx(tx)
	params := db.GetChannelInstallationParams{ID: id, ChannelType: string(TypeMax)}
	row, err := q.GetChannelInstallation(ctx, params)
	if err == nil {
		err = lockAgentInstalls(ctx, q, row.AgentID)
	}
	if err == nil {
		row, err = q.GetChannelInstallation(ctx, params)
	}
	if err == nil && (row.Status != "active" || DecodePublicConfig(row.Config).WebhookPending || DecodePublicConfig(row.Config).BotID != botID) {
		err = ErrNotFound
	}
	if err != nil {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		return nil, db.ChannelInstallation{}, err
	}
	return tx, row, nil
}

func (s *InstallService) Revoke(ctx context.Context, id, workspaceID, actorID pgtype.UUID) error {
	tx, err := s.tx.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := s.q.WithTx(tx)
	if err := authorizeManager(ctx, q, workspaceID, actorID); err != nil {
		return err
	}
	params := db.GetChannelInstallationInWorkspaceParams{ID: id, WorkspaceID: workspaceID, ChannelType: string(TypeMax)}
	row, err := q.GetChannelInstallationInWorkspace(ctx, params)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if err := lockAgentInstalls(ctx, q, row.AgentID); err != nil {
		return err
	}
	row, err = q.GetChannelInstallationInWorkspace(ctx, params)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	info := DecodePublicConfig(row.Config)
	if err := lockBotInstalls(ctx, q, info.BotID); err != nil {
		return err
	}

	if err := q.SetChannelInstallationStatus(ctx, db.SetChannelInstallationStatusParams{ID: id, Status: "revoked"}); err != nil {
		return err
	}
	// Remove route and identity state so old queued turns and links cannot be
	// revived by a later installation using this row.
	if _, err := q.ClearChannelInstallationBotScopedRows(ctx, id); err != nil {
		return err
	}
	if creds, err := s.credentials(row); err == nil && info.WebhookURL != "" {
		if err := s.api(creds.Token).unsubscribe(ctx, info.WebhookURL); err != nil {
			slog.WarnContext(ctx, "MAX webhook unsubscription failed", "installation_id", util.UUIDToString(id), "error", err)
		}
	}
	return tx.Commit(ctx)
}
