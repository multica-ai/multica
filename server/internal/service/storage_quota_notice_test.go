package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/entitlement"
	"github.com/multica-ai/multica/server/internal/entitlement/entitlementtest"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type storageNoticeFixture struct {
	*testutil.Fixture
	quota       StorageQuota
	stub        *entitlementtest.Stub
	workspaceID string
	ownerID     string
}

// newStorageNoticeFixture is a workspace with one owner, holding 900 bytes, on
// 12 November 2026.
func newStorageNoticeFixture(t *testing.T) *storageNoticeFixture {
	t.Helper()
	pool := newResolveOriginatorPool(t)
	workspaceID, ownerID, _, _ := seedAttributionFixture(t, pool)
	fx := testutil.New(pool, workspaceID, ownerID)
	fx.Cleanup(t, `DELETE FROM entitlement_limit_overage WHERE workspace_id = $1`, workspaceID)
	fx.Cleanup(t, `DELETE FROM inbox_item WHERE workspace_id = $1`, workspaceID)
	stub := entitlementtest.New()
	return &storageNoticeFixture{
		Fixture: fx, stub: stub, workspaceID: workspaceID, ownerID: ownerID,
		quota: StorageQuota{
			Sums: &fixedStorageSum{used: 900}, Entitlements: stub,
			Overages:  EntitlementOverages{Queries: db.New(pool)},
			TxStarter: pool, Bus: events.New(),
			now: func() time.Time { return time.Date(2026, 11, 12, 8, 0, 0, 0, time.UTC) },
		},
	}
}

// fixedStorageSum is safe for concurrent admissions, unlike fakeStorageSums.
type fixedStorageSum struct{ used int64 }

func (s *fixedStorageSum) SumWorkspaceAttachmentBytes(context.Context, pgtype.UUID) (int64, error) {
	return s.used, nil
}

// setLimit is the gate as Cloud sends it: an enforced one asks for a notice.
func (f *storageNoticeFixture) setLimit(action entitlement.Action, limit int, onRejection string) {
	decision := storageDecision(action, limit)
	if onRejection != "" {
		decision.Gate.Notifications = &entitlement.NotificationPolicy{OnRejection: onRejection}
	}
	f.stub.Set(uuid.MustParse(f.workspaceID), entitlement.GateStorageBytes, decision)
}

func (f *storageNoticeFixture) upload(t *testing.T, bytes int64) error {
	t.Helper()
	return f.quota.Admit(t.Context(), util.MustParseUUID(f.workspaceID), bytes, StorageSourceUpload)
}

func (f *storageNoticeFixture) wantRefused(t *testing.T) {
	t.Helper()
	var reached *StorageLimitReachedError
	if err := f.upload(t, 5000); !errors.As(err, &reached) {
		t.Fatalf("admit = %v, want the storage limit refusal", err)
	}
}

func (f *storageNoticeFixture) wantNotices(t *testing.T, recipientID string, want int) {
	t.Helper()
	got := f.Count(t, `SELECT count(*) FROM inbox_item WHERE workspace_id = $1 AND recipient_id = $2 AND type = $3`,
		f.workspaceID, recipientID, StorageQuotaNoticeType)
	if got != want {
		t.Fatalf("notices for %s = %d, want %d", recipientID, got, want)
	}
}

func (f *storageNoticeFixture) addMember(t *testing.T, role string) string {
	t.Helper()
	userID := f.User(t, "Storage "+role, "storage-"+role+"-"+uuid.NewString()+"@multica.test")
	f.Member(t, f.workspaceID, userID, role)
	return userID
}

// An agent uploads in parallel: every upload is refused, the owner and the
// admin hear once, a member not at all.
func TestStorageNoticeConcurrentRefusalsNotifyOnce(t *testing.T) {
	f := newStorageNoticeFixture(t)
	adminID, memberID := f.addMember(t, "admin"), f.addMember(t, "member")
	f.setLimit(entitlement.ActionEnforce, 1000, entitlement.NotificationFirstRejectionPerLimit)
	var mu sync.Mutex
	announced := 0
	f.quota.Bus.Subscribe(protocol.EventInboxNew, func(events.Event) {
		mu.Lock()
		defer mu.Unlock()
		announced++
	})

	const uploads = 20
	errs := make([]error, uploads)
	var wg sync.WaitGroup
	for i := range uploads {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = f.upload(t, 200)
		}()
	}
	wg.Wait()
	for i, err := range errs {
		var reached *StorageLimitReachedError
		if !errors.As(err, &reached) {
			t.Fatalf("upload %d = %v, want refused", i, err)
		}
	}
	f.wantNotices(t, f.ownerID, 1)
	f.wantNotices(t, adminID, 1)
	f.wantNotices(t, memberID, 0)
	if announced != 2 {
		t.Fatalf("announced %d items, want 2", announced)
	}
}

func TestStorageNoticeContent(t *testing.T) {
	f := newStorageNoticeFixture(t)
	f.quota.Sums = &fixedStorageSum{used: 9_600_000_000}
	f.setLimit(entitlement.ActionEnforce, 10_000_000_000, entitlement.NotificationFirstRejectionPerLimit)
	if err := f.upload(t, 500_000_000); err == nil {
		t.Fatal("upload past the limit admitted")
	}
	var body string
	var raw []byte
	f.QueryRow(t, `SELECT body, details FROM inbox_item WHERE workspace_id = $1 AND recipient_id = $2 AND type = $3`,
		f.workspaceID, f.ownerID, StorageQuotaNoticeType).Scan(&body, &raw)
	for _, want := range []string{"9.6 GB of its 10 GB", "can't be uploaded", "Existing attachments aren't affected"} {
		if !strings.Contains(body, want) {
			t.Errorf("body %q lacks %q", body, want)
		}
	}
	if strings.Contains(body, "reset") {
		t.Errorf("body %q mentions a reset storage never has", body)
	}
	// Clients parse details as a string map.
	var details map[string]string
	if err := json.Unmarshal(raw, &details); err != nil ||
		details["used_bytes"] != "9600000000" || details["limit_bytes"] != "10000000000" {
		t.Fatalf("details = %s, err = %v", raw, err)
	}
}

