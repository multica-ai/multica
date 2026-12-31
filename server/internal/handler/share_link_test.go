package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/agentsecret"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/seatcapacity"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

var testSeq atomic.Int64

type shareJoinCapacityStub struct {
	mu              sync.Mutex
	claimTokens     []uuid.UUID
	releaseTokens   []uuid.UUID
	claimGate       *sync.WaitGroup
	claimDecision   *seatcapacity.Decision
	releaseDecision *seatcapacity.Decision
}

func (*shareJoinCapacityStub) RecoveryAvailable() bool { return true }

func (s *shareJoinCapacityStub) ReserveInvitation(context.Context, uuid.UUID, uuid.UUID, time.Time) (seatcapacity.Decision, error) {
	return seatcapacity.Decision{Managed: true, Allowed: true}, nil
}
func (s *shareJoinCapacityStub) ClaimShareJoin(_ context.Context, _ uuid.UUID, token uuid.UUID) (seatcapacity.Decision, error) {
	s.mu.Lock()
	s.claimTokens = append(s.claimTokens, token)
	s.mu.Unlock()
	if s.claimGate != nil {
		s.claimGate.Done()
		s.claimGate.Wait()
	}
	decision := seatcapacity.Decision{Managed: true, Allowed: true}
	if s.claimDecision != nil {
		decision = *s.claimDecision
	}
	return decision, nil
}
func (s *shareJoinCapacityStub) Consume(context.Context, uuid.UUID, uuid.UUID) (seatcapacity.Decision, error) {
	return seatcapacity.Decision{Managed: true, Allowed: true}, nil
}
func (s *shareJoinCapacityStub) Confirm(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) (seatcapacity.Decision, error) {
	return seatcapacity.Decision{Managed: true, Allowed: true}, nil
}
func (s *shareJoinCapacityStub) Release(_ context.Context, _ uuid.UUID, token uuid.UUID) (seatcapacity.Decision, error) {
	s.mu.Lock()
	s.releaseTokens = append(s.releaseTokens, token)
	decision := seatcapacity.Decision{Managed: true, Allowed: true}
	if s.releaseDecision != nil {
		decision = *s.releaseDecision
	}
	s.mu.Unlock()
	return decision, nil
}
func (s *shareJoinCapacityStub) ReleaseMember(context.Context, uuid.UUID, uuid.UUID) (seatcapacity.Decision, error) {
	return seatcapacity.Decision{Managed: true, Allowed: true}, nil
}
func (s *shareJoinCapacityStub) GetOperation(context.Context, uuid.UUID, uuid.UUID) (seatcapacity.Decision, error) {
	return seatcapacity.Decision{}, nil
}

func (s *shareJoinCapacityStub) tokens() []uuid.UUID {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]uuid.UUID(nil), s.claimTokens...)
}

func (s *shareJoinCapacityStub) releases() []uuid.UUID {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]uuid.UUID(nil), s.releaseTokens...)
}

func pgInt32(v int32) *int32 { return &v }

func clearShareLinksForTestWorkspace(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	if _, err := testPool.Exec(ctx,
		`DELETE FROM workspace_share_link WHERE workspace_id = $1`,
		parseUUID(testWorkspaceID),
	); err != nil {
		t.Fatalf("clear share links: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(),
			`DELETE FROM workspace_share_link WHERE workspace_id = $1`,
			parseUUID(testWorkspaceID),
		)
	})
}

// createTestUserAndMember inserts a fresh user and (optionally) a member row in
// the test workspace with the given role. Returns the new user id.
func createTestUserAndMember(t *testing.T, role string) string {
	t.Helper()
	ctx := context.Background()
	seq := testSeq.Add(1)
	var userID string
	if err := testPool.QueryRow(ctx,
		`INSERT INTO "user" (name, email) VALUES ($1, $2) RETURNING id`,
		fmt.Sprintf("sharelink-test-%d", seq),
		fmt.Sprintf("sharelink-test-%d-%s@multica.ai", seq, uuid.NewString()),
	).Scan(&userID); err != nil {
		t.Fatalf("create share-link test user: %v", err)
	}
	if role != "" {
		if _, err := testPool.Exec(ctx,
			`INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, $3)`,
			parseUUID(testWorkspaceID), parseUUID(userID), role,
		); err != nil {
			t.Fatalf("create share-link test member: %v", err)
		}
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM member WHERE user_id = $1`, parseUUID(userID))
		testPool.Exec(context.Background(), testutil.DeleteUserByID, parseUUID(userID))
	})
	return userID
}

// createTestShareLink inserts a share link directly and returns its code.
func createTestShareLink(t *testing.T, workspaceID, role string, maxUses int32, expireHours int32) db.WorkspaceShareLink {
	t.Helper()
	ctx := context.Background()
	var link db.WorkspaceShareLink
	err := testPool.QueryRow(ctx, `
		INSERT INTO workspace_share_link (workspace_id, code, code_hash, created_by, role, max_uses, expires_at)
		VALUES ($1, $2, encode(sha256(convert_to($2, 'UTF8')), 'hex'), $3, $4,
		        CASE WHEN $5 = 0 THEN NULL ELSE $5 END,
		        CASE WHEN $6 = 0 THEN NULL ELSE now() + ($6 * interval '1 hour') END)
		RETURNING id, workspace_id, code, created_by, role, expires_at, max_uses, use_count, is_active, created_at
	`,
		parseUUID(workspaceID),
		fmt.Sprintf("testcode-%d", testSeq.Add(1)),
		parseUUID(testUserID),
		role,
		pgInt32(maxUses),
		pgInt32(expireHours),
	).Scan(&link.ID, &link.WorkspaceID, &link.Code, &link.CreatedBy, &link.Role, &link.ExpiresAt, &link.MaxUses, &link.UseCount, &link.IsActive, &link.CreatedAt)
	if err != nil {
		t.Fatalf("create test share link: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM workspace_share_link WHERE id = $1`, link.ID)
	})
	return link
}

