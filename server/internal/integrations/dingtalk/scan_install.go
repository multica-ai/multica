package dingtalk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/redis/go-redis/v9"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	scanPending   = "pending"
	scanConnected = "connected"
	scanExpired   = "expired"
	scanFailed    = "failed"
	scanConflict  = "conflict"
	scanCancelled = "cancelled"

	scanResultRetention = 5 * time.Minute
	scanRequestTimeout  = 20 * time.Second
	scanMaxTTL          = 10 * time.Minute
	scanBeginCooldown   = 5 * time.Second
)

var (
	ErrScanSessionNotFound = errors.New("dingtalk: scan session not found")
	ErrScanBusy            = errors.New("dingtalk: scan session busy")
)

type ScanTarget struct {
	WorkspaceID pgtype.UUID
	AgentID     pgtype.UUID
	InitiatorID pgtype.UUID
}

type BeginScanResult struct {
	SessionID           string `json:"session_id"`
	QRCodeURL           string `json:"qr_code_url"`
	ExpiresInSeconds    int64  `json:"expires_in_seconds"`
	PollIntervalSeconds int64  `json:"poll_interval_seconds"`
}

type scanSession struct {
	ID         string
	Target     ScanTarget
	DeviceCode []byte
	QRCode     []byte
	Authorized []byte
	CreatedAt  time.Time
	ExpiresAt  time.Time
	Interval   time.Duration
	NextPollAt time.Time
	Status     string
}

// No provider is enabled by the normal DingTalk BYO configuration. The
// operator needs an approved, vendor-issued registration source and shared
// Redis before this additional setup method can even be offered.
func NewScanService(install *InstallService, rdb redis.UniversalClient, source string) *ScanService {
	source = strings.TrimSpace(source)
	if install == nil || rdb == nil || source == "" {
		return nil
	}
	return newScanService(install, rdb, source)
}

type ScanService struct {
	install  *InstallService
	provider registrationClient
	sessions *scanSessions
	now      func() time.Time
}

func newScanService(install *InstallService, rdb redis.UniversalClient, source string) *ScanService {
	return &ScanService{
		install: install,
		provider: registrationClient{
			baseURL: dingTalkRegistrationURL,
			source:  source,
			http:    &http.Client{CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }},
		},
		sessions: newScanSessions(rdb), now: time.Now,
	}
}

func (s *ScanService) Begin(ctx context.Context, target ScanTarget) (BeginScanResult, error) {
	ctx, cancel := context.WithTimeout(ctx, scanRequestTimeout)
	defer cancel()
	key := target.key()
	claim, err := s.sessions.claim(ctx, key)
	if err != nil {
		return BeginScanResult{}, err
	}
	if claim == nil {
		return BeginScanResult{}, ErrScanBusy
	}
	defer claim.release(ctx)
	previous, err := s.sessions.get(ctx, key)
	now := s.now()
	if err != nil && !errors.Is(err, ErrScanSessionNotFound) {
		return BeginScanResult{}, err
	}
	if err == nil {
		if previous.Status == scanPending && now.Before(previous.ExpiresAt) {
			if previous.Target != target {
				return BeginScanResult{}, ErrScanBusy
			}
			return s.beginView(previous)
		}
		if now.Before(previous.CreatedAt.Add(scanBeginCooldown)) {
			return BeginScanResult{}, ErrScanBusy
		}
	}
	installations, err := s.install.ListByWorkspace(ctx, target.WorkspaceID)
	if err != nil {
		return BeginScanResult{}, err
	}
	for _, inst := range installations {
		if inst.AgentID == target.AgentID && inst.Status != "revoked" {
			return BeginScanResult{}, ErrAgentAlreadyConnected
		}
	}
	begin, err := s.provider.begin(ctx)
	if err != nil {
		return BeginScanResult{}, err
	}
	id := uuid.NewString()
	code, err := s.install.box.SealWithAAD([]byte(begin.DeviceCode), scanAAD(id, "code"))
	if err != nil {
		return BeginScanResult{}, err
	}
	qr, err := s.install.box.SealWithAAD([]byte(begin.QRCodeURL), scanAAD(id, "qr"))
	if err != nil {
		return BeginScanResult{}, err
	}
	now = s.now()
	interval := time.Duration(begin.Interval) * time.Second
	ttl := min(time.Duration(begin.ExpiresIn)*time.Second, scanMaxTTL)
	session := scanSession{
		ID: id, Target: target, DeviceCode: code, QRCode: qr, CreatedAt: now,
		ExpiresAt: now.Add(ttl), Interval: interval, NextPollAt: now.Add(interval), Status: scanPending,
	}
	if err := claim.save(ctx, session); err != nil {
		return BeginScanResult{}, err
	}
	return s.beginView(session)
}

