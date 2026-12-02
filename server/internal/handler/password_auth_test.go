package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/auth"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// passwordAuthHandler returns a handler with local password auth enabled
// without mutating the shared test handler other suites read.
func passwordAuthHandler() *Handler {
	h := *testHandler
	h.cfg.PasswordAuthEnabled = true
	return &h
}

func createUserWithPassword(t *testing.T, password string) db.User {
	t.Helper()
	seq := testSeq.Add(1)
	email := fmt.Sprintf("password-test-%d@multica.ai", seq)
	hash, err := auth.HashPassword(password)
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	user, err := testHandler.Queries.CreateUserWithPassword(context.Background(), db.CreateUserWithPasswordParams{
		ID:           uuidToPG(uuid.New()),
		Name:         fmt.Sprintf("password-test-%d", seq),
		Email:        email,
		PasswordHash: pgtype.Text{String: hash, Valid: true},
	})
	if err != nil {
		t.Fatalf("create user with password: %v", err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = testPool.Exec(ctx, `DELETE FROM member WHERE user_id = $1`, user.ID)
		_, _ = testPool.Exec(ctx, `DELETE FROM password_login_lockout WHERE email = $1`, user.Email)
		_, _ = testPool.Exec(ctx, `DELETE FROM "user" WHERE id = $1`, user.ID)
	})
	return user
}

func createUserWithoutPassword(t *testing.T) db.User {
	t.Helper()
	seq := testSeq.Add(1)
	user, err := testHandler.Queries.CreateUser(context.Background(), db.CreateUserParams{
		Name:      fmt.Sprintf("no-password-test-%d", seq),
		Email:     fmt.Sprintf("no-password-test-%d@multica.ai", seq),
		AvatarUrl: pgtype.Text{},
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = testPool.Exec(ctx, `DELETE FROM member WHERE user_id = $1`, user.ID)
		_, _ = testPool.Exec(ctx, `DELETE FROM password_login_lockout WHERE email = $1`, user.Email)
		_, _ = testPool.Exec(ctx, `DELETE FROM "user" WHERE id = $1`, user.ID)
	})
	return user
}

func TestSetupInstance_RejectsExistingInstance(t *testing.T) {
	// The shared test database already has users, so setup must be closed.
	h := passwordAuthHandler()
	req := newRequest("POST", "/auth/setup", SetupRequest{
		Email:    fmt.Sprintf("setup-%d@multica.ai", testSeq.Add(1)),
		Password: "setup-password",
	})
	w := httptest.NewRecorder()
	h.SetupInstance(w, req)
	if w.Code != http.StatusConflict {
		t.Fatalf("setup on an initialized instance: expected 409, got %d: %s", w.Code, w.Body.String())
	}
}

func TestSetupInstance_RejectsInvalidInput(t *testing.T) {
	h := passwordAuthHandler()

	weak := newRequest("POST", "/auth/setup", SetupRequest{
		Email:    fmt.Sprintf("setup-weak-%d@multica.ai", testSeq.Add(1)),
		Password: "short",
	})
	w := httptest.NewRecorder()
	h.SetupInstance(w, weak)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("weak password: expected 400, got %d: %s", w.Code, w.Body.String())
	}

	disabled := *testHandler
	disabledReq := newRequest("POST", "/auth/setup", SetupRequest{
		Email:    fmt.Sprintf("setup-disabled-%d@multica.ai", testSeq.Add(1)),
		Password: "valid-password",
	})
	w = httptest.NewRecorder()
	disabled.SetupInstance(w, disabledReq)
	if w.Code != http.StatusNotFound {
		t.Fatalf("disabled password auth: expected 404, got %d: %s", w.Code, w.Body.String())
	}
}

func TestPasswordLogin(t *testing.T) {
	h := passwordAuthHandler()
	user := createUserWithPassword(t, "correct-password")

	req := newRequest("POST", "/auth/password/login", PasswordLoginRequest{
		Email:    user.Email,
		Password: "correct-password",
	})
	w := httptest.NewRecorder()
	h.PasswordLogin(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("login: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp LoginResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode login response: %v", err)
	}
	if resp.Token == "" || resp.User.ID != uuidToString(user.ID) {
		t.Fatalf("unexpected login response: token=%q user=%q", resp.Token, resp.User.ID)
	}
	if !resp.User.HasPassword {
		t.Fatal("login response must report has_password=true")
	}

	wrong := newRequest("POST", "/auth/password/login", PasswordLoginRequest{
		Email:    user.Email,
		Password: "wrong-password",
	})
	w = httptest.NewRecorder()
	h.PasswordLogin(w, wrong)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password: expected 401, got %d: %s", w.Code, w.Body.String())
	}

	unknown := newRequest("POST", "/auth/password/login", PasswordLoginRequest{
		Email:    "nobody-" + user.Email,
		Password: "whatever",
	})
	w = httptest.NewRecorder()
	h.PasswordLogin(w, unknown)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unknown email: expected 401, got %d: %s", w.Code, w.Body.String())
	}
}