// --- Tests ---

func TestCreateShareLink_RequiresOwnerAdmin(t *testing.T) {
	clearShareLinksForTestWorkspace(t)

	r := chi.NewRouter()
	r.Route("/api/workspaces/{id}", func(r chi.Router) {
		r.Use(middleware.RequireWorkspaceRoleFromURL(testHandler.Queries, "id", "owner", "admin"))
		r.Post("/share-links", testHandler.CreateShareLink)
	})

	// Owner succeeds.
	req := newRequest("POST", "/api/workspaces/"+testWorkspaceID+"/share-links", CreateShareLinkRequest{Role: "member"})
	req = withURLParam(req, "id", testWorkspaceID)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("owner create: expected 201, got %d: %s", w.Code, w.Body.String())
	}

	// Plain member is denied.
	memberID := createTestUserAndMember(t, "member")
	req2 := newRequest("POST", "/api/workspaces/"+testWorkspaceID+"/share-links", CreateShareLinkRequest{Role: "member"})
	req2.Header.Set("X-User-ID", memberID)
	req2 = withURLParam(req2, "id", testWorkspaceID)
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusForbidden {
		t.Fatalf("member create: expected 403, got %d: %s", w2.Code, w2.Body.String())
	}
}

func TestListShareLinks_RequiresOwnerAdmin(t *testing.T) {
	clearShareLinksForTestWorkspace(t)
	createTestShareLink(t, testWorkspaceID, "member", 0, 0)

	r := chi.NewRouter()
	r.Route("/api/workspaces/{id}", func(r chi.Router) {
		r.Use(middleware.RequireWorkspaceRoleFromURL(testHandler.Queries, "id", "owner", "admin"))
		r.Get("/share-links", testHandler.ListShareLinks)
	})

	// Owner can list.
	req := newRequest("GET", "/api/workspaces/"+testWorkspaceID+"/share-links", nil)
	req = withURLParam(req, "id", testWorkspaceID)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("owner list: expected 200, got %d: %s", w.Code, w.Body.String())
	}

	// Plain member denied.
	memberID := createTestUserAndMember(t, "member")
	req2 := newRequest("GET", "/api/workspaces/"+testWorkspaceID+"/share-links", nil)
	req2.Header.Set("X-User-ID", memberID)
	req2 = withURLParam(req2, "id", testWorkspaceID)
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusForbidden {
		t.Fatalf("member list: expected 403, got %d: %s", w2.Code, w2.Body.String())
	}
}

func TestCreateShareLink_InvalidatesOldLink(t *testing.T) {
	clearShareLinksForTestWorkspace(t)

	first := createTestShareLink(t, testWorkspaceID, "member", 0, 0)

	req := newRequest("POST", "/api/workspaces/"+testWorkspaceID+"/share-links", CreateShareLinkRequest{Role: "member"})
	req = withURLParam(req, "id", testWorkspaceID)
	w := httptest.NewRecorder()
	testHandler.CreateShareLink(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("create: expected 201, got %d: %s", w.Code, w.Body.String())
	}

	var active bool
	if err := testPool.QueryRow(context.Background(),
		`SELECT is_active FROM workspace_share_link WHERE id = $1`, first.ID).Scan(&active); err != nil {
		t.Fatalf("reload old link: %v", err)
	}
	if active {
		t.Fatal("old share link must be deactivated after creating a new one")
	}
}

func TestCreateShareLink_RejectsInvalidInput(t *testing.T) {
	clearShareLinksForTestWorkspace(t)

	// Negative expires_in is rejected.
	neg := -1
	req := newRequest("POST", "/api/workspaces/"+testWorkspaceID+"/share-links", CreateShareLinkRequest{Role: "member", ExpiresIn: &neg})
	req = withURLParam(req, "id", testWorkspaceID)
	w := httptest.NewRecorder()
	testHandler.CreateShareLink(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("negative expires_in: expected 400, got %d: %s", w.Code, w.Body.String())
	}

	// Zero max_uses is rejected.
	zero := 0
	req2 := newRequest("POST", "/api/workspaces/"+testWorkspaceID+"/share-links", CreateShareLinkRequest{Role: "member", MaxUses: &zero})
	req2 = withURLParam(req2, "id", testWorkspaceID)
	w2 := httptest.NewRecorder()
	testHandler.CreateShareLink(w2, req2)
	if w2.Code != http.StatusBadRequest {
		t.Fatalf("zero max_uses: expected 400, got %d: %s", w2.Code, w2.Body.String())
	}
}

