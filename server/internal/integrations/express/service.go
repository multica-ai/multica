// Package express connects eXpress Bot API v4 callbacks and BotX notifications
// to Multica's channel engine.
package express

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const TypeExpress channel.Type = "express"

var (
	ErrConflict     = errors.New("eXpress bot is already connected")
	ErrNotFound     = errors.New("eXpress installation not found")
	ErrTokenInvalid = errors.New("binding token is invalid or expired")
	ErrNotMember    = errors.New("you are not a member of this workspace")
	ErrNotAdmin     = errors.New("workspace admin access is required")
	ErrAlreadyBound = errors.New("this eXpress account is already bound")
)

type config struct {
	BotID           string `json:"app_id"`
	Name            string `json:"bot_username,omitempty"`
	ServerURL       string `json:"server_url"`
	SecretEncrypted []byte `json:"bot_secret_encrypted"`
}

type PublicConfig struct {
	BotID       string
	BotUsername string
	ServerURL   string
}

func DecodePublicConfig(raw json.RawMessage) PublicConfig {
	var cfg config
	_ = json.Unmarshal(raw, &cfg)
	return PublicConfig{BotID: cfg.BotID, BotUsername: cfg.Name, ServerURL: cfg.ServerURL}
}

type Service struct {
	q               *db.Queries
	tx              engine.TxStarter
	box             *secretbox.Box
	router          channel.InboundHandler
	appURL          string
	callbackBaseURL string
	log             *slog.Logger
	client          *http.Client
	outbound        chan events.Event
	done            chan struct{}
	wg              sync.WaitGroup
}

func NewService(q *db.Queries, tx engine.TxStarter, box *secretbox.Box, router *engine.Router, appURL, callbackBaseURL string, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{
		q: q, tx: tx, box: box, router: router.Handle, appURL: strings.TrimRight(appURL, "/"), callbackBaseURL: strings.TrimRight(callbackBaseURL, "/"), log: log, client: newHTTPClient(os.Getenv("MULTICA_EXPRESS_ALLOWED_HOSTS")),
		outbound: make(chan events.Event, 256), done: make(chan struct{}),
	}
}

func (s *Service) Register(bus *events.Bus) {
	for _, eventType := range []string{protocol.EventChatDone, protocol.EventTaskFailed, protocol.EventTaskCancelled} {
		bus.Subscribe(eventType, func(e events.Event) {
			if e.ChatSessionID == "" {
				return
			}
			select {
			case <-s.done:
				return
			default:
			}
			select {
			case s.outbound <- e:
			default:
				s.log.Debug("eXpress reply deferred to reconciliation", "task_id", e.TaskID)
			}
		})
	}
}

func (s *Service) Start(ctx context.Context) {
	for range 4 {
		s.wg.Go(func() {
			for ctx.Err() == nil {
				select {
				case <-ctx.Done():
					return
				case event := <-s.outbound:
					call, cancel := context.WithTimeout(ctx, 3*time.Minute)
					if err := s.deliverEvent(call, event); err != nil {
						s.log.WarnContext(call, "eXpress reply delivery failed", "task_id", event.TaskID, "error", err)
					}
					cancel()
				}
			}
		})
	}
	s.wg.Go(func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			s.reconcileReplies(ctx)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	})

	go func() {
		s.wg.Wait()
		close(s.done)
	}()
}

func (s *Service) WaitWithTimeout(timeout time.Duration) bool {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-s.done:
		return true
	case <-timer.C:
		return false
	}
}

func credentialScope(cfg config) []byte {
	return []byte(string(TypeExpress) + "\x00" + cfg.BotID + "\x00" + cfg.ServerURL)
}

func (s *Service) decodeCredentials(row db.ChannelInstallation) (credentials, error) {
	var cfg config
	if json.Unmarshal(row.Config, &cfg) != nil || !validUUID(cfg.BotID) {
		return credentials{}, ErrInvalidConfig
	}
	if normalized, err := normalizeServer(cfg.ServerURL); err != nil || normalized != cfg.ServerURL {
		return credentials{}, ErrInvalidConfig
	}
	secret, err := s.box.OpenWithAAD(cfg.SecretEncrypted, credentialScope(cfg))
	if err != nil || len(secret) == 0 {
		return credentials{}, ErrInvalidConfig
	}
	return credentials{BotID: cfg.BotID, ServerURL: cfg.ServerURL, Secret: string(secret)}, nil
}

func (s *Service) List(ctx context.Context, workspaceID pgtype.UUID) ([]db.ChannelInstallation, error) {
	return s.q.ListChannelInstallationsByWorkspace(ctx, db.ListChannelInstallationsByWorkspaceParams{WorkspaceID: workspaceID, ChannelType: string(TypeExpress)})
}

func (s *Service) WebhookURL(installation pgtype.UUID) string {
	return s.callbackBaseURL + "/api/integrations/express/" + util.UUIDToString(installation)
}

type RegisterParams struct {
	WorkspaceID, AgentID, InstallerID pgtype.UUID
	BotID, BotSecret, ServerURL       string
}