func (s *ScanService) beginView(session scanSession) (BeginScanResult, error) {
	remaining := session.ExpiresAt.Sub(s.now())
	if remaining <= 0 {
		return BeginScanResult{}, ErrScanSessionNotFound
	}
	qr, err := s.install.box.OpenWithAAD(session.QRCode, scanAAD(session.ID, "qr"))
	if err != nil {
		return BeginScanResult{}, err
	}
	return BeginScanResult{
		SessionID: session.ID, QRCodeURL: string(qr),
		ExpiresInSeconds:    int64((remaining + time.Second - 1) / time.Second),
		PollIntervalSeconds: int64(session.Interval / time.Second),
	}, nil
}

// Poll serializes the state and the provider call with the same per-agent
// claim as Begin/Cancel. An authorized credential pair is sealed and persisted
// before the install transaction so a transient database failure need not
// consume another upstream authorization.
func (s *ScanService) Poll(ctx context.Context, target ScanTarget, id string) (string, *db.ChannelInstallation, error) {
	ctx, cancel := context.WithTimeout(ctx, scanRequestTimeout)
	defer cancel()
	session, err := s.get(ctx, target, id)
	if err != nil {
		return "", nil, err
	}
	if status, ready := session.pollStatus(s.now()); !ready {
		return status, nil, nil
	}
	claim, err := s.sessions.claim(ctx, target.key())
	if err != nil {
		return "", nil, err
	}
	if claim == nil {
		return scanPending, nil, nil
	}
	defer claim.release(ctx)
	session, err = s.get(ctx, target, id)
	if err != nil {
		return "", nil, err
	}
	if status, ready := session.pollStatus(s.now()); !ready {
		return status, nil, nil
	}
	// Save the next allowed poll before talking to the upstream provider. Failed
	// and abandoned requests must not reset the provider pacing.
	session.NextPollAt = s.now().Add(session.Interval)
	if err := claim.save(ctx, session); err != nil {
		return "", nil, err
	}
	if len(session.Authorized) == 0 {
		code, err := s.install.box.OpenWithAAD(session.DeviceCode, scanAAD(id, "code"))
		if err != nil {
			return "", nil, err
		}
		reply, err := s.provider.poll(ctx, string(code))
		if err != nil {
			return "", nil, err
		}
		if !s.now().Before(session.ExpiresAt) {
			return s.finish(ctx, claim, session, scanExpired, nil)
		}
		switch strings.ToUpper(strings.TrimSpace(reply.Status)) {
		case "WAITING":
			return scanPending, nil, nil
		case "EXPIRED":
			return s.finish(ctx, claim, session, scanExpired, nil)
		case "FAIL":
			return s.finish(ctx, claim, session, scanFailed, nil)
		case "SUCCESS":
			if strings.TrimSpace(reply.AppKey) == "" || strings.TrimSpace(reply.AppSecret) == "" {
				return s.finish(ctx, claim, session, scanFailed, nil)
			}
			data, err := json.Marshal(RegisterBYOParams{WorkspaceID: target.WorkspaceID, AgentID: target.AgentID, InitiatorID: target.InitiatorID, AppKey: reply.AppKey, AppSecret: reply.AppSecret})
			if err != nil {
				return "", nil, err
			}
			session.Authorized, err = s.install.box.SealWithAAD(data, scanAAD(id, "authorized"))
			if err != nil {
				return "", nil, err
			}
			session.DeviceCode = nil
			if err := claim.save(ctx, session); err != nil {
				return "", nil, err
			}
		default:
			return "", nil, ErrScanProvider
		}
	}
	if !s.now().Before(session.ExpiresAt) {
		return s.finish(ctx, claim, session, scanExpired, nil)
	}
	raw, err := s.install.box.OpenWithAAD(session.Authorized, scanAAD(id, "authorized"))
	if err != nil {
		return "", nil, err
	}
	var params RegisterBYOParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return "", nil, err
	}
	if ctx.Err() != nil {
		return "", nil, ctx.Err()
	}
	installCtx, stopInstall := context.WithDeadline(ctx, session.ExpiresAt)
	defer stopInstall()
	row, err := s.install.register(installCtx, params, true)
	switch {
	case err == nil:
		return s.finish(ctx, claim, session, scanConnected, &row)
	case errors.Is(err, ErrAgentAlreadyConnected), errors.Is(err, ErrRobotOwnedBySameWorkspace), errors.Is(err, ErrRobotOwnedByAnotherWorkspace), errors.Is(err, ErrRobotOwnedByArchivedAgent):
		return s.finish(ctx, claim, session, scanConflict, nil)
	case errors.Is(err, ErrInvalidAppKey), errors.Is(err, ErrInvalidAppSecret), errors.Is(err, ErrCredentialValidation):
		return s.finish(ctx, claim, session, scanFailed, nil)
	default:
		return "", nil, err
	}
}