func TestPasswordLogin_AccountWithoutPassword(t *testing.T) {
	h := passwordAuthHandler()
	user := createUserWithoutPassword(t)

	req := newRequest("POST", "/auth/password/login", PasswordLoginRequest{
		Email:    user.Email,
		Password: "any-password",
	})
	w := httptest.NewRecorder()
	h.PasswordLogin(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("account without password: expected 401, got %d: %s", w.Code, w.Body.String())
	}
}

func TestPasswordLogin_Disabled(t *testing.T) {
	h := *testHandler
	req := newRequest("POST", "/auth/password/login", PasswordLoginRequest{
		Email:    "someone@example.com",
		Password: "any-password",
	})
	w := httptest.NewRecorder()
	h.PasswordLogin(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("disabled: expected 404, got %d: %s", w.Code, w.Body.String())
	}
}

func TestPasswordLogin_Lockout(t *testing.T) {
	h := passwordAuthHandler()
	user := createUserWithPassword(t, "correct-password")
	t.Cleanup(func() {
		_ = h.Queries.ResetPasswordLoginLockout(context.Background(), user.Email)
	})

	for i := 0; i < defaultPasswordLoginLockoutThreshold; i++ {
		req := newRequest("POST", "/auth/password/login", PasswordLoginRequest{
			Email:    user.Email,
			Password: "wrong-password",
		})
		w := httptest.NewRecorder()
		h.PasswordLogin(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: expected 401, got %d: %s", i+1, w.Code, w.Body.String())
		}
	}

	req := newRequest("POST", "/auth/password/login", PasswordLoginRequest{
		Email:    user.Email,
		Password: "correct-password",
	})
	w := httptest.NewRecorder()
	h.PasswordLogin(w, req)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("locked email: expected 429, got %d: %s", w.Code, w.Body.String())
	}
	if w.Header().Get("Retry-After") == "" {
		t.Fatal("locked email response must set Retry-After")
	}
}

func TestSetMyPassword(t *testing.T) {
	h := passwordAuthHandler()
	user := createUserWithoutPassword(t)

	req := newRequest("PATCH", "/api/me/password", SetPasswordRequest{Password: "first-password"})
	req.Header.Set("X-User-ID", uuidToString(user.ID))
	w := httptest.NewRecorder()
	h.SetMyPassword(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("set first password: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp UserResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode user: %v", err)
	}
	if !resp.HasPassword {
		t.Fatal("set password response must report has_password=true")
	}

	loaded, err := h.Queries.GetUser(context.Background(), user.ID)
	if err != nil {
		t.Fatalf("load user: %v", err)
	}
	if !loaded.PasswordHash.Valid || !auth.VerifyPassword(loaded.PasswordHash.String, "first-password") {
		t.Fatal("stored hash does not verify the new password")
	}

	wrongCurrent := newRequest("PATCH", "/api/me/password", SetPasswordRequest{
		CurrentPassword: "wrong-current",
		Password:        "second-password",
	})
	wrongCurrent.Header.Set("X-User-ID", uuidToString(user.ID))
	w = httptest.NewRecorder()
	h.SetMyPassword(w, wrongCurrent)
	if w.Code != http.StatusForbidden {
		t.Fatalf("wrong current password: expected 403, got %d: %s", w.Code, w.Body.String())
	}

	correctCurrent := newRequest("PATCH", "/api/me/password", SetPasswordRequest{
		CurrentPassword: "first-password",
		Password:        "second-password",
	})
	correctCurrent.Header.Set("X-User-ID", uuidToString(user.ID))
	w = httptest.NewRecorder()
	h.SetMyPassword(w, correctCurrent)
	if w.Code != http.StatusOK {
		t.Fatalf("rotate password: expected 200, got %d: %s", w.Code, w.Body.String())
	}
}

