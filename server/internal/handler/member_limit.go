package handler

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/entitlement"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Member and guest limits (MUL-9488, MUL-10513).
//
// Cloud caps the members of a workspace through the "members" gate and its
// guests through the "guest_count" gate. A member and a guest each take a
// slot of their own kind only: a guest never counts against the member
// limit, nor a member against the guest limit. Every path that adds one
// checks the gate of its kind:
//
//   - Creating an invitation or joining by share link counts members (or
//     guests) plus live pending invitations of that kind, because each
//     pending invitation already holds a slot it can still turn into a
//     member or guest.
//   - Accepting an invitation counts members (or guests) only: its own
//     invitation is the slot it holds.
//   - Promoting a guest takes a member slot; making a member a guest takes a
//     guest slot. Removing either, or the slot a role change gives up, is
//     never checked, so a workspace already over a limit keeps everyone.
//
// Paid plans get the members gate off and keep using purchased seats
// (seat_capacity.go). Off skips the check without reading anything, which is
// also the self-hosted behavior.
//
// A path checks twice. Before its side effects (Cloud seat calls, rate-limit
// budgets) it counts without a lock, so a full workspace is refused early,
// and re-reads Cloud's policy before refusing. Inside the transaction that
// writes the member or invitation it takes the workspace's admission lock
// first, before any row lock, and counts again; that second count is the one
// that holds when two admissions race for the last slot.

const (
	memberLimitReachedCode = "member_limit_reached"
	guestLimitReachedCode  = "guest_limit_reached"
)

var (
	errMemberLimitReached = errors.New("workspace has reached its member limit")
	errGuestLimitReached  = errors.New("workspace has reached its guest limit")
)

// guestRole takes no member slot (MUL-9420).
const guestRole = "guest"

func roleTakesMemberSlot(role string) bool { return role != guestRole }

// memberLimit is one admission's headcount decision: the members gate for a
// member, the guest_count gate for a guest. It is read before the admission's
// transaction so no Cloud call runs while the admission lock is held. The
// zero value admits everything.
type memberLimit struct {
	overages    service.EntitlementOverages
	workspaceID pgtype.UUID
	gate        entitlement.GateName
	// reserved is set when the member or guest takes the slot its own
	// pending invitation already holds.
	reserved bool
	decision entitlement.Decision
}

// limitGateForRole is the gate whose slot a new member of role takes.
func limitGateForRole(role string) entitlement.GateName {
	if roleTakesMemberSlot(role) {
		return entitlement.GateMembers
	}
	return entitlement.GateGuestCount
}

// memberLimitFor reads the gate of role's kind for one admission and refuses
// it early when it is enforced and already over the limit. A refusal is
// recorded and returned as errMemberLimitReached or errGuestLimitReached.
func (h *Handler) memberLimitFor(ctx context.Context, workspaceID pgtype.UUID, role string, reserved bool) (memberLimit, error) {
	m := h.memberLimitPolicy(ctx, workspaceID, role)
	m.reserved = reserved
	if !m.active() || m.decision.Gate.Action != entitlement.ActionEnforce {
		return m, nil
	}
	slots, err := h.Queries.CountWorkspaceMemberSlots(ctx, workspaceID)
	if err != nil {
		return m, err
	}
	if !m.exceeds(slots) {
		return m, nil
	}
	// About to refuse: re-read the policy so a workspace that has just
	// upgraded is not refused on a policy cached before the upgrade.
	if refresher, ok := h.Entitlements.(entitlement.Refresher); ok {
		m.decision = refresher.RefreshGate(ctx, uuid.UUID(workspaceID.Bytes), m.gate)
		if !m.active() || m.decision.Gate.Action != entitlement.ActionEnforce || !m.exceeds(slots) {
			return m, nil
		}
	}
	m.overLimit(slots).record(ctx)
	return m, m.reachedErr()
}

func (h *Handler) memberLimitPolicy(ctx context.Context, workspaceID pgtype.UUID, role string) memberLimit {
	m := memberLimit{
		overages:    service.EntitlementOverages{Queries: h.Queries},
		workspaceID: workspaceID,
		gate:        limitGateForRole(role),
		decision:    entitlement.Decision{Gate: entitlement.Gate{Action: entitlement.ActionOff}},
	}
	if h.Entitlements != nil && workspaceID.Valid {
		m.decision = h.Entitlements.Gate(ctx, uuid.UUID(workspaceID.Bytes), m.gate)
	}
	return m
}

func (m memberLimit) reachedErr() error {
	if m.gate == entitlement.GateGuestCount {
		return errGuestLimitReached
	}
	return errMemberLimitReached
}

