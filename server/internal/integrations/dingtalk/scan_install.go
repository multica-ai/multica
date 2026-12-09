package dingtalk

import (
	"context"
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

	// The browser may need to read a terminal result after the QR has expired.
	scanResultRetention = 5 * time.Minute
	scanRequestTimeout  = 20 * time.Second
)

var ErrScanSessionNotFound = errors.New("dingtalk: scan session not found")

// ScanTarget binds a QR session to the exact agent and user that requested it.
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
	Target     ScanTarget
	DeviceCode []byte
	ExpiresAt  time.Time
	Interval   time.Duration
	NextPollAt time.Time
	Status     string
}

// ScanService uses client-driven polling so closing the dialog stops polling
// DingTalk. Shared expiring state lets any API replica serve the next request.
type ScanService struct {
	install  *InstallService
	provider registrationClient
	sessions *scanSessions
	now      func() time.Time
}

func NewScanService(install *InstallService, rdb redis.UniversalClient) *ScanService {
	return &ScanService{
		install: install,
		provider: registrationClient{
			baseURL: dingTalkRegistrationURL,
			http: &http.Client{
				CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
			},
		},
		sessions: newScanSessions(rdb),
		now:      time.Now,
	}
}

func (s *ScanService) Begin(ctx context.Context, target ScanTarget) (BeginScanResult, error) {
	ctx, cancel := context.WithTimeout(ctx, scanRequestTimeout)
	defer cancel()
	begin, err := s.provider.begin(ctx)
	if err != nil {
		return BeginScanResult{}, err
	}
	id := uuid.NewString()
	code, err := s.install.box.SealWithAAD([]byte(begin.DeviceCode), scanCodeAAD(id))
	if err != nil {
		return BeginScanResult{}, err
	}
	now := s.now()
	interval := time.Duration(begin.Interval) * time.Second
	if err := s.sessions.create(ctx, id, scanSession{
		Target:     target,
		DeviceCode: code,
		ExpiresAt:  now.Add(time.Duration(begin.ExpiresIn) * time.Second),
		Interval:   interval,
		NextPollAt: now.Add(interval),
		Status:     scanPending,
	}); err != nil {
		return BeginScanResult{}, err
	}
	return BeginScanResult{
		SessionID:           id,
		QRCodeURL:           begin.QRCodeURL,
		ExpiresInSeconds:    begin.ExpiresIn,
		PollIntervalSeconds: begin.Interval,
	}, nil
}

// Poll returns the status and, on a newly completed install, the row for the
// caller's realtime notification. Neither the device code nor the credentials
// are part of the browser response.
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
	release, err := s.sessions.claim(ctx, id)
	if err != nil {
		return "", nil, err
	}
	if release == nil {
		return scanPending, nil, nil
	}
	defer release()

	// The previous holder may have finished while this request was acquiring
	// the claim. Re-read before contacting DingTalk or committing a bot.
	session, err = s.get(ctx, target, id)
	if err != nil {
		return "", nil, err
	}
	if status, ready := session.pollStatus(s.now()); !ready {
		return status, nil, nil
	}
	code, err := s.install.box.OpenWithAAD(session.DeviceCode, scanCodeAAD(id))
	if err != nil {
		return "", nil, err
	}
	reply, err := s.provider.poll(ctx, string(code))
	if err != nil {
		return "", nil, err
	}
	if !s.now().Before(session.ExpiresAt) {
		return scanExpired, nil, nil
	}
	return s.completePoll(ctx, id, session, reply)
}

func (s *ScanService) completePoll(ctx context.Context, id string, session scanSession, reply registrationReply) (string, *db.ChannelInstallation, error) {
	var installed *db.ChannelInstallation
	switch strings.ToUpper(strings.TrimSpace(reply.Status)) {
	case "WAITING":
		session.NextPollAt = s.now().Add(session.Interval)
	case "EXPIRED":
		session.Status = scanExpired
	case "FAIL":
		session.Status = scanFailed
	case "SUCCESS":
		row, err := s.install.register(ctx, RegisterBYOParams{
			WorkspaceID: session.Target.WorkspaceID,
			AgentID:     session.Target.AgentID,
			InitiatorID: session.Target.InitiatorID,
			AppKey:      reply.AppKey,
			AppSecret:   reply.AppSecret,
		}, true)
		switch {
		case err == nil:
			installed = &row
			session.Status = scanConnected
		case errors.Is(err, ErrAgentAlreadyConnected), errors.Is(err, ErrRobotOwnedBySameWorkspace),
			errors.Is(err, ErrRobotOwnedByAnotherWorkspace), errors.Is(err, ErrRobotOwnedByArchivedAgent):
			session.Status = scanConflict
		case errors.Is(err, ErrInvalidAppKey), errors.Is(err, ErrInvalidAppSecret), errors.Is(err, ErrCredentialValidation):
			session.Status = scanFailed
		default:
			return "", nil, err
		}
	default:
		return "", nil, ErrScanProvider
	}
	if session.Status != scanPending {
		session.DeviceCode = nil
	}
	if err := s.sessions.save(ctx, id, session); err != nil {
		if installed == nil {
			return "", nil, err
		}
		// The installation already committed, which is the durable result.
		s.install.logger.Warn("dingtalk: could not cache scan completion")
	}
	return session.Status, installed, nil
}

func (s *ScanService) get(ctx context.Context, target ScanTarget, id string) (scanSession, error) {
	session, err := s.sessions.get(ctx, id)
	if err != nil {
		return scanSession{}, err
	}
	if session.Target != target {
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

func scanCodeAAD(id string) []byte {
	return []byte("dingtalk:registration:" + id)
}