func createShareLinkForTest(t *testing.T, userID string, body CreateShareLinkRequest) *testutil.Response {
	t.Helper()
	req := newRequest("POST", "/api/workspaces/"+testWorkspaceID+"/share-links", body)
	req.Header.Set("X-User-ID", userID)
	return testutil.Call(t, testHandler.CreateShareLink, withURLParam(req, "id", testWorkspaceID))
}

func listShareLinksForTest(t *testing.T) []ShareLinkResponse {
	t.Helper()
	req := newRequest("GET", "/api/workspaces/"+testWorkspaceID+"/share-links", nil)
	var links []ShareLinkResponse
	testutil.Call(t, testHandler.ListShareLinks, withURLParam(req, "id", testWorkspaceID)).Want(http.StatusOK).JSON(&links)
	return links
}

func TestCreateShareLink_Limits(t *testing.T) {
	clearShareLinksForTestWorkspace(t)

	create := func(expiresIn, maxUses *int) *testutil.Response {
		return createShareLinkForTest(t, testUserID, CreateShareLinkRequest{Role: "member", ExpiresIn: expiresIn, MaxUses: maxUses})
	}
	assertLimits := func(res *testutil.Response, hours int, uses int32) {
		t.Helper()
		var link ShareLinkResponse
		res.Want(http.StatusCreated).JSON(&link)
		if link.MaxUses == nil || *link.MaxUses != uses {
			t.Fatalf("max_uses = %v, want %d", link.MaxUses, uses)
		}
		if link.ExpiresAt == nil {
			t.Fatal("link has no expiry")
		}
		expires, err := time.Parse(time.RFC3339, *link.ExpiresAt)
		if err != nil {
			t.Fatalf("parse expires_at: %v", err)
		}
		if off := time.Until(expires) - time.Duration(hours)*time.Hour; off.Abs() > 5*time.Minute {
			t.Fatalf("expires in %s, want %dh", time.Until(expires), hours)
		}
	}

	ptr := func(v int) *int { return &v }
	assertLimits(create(nil, nil), 7*24, 100)
	assertLimits(create(ptr(30*24), ptr(1000)), 30*24, 1000)
	create(ptr(30*24+1), nil).Want(http.StatusBadRequest)
	create(nil, ptr(1001)).Want(http.StatusBadRequest)
	// Values that would wrap a time.Duration or an int32.
	create(ptr(1<<62), nil).Want(http.StatusBadRequest)
	create(nil, ptr(1<<32+1)).Want(http.StatusBadRequest)
}

// The stored row holds nothing that joins: the code is sealed and only its
// hash is matched. Admins still get the full code back from the list.
func TestShareLink_CodeIsStoredHashedAndSealed(t *testing.T) {
	clearShareLinksForTestWorkspace(t)
	enableAgentSecretsForTest(t, 0x61)

	var created ShareLinkResponse
	createShareLinkForTest(t, testUserID, CreateShareLinkRequest{Role: "member"}).Want(http.StatusCreated).JSON(&created)

	var plain, hash pgtype.Text
	var sealed []byte
	dbfx.QueryRow(t, `SELECT code, code_hash, code_sealed FROM workspace_share_link WHERE id = $1`, created.ID).Scan(&plain, &hash, &sealed)
	if plain.Valid {
		t.Fatal("the code is stored in plaintext")
	}
	if hash.String != auth.HashToken(created.Code) {
		t.Fatalf("code_hash = %q, want the SHA-256 of the code", hash.String)
	}
	if len(sealed) == 0 || bytes.Contains(sealed, []byte(created.Code)) {
		t.Fatal("code_sealed does not hold an encrypted code")
	}

	if links := listShareLinksForTest(t); len(links) != 1 || links[0].Code != created.Code {
		t.Fatalf("listed links = %+v, want the created code", links)
	}
	preview := withURLParam(newRequest("GET", "/api/share-links/x", nil), "code", created.Code)
	testutil.Call(t, testHandler.GetShareLinkInfo, preview).Want(http.StatusOK)

	userID := createTestUserAndMember(t, "")
	joinWorkspaceByLink(t, hash.String, userID).Want(http.StatusNotFound)
	joinWorkspaceByLink(t, created.Code, userID).Want(http.StatusOK)
}

// A link written by a build without code_hash works as it is, and keeps
// working once `agent_secrets encrypt` has sealed it.
func TestShareLink_CodeWithoutHashJoinsBeforeAndAfterEncrypt(t *testing.T) {
	clearShareLinksForTestWorkspace(t)
	codec := enableAgentSecretsForTest(t, 0x62)
	t.Cleanup(func() {
		if _, err := agentsecret.Backfill(context.Background(), testHandler.Queries, codec, agentsecret.Decrypt, 50); err != nil {
			t.Errorf("cleanup decrypt: %v", err)
		}
	})

	code := "legacy-" + uuid.NewString()
	linkID := dbfx.Insert(t, "workspace_share_link", testutil.Cols{
		"workspace_id": testWorkspaceID, "code": code, "created_by": testUserID, "role": "member",
	})
	joinWorkspaceByLink(t, code, createTestUserAndMember(t, "")).Want(http.StatusOK)

	if _, err := agentsecret.Backfill(context.Background(), testHandler.Queries, codec, agentsecret.Encrypt, 50); err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM workspace_share_link WHERE id = $1 AND code IS NULL AND code_sealed IS NOT NULL`, linkID); n != 1 {
		t.Fatal("encrypt left the code in plaintext")
	}
	joinWorkspaceByLink(t, code, createTestUserAndMember(t, "")).Want(http.StatusOK)
	if links := listShareLinksForTest(t); len(links) != 1 || links[0].Code != code {
		t.Fatalf("listed links = %+v, want the original code", links)
	}

	if _, err := agentsecret.Backfill(context.Background(), testHandler.Queries, codec, agentsecret.Decrypt, 50); err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM workspace_share_link WHERE id = $1 AND code = $2 AND code_sealed IS NULL`, linkID, code); n != 1 {
		t.Fatal("decrypt did not restore the code")
	}
}

