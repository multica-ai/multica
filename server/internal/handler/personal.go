package handler

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/auth"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// PersonalAccess hands an OS user's session to their browser without
// publishing the launcher key or putting a reusable JWT in browser history.
type PersonalAccess struct {
	h       *Handler
	key     string
	mu      sync.Mutex
	ticket  string
	token   string
	expires time.Time
}

func NewPersonalAccess(h *Handler, key string) *PersonalAccess {
	return &PersonalAccess{h: h, key: key}
}

func personalKeyMatches(key string, r *http.Request) bool {
	return len(key) >= 32 && r.Header.Get("Origin") == "" &&
		subtle.ConstantTimeCompare([]byte(key), []byte(r.Header.Get("X-Personal-Key"))) == 1
}

func (h *Handler) NativeDaemonCredential(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !personalKeyMatches(os.Getenv("MULTICA_PERSONAL_KEY"), r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	raw, err := auth.GenerateDaemonToken()
	if err == nil {
		_, err = h.Queries.CreateDaemonToken(r.Context(), db.CreateDaemonTokenParams{
			TokenHash: auth.HashToken(raw), DaemonID: "mac-native-local",
			WorkspaceID: parseUUID(chi.URLParam(r, "id")), OwnerID: parseUUID(requestUserID(r)),
			ExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(30 * 24 * time.Hour), Valid: true},
		})
	}
	if err != nil {
		http.Error(w, "cannot initialize native daemon", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"token": raw})
}

func (p *PersonalAccess) Session(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !personalKeyMatches(p.key, r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	user, _, err := p.h.findOrCreateUser(r.Context(), "owner@personal.invalid")
	if err != nil {
		http.Error(w, "cannot initialize local owner", http.StatusInternalServerError)
		return
	}
	token, err := p.h.issueJWT(user)
	if err != nil {
		http.Error(w, "cannot initialize local session", http.StatusInternalServerError)
		return
	}
	var nonce [32]byte
	rand.Read(nonce[:])
	p.ticket, p.token, p.expires = hex.EncodeToString(nonce[:]), token, time.Now().Add(time.Minute)
	writeJSON(w, http.StatusOK, map[string]string{"ticket": p.ticket, "token": token})
}

func (p *PersonalAccess) Open(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var input struct{ Ticket string }
	if origin := r.Header.Get("Origin"); origin == "" || origin != os.Getenv("FRONTEND_ORIGIN") ||
		json.NewDecoder(http.MaxBytesReader(w, r.Body, 512)).Decode(&input) != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ticket == "" || !time.Now().Before(p.expires) ||
		subtle.ConstantTimeCompare([]byte(input.Ticket), []byte(p.ticket)) != 1 {
		http.Error(w, "invalid or expired ticket", http.StatusForbidden)
		return
	}
	if err := auth.SetAuthCookies(w, p.token); err != nil {
		http.Error(w, "cannot initialize browser session", http.StatusInternalServerError)
		return
	}
	p.ticket, p.token = "", ""
	w.WriteHeader(http.StatusNoContent)
}