func TestRegisterViaShareLink(t *testing.T) {
	clearShareLinksForTestWorkspace(t)
	link := createTestShareLink(t, testWorkspaceID, "member", 5, 0)
	h := passwordAuthHandler()

	email := fmt.Sprintf("password-register-%d@multica.ai", testSeq.Add(1))
	req := newRequest("POST", "/api/share-links/register", RegisterViaShareLinkRequest{
		Code:     link.Code,
		Email:    email,
		Name:     "Registered User",
		Password: "register-password",
	})
	w := httptest.NewRecorder()
	h.RegisterViaShareLink(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("register: expected 200, got %d: %s", w.Code, w.Body.String())
	}

	var resp struct {
		Token         string       `json:"token"`
		User          UserResponse `json:"user"`
		WorkspaceSlug string       `json:"workspace_slug"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode register response: %v", err)
	}
	if resp.Token == "" || resp.User.Email != email || !resp.User.HasPassword {
		t.Fatalf("unexpected register response: %+v", resp)
	}
	userID := parseUUID(resp.User.ID)
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = testPool.Exec(ctx, `DELETE FROM member WHERE user_id = $1`, userID)
		_, _ = testPool.Exec(ctx, `DELETE FROM password_login_lockout WHERE email = $1`, email)
		_, _ = testPool.Exec(ctx, `DELETE FROM "user" WHERE id = $1`, userID)
	})

	created, err := h.Queries.GetUser(context.Background(), userID)
	if err != nil {
		t.Fatalf("load registered user: %v", err)
	}
	if !created.PasswordHash.Valid || !auth.VerifyPassword(created.PasswordHash.String, "register-password") {
		t.Fatal("registered user does not have a verifiable password hash")
	}
	var memberCount int
	if err := testPool.QueryRow(context.Background(),
		`SELECT count(*) FROM member WHERE user_id = $1 AND workspace_id = $2`,
		userID, parseUUID(testWorkspaceID)).Scan(&memberCount); err != nil {
		t.Fatalf("count membership: %v", err)
	}
	if memberCount != 1 {
		t.Fatalf("registered user must join the workspace, got %d memberships", memberCount)
	}
}

func TestRegisterViaShareLink_RejectsExistingAccount(t *testing.T) {
	clearShareLinksForTestWorkspace(t)
	link := createTestShareLink(t, testWorkspaceID, "member", 5, 0)
	h := passwordAuthHandler()
	existing := createUserWithPassword(t, "existing-password")

	req := newRequest("POST", "/api/share-links/register", RegisterViaShareLinkRequest{
		Code:     link.Code,
		Email:    existing.Email,
		Password: "attacker-password",
	})
	w := httptest.NewRecorder()
	h.RegisterViaShareLink(w, req)
	if w.Code != http.StatusConflict {
		t.Fatalf("existing account: expected 409, got %d: %s", w.Code, w.Body.String())
	}
}

func TestRegisterViaShareLink_RejectsInvalidInput(t *testing.T) {
	clearShareLinksForTestWorkspace(t)
	link := createTestShareLink(t, testWorkspaceID, "member", 5, 0)
	h := passwordAuthHandler()

	weak := newRequest("POST", "/api/share-links/register", RegisterViaShareLinkRequest{
		Code:     link.Code,
		Email:    fmt.Sprintf("weak-%d@multica.ai", testSeq.Add(1)),
		Password: "short",
	})
	w := httptest.NewRecorder()
	h.RegisterViaShareLink(w, weak)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("weak password: expected 400, got %d: %s", w.Code, w.Body.String())
	}

	invalidCode := newRequest("POST", "/api/share-links/register", RegisterViaShareLinkRequest{
		Code:     "missing-code",
		Email:    fmt.Sprintf("invalid-code-%d@multica.ai", testSeq.Add(1)),
		Password: "valid-password",
	})
	w = httptest.NewRecorder()
	h.RegisterViaShareLink(w, invalidCode)
	if w.Code != http.StatusNotFound {
		t.Fatalf("invalid code: expected 404, got %d: %s", w.Code, w.Body.String())
	}

	disabled := *testHandler
	disabledReq := newRequest("POST", "/api/share-links/register", RegisterViaShareLinkRequest{
		Code:     link.Code,
		Email:    fmt.Sprintf("disabled-%d@multica.ai", testSeq.Add(1)),
		Password: "valid-password",
	})
	w = httptest.NewRecorder()
	disabled.RegisterViaShareLink(w, disabledReq)
	if w.Code != http.StatusNotFound {
		t.Fatalf("disabled password auth: expected 404, got %d: %s", w.Code, w.Body.String())
	}
}