func (s *ScanService) finish(ctx context.Context, claim *scanClaim, session scanSession, status string, installed *db.ChannelInstallation) (string, *db.ChannelInstallation, error) {
	session.Status = status
	session.DeviceCode, session.QRCode, session.Authorized = nil, nil, nil
	if err := claim.save(ctx, session); err != nil {
		if installed == nil {
			return "", nil, err
		}
		s.install.logger.Warn("dingtalk: could not cache scan completion")
	}
	return status, installed, nil
}

// Cancellation is local to Multica: a QR scanned at DingTalk may already have
// created a robot there. Once cancellation succeeds this authorization cannot
// write a Multica installation. A concurrent poll claims first or loses; a
// completed installation is never rolled back by cancelling.
func (s *ScanService) Cancel(ctx context.Context, target ScanTarget, id string) error {
	ctx, cancel := context.WithTimeout(ctx, scanRequestTimeout)
	defer cancel()
	claim, err := s.sessions.claim(ctx, target.key())
	if err != nil {
		return err
	}
	if claim == nil {
		return ErrScanBusy
	}
	defer claim.release(ctx)
	session, err := s.get(ctx, target, id)
	if err != nil {
		return err
	}
	if session.Status != scanPending {
		return nil
	}
	_, _, err = s.finish(ctx, claim, session, scanCancelled, nil)
	return err
}

func (s *ScanService) get(ctx context.Context, target ScanTarget, id string) (scanSession, error) {
	session, err := s.sessions.get(ctx, target.key())
	if err != nil {
		return scanSession{}, err
	}
	if session.Target != target || session.ID != id {
		return scanSession{}, ErrScanSessionNotFound
	}
	return session, nil
}

func (s scanSession) pollStatus(now time.Time) (string, bool) {
	if s.Status != scanPending {
		return s.Status, false
	}
	if !now.Before(s.ExpiresAt) {
		return scanExpired, false
	}
	return scanPending, !now.Before(s.NextPollAt)
}

func scanAAD(id, kind string) []byte { return []byte("dingtalk:registration:" + id + ":" + kind) }