func (m memberLimit) active() bool {
	action := m.decision.Gate.Action
	return (action == entitlement.ActionObserve || action == entitlement.ActionEnforce) &&
		m.decision.Gate.Limit != nil
}

func (m memberLimit) limit() int64 { return int64(*m.decision.Gate.Limit) }

// held is the slots of this admission's kind already taken: by members (or
// guests), and by live pending invitations of that kind.
func (m memberLimit) held(slots db.CountWorkspaceMemberSlotsRow) (current, pending int64) {
	if m.gate == entitlement.GateGuestCount {
		return slots.Guests, slots.PendingGuestInvitations
	}
	return slots.Members, slots.PendingInvitations
}

// attempted is the slot count once this admission is made, counting itself.
func (m memberLimit) attempted(slots db.CountWorkspaceMemberSlotsRow) int64 {
	current, pending := m.held(slots)
	if m.reserved {
		return current + 1
	}
	return current + pending + 1
}

func (m memberLimit) exceeds(slots db.CountWorkspaceMemberSlotsRow) bool {
	return m.attempted(slots) > m.limit()
}

// lock serializes the workspace's member and guest admissions until tx ends.
// Take it first in the transaction, before any other lock, so every admission
// path acquires its locks in the same order.
func (m memberLimit) lock(ctx context.Context, q *db.Queries) error {
	if !m.active() {
		return nil
	}
	return q.LockWorkspaceMemberAdmission(ctx, m.workspaceID)
}

// admit counts under the lock taken by lock. Within the limit it returns
// nothing to record. Over it, observe admits and enforce returns
// errMemberLimitReached or errGuestLimitReached; either way the returned
// admission records the attempt once the transaction has ended.
func (m memberLimit) admit(ctx context.Context, q *db.Queries) (memberLimitAdmission, error) {
	if !m.active() {
		return memberLimitAdmission{}, nil
	}
	slots, err := q.CountWorkspaceMemberSlots(ctx, m.workspaceID)
	if err != nil {
		return memberLimitAdmission{}, err
	}
	if !m.exceeds(slots) {
		return memberLimitAdmission{}, nil
	}
	admission := m.overLimit(slots)
	if m.decision.Gate.Action == entitlement.ActionEnforce {
		return admission, m.reachedErr()
	}
	return admission, nil
}

func (m memberLimit) overLimit(slots db.CountWorkspaceMemberSlotsRow) memberLimitAdmission {
	start, end := memberLimitPeriod(time.Now())
	return memberLimitAdmission{overages: m.overages, attempt: &service.LimitExceededAttempt{
		WorkspaceID:    m.workspaceID,
		Gate:           m.gate,
		Action:         m.decision.Gate.Action,
		PeriodStart:    start,
		PeriodEnd:      end,
		Limit:          m.limit(),
		AttemptedUsage: m.attempted(slots),
	}}
}

// memberLimitPeriod groups member- and guest-limit attempts by UTC calendar
// month. Neither gate has a period; the month only buckets the over-limit records,
// so rollout reach reads the same way as the monthly autopilot quota.
func memberLimitPeriod(now time.Time) (time.Time, time.Time) {
	now = now.UTC()
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	return start, start.AddDate(0, 1, 0)
}

// memberLimitAdmission is an over-limit attempt waiting to be recorded.
type memberLimitAdmission struct {
	overages service.EntitlementOverages
	attempt  *service.LimitExceededAttempt
}

// record stores the attempt, if any. Call it after the transaction has
// ended: committed for an observed admission, rolled back for a refusal.
// Recording is best-effort and never changes the outcome.
func (a memberLimitAdmission) record(ctx context.Context) {
	if a.attempt != nil {
		a.overages.Record(ctx, *a.attempt)
	}
}

func writeMemberLimitReached(w http.ResponseWriter) {
	writeErrorCode(w, http.StatusForbidden, memberLimitReachedCode,
		"This workspace has reached its plan's member limit. Upgrade the plan to add more members.")
}

func writeGuestLimitReached(w http.ResponseWriter) {
	writeErrorCode(w, http.StatusForbidden, guestLimitReachedCode,
		"This workspace has reached its plan's guest limit. Remove a guest or revoke a pending guest invitation to add another.")
}

// isLimitReached reports whether err refuses an admission over the member or
// guest limit.
func isLimitReached(err error) bool {
	return errors.Is(err, errMemberLimitReached) || errors.Is(err, errGuestLimitReached)
}

// writeLimitReached writes the refusal for err when it is a member or guest
// limit refusal, and reports whether it did.
func writeLimitReached(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, errMemberLimitReached):
		writeMemberLimitReached(w)
	case errors.Is(err, errGuestLimitReached):
		writeGuestLimitReached(w)
	default:
		return false
	}
	return true
}