// A link someone was removed or demoted with must not let them back in,
// whoever created it. A member leaving on their own keeps it for the others.
func TestShareLink_AfterItsHolderLosesMembership(t *testing.T) {
	memberRequest := func(method, memberID, asUserID string) *http.Request {
		req := newRequest(method, "/api/workspaces/"+testWorkspaceID+"/members/"+memberID, nil)
		req.Header.Set("X-User-ID", asUserID)
		return withURLParams(req, "id", testWorkspaceID, "memberId", memberID)
	}
	for _, tc := range []struct {
		name      string
		end       func(t *testing.T, userID, memberID string) *testutil.Response
		wantAlive bool
	}{
		{"removed by someone else", func(t *testing.T, _, memberID string) *testutil.Response {
			return testutil.Call(t, testHandler.DeleteMember, memberRequest("DELETE", memberID, testUserID))
		}, false},
		{"made a guest", func(t *testing.T, _, memberID string) *testutil.Response {
			project := dbfx.Project(t, "Share link guest project")
			return setMemberRole(t, testWorkspaceID, memberID, UpdateMemberRequest{Role: "guest", ProjectIDs: []string{project}})
		}, false},
		{"left", func(t *testing.T, userID, memberID string) *testutil.Response {
			return testutil.Call(t, testHandler.LeaveWorkspace, memberRequest("POST", memberID, userID))
		}, true},
		{"removed themselves", func(t *testing.T, userID, memberID string) *testutil.Response {
			return testutil.Call(t, testHandler.DeleteMember, memberRequest("DELETE", memberID, userID))
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearShareLinksForTestWorkspace(t)
			link := createTestShareLink(t, testWorkspaceID, "admin", 0, 0)
			userID := createTestUserAndMember(t, "admin")
			var memberID string
			dbfx.QueryRow(t, `SELECT id FROM member WHERE workspace_id = $1 AND user_id = $2`, testWorkspaceID, userID).Scan(&memberID)

			if res := tc.end(t, userID, memberID); res.Code >= 300 {
				t.Fatalf("end membership: %d %s", res.Code, res.Body.String())
			}

			want := http.StatusNotFound
			if tc.wantAlive {
				want = http.StatusOK
			}
			joinWorkspaceByLink(t, link.Code.String, createTestUserAndMember(t, "")).Want(want)
		})
	}
}

// An admin whose create request is in flight while they are removed ends up
// with no link, not with one made just after the removal cleared them.
func TestCreateShareLink_RefusedWhenRequesterIsRemovedMeanwhile(t *testing.T) {
	clearShareLinksForTestWorkspace(t)
	ctx := t.Context()
	userID := createTestUserAndMember(t, "admin")

	removal, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer removal.Rollback(ctx)
	if _, err := removal.Exec(ctx, `DELETE FROM member WHERE workspace_id = $1 AND user_id = $2`, testWorkspaceID, userID); err != nil {
		t.Fatal(err)
	}

	result := make(chan *testutil.Response, 1)
	go func() { result <- createShareLinkForTest(t, userID, CreateShareLinkRequest{Role: "admin"}) }()
	select {
	case res := <-result:
		t.Fatalf("create did not wait for the removal: %d %s", res.Code, res.Body.String())
	case <-time.After(300 * time.Millisecond):
	}
	if err := removal.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	(<-result).Want(http.StatusForbidden)
	if n := dbfx.Count(t, `SELECT count(*) FROM workspace_share_link WHERE workspace_id = $1 AND is_active`, testWorkspaceID); n != 0 {
		t.Fatalf("%d active links after the removal, want 0", n)
	}
}

