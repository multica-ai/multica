package dingtalk

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// InstallService persists a DingTalk Stream-mode robot after manual setup or
// device authorization. It owns the at-rest encryption so no caller can
// write a channel_installation with a plaintext secret — plus the shared
// persistInstall transaction and the list / get / revoke management surface.

var (
	// ErrInstallationNotFound surfaces "no row matches in this workspace".
	ErrInstallationNotFound = errors.New("dingtalk installation not found")
	// A pending scan must not replace a bot connected since the scan began.
	ErrAgentAlreadyConnected = errors.New("dingtalk: this agent already has a connected robot")
	// ErrRobotOwnedByAnotherWorkspace is returned when the pasted DingTalk robot
	// is already connected to a live owner in a DIFFERENT Multica workspace — it
	// would collide with the (channel_type, app_id) routing index. A DingTalk
	// robot is one bot identity and maps to one agent; reusing it here requires
	// disconnecting it in the other workspace first.
	ErrRobotOwnedByAnotherWorkspace = errors.New("dingtalk: this DingTalk robot is already connected to a different Multica workspace")
	// ErrRobotOwnedBySameWorkspace is returned when the robot is already connected
	// to a DIFFERENT (live, non-archived) agent in the SAME workspace, pointing
	// the user at the Disconnect they can actually reach (#4810).
	ErrRobotOwnedBySameWorkspace = errors.New("dingtalk: this DingTalk robot is already connected to another agent in this workspace")
	// ErrRobotOwnedByArchivedAgent is returned when the robot's owning agent is
	// archived (and so still holds the robot, since archiving is reversible). The
	// user recovers by restoring that agent or disconnecting its robot.
	ErrRobotOwnedByArchivedAgent = errors.New("dingtalk: this DingTalk robot is connected to an archived agent in this workspace")
)

// installQueries is the slice of generated queries InstallService needs. WithTx
// returns the same interface bound to a transaction so persistInstall runs its
// upsert atomically (and so tests can inject a fake without a real DB).
type installQueries interface {
	WithTx(tx pgx.Tx) installQueries
	LockDingTalkInstallationOwner(ctx context.Context, arg db.LockDingTalkInstallationOwnerParams) error
	GetDingTalkInstallationOwnerForUpdate(ctx context.Context, arg db.GetDingTalkInstallationOwnerForUpdateParams) (db.GetDingTalkInstallationOwnerForUpdateRow, error)
	DeleteDingTalkInstallationForReplacement(ctx context.Context, arg db.DeleteDingTalkInstallationForReplacementParams) (pgtype.UUID, error)
	UpsertChannelInstallation(ctx context.Context, arg db.UpsertChannelInstallationParams) (db.ChannelInstallation, error)
	ReclaimDeadChannelInstallationByAppID(ctx context.Context, arg db.ReclaimDeadChannelInstallationByAppIDParams) (pgtype.UUID, error)
	GetChannelInstallationOwnerByAppID(ctx context.Context, arg db.GetChannelInstallationOwnerByAppIDParams) (db.GetChannelInstallationOwnerByAppIDRow, error)
	ListChannelInstallationsByWorkspace(ctx context.Context, arg db.ListChannelInstallationsByWorkspaceParams) ([]db.ChannelInstallation, error)
	GetChannelInstallationInWorkspace(ctx context.Context, arg db.GetChannelInstallationInWorkspaceParams) (db.ChannelInstallation, error)
	SetChannelInstallationStatus(ctx context.Context, arg db.SetChannelInstallationStatusParams) error
}

// dbInstallQueries adapts *db.Queries to installQueries — the generated WithTx
// returns *db.Queries, so we wrap it to return the interface (the same adapter
// pattern slack.InstallService uses).
type dbInstallQueries struct{ *db.Queries }

func (q dbInstallQueries) WithTx(tx pgx.Tx) installQueries {
	return dbInstallQueries{q.Queries.WithTx(tx)}
}

// InstallService owns the at-rest encryption of the AppSecret (so no caller can
// write a channel_installation with a plaintext secret) and the shared install
// transaction. The box MUST be non-nil (we refuse plaintext storage even in
// dev).
type InstallService struct {
	box               *secretbox.Box
	q                 installQueries
	tx                engine.TxStarter
	httpClient        *http.Client
	logger            *slog.Logger
	validationTimeout time.Duration

	// apiBase overrides the DingTalk Open-API base for the BYO access-token
	// validation call (tests point it at an httptest server). Empty uses the real
	// DingTalk API.
	apiBase string
}