// MemberLimitResponse is the member limit as clients render it. action is off
// when no limit applies, including self-hosted deployments; limit, members and
// pending_invitations are present only while a limit applies. Guests are not
// counted.
type MemberLimitResponse struct {
	Action             string `json:"action"`
	Limit              *int64 `json:"limit,omitempty"`
	Members            *int64 `json:"members,omitempty"`
	PendingInvitations *int64 `json:"pending_invitations,omitempty"`
}

// GuestLimitResponse is the guest limit as clients render it, shaped like
// MemberLimitResponse: limit, guests and pending_invitations (guest
// invitations only) are present only while a limit applies.
type GuestLimitResponse struct {
	Action             string `json:"action"`
	Limit              *int64 `json:"limit,omitempty"`
	Guests             *int64 `json:"guests,omitempty"`
	PendingInvitations *int64 `json:"pending_invitations,omitempty"`
}

// GetMemberLimit — GET /api/workspaces/{id}/member-limit
//
// Member-readable, like the member and invitation lists it counts. Clients
// use it to show the limit before an invitation is refused; the server checks
// every admission regardless.
func (h *Handler) GetMemberLimit(w http.ResponseWriter, r *http.Request) {
	m, slots, ok := h.readMemberLimit(w, r, entitlement.GateMembers)
	if !ok {
		return
	}
	resp := MemberLimitResponse{Action: string(m.decision.Gate.Action)}
	if m.active() {
		limit := m.limit()
		resp.Limit, resp.Members, resp.PendingInvitations = &limit, &slots.Members, &slots.PendingInvitations
	}
	writeJSON(w, http.StatusOK, resp)
}

// GetGuestLimit — GET /api/workspaces/{id}/guest-limit
//
// The guest_count counterpart of GetMemberLimit.
func (h *Handler) GetGuestLimit(w http.ResponseWriter, r *http.Request) {
	m, slots, ok := h.readMemberLimit(w, r, entitlement.GateGuestCount)
	if !ok {
		return
	}
	resp := GuestLimitResponse{Action: string(m.decision.Gate.Action)}
	if m.active() {
		limit := m.limit()
		resp.Limit, resp.Guests, resp.PendingInvitations = &limit, &slots.Guests, &slots.PendingGuestInvitations
	}
	writeJSON(w, http.StatusOK, resp)
}

// readMemberLimit reads gate and, while it applies, the slots it counts, for
// a member of the workspace in the URL. A gate that does not apply reads as
// off.
func (h *Handler) readMemberLimit(w http.ResponseWriter, r *http.Request, gate entitlement.GateName) (memberLimit, db.CountWorkspaceMemberSlotsRow, bool) {
	var slots db.CountWorkspaceMemberSlotsRow
	wsID := workspaceIDFromURL(r, "id")
	if _, ok := h.requireWorkspaceMember(w, r, wsID, "workspace not found"); !ok {
		return memberLimit{}, slots, false
	}
	workspaceID, ok := parseUUIDOrBadRequest(w, wsID, "workspace id")
	if !ok {
		return memberLimit{}, slots, false
	}
	m := memberLimit{workspaceID: workspaceID, gate: gate}
	if h.Entitlements != nil {
		m.decision = h.Entitlements.Gate(r.Context(), uuid.UUID(workspaceID.Bytes), gate)
	}
	if !m.active() {
		m.decision = entitlement.Decision{Gate: entitlement.Gate{Action: entitlement.ActionOff}}
		return m, slots, true
	}
	var err error
	if slots, err = h.Queries.CountWorkspaceMemberSlots(r.Context(), workspaceID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load "+limitName(gate))
		return m, slots, false
	}
	// Before telling the client the workspace is full, re-read the policy as
	// an admission would: right after an upgrade or a seat purchase the cached
	// one is still the old plan's, and the client would offer an upgrade the
	// workspace already has.
	if m.decision.Gate.Action == entitlement.ActionEnforce && m.exceeds(slots) {
		if refresher, ok := h.Entitlements.(entitlement.Refresher); ok {
			m.decision = refresher.RefreshGate(r.Context(), uuid.UUID(workspaceID.Bytes), gate)
			if !m.active() {
				m.decision = entitlement.Decision{Gate: entitlement.Gate{Action: entitlement.ActionOff}}
			}
		}
	}
	return m, slots, true
}

func limitName(gate entitlement.GateName) string {
	if gate == entitlement.GateGuestCount {
		return "guest limit"
	}
	return "member limit"
}