func TestJoinShareLink_ExpiredAndRevoked(t *testing.T) {
	clearShareLinksForTestWorkspace(t)

	// Expired link.
	expired := createTestShareLink(t, testWorkspaceID, "member", 0, -1)
	userID := createTestUserAndMember(t, "")

	req := newRequest("POST", "/api/share-links/join", JoinByShareLinkRequest{Code: expired.Code.String})
	req.Header.Set("X-User-ID", userID)
	w := httptest.NewRecorder()
	testHandler.JoinByShareLink(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expired join: expected 404, got %d: %s", w.Code, w.Body.String())
	}

	// Deactivate the expired link so the workspace has room for a new active one.
	if _, err := testPool.Exec(context.Background(),
		`UPDATE workspace_share_link SET is_active = false WHERE id = $1`, expired.ID); err != nil {
		t.Fatalf("deactivate expired link: %v", err)
	}

	// Revoked link.
	revoked := createTestShareLink(t, testWorkspaceID, "member", 0, 0)
	if _, err := testPool.Exec(context.Background(),
		`UPDATE workspace_share_link SET is_active = false WHERE id = $1`, revoked.ID); err != nil {
		t.Fatalf("revoke link: %v", err)
	}
	req2 := newRequest("POST", "/api/share-links/join", JoinByShareLinkRequest{Code: revoked.Code.String})
	req2.Header.Set("X-User-ID", userID)
	w2 := httptest.NewRecorder()
	testHandler.JoinByShareLink(w2, req2)
	if w2.Code != http.StatusNotFound {
		t.Fatalf("revoked join: expected 404, got %d: %s", w2.Code, w2.Body.String())
	}
}

func TestJoinShareLink_ConcurrentLastUse(t *testing.T) {
	clearShareLinksForTestWorkspace(t)

	// max_uses = 1: only one concurrent join may succeed.
	link := createTestShareLink(t, testWorkspaceID, "member", 1, 0)

	const n = 4
	results := make(chan int, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			userID := createTestUserAndMember(t, "")
			req := newRequest("POST", "/api/share-links/join", JoinByShareLinkRequest{Code: link.Code.String})
			req.Header.Set("X-User-ID", userID)
			w := httptest.NewRecorder()
			testHandler.JoinByShareLink(w, req)
			results <- w.Code
		}()
	}
	wg.Wait()
	close(results)

	ok := 0
	conflict := 0
	for code := range results {
		switch code {
		case http.StatusOK:
			ok++
		case http.StatusNotFound, http.StatusConflict:
			conflict++
		default:
			t.Fatalf("unexpected join status: %d", code)
		}
	}
	if ok != 1 {
		t.Fatalf("max_uses=1: expected exactly 1 success, got %d", ok)
	}
}

func TestJoinShareLink_DuplicateJoinDoesNotConsumeUse(t *testing.T) {
	clearShareLinksForTestWorkspace(t)

	link := createTestShareLink(t, testWorkspaceID, "member", 5, 0)
	userID := createTestUserAndMember(t, "")

	// First join succeeds.
	req := newRequest("POST", "/api/share-links/join", JoinByShareLinkRequest{Code: link.Code.String})
	req.Header.Set("X-User-ID", userID)
	w := httptest.NewRecorder()
	testHandler.JoinByShareLink(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("first join: expected 200, got %d: %s", w.Code, w.Body.String())
	}

	// Duplicate join is rejected and must NOT consume another use.
	req2 := newRequest("POST", "/api/share-links/join", JoinByShareLinkRequest{Code: link.Code.String})
	req2.Header.Set("X-User-ID", userID)
	w2 := httptest.NewRecorder()
	testHandler.JoinByShareLink(w2, req2)
	if w2.Code != http.StatusConflict {
		t.Fatalf("duplicate join: expected 409, got %d: %s", w2.Code, w2.Body.String())
	}

	var useCount int32
	if err := testPool.QueryRow(context.Background(),
		`SELECT use_count FROM workspace_share_link WHERE id = $1`, link.ID).Scan(&useCount); err != nil {
		t.Fatalf("reload use count: %v", err)
	}
	if useCount != 1 {
		t.Fatalf("duplicate join must not consume a use: expected use_count=1, got %d", useCount)
	}
}