// NewInstallService binds the service to queries, a tx starter (*pgxpool.Pool),
// and an encryption box. Listing / revoking and BYO register all require only
// the box (the at-rest key); there is no hosted OAuth credential.
func NewInstallService(q *db.Queries, tx engine.TxStarter, box *secretbox.Box, logger *slog.Logger) (*InstallService, error) {
	if q == nil {
		return nil, errors.New("dingtalk: InstallService requires queries")
	}
	return newInstallService(dbInstallQueries{q}, tx, box, logger)
}

// newInstallService is the testable core: it takes the installQueries interface
// so tests can inject a fake (with a fake TxStarter) without a real DB.
func newInstallService(q installQueries, tx engine.TxStarter, box *secretbox.Box, logger *slog.Logger) (*InstallService, error) {
	if box == nil {
		return nil, errors.New("dingtalk: InstallService requires a non-nil secretbox.Box")
	}
	if q == nil {
		return nil, errors.New("dingtalk: InstallService requires queries")
	}
	if tx == nil {
		return nil, errors.New("dingtalk: InstallService requires a tx starter")
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &InstallService{
		box:               box,
		q:                 q,
		tx:                tx,
		httpClient:        http.DefaultClient,
		logger:            logger,
		validationTimeout: 10 * time.Second,
	}, nil
}

// installPersist carries the resolved fields persistInstall writes. configJSON
// holds the AppKey (config->>'app_id') used for inbound routing; the ROW itself
// is keyed by (workspace, agent) — one bot per agent.
type installPersist struct {
	wsID        pgtype.UUID
	agentID     pgtype.UUID
	installerID pgtype.UUID
	// appIDKey is the AppKey stored at config->>'app_id'; it MUST equal the
	// app_id inside configJSON. It keys the dead-owner reclaim and the live-owner
	// lookup that drives the accurate conflict message.
	appIDKey           string
	configJSON         []byte
	requireUnconnected bool
}

// pgUniqueViolation is the Postgres SQLSTATE for a unique-constraint violation.
const pgUniqueViolation = "23505"

// persistInstall stores one DingTalk bot per (workspace, agent). Reconnecting
// the SAME AppKey updates the row in place and preserves its installation-scoped
// state. Connecting a DIFFERENT AppKey retires that state and inserts a fresh
// installation id: DingTalk senderStaffId is only organization-scoped, so user
// and session bindings must never cross from one robot identity to another.
//
// The (channel_type, app_id) routing index is the only OTHER unique constraint.
// It is NOT this upsert's conflict target, so binding the robot to a DIFFERENT
// agent would trip it. Before upserting we therefore reclaim a DEAD prior owner
// of the AppKey (a revoked placeholder, or an orphan whose workspace/agent was
// deleted) so the robot can move to the new agent; a LIVE owner trips the unique
// index and is refused with an accurate conflict sentinel.
func (s *InstallService) persistInstall(ctx context.Context, p installPersist) (db.ChannelInstallation, error) {
	tx, err := s.tx.Begin(ctx)
	if err != nil {
		return db.ChannelInstallation{}, fmt.Errorf("begin install tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := s.q.WithTx(tx)

	// A replacement deletes and recreates the unique (workspace, agent,
	// channel) row. Serialize the logical slot across that gap so concurrent
	// installs cannot update the newly-created identity in place.
	if err := qtx.LockDingTalkInstallationOwner(ctx, db.LockDingTalkInstallationOwnerParams{
		WorkspaceID: p.wsID,
		AgentID:     p.agentID,
	}); err != nil {
		return db.ChannelInstallation{}, fmt.Errorf("lock dingtalk installation owner: %w", err)
	}

	// Free the (dingtalk, app_id) routing slot from any DEAD prior owner — a
	// revoked placeholder, or an orphan whose owning workspace/agent was deleted
	// (#4810) — before the upsert, so a robot whose old owner is gone can be
	// rebound. A live owner (active agent, including an archived one) is left in
	// place and trips the unique index below, which we turn into an accurate
	// conflict.
	if _, err := qtx.ReclaimDeadChannelInstallationByAppID(ctx, db.ReclaimDeadChannelInstallationByAppIDParams{
		ChannelType: string(TypeDingTalk),
		AppID:       p.appIDKey,
		WorkspaceID: p.wsID,
		AgentID:     p.agentID,
	}); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		// pgx.ErrNoRows just means nothing was dead — a no-op, not a failure.
		return db.ChannelInstallation{}, fmt.Errorf("reclaim dead dingtalk installation: %w", err)
	}

	current, err := qtx.GetDingTalkInstallationOwnerForUpdate(ctx, db.GetDingTalkInstallationOwnerForUpdateParams{
		WorkspaceID: p.wsID,
		AgentID:     p.agentID,
	})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return db.ChannelInstallation{}, fmt.Errorf("load current dingtalk installation: %w", err)
	}
	// A QR authorization is create-only, even if its app ID happens to match the
	// active robot. Never rotate credentials or touch its existing state.
	if err == nil && p.requireUnconnected {
		previous, err := qtx.GetChannelInstallationInWorkspace(ctx, db.GetChannelInstallationInWorkspaceParams{
			ID:          current.ID,
			WorkspaceID: p.wsID,
			ChannelType: string(TypeDingTalk),
		})
		if err != nil {
			return db.ChannelInstallation{}, fmt.Errorf("check existing dingtalk installation: %w", err)
		}
		if previous.Status != "revoked" {
			return db.ChannelInstallation{}, ErrAgentAlreadyConnected
		}
	}
	if err == nil && current.AppID != p.appIDKey {
		if _, err := qtx.DeleteDingTalkInstallationForReplacement(ctx, db.DeleteDingTalkInstallationForReplacementParams{
			InstallationID: current.ID,
			WorkspaceID:    p.wsID,
			AgentID:        p.agentID,
		}); err != nil {
			return db.ChannelInstallation{}, fmt.Errorf("retire replaced dingtalk installation: %w", err)
		}
	}

	inst, err := qtx.UpsertChannelInstallation(ctx, db.UpsertChannelInstallationParams{
		WorkspaceID:     p.wsID,
		AgentID:         p.agentID,
		ChannelType:     string(TypeDingTalk),
		Config:          p.configJSON,
		InstallerUserID: p.installerID,
	})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == pgUniqueViolation {
			// Give the connection back: the owner is read on another one.
			_ = tx.Rollback(ctx)
			return db.ChannelInstallation{}, s.liveOwnerConflictErr(ctx, p.wsID, p.appIDKey)
		}
		return db.ChannelInstallation{}, fmt.Errorf("upsert dingtalk installation: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return db.ChannelInstallation{}, fmt.Errorf("commit dingtalk install: %w", err)
	}
	return inst, nil
}

// liveOwnerConflictErr classifies who holds the (dingtalk, app_id) routing slot
// after the dead-owner reclaim ran, so persistInstall returns a sentinel the
// handler renders as an accurate message rather than a catch-all that always
// blames "another workspace" (#4810). Read on the base pool (s.q), since the
// failed upsert has aborted the tx. A now-free slot (concurrent disconnect) or
// lookup error falls back to the generic cross-workspace sentinel — a retry
// then succeeds.
func (s *InstallService) liveOwnerConflictErr(ctx context.Context, requestingWorkspaceID pgtype.UUID, appID string) error {
	owner, err := s.q.GetChannelInstallationOwnerByAppID(ctx, db.GetChannelInstallationOwnerByAppIDParams{
		ChannelType: string(TypeDingTalk),
		AppID:       appID,
	})
	if err != nil {
		return ErrRobotOwnedByAnotherWorkspace
	}
	switch {
	case owner.WorkspaceID != requestingWorkspaceID:
		return ErrRobotOwnedByAnotherWorkspace
	case owner.AgentArchivedAt.Valid:
		return ErrRobotOwnedByArchivedAgent
	default:
		return ErrRobotOwnedBySameWorkspace
	}
}

// ListByWorkspace returns every DingTalk installation in the workspace (active
// and revoked), for the management surface.
func (s *InstallService) ListByWorkspace(ctx context.Context, wsID pgtype.UUID) ([]db.ChannelInstallation, error) {
	return s.q.ListChannelInstallationsByWorkspace(ctx, db.ListChannelInstallationsByWorkspaceParams{
		WorkspaceID: wsID,
		ChannelType: string(TypeDingTalk),
	})
}

// GetInWorkspace is the workspace-scoped lookup so a forged installation id from
// another workspace returns NotFound instead of leaking existence.
func (s *InstallService) GetInWorkspace(ctx context.Context, id, wsID pgtype.UUID) (db.ChannelInstallation, error) {
	inst, err := s.q.GetChannelInstallationInWorkspace(ctx, db.GetChannelInstallationInWorkspaceParams{
		ID:          id,
		WorkspaceID: wsID,
		ChannelType: string(TypeDingTalk),
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return db.ChannelInstallation{}, ErrInstallationNotFound
		}
		return db.ChannelInstallation{}, err
	}
	return inst, nil
}

// Revoke flips status to 'revoked'. The row is preserved for audit; a re-install
// flips it back to 'active'. The Supervisor stops supervising the installation
// (ListActiveInstallations filters to active), so its Stream connection winds
// down, and outbound drops too.
func (s *InstallService) Revoke(ctx context.Context, id pgtype.UUID) error {
	return s.q.SetChannelInstallationStatus(ctx, db.SetChannelInstallationStatusParams{
		ID:     id,
		Status: "revoked",
	})
}