func (s *Service) Install(ctx context.Context, p RegisterParams) (db.ChannelInstallation, error) {
	serverURL, err := normalizeServer(p.ServerURL)
	botID := strings.ToLower(strings.TrimSpace(p.BotID))
	secret := strings.TrimSpace(p.BotSecret)
	if err != nil || !validUUID(botID) || secret == "" || len(secret) > 1024 {
		return db.ChannelInstallation{}, ErrInvalidConfig
	}
	api := botAPI{credentials{BotID: botID, ServerURL: serverURL, Secret: secret}, s.client}
	name, err := api.verify(ctx)
	if err != nil {
		return db.ChannelInstallation{}, err
	}
	cfg := config{BotID: botID, ServerURL: serverURL, Name: name}
	cfg.SecretEncrypted, err = s.box.SealWithAAD([]byte(secret), credentialScope(cfg))
	if err != nil {
		return db.ChannelInstallation{}, err
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return db.ChannelInstallation{}, err
	}

	tx, err := s.tx.Begin(ctx)
	if err != nil {
		return db.ChannelInstallation{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.q.WithTx(tx)
	if err := lockInstallationAgent(ctx, q, p.AgentID); err != nil {
		return db.ChannelInstallation{}, err
	}
	if err := q.LockChannelInstallationAppIDSlot(ctx, db.LockChannelInstallationAppIDSlotParams{ChannelType: string(TypeExpress), AppID: botID}); err != nil {
		return db.ChannelInstallation{}, err
	}
	member, err := q.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{WorkspaceID: p.WorkspaceID, UserID: p.InstallerID})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && member.Role != "admin" && member.Role != "owner") {
		return db.ChannelInstallation{}, ErrNotAdmin
	}
	if err != nil {
		return db.ChannelInstallation{}, err
	}
	if _, err := q.LockAgentForTaskEnqueue(ctx, p.AgentID); err != nil {
		return db.ChannelInstallation{}, err
	}
	rows, err := q.ListChannelInstallationsByWorkspace(ctx, db.ListChannelInstallationsByWorkspaceParams{WorkspaceID: p.WorkspaceID, ChannelType: string(TypeExpress)})
	if err != nil {
		return db.ChannelInstallation{}, err
	}
	for _, old := range rows {
		if old.AgentID != p.AgentID {
			continue
		}
		if old.Status == "active" {
			return db.ChannelInstallation{}, ErrConflict
		}
		// Disconnect clears old tokens and sessions. Clear once more before
		// reconnecting to remove any late writes made by an in-flight callback.
		if _, err := q.ClearChannelInstallationBotScopedRows(ctx, old.ID); err != nil {
			return db.ChannelInstallation{}, err
		}
	}
	_, err = q.ReclaimDeadChannelInstallationByAppID(ctx, db.ReclaimDeadChannelInstallationByAppIDParams{
		ChannelType: string(TypeExpress), AppID: botID, WorkspaceID: p.WorkspaceID, AgentID: p.AgentID,
	})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return db.ChannelInstallation{}, err
	}
	row, err := q.UpsertChannelInstallation(ctx, db.UpsertChannelInstallationParams{
		WorkspaceID: p.WorkspaceID, AgentID: p.AgentID, InstallerUserID: p.InstallerID, ChannelType: string(TypeExpress), Config: raw,
	})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return db.ChannelInstallation{}, ErrConflict
		}
		return db.ChannelInstallation{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return db.ChannelInstallation{}, err
	}
	return row, nil
}

func (s *Service) activeInstallation(ctx context.Context, id pgtype.UUID) (db.ChannelInstallation, error) {
	row, err := s.q.GetChannelInstallation(ctx, db.GetChannelInstallationParams{ID: id, ChannelType: string(TypeExpress)})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && row.Status != "active") {
		return db.ChannelInstallation{}, ErrNotFound
	}
	return row, err
}

func (s *Service) Revoke(ctx context.Context, workspaceID, id pgtype.UUID) error {
	query := db.GetChannelInstallationInWorkspaceParams{ID: id, WorkspaceID: workspaceID, ChannelType: string(TypeExpress)}
	row, err := s.q.GetChannelInstallationInWorkspace(ctx, query)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	tx, err := s.tx.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.q.WithTx(tx)
	if err := lockInstallationAgent(ctx, q, row.AgentID); err != nil {
		return err
	}
	// Workspaces and channel installations can outlive a deleted agent.
	// Revocation must remain possible for that installation.
	if _, err := q.LockAgentForTaskEnqueue(ctx, row.AgentID); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if _, err := q.GetChannelInstallationInWorkspace(ctx, query); errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	if err := q.SetChannelInstallationStatus(ctx, db.SetChannelInstallationStatusParams{ID: id, Status: "revoked"}); err != nil {
		return err
	}
	if _, err := q.ClearChannelInstallationBotScopedRows(ctx, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func lockInstallationAgent(ctx context.Context, q *db.Queries, agentID pgtype.UUID) error {
	return q.LockChannelInstallationAppIDSlot(ctx, db.LockChannelInstallationAppIDSlotParams{
		ChannelType: "express-agent", AppID: util.UUIDToString(agentID),
	})
}

func hashToken(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