func TestJoinShareLink_ReactivatesDeadLetterWithSameCapacityToken(t *testing.T) {
	clearShareLinksForTestWorkspace(t)
	link := createTestShareLink(t, testWorkspaceID, "member", 5, 0)
	userID := createTestUserAndMember(t, "")
	stub := &shareJoinCapacityStub{}
	useSeatCapacity(t, stub)

	queries := db.New(testPool)
	originalToken := uuid.New()
	intent, err := queries.CreateOrReactivateShareJoinCapacityIntent(context.Background(), db.CreateOrReactivateShareJoinCapacityIntentParams{
		WorkspaceID: link.WorkspaceID, OperationToken: uuidToPG(originalToken),
		ShareLinkID: link.ID, UserID: parseUUID(userID),
		NextAttemptAt: pgtype.Timestamptz{Time: time.Now(), Valid: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM seat_capacity_outbox WHERE operation_token = $1`, intent.OperationToken)
	})
	if _, err := testPool.Exec(context.Background(), `
		UPDATE seat_capacity_outbox
		SET attempt_count = 10, dead_lettered_at = now(), last_error = 'stuck'
		WHERE operation_token = $1
	`, intent.OperationToken); err != nil {
		t.Fatal(err)
	}

	req := newRequest("POST", "/api/share-links/join", JoinByShareLinkRequest{Code: link.Code.String})
	req.Header.Set("X-User-ID", userID)
	w := httptest.NewRecorder()
	testHandler.JoinByShareLink(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("join: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	tokens := stub.tokens()
	if len(tokens) != 1 || tokens[0] != originalToken {
		t.Fatalf("claim tokens=%v, want original %s", tokens, originalToken)
	}
}

func TestJoinShareLink_ConcurrentSameUserUsesOneCapacityOperation(t *testing.T) {
	clearShareLinksForTestWorkspace(t)
	link := createTestShareLink(t, testWorkspaceID, "member", 5, 0)
	userID := createTestUserAndMember(t, "")
	gate := &sync.WaitGroup{}
	gate.Add(2)
	stub := &shareJoinCapacityStub{claimGate: gate}
	useSeatCapacity(t, stub)
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `
			DELETE FROM seat_capacity_outbox
			WHERE workspace_id = $1 AND share_link_id = $2 AND user_id = $3
		`, link.WorkspaceID, link.ID, parseUUID(userID))
	})

	start := make(chan struct{})
	statuses := make(chan int, 2)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			req := newRequest("POST", "/api/share-links/join", JoinByShareLinkRequest{Code: link.Code.String})
			req.Header.Set("X-User-ID", userID)
			w := httptest.NewRecorder()
			testHandler.JoinByShareLink(w, req)
			statuses <- w.Code
		}()
	}
	close(start)
	wg.Wait()
	close(statuses)
	var successes, conflicts int
	for status := range statuses {
		switch status {
		case http.StatusOK:
			successes++
		case http.StatusConflict:
			conflicts++
		default:
			t.Fatalf("unexpected concurrent join status %d", status)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("successes=%d conflicts=%d, want 1/1", successes, conflicts)
	}
	tokens := stub.tokens()
	if len(tokens) != 2 || tokens[0] != tokens[1] {
		t.Fatalf("concurrent claim tokens=%v, want one logical operation", tokens)
	}
	var members int
	if err := testPool.QueryRow(context.Background(), `
		SELECT count(*) FROM member WHERE workspace_id = $1 AND user_id = $2
	`, link.WorkspaceID, parseUUID(userID)).Scan(&members); err != nil {
		t.Fatal(err)
	}
	if members != 1 {
		t.Fatalf("member rows=%d, want 1", members)
	}
}

// pendingInvitationForShareJoiner inserts a pending email invitation for a
// share-link join test user and returns its id. role is the invitation's own
// role, which the join must NOT propagate to the member.
func pendingInvitationForShareJoiner(t *testing.T, userID, email, role string) string {
	t.Helper()
	return dbfx.Insert(t, "workspace_invitation", testutil.Cols{
		"workspace_id":    testWorkspaceID,
		"inviter_id":      testUserID,
		"invitee_email":   email,
		"invitee_user_id": userID,
		"role":            role,
		"status":          "pending",
		"expires_at":      testutil.Raw("now() + interval '1 day'"),
	})
}

func shareJoinerEmail(t *testing.T, userID string) string {
	t.Helper()
	var email string
	if err := testPool.QueryRow(context.Background(),
		`SELECT email FROM "user" WHERE id = $1`, parseUUID(userID),
	).Scan(&email); err != nil {
		t.Fatalf("load share-join test user email: %v", err)
	}
	return email
}

func invitationStatusOf(t *testing.T, invitationID string) (string, string) {
	t.Helper()
	var status, role string
	if err := testPool.QueryRow(context.Background(),
		`SELECT status, role FROM workspace_invitation WHERE id = $1`, parseUUID(invitationID),
	).Scan(&status, &role); err != nil {
		t.Fatalf("reload invitation: %v", err)
	}
	return status, role
}

// A user invited by email who joins through the share link instead must have
// that pending invitation settled in the same transaction: otherwise the row
// keeps holding its seat reservation, keeps showing in their pending list,
// and a later Accept on it dies on the CreateMember 409. The link's role
// wins — the user chose this entry point — and the invitation row keeps its
// own role, only its status is settled.
func TestJoinShareLink_SettlesPendingInvitation(t *testing.T) {
	clearShareLinksForTestWorkspace(t)
	link := createTestShareLink(t, testWorkspaceID, "member", 5, 0)
	userID := createTestUserAndMember(t, "")
	invitationID := pendingInvitationForShareJoiner(t, userID, shareJoinerEmail(t, userID), "admin")

	req := newRequest("POST", "/api/share-links/join", JoinByShareLinkRequest{Code: link.Code.String})
	req.Header.Set("X-User-ID", userID)
	w := httptest.NewRecorder()
	testHandler.JoinByShareLink(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("join: expected 200, got %d: %s", w.Code, w.Body.String())
	}

	status, role := invitationStatusOf(t, invitationID)
	if status != "accepted" {
		t.Fatalf("invitation status = %q, want accepted", status)
	}
	if role != "admin" {
		t.Fatalf("invitation role = %q, want untouched admin", role)
	}
	var memberRole string
	if err := testPool.QueryRow(context.Background(),
		`SELECT role FROM member WHERE workspace_id = $1 AND user_id = $2`,
		parseUUID(testWorkspaceID), parseUUID(userID),
	).Scan(&memberRole); err != nil {
		t.Fatalf("load member: %v", err)
	}
	if memberRole != "member" {
		t.Fatalf("member role = %q, want the share link's member role", memberRole)
	}
}

// The settled invitation signals its conclusion on the same channel the
// accept path uses, so workspace admins refresh their pending-invitation
// list instead of holding a row that is already over.
func TestJoinShareLink_SettledInvitationPublishesAcceptedEvent(t *testing.T) {
	clearShareLinksForTestWorkspace(t)
	link := createTestShareLink(t, testWorkspaceID, "member", 5, 0)
	userID := createTestUserAndMember(t, "")
	invitationID := pendingInvitationForShareJoiner(t, userID, shareJoinerEmail(t, userID), "member")

	gotEvent := make(chan map[string]any, 1)
	testHandler.Bus.Subscribe(protocol.EventInvitationAccepted, func(e events.Event) {
		if payload, ok := e.Payload.(map[string]any); ok {
			select {
			case gotEvent <- payload:
			default:
			}
		}
	})

	req := newRequest("POST", "/api/share-links/join", JoinByShareLinkRequest{Code: link.Code.String})
	req.Header.Set("X-User-ID", userID)
	w := httptest.NewRecorder()
	testHandler.JoinByShareLink(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("join: expected 200, got %d: %s", w.Code, w.Body.String())
	}

	var payload map[string]any
	select {
	case payload = <-gotEvent:
	default:
		t.Fatalf("no invitation:accepted event published for the settled invitation")
	}
	if payload["invitation_id"] != invitationID {
		t.Fatalf("event invitation_id = %v, want %s", payload["invitation_id"], invitationID)
	}
}

// In managed capacity mode the settled invitation was holding a seat
// reservation keyed by the invitation id; the join's own confirmed claim now
// covers the seat, so the reservation must be released — otherwise the same
// user holds a member seat and an invitation reservation at once.
func TestJoinShareLink_SettledInvitationReleasesSeatReservation(t *testing.T) {
	clearShareLinksForTestWorkspace(t)
	link := createTestShareLink(t, testWorkspaceID, "member", 5, 0)
	userID := createTestUserAndMember(t, "")
	email := shareJoinerEmail(t, userID)
	invitationUUID := parseUUID(pendingInvitationForShareJoiner(t, userID, email, "member"))

	stub := &shareJoinCapacityStub{}
	useSeatCapacity(t, stub)
	// Pre-create the reservation intent the way CreateInvitation does.
	queries := db.New(testPool)
	if _, err := queries.UpsertSeatCapacityIntent(context.Background(), db.UpsertSeatCapacityIntentParams{
		WorkspaceID:    link.WorkspaceID,
		OperationToken: invitationUUID,
		Action:         seatcapacity.ActionReserveInvitation,
		NextAttemptAt:  pgtype.Timestamptz{Time: time.Now(), Valid: true},
		SubjectID:      invitationUUID,
		InvitationID:   invitationUUID,
		ExpiresAt:      pgtype.Timestamptz{Time: time.Now().Add(24 * time.Hour), Valid: true},
	}); err != nil {
		t.Fatalf("seed invitation reservation intent: %v", err)
	}

	req := newRequest("POST", "/api/share-links/join", JoinByShareLinkRequest{Code: link.Code.String})
	req.Header.Set("X-User-ID", userID)
	w := httptest.NewRecorder()
	testHandler.JoinByShareLink(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("join: expected 200, got %d: %s", w.Code, w.Body.String())
	}

	released := stub.releases()
	if len(released) != 1 || released[0] != uuid.UUID(invitationUUID.Bytes) {
		t.Fatalf("release calls = %v, want the invitation reservation %s", released, invitationUUID)
	}
	var intents int
	if err := testPool.QueryRow(context.Background(),
		`SELECT count(*) FROM seat_capacity_outbox WHERE operation_token = $1`, invitationUUID,
	).Scan(&intents); err != nil {
		t.Fatal(err)
	}
	if intents != 0 {
		t.Fatalf("seat_capacity_outbox rows for the invitation = %d, want 0 after release", intents)
	}
	if status, _ := invitationStatusOf(t, invitationUUID.String()); status != "accepted" {
		t.Fatalf("invitation status = %q, want accepted", status)
	}
}

// Unmanaged capacity keeps no durable reservation for an invitation, so the
// settle must still succeed end to end and leave nothing stranded in the
// outbox.
func TestJoinShareLink_SettlesPendingInvitationUnmanagedCapacity(t *testing.T) {
	clearShareLinksForTestWorkspace(t)
	link := createTestShareLink(t, testWorkspaceID, "member", 5, 0)
	userID := createTestUserAndMember(t, "")
	invitationUUID := parseUUID(pendingInvitationForShareJoiner(t, userID, shareJoinerEmail(t, userID), "member"))

	unmanaged := seatcapacity.Decision{Managed: false, Allowed: false}
	stub := &shareJoinCapacityStub{claimDecision: &unmanaged, releaseDecision: &unmanaged}
	useSeatCapacity(t, stub)

	req := newRequest("POST", "/api/share-links/join", JoinByShareLinkRequest{Code: link.Code.String})
	req.Header.Set("X-User-ID", userID)
	w := httptest.NewRecorder()
	testHandler.JoinByShareLink(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("join: expected 200, got %d: %s", w.Code, w.Body.String())
	}

	if status, _ := invitationStatusOf(t, invitationUUID.String()); status != "accepted" {
		t.Fatalf("invitation status = %q, want accepted", status)
	}
	var intents int
	if err := testPool.QueryRow(context.Background(),
		`SELECT count(*) FROM seat_capacity_outbox WHERE operation_token = $1`, invitationUUID,
	).Scan(&intents); err != nil {
		t.Fatal(err)
	}
	if intents != 0 {
		t.Fatalf("seat_capacity_outbox rows for the invitation = %d, want 0", intents)
	}
}

// A share-link join for a user without a pending invitation proceeds as
// before — the settle lookup misses and changes nothing.
func TestJoinShareLink_NoPendingInvitationJoinsNormally(t *testing.T) {
	clearShareLinksForTestWorkspace(t)
	link := createTestShareLink(t, testWorkspaceID, "admin", 5, 0)
	userID := createTestUserAndMember(t, "")

	req := newRequest("POST", "/api/share-links/join", JoinByShareLinkRequest{Code: link.Code.String})
	req.Header.Set("X-User-ID", userID)
	w := httptest.NewRecorder()
	testHandler.JoinByShareLink(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("join: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var members int
	if err := testPool.QueryRow(context.Background(),
		`SELECT count(*) FROM member WHERE workspace_id = $1 AND user_id = $2`,
		parseUUID(testWorkspaceID), parseUUID(userID),
	).Scan(&members); err != nil {
		t.Fatal(err)
	}
	if members != 1 {
		t.Fatalf("member rows=%d, want 1", members)
	}
}

func TestGetShareLinkInfo_PublicResponseSlim(t *testing.T) {
	clearShareLinksForTestWorkspace(t)
	link := createTestShareLink(t, testWorkspaceID, "admin", 0, 0)

	req := newRequest("GET", "/api/share-links/"+link.Code.String, nil)
	req = withURLParam(req, "code", link.Code.String)
	w := httptest.NewRecorder()
	testHandler.GetShareLinkInfo(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("public preview: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var raw map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
		t.Fatalf("parse preview: %v", err)
	}
	if _, ok := raw["creator_email"]; ok {
		t.Fatal("public preview must not expose the inviter's email")
	}
	if _, ok := raw["workspace_id"]; ok {
		t.Fatal("public preview must not expose the internal workspace id")
	}
	if _, ok := raw["code"]; ok {
		t.Fatal("public preview must not expose the invite code")
	}
}

func TestShareLink_CrossWorkspaceDenied(t *testing.T) {
	clearShareLinksForTestWorkspace(t)

	// A user who is a member of another workspace must not list/create links
	// in the test workspace. Create a member in a throwaway workspace.
	ctx := context.Background()
	var otherWS string
	if err := testPool.QueryRow(ctx,
		`INSERT INTO workspace (name, slug) VALUES ($1, $2) RETURNING id`,
		"ShareLink Other", fmt.Sprintf("sharelink-other-%d", testSeq.Add(1)),
	).Scan(&otherWS); err != nil {
		t.Fatalf("create other workspace: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), testutil.DeleteWorkspaceByID, parseUUID(otherWS))
	})

	otherUser := createTestUserAndMember(t, "")
	if _, err := testPool.Exec(ctx,
		`INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, 'owner')`,
		parseUUID(otherWS), parseUUID(otherUser),
	); err != nil {
		t.Fatalf("add owner to other workspace: %v", err)
	}

	r := chi.NewRouter()
	r.Route("/api/workspaces/{id}", func(r chi.Router) {
		r.Use(middleware.RequireWorkspaceRoleFromURL(testHandler.Queries, "id", "owner", "admin"))
		r.Post("/share-links", testHandler.CreateShareLink)
	})

	// otherUser is not a member of the test workspace -> must be denied.
	req := newRequest("POST", "/api/workspaces/"+testWorkspaceID+"/share-links", CreateShareLinkRequest{Role: "member"})
	req.Header.Set("X-User-ID", otherUser)
	req = withURLParam(req, "id", testWorkspaceID)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden && w.Code != http.StatusNotFound {
		t.Fatalf("cross-workspace create: expected 403 or 404, got %d: %s", w.Code, w.Body.String())
	}
}

func TestCreateShareLink_ConcurrentCreatesSingleActive(t *testing.T) {
	clearShareLinksForTestWorkspace(t)

	// Concurrent creates on the same workspace: the partial unique index
	// (workspace_id WHERE is_active) serializes them so that at most one active
	// link exists at any time — later creates deactivate the earlier one rather
	// than both succeeding. Assert the invariant: exactly one active row.
	const n = 3
	results := make(chan int, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := newRequest("POST", "/api/workspaces/"+testWorkspaceID+"/share-links", CreateShareLinkRequest{Role: "member"})
			req = withURLParam(req, "id", testWorkspaceID)
			w := httptest.NewRecorder()
			testHandler.CreateShareLink(w, req)
			results <- w.Code
		}()
	}
	wg.Wait()
	close(results)

	for code := range results {
		if code != http.StatusCreated && code != http.StatusConflict && code != http.StatusInternalServerError {
			t.Fatalf("unexpected create status: %d", code)
		}
	}

	var active int
	if err := testPool.QueryRow(context.Background(),
		`SELECT count(*) FROM workspace_share_link WHERE workspace_id = $1 AND is_active = true`,
		parseUUID(testWorkspaceID),
	).Scan(&active); err != nil {
		t.Fatalf("count active links: %v", err)
	}
	if active != 1 {
		t.Fatalf("concurrent creates: expected exactly 1 active link, got %d", active)
	}
}