// Each limit is notified once a month: a new limit notifies again, going back
// to one already notified does not, and the next month starts over.
func TestStorageNoticeOncePerLimitAndMonth(t *testing.T) {
	f := newStorageNoticeFixture(t)
	for _, step := range []struct {
		limit int
		total int
	}{{1000, 1}, {1000, 1}, {2000, 2}, {1000, 2}, {2000, 2}} {
		f.setLimit(entitlement.ActionEnforce, step.limit, entitlement.NotificationFirstRejectionPerLimit)
		f.wantRefused(t)
		f.wantNotices(t, f.ownerID, step.total)
	}
	f.quota.now = func() time.Time { return time.Date(2026, 11, 30, 23, 59, 59, 0, time.UTC) }
	f.wantRefused(t)
	f.wantNotices(t, f.ownerID, 2)
	f.quota.now = func() time.Time { return time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC) }
	f.wantRefused(t)
	f.wantRefused(t)
	f.wantNotices(t, f.ownerID, 3)
}

func TestStorageNoticePerPeriodPolicyIgnoresNewLimits(t *testing.T) {
	f := newStorageNoticeFixture(t)
	for _, limit := range []int{1000, 2000} {
		f.setLimit(entitlement.ActionEnforce, limit, entitlement.NotificationFirstRejectionPerPeriod)
		f.wantRefused(t)
	}
	f.wantNotices(t, f.ownerID, 1)
}

// With nobody to tell, the limit stays unmarked and the next refusal reaches a
// manager added since.
func TestStorageNoticeRetriesWithoutAManager(t *testing.T) {
	f := newStorageNoticeFixture(t)
	f.setLimit(entitlement.ActionEnforce, 1000, entitlement.NotificationFirstRejectionPerLimit)
	f.Exec(t, `UPDATE member SET role = 'member' WHERE workspace_id = $1 AND user_id = $2`, f.workspaceID, f.ownerID)
	f.wantRefused(t)
	f.wantNotices(t, f.ownerID, 0)

	adminID := f.addMember(t, "admin")
	f.wantRefused(t)
	f.wantRefused(t)
	f.wantNotices(t, adminID, 1)
}

// Nothing was refused, or Cloud did not ask for notices: nobody is told.
func TestStorageNoticeOnlyForARefusalCloudWantsNotified(t *testing.T) {
	f := newStorageNoticeFixture(t)
	perLimit := entitlement.NotificationFirstRejectionPerLimit

	f.setLimit(entitlement.ActionObserve, 100, perLimit)
	if err := f.upload(t, 5000); err != nil {
		t.Fatalf("observe refused: %v", err)
	}
	f.setLimit(entitlement.ActionEnforce, 100, perLimit)
	f.quota.RecordStored(t.Context(), util.MustParseUUID(f.workspaceID), StorageSourceChannel)
	f.wantNotices(t, f.ownerID, 0)

	f.setLimit(entitlement.ActionEnforce, 1000, "")
	f.wantRefused(t)
	f.wantNotices(t, f.ownerID, 0)

	// Rows from before Cloud asked do not count as notified.
	f.setLimit(entitlement.ActionEnforce, 1000, perLimit)
	f.wantRefused(t)
	f.wantNotices(t, f.ownerID, 1)
}

// failingCommitTx writes everything and then fails to commit.
type failingCommitTx struct{ pgx.Tx }

func (tx failingCommitTx) Commit(ctx context.Context) error {
	_ = tx.Tx.Rollback(ctx)
	return errors.New("commit failed")
}

type failingCommitStarter struct{ TxStarter }

func (s failingCommitStarter) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := s.TxStarter.Begin(ctx)
	return failingCommitTx{tx}, err
}

// A delivery that fails leaves the refusal as it is, announces nothing, and is
// retried by the next refusal.
func TestStorageNoticeFailureKeepsTheRefusalAndRetries(t *testing.T) {
	f := newStorageNoticeFixture(t)
	f.setLimit(entitlement.ActionEnforce, 1000, entitlement.NotificationFirstRejectionPerLimit)
	announced := 0
	f.quota.Bus.Subscribe(protocol.EventInboxNew, func(events.Event) { announced++ })
	working := f.quota.TxStarter

	f.quota.TxStarter = failingCommitStarter{working}
	f.wantRefused(t)
	f.wantNotices(t, f.ownerID, 0)
	if announced != 0 {
		t.Fatalf("announced %d items that were rolled back", announced)
	}

	f.quota.TxStarter = working
	f.wantRefused(t)
	f.wantNotices(t, f.ownerID, 1)
}

func TestFormatStorageSize(t *testing.T) {
	for bytes, want := range map[int64]string{
		0: "0 B", 999: "999 B", 48_000_000: "48 MB", 999_940_000: "999.9 MB", 999_990_000: "1 GB",
		23_400_000_000: "23.4 GB", 2_500_000_000_000: "2.5 TB",
	} {
		if got := formatStorageSize(bytes); got != want {
			t.Errorf("formatStorageSize(%d) = %q, want %q", bytes, got, want)
		}
	}
}
