package daemonws

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const (
	writeWait  = 10 * time.Second
	pongWait   = 60 * time.Second
	pingPeriod = (pongWait * 9) / 10
)

// ClientIdentity captures the already-authenticated daemon connection scope.
type ClientIdentity struct {
	DaemonID string
	// DaemonTokenHash is the hash of the mdt_ token that authenticated the
	// connection (empty for user credentials). RPCs replay requests without
	// an Authorization header, so credential-specific checks such as Qoder
	// revocation re-validate this hash on every call (MUL-8154).
	DaemonTokenHash string
	// DaemonTokenOwnerID is the runtime owner that token is bound to (empty
	// for Qoder-managed tokens and user credentials), replayed into every RPC
	// so the per-runtime owner binding holds over WS as well (MUL-8154).
	DaemonTokenOwnerID string
	UserID             string
	// WorkspaceID is the legacy single-workspace scope used by older callers
	// and daemon-token auth. New code should populate WorkspaceIDs from the
	// runtime rows authorized for this connection.
	WorkspaceID  string
	WorkspaceIDs []string
	RuntimeIDs   []string
	// RuntimeLeases is populated from the connection-time batch authorization
	// query. Entries are retained for the lifetime of the connection to avoid
	// concurrent map writes; they are not an authorization source. client.runtimes
	// is the sole mutable heartbeat scope and is checked before a lease is used.
	// Each value tracks only the DB liveness state needed to throttle writes.
	RuntimeLeases map[string]*RuntimeLease
	ClientVersion string
	// Capabilities is the raw X-Client-Capabilities header captured at connect,
	// so RPC handlers can honor the same capability gating as the HTTP path.
	Capabilities string
	// PersonalAccessToken is set when a mul_ personal access token
	// authenticated the connection (nil for daemon tokens and sessions).
	// RPCs replay it into each synthetic request, so a workspace-bound PAT
	// stays bound to its workspace over WS as it is over HTTP (MUL-10994).
	PersonalAccessToken *PersonalAccessToken
}

// PersonalAccessToken is the PAT metadata a connection keeps for its RPCs.
type PersonalAccessToken struct {
	TokenPrefix string
	Scopes      []string
	// WorkspaceID is the workspace the token is bound to; empty for a token
	// that may reach every workspace its user belongs to.
	WorkspaceID string
}

// RuntimeLease is the connection-scoped liveness state for one already
// authenticated runtime. Ownership is immutable after the WebSocket upgrade;
// only the last DB write and status advance as heartbeats are processed.
type RuntimeLease struct {
	// MachineKey is derived from the authorized row at connect, never from a frame.
	MachineKey string
	mu         sync.Mutex

	workspaceID     string
	status          string
	lastSeenAt      time.Time
	lastSeenAtValid bool

	// membershipVerifiedAt is when the connection's principal was last
	// confirmed a member of workspaceID: at connect, then on heartbeats.
	membershipVerifiedAt time.Time
}

// RuntimeLeaseState is an atomic snapshot used by the heartbeat handler.
type RuntimeLeaseState struct {
	WorkspaceID     string
	Status          string
	LastSeenAt      time.Time
	LastSeenAtValid bool
}

func NewRuntimeLease(workspaceID, status string, lastSeenAt time.Time, lastSeenAtValid bool) *RuntimeLease {
	return &RuntimeLease{
		workspaceID:          workspaceID,
		status:               status,
		lastSeenAt:           lastSeenAt,
		lastSeenAtValid:      lastSeenAtValid,
		membershipVerifiedAt: time.Now(),
	}
}

// MembershipVerifiedWithin reports whether membership was confirmed less than
// ttl before now.
func (l *RuntimeLease) MembershipVerifiedWithin(now time.Time, ttl time.Duration) bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return now.Sub(l.membershipVerifiedAt) < ttl
}

// MarkMembershipVerified records a successful membership check at at.
func (l *RuntimeLease) MarkMembershipVerified(at time.Time) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.membershipVerifiedAt = at
	l.mu.Unlock()
}

func (l *RuntimeLease) Snapshot() RuntimeLeaseState {
	if l == nil {
		return RuntimeLeaseState{}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return RuntimeLeaseState{
		WorkspaceID:     l.workspaceID,
		Status:          l.status,
		LastSeenAt:      l.lastSeenAt,
		LastSeenAtValid: l.lastSeenAtValid,
	}
}

// MarkDBWriteScheduled advances the connection's DB-flush watermark after a
// synchronous write succeeds or a durable batch entry has been accepted.
func (l *RuntimeLease) MarkDBWriteScheduled(at time.Time) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.status = "online"
	l.lastSeenAt = at
	l.lastSeenAtValid = true
	l.mu.Unlock()
}

// AuthorizedWorkspaceIDs returns the connection's workspace scope in stable
// order, preferring the multi-workspace field and falling back to WorkspaceID
// for older tests/callers.
func (i ClientIdentity) AuthorizedWorkspaceIDs() []string {
	seen := make(map[string]struct{}, len(i.WorkspaceIDs)+1)
	out := make([]string, 0, len(i.WorkspaceIDs)+1)
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	for _, id := range i.WorkspaceIDs {
		add(id)
	}
	if len(out) == 0 {
		add(i.WorkspaceID)
	}
	return out
}

func (i ClientIdentity) PrimaryWorkspaceID() string {
	ids := i.AuthorizedWorkspaceIDs()
	if len(ids) == 0 {
		return ""
	}
	return ids[0]
}

// AllowsWorkspace reports whether workspaceID is within the connection scope.
// An empty scope remains permissive for legacy unit tests that construct
// ClientIdentity directly without workspace data.
func (i ClientIdentity) AllowsWorkspace(workspaceID string) bool {
	ids := i.AuthorizedWorkspaceIDs()
	if len(ids) == 0 {
		return true
	}
	for _, id := range ids {
		if id == workspaceID {
			return true
		}
	}
	return false
}

// canReceiveWorkspaceHint reports whether the connection is known to be
// authorized for workspaceID. Unlike AllowsWorkspace it fails closed: a
// connection without runtimes has no workspace scope to check, so it is
// refused.
func (i ClientIdentity) canReceiveWorkspaceHint(workspaceID string) bool {
	if pat := i.PersonalAccessToken; pat != nil && pat.WorkspaceID != "" && pat.WorkspaceID != workspaceID {
		return false
	}
	return slices.Contains(i.AuthorizedWorkspaceIDs(), workspaceID)
}

type client struct {
	hub       *Hub
	conn      *websocket.Conn
	send      chan []byte
	identity  ClientIdentity
	runtimeMu sync.RWMutex
	runtimes  map[string]struct{}

	// ctx is cancelled when the connection tears down, so async RPC handlers
	// stop instead of running against a dead socket. cancel is invoked from
	// readPump's defer.
	ctx    context.Context
	cancel context.CancelFunc

	// sendMu guards sendClosed so a late async send (e.g. an RPC response
	// goroutine) can never write to the closed send channel. teardown flips
	// sendClosed under sendMu before closing send.
	sendMu     sync.Mutex
	sendClosed bool

	dedupMu  sync.Mutex
	seenIDs  map[string]struct{}
	seenList []string

	// rpcSem bounds concurrent RPC handlers for this connection.
	rpcSem chan struct{}

	// hb holds heartbeats waiting for the connection's heartbeat worker;
	// guarded by hbMu. See heartbeat_queue.go.
	hbMu sync.Mutex
	hb   heartbeatQueue

	// capabilitiesSent records that an ack carrying the server capabilities
	// was queued on this connection. Only the heartbeat worker touches it.
	capabilitiesSent bool
}

// trySend delivers frame to the write pump without blocking and without ever
// writing to a closed channel (safe against concurrent teardown). Returns false
// when the buffer is full or the connection is closing.
func (c *client) trySend(frame []byte) bool {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	if c.sendClosed {
		return false
	}
	select {
	case c.send <- frame:
		return true
	default:
		return false
	}
}

const (
	eventDedupCapacity = 128
	// The runtime-gone cache is hub-wide rather than per connection. Size it
	// independently to retain a complete runtime GC batch (currently capped at
	// 500) through local delivery and Redis loopback.
	runtimeGoneDedupCapacity = 512
)

// markSeen records eventID as already delivered to this client. Empty event IDs
// disable dedup and are always delivered.
func (c *client) markSeen(eventID string) bool {
	if eventID == "" {
		return true
	}
	c.dedupMu.Lock()
	defer c.dedupMu.Unlock()
	if c.seenIDs == nil {
		c.seenIDs = make(map[string]struct{}, eventDedupCapacity)
	}
	if _, ok := c.seenIDs[eventID]; ok {
		return false
	}
	c.seenIDs[eventID] = struct{}{}
	c.seenList = append(c.seenList, eventID)
	if len(c.seenList) > eventDedupCapacity {
		drop := c.seenList[0]
		c.seenList = c.seenList[1:]
		delete(c.seenIDs, drop)
	}
	return true
}

func (c *client) allowsRuntime(runtimeID string) bool {
	c.runtimeMu.RLock()
	defer c.runtimeMu.RUnlock()
	_, ok := c.runtimes[runtimeID]
	return ok
}

func (c *client) removeRuntime(runtimeID string) {
	c.runtimeMu.Lock()
	delete(c.runtimes, runtimeID)
	c.runtimeMu.Unlock()
}

func (c *client) runtimeCount() int {
	c.runtimeMu.RLock()
	defer c.runtimeMu.RUnlock()
	return len(c.runtimes)
}

// markRuntimeGoneSeen deduplicates a runtime invalidation at the Hub level.
// Runtime invalidation removes the client from byRuntime, so the ordinary
// per-client event cache is no longer reachable when the Redis loopback of a
// locally delivered event arrives.
func (h *Hub) markRuntimeGoneSeen(eventID string) bool {
	if eventID == "" {
		return true
	}
	h.runtimeGoneDedupMu.Lock()
	defer h.runtimeGoneDedupMu.Unlock()
	if _, ok := h.runtimeGoneSeenIDs[eventID]; ok {
		return false
	}
	h.runtimeGoneSeenIDs[eventID] = struct{}{}
	h.runtimeGoneSeenOrder = append(h.runtimeGoneSeenOrder, eventID)
	if len(h.runtimeGoneSeenOrder) > runtimeGoneDedupCapacity {
		drop := h.runtimeGoneSeenOrder[0]
		h.runtimeGoneSeenOrder = h.runtimeGoneSeenOrder[1:]
		delete(h.runtimeGoneSeenIDs, drop)
	}
	return true
}

func (h *Hub) forgetRuntimeGoneSeen(eventID string) {
	if eventID == "" {
		return
	}
	h.runtimeGoneDedupMu.Lock()
	delete(h.runtimeGoneSeenIDs, eventID)
	for index, seenID := range h.runtimeGoneSeenOrder {
		if seenID == eventID {
			h.runtimeGoneSeenOrder = append(h.runtimeGoneSeenOrder[:index], h.runtimeGoneSeenOrder[index+1:]...)
			break
		}
	}
	h.runtimeGoneDedupMu.Unlock()
}

// HeartbeatHandler processes a daemon:heartbeat frame. It must verify that
// runtimeID is one of identity.RuntimeIDs (the connection's authenticated
// scope) and return the ack payload to send back. Returning an error skips
// the ack and is logged at debug level. The hub calls it from the
// connection's heartbeat worker, one beat at a time per connection, never
// from the read pump.
type HeartbeatHandler func(ctx context.Context, identity ClientIdentity, runtimeID string, req protocol.DaemonHeartbeatRequestPayload) (*protocol.DaemonHeartbeatAckPayload, error)

// RPCHandler processes a generic daemon:rpc_request (MUL-4257). It dispatches
// on method (e.g. "tasks.claim"), scoping work to identity (DaemonID +
// authenticated RuntimeIDs), and returns an HTTP-style status plus a response
// body OR an error. A returned error is surfaced to the daemon as a non-2xx
// RPC response so it can fall back to HTTP. The handler runs in its own
// goroutine, so it must not assume it owns the read pump.
type RPCHandler func(ctx context.Context, identity ClientIdentity, method string, body json.RawMessage) (status int, respBody json.RawMessage, err error)

// maxInFlightRPCPerClient bounds concurrent RPC handlers per connection so a
// single daemon cannot fan out unbounded goroutines / DB work over one socket.
const maxInFlightRPCPerClient = 8

// MessageKindRecorder is the optional metric hook called once per inbound
// daemon WebSocket frame. kind is the protocol message type with the
// "daemon:" prefix stripped (e.g. "heartbeat") or the literal "unknown" for
// types we don't model. A nil recorder is safely no-op'd.
type MessageKindRecorder interface {
	RecordDaemonWSMessageReceived(kind string)
}

// Hub keeps daemon WebSocket connections indexed by runtime ID. Messages are
// best-effort wakeup hints; the daemon still uses HTTP claim for correctness.
type Hub struct {
	upgrader websocket.Upgrader

	mu          sync.RWMutex
	clients     map[*client]bool
	byRuntime   map[string]map[*client]bool
	byWorkspace map[string]map[*client]bool
	byUser      map[string]map[*client]bool

	runtimeGoneDedupMu   sync.Mutex
	runtimeGoneSeenIDs   map[string]struct{}
	runtimeGoneSeenOrder []string

	hbMu        sync.RWMutex
	onHeartbeat HeartbeatHandler

	rpcMu sync.RWMutex
	onRPC RPCHandler

	kindMu       sync.RWMutex
	kindRecorder MessageKindRecorder

	// taskWatchers are in-process task_available listeners keyed by runtime
	// ID; see WatchTaskAvailable.
	watchMu      sync.Mutex
	taskWatchers map[string]map[chan struct{}]struct{}
}

func NewHub() *Hub {
	return &Hub{
		upgrader: websocket.Upgrader{
			// Daemon clients authenticate with Authorization headers before the
			// upgrade. Browsers cannot set those headers through the native WS API,
			// and DaemonAuth does not accept cookies, so cookie-based CSWSH does
			// not apply to this endpoint. Re-evaluate this if DaemonAuth ever
			// grows cookie fallback.
			CheckOrigin: func(r *http.Request) bool { return true },
		},
		clients:            make(map[*client]bool),
		byRuntime:          make(map[string]map[*client]bool),
		byWorkspace:        make(map[string]map[*client]bool),
		byUser:             make(map[string]map[*client]bool),
		runtimeGoneSeenIDs: make(map[string]struct{}, runtimeGoneDedupCapacity),
		taskWatchers:       make(map[string]map[chan struct{}]struct{}),
	}
}

// WatchTaskAvailable lets an in-process runtime (the server's Qoder Cloud
// bridge) receive the task_available hints a daemon would get over its
// WebSocket, whether raised on this node or relayed from another one. Hints
// coalesce: the channel holds at most one pending signal. Like every hint it
// is best-effort, so the watcher still needs a fallback claim. stop
// unsubscribes and may be called more than once.
func (h *Hub) WatchTaskAvailable(runtimeID string) (signals <-chan struct{}, stop func()) {
	ch := make(chan struct{}, 1)
	h.watchMu.Lock()
	if h.taskWatchers[runtimeID] == nil {
		h.taskWatchers[runtimeID] = make(map[chan struct{}]struct{})
	}
	h.taskWatchers[runtimeID][ch] = struct{}{}
	h.watchMu.Unlock()
	return ch, func() {
		h.watchMu.Lock()
		defer h.watchMu.Unlock()
		delete(h.taskWatchers[runtimeID], ch)
		if len(h.taskWatchers[runtimeID]) == 0 {
			delete(h.taskWatchers, runtimeID)
		}
	}
}

func (h *Hub) signalTaskWatchers(runtimeID string) {
	h.watchMu.Lock()
	defer h.watchMu.Unlock()
	for ch := range h.taskWatchers[runtimeID] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// SetHeartbeatHandler installs the callback used for daemon:heartbeat frames.
// Wiring is done after handler construction because the handler depends on
// DB queries that aren't available when the hub is built. A nil handler
// disables WS heartbeat processing — daemons fall back to HTTP heartbeat
// transparently because their fallback timer fires whenever no ack arrives.
func (h *Hub) SetHeartbeatHandler(fn HeartbeatHandler) {
	if h == nil {
		return
	}
	h.hbMu.Lock()
	h.onHeartbeat = fn
	h.hbMu.Unlock()
}

func (h *Hub) heartbeatHandler() HeartbeatHandler {
	h.hbMu.RLock()
	defer h.hbMu.RUnlock()
	return h.onHeartbeat
}

// SetRPCHandler installs the callback used for daemon:rpc_request frames
// (MUL-4257). Like SetHeartbeatHandler it is wired after handler construction.
// A nil handler disables WS RPC — daemons fall back to the HTTP claim endpoint.
func (h *Hub) SetRPCHandler(fn RPCHandler) {
	if h == nil {
		return
	}
	h.rpcMu.Lock()
	h.onRPC = fn
	h.rpcMu.Unlock()
}

func (h *Hub) rpcHandler() RPCHandler {
	h.rpcMu.RLock()
	defer h.rpcMu.RUnlock()
	return h.onRPC
}

// SetMessageKindRecorder installs an optional callback fired exactly once per
// inbound daemon WebSocket frame. Used by the metrics layer to count traffic
// by handler kind without hard-coupling the hub to any specific collector.
func (h *Hub) SetMessageKindRecorder(rec MessageKindRecorder) {
	if h == nil {
		return
	}
	h.kindMu.Lock()
	h.kindRecorder = rec
	h.kindMu.Unlock()
}

func (h *Hub) messageKindRecorder() MessageKindRecorder {
	if h == nil {
		return nil
	}
	h.kindMu.RLock()
	defer h.kindMu.RUnlock()
	return h.kindRecorder
}

func (h *Hub) HandleWebSocket(w http.ResponseWriter, r *http.Request, identity ClientIdentity) {
	if len(identity.RuntimeIDs) == 0 && identity.UserID == "" {
		http.Error(w, `{"error":"runtime_ids or user identity required"}`, http.StatusBadRequest)
		return
	}

	conn, err := h.upgrader.Upgrade(w, r, nil)
	if err != nil {
		slog.Error("daemon websocket upgrade failed", "error", err)
		return
	}

	runtimes := make(map[string]struct{}, len(identity.RuntimeIDs))
	for _, runtimeID := range identity.RuntimeIDs {
		if runtimeID != "" {
			runtimes[runtimeID] = struct{}{}
		}
	}
	c := &client{
		hub:      h,
		conn:     conn,
		send:     make(chan []byte, 16),
		identity: identity,
		runtimes: runtimes,
		rpcSem:   make(chan struct{}, maxInFlightRPCPerClient),
	}
	c.ctx, c.cancel = context.WithCancel(context.Background())
	h.register(c)

	go c.writePump()
	go c.readPump()
}

// NotifyTaskAvailable sends a best-effort wakeup to daemons watching runtimeID.
func (h *Hub) NotifyTaskAvailable(runtimeID, taskID string) {
	h.notifyTask(protocol.EventDaemonTaskAvailable, runtimeID, taskID, "")
}

// NotifyTaskSupplementAvailable wakes only the daemon that owns runtimeID;
// the task ID lets that daemon wake the matching in-flight run without polling
// or disturbing the machine-level new-task claim loop.
func (h *Hub) NotifyTaskSupplementAvailable(runtimeID, taskID string) {
	h.notifyTask(protocol.EventDaemonTaskSupplementAvailable, runtimeID, taskID, "")
}

// NotifyTaskTerminal tells the daemon that owns runtimeID that taskID reached a
// terminal state, so its cancellation watcher re-checks now instead of on its
// next safety poll.
func (h *Hub) NotifyTaskTerminal(runtimeID, taskID string) {
	h.notifyTask(protocol.EventDaemonTaskTerminal, runtimeID, taskID, "")
}

// NotifyRuntimeProfilesChanged asks connected daemons in workspaceID to pull
// runtime profiles after a create, update, disable, or delete.
func (h *Hub) NotifyRuntimeProfilesChanged(workspaceID, profileID string) {
	h.notifyRuntimeProfilesChanged(workspaceID, profileID, "")
}

// NotifyWorkspacesChanged asks every connected daemon authenticated as userID
// to reconcile its workspace membership set.
func (h *Hub) NotifyWorkspacesChanged(userID string) {
	h.notifyWorkspacesChanged(userID, "")
}

// NotifyLocalPRsChanged tells the connected daemons authenticated as userID and
// authorized for workspaceID that their local-prs list for it may have a pull
// request to refresh.
func (h *Hub) NotifyLocalPRsChanged(userID, workspaceID string) {
	h.notifyLocalPRsChanged(userID, workspaceID, "")
}

// NotifyPendingWork tells daemons watching runtimeID that a heartbeat-carried
// request is queued, so they can heartbeat now instead of waiting for the next
// scheduled tick (MUL-5444). Best-effort like every other hub notification: the
// daemon's own heartbeat schedule remains the correctness path.
func (h *Hub) NotifyPendingWork(runtimeID, kind string) {
	h.notifyPendingWork(runtimeID, kind, "")
}

// NotifyFileChangesRequested tells daemons watching runtimeID that a run file
// change body request is queued, so they can pull it now instead of waiting
// for a user retry. Best-effort like every other hub notification: an
// undelivered hint only costs the interactive wait, and the request expires
// server-side after its TTL.
func (h *Hub) NotifyFileChangesRequested(runtimeID string) {
	h.notifyFileChangesRequested(runtimeID, "")
}

// NotifyRuntimeGone tells daemons watching runtimeID that the server deleted
// the runtime and removes it from each connection's heartbeat scope. The
// heartbeat scheduler's batch write receipts remain the correctness fallback
// when this best-effort notification is missed.
func (h *Hub) NotifyRuntimeGone(runtimeID string) {
	h.notifyRuntimeGone(runtimeID, "")
}

func (h *Hub) notifyTask(eventType, runtimeID, taskID, eventID string) {
	if h == nil || runtimeID == "" || (taskWakeupNeedsTaskID(eventType) && taskID == "") {
		return
	}
	data, err := taskWakeupFrame(eventType, runtimeID, taskID)
	if err != nil {
		return
	}
	if eventType == protocol.EventDaemonTaskAvailable {
		h.signalTaskWatchers(runtimeID)
	}
	delivered, deduped := h.notifyFrame(runtimeID, data, eventID)
	if delivered {
		M.WakeupDeliveredHit.Add(1)
	} else if !deduped {
		M.WakeupDeliveredMiss.Add(1)
	}
}

func (h *Hub) notifyRuntimeProfilesChanged(workspaceID, profileID, eventID string) {
	if h == nil || workspaceID == "" {
		return
	}
	data, err := runtimeProfilesChangedFrame(workspaceID, profileID)
	if err != nil {
		return
	}
	h.notifyWorkspaceFrame(workspaceID, data, eventID)
}

func (h *Hub) notifyWorkspacesChanged(userID, eventID string) {
	if h == nil || userID == "" {
		return
	}
	data, err := workspacesChangedFrame()
	if err != nil {
		return
	}
	h.notifyUserFrame(userID, data, eventID, nil)
}

func (h *Hub) notifyLocalPRsChanged(userID, workspaceID, eventID string) {
	if h == nil || userID == "" || workspaceID == "" {
		return
	}
	data, err := localPRsChangedFrame(workspaceID)
	if err != nil {
		return
	}
	h.notifyUserWorkspaceFrame(userID, workspaceID, data, eventID)
}

func (h *Hub) notifyPendingWork(runtimeID, kind, eventID string) {
	if h == nil || runtimeID == "" {
		return
	}
	data, err := pendingWorkFrame(runtimeID, kind)
	if err != nil {
		return
	}
	delivered, deduped := h.notifyFrame(runtimeID, data, eventID)
	if delivered {
		M.WakeupDeliveredHit.Add(1)
	} else if !deduped {
		M.WakeupDeliveredMiss.Add(1)
	}
}

func (h *Hub) notifyFileChangesRequested(runtimeID, eventID string) {
	if h == nil || runtimeID == "" {
		return
	}
	data, err := fileChangesRequestedFrame(runtimeID)
	if err != nil {
		return
	}
	delivered, deduped := h.notifyFrame(runtimeID, data, eventID)
	if delivered {
		M.WakeupDeliveredHit.Add(1)
	} else if !deduped {
		M.WakeupDeliveredMiss.Add(1)
	}
}

func (h *Hub) notifyRuntimeGone(runtimeID, eventID string) {
	if h == nil || runtimeID == "" {
		return
	}
	data, err := runtimeGoneFrame(runtimeID)
	if err != nil {
		return
	}
	delivered, deduped := h.invalidateRuntime(runtimeID, data, eventID)
	if delivered {
		M.RuntimeGoneDeliveredHit.Add(1)
	} else if !deduped {
		M.RuntimeGoneDeliveredMiss.Add(1)
	}
}

func (h *Hub) invalidateRuntime(runtimeID string, data []byte, eventID string) (delivered bool, deduped bool) {
	h.mu.Lock()
	connections := h.byRuntime[runtimeID]
	clients := make([]*client, 0, len(connections))
	for c := range connections {
		c.removeRuntime(runtimeID)
		clients = append(clients, c)
	}
	delete(h.byRuntime, runtimeID)
	h.mu.Unlock()
	if len(clients) == 0 {
		if !h.markRuntimeGoneSeen(eventID) {
			return false, true
		}
		// Do not consume the event when it raced just ahead of connection
		// registration. Its Redis loopback/replay can still invalidate the
		// newly registered scope; the batch receipt remains the final fallback.
		h.forgetRuntimeGoneSeen(eventID)
		return false, false
	}
	// Mark only after removing the current clients. If this event was already
	// seen, the clients collected above registered after its first delivery and
	// still need invalidation; clients from the first delivery are no longer in
	// byRuntime and cannot receive a duplicate frame.
	h.markRuntimeGoneSeen(eventID)

	slow := make([]*client, 0)
	for _, c := range clients {
		if !c.markSeen(eventID) {
			deduped = true
			continue
		}
		if c.trySend(data) {
			delivered = true
		} else {
			slow = append(slow, c)
		}
	}
	for _, c := range slow {
		M.SlowEvictionsTotal.Add(1)
		h.unregister(c)
		c.conn.Close()
	}
	return delivered, deduped
}

func (h *Hub) DeliverDaemonRuntime(scopeID string, frame []byte, eventID string) {
	if h == nil {
		return
	}
	var msg protocol.Message
	if err := json.Unmarshal(frame, &msg); err != nil {
		M.WakeupReceivedTotal.Add(1)
		slog.Debug("daemon websocket relay: invalid frame", "error", err, "scope_id", scopeID, "event_id", eventID)
		M.WakeupDeliveredMiss.Add(1)
		return
	}
	if msg.Type == protocol.EventDaemonHeartbeatAck {
		M.RuntimeGoneReceivedTotal.Add(1)
	} else {
		M.WakeupReceivedTotal.Add(1)
	}
	switch msg.Type {
	case protocol.EventDaemonTaskAvailable, protocol.EventDaemonTaskSupplementAvailable, protocol.EventDaemonTaskTerminal:
		var payload protocol.TaskAvailablePayload
		if err := json.Unmarshal(msg.Payload, &payload); err != nil || payload.RuntimeID == "" || (taskWakeupNeedsTaskID(msg.Type) && payload.TaskID == "") {
			slog.Debug("daemon websocket relay: invalid task wakeup payload", "type", msg.Type, "error", err, "scope_id", scopeID, "event_id", eventID)
			M.WakeupDeliveredMiss.Add(1)
			return
		}
		if msg.Type == protocol.EventDaemonTaskAvailable {
			h.signalTaskWatchers(payload.RuntimeID)
		}
		delivered, deduped := h.notifyFrame(payload.RuntimeID, frame, eventID)
		if delivered {
			M.WakeupDeliveredHit.Add(1)
		} else if !deduped {
			M.WakeupDeliveredMiss.Add(1)
		}
	case protocol.EventDaemonRuntimeProfilesChanged:
		var payload protocol.RuntimeProfilesChangedPayload
		if err := json.Unmarshal(msg.Payload, &payload); err != nil || payload.WorkspaceID == "" {
			slog.Debug("daemon websocket relay: invalid runtime_profiles_changed payload", "error", err, "scope_id", scopeID, "event_id", eventID)
			M.WakeupDeliveredMiss.Add(1)
			return
		}
		delivered, deduped := h.notifyWorkspaceFrame(payload.WorkspaceID, frame, eventID)
		if delivered {
			M.WakeupDeliveredHit.Add(1)
		} else if !deduped {
			M.WakeupDeliveredMiss.Add(1)
		}
	case protocol.EventDaemonWorkspacesChanged:
		delivered, deduped := h.notifyUserFrame(scopeID, frame, eventID, nil)
		if delivered {
			M.WakeupDeliveredHit.Add(1)
		} else if !deduped {
			M.WakeupDeliveredMiss.Add(1)
		}
	case protocol.EventDaemonLocalPRsChanged:
		var payload protocol.LocalPRsChangedPayload
		if err := json.Unmarshal(msg.Payload, &payload); err != nil || payload.WorkspaceID == "" {
			slog.Debug("daemon websocket relay: invalid local_prs_changed payload", "error", err, "scope_id", scopeID, "event_id", eventID)
			M.WakeupDeliveredMiss.Add(1)
			return
		}
		delivered, deduped := h.notifyUserWorkspaceFrame(scopeID, payload.WorkspaceID, frame, eventID)
		if delivered {
			M.WakeupDeliveredHit.Add(1)
		} else if !deduped {
			M.WakeupDeliveredMiss.Add(1)
		}
	case protocol.EventDaemonPendingWork:
		var payload protocol.PendingWorkPayload
		if err := json.Unmarshal(msg.Payload, &payload); err != nil || payload.RuntimeID == "" {
			slog.Debug("daemon websocket relay: invalid pending_work payload", "error", err, "scope_id", scopeID, "event_id", eventID)
			M.WakeupDeliveredMiss.Add(1)
			return
		}
		delivered, deduped := h.notifyFrame(payload.RuntimeID, frame, eventID)
		if delivered {
			M.WakeupDeliveredHit.Add(1)
		} else if !deduped {
			M.WakeupDeliveredMiss.Add(1)
		}
	case protocol.EventDaemonFileChangesRequested:
		var payload protocol.FileChangesRequestedPayload
		if err := json.Unmarshal(msg.Payload, &payload); err != nil || payload.RuntimeID == "" {
			slog.Debug("daemon websocket relay: invalid file_changes_requested payload", "error", err, "scope_id", scopeID, "event_id", eventID)
			M.WakeupDeliveredMiss.Add(1)
			return
		}
		delivered, deduped := h.notifyFrame(payload.RuntimeID, frame, eventID)
		if delivered {
			M.WakeupDeliveredHit.Add(1)
		} else if !deduped {
			M.WakeupDeliveredMiss.Add(1)
		}
	case protocol.EventDaemonHeartbeatAck:
		var payload protocol.DaemonHeartbeatAckPayload
		if err := json.Unmarshal(msg.Payload, &payload); err != nil || payload.RuntimeID == "" || payload.Status != protocol.HeartbeatStatusRuntimeGone || !payload.RuntimeGone {
			slog.Debug("daemon websocket relay: invalid runtime_gone payload", "error", err, "scope_id", scopeID, "event_id", eventID)
			M.RuntimeGoneDeliveredMiss.Add(1)
			return
		}
		delivered, deduped := h.invalidateRuntime(payload.RuntimeID, frame, eventID)
		if delivered {
			M.RuntimeGoneDeliveredHit.Add(1)
		} else if !deduped {
			M.RuntimeGoneDeliveredMiss.Add(1)
		}
	default:
		M.WakeupDeliveredMiss.Add(1)
		return
	}
}

func (h *Hub) notifyFrame(runtimeID string, data []byte, eventID string) (delivered bool, deduped bool) {
	h.mu.RLock()
	clients := h.byRuntime[runtimeID]
	slow := make([]*client, 0)
	for c := range clients {
		if !c.markSeen(eventID) {
			deduped = true
			continue
		}
		select {
		case c.send <- data:
			delivered = true
		default:
			slow = append(slow, c)
		}
	}
	h.mu.RUnlock()

	for _, c := range slow {
		h.unregister(c)
		c.conn.Close()
	}
	if len(slow) > 0 {
		M.SlowEvictionsTotal.Add(int64(len(slow)))
	}
	return delivered, deduped
}

func (h *Hub) notifyWorkspaceFrame(workspaceID string, data []byte, eventID string) (delivered bool, deduped bool) {
	h.mu.RLock()
	clients := h.byWorkspace[workspaceID]
	slow := make([]*client, 0)
	for c := range clients {
		if !c.markSeen(eventID) {
			deduped = true
			continue
		}
		select {
		case c.send <- data:
			delivered = true
		default:
			slow = append(slow, c)
		}
	}
	h.mu.RUnlock()

	for _, c := range slow {
		h.unregister(c)
		c.conn.Close()
	}
	if len(slow) > 0 {
		M.SlowEvictionsTotal.Add(int64(len(slow)))
	}
	return delivered, deduped
}

// notifyUserWorkspaceFrame delivers a hint about one workspace to the
// connections of userID that are authorized for it.
func (h *Hub) notifyUserWorkspaceFrame(userID, workspaceID string, data []byte, eventID string) (delivered bool, deduped bool) {
	return h.notifyUserFrame(userID, data, eventID, func(i ClientIdentity) bool {
		return i.canReceiveWorkspaceHint(workspaceID)
	})
}

// notifyUserFrame delivers data to every connection of userID that allow
// accepts. A nil allow accepts all of them and is only for account-level hints
// that name no workspace.
func (h *Hub) notifyUserFrame(userID string, data []byte, eventID string, allow func(ClientIdentity) bool) (delivered bool, deduped bool) {
	h.mu.RLock()
	clients := h.byUser[userID]
	slow := make([]*client, 0)
	for c := range clients {
		if allow != nil && !allow(c.identity) {
			continue
		}
		if !c.markSeen(eventID) {
			deduped = true
			continue
		}
		select {
		case c.send <- data:
			delivered = true
		default:
			slow = append(slow, c)
		}
	}
	h.mu.RUnlock()

	for _, c := range slow {
		h.unregister(c)
		c.conn.Close()
	}
	if len(slow) > 0 {
		M.SlowEvictionsTotal.Add(int64(len(slow)))
	}
	return delivered, deduped
}

// taskWakeupNeedsTaskID reports whether a task-scoped hint is meaningless
// without its task ID. Only daemon:task_available may omit it (a runtime-wide
// "work may be claimable" nudge).
func taskWakeupNeedsTaskID(eventType string) bool {
	return eventType == protocol.EventDaemonTaskSupplementAvailable || eventType == protocol.EventDaemonTaskTerminal
}

func taskWakeupFrame(eventType, runtimeID, taskID string) ([]byte, error) {
	return json.Marshal(protocol.Message{
		Type: eventType,
		Payload: mustMarshalRaw(protocol.TaskAvailablePayload{
			RuntimeID: runtimeID,
			TaskID:    taskID,
		}),
	})
}

func runtimeProfilesChangedFrame(workspaceID, profileID string) ([]byte, error) {
	return json.Marshal(protocol.Message{
		Type: protocol.EventDaemonRuntimeProfilesChanged,
		Payload: mustMarshalRaw(protocol.RuntimeProfilesChangedPayload{
			WorkspaceID:      workspaceID,
			RuntimeProfileID: profileID,
		}),
	})
}

func workspacesChangedFrame() ([]byte, error) {
	return json.Marshal(protocol.Message{
		Type:    protocol.EventDaemonWorkspacesChanged,
		Payload: mustMarshalRaw(protocol.WorkspacesChangedPayload{}),
	})
}

func localPRsChangedFrame(workspaceID string) ([]byte, error) {
	return json.Marshal(protocol.Message{
		Type:    protocol.EventDaemonLocalPRsChanged,
		Payload: mustMarshalRaw(protocol.LocalPRsChangedPayload{WorkspaceID: workspaceID}),
	})
}

func pendingWorkFrame(runtimeID, kind string) ([]byte, error) {
	return json.Marshal(protocol.Message{
		Type: protocol.EventDaemonPendingWork,
		Payload: mustMarshalRaw(protocol.PendingWorkPayload{
			RuntimeID: runtimeID,
			Kind:      kind,
		}),
	})
}

func fileChangesRequestedFrame(runtimeID string) ([]byte, error) {
	return json.Marshal(protocol.Message{
		Type: protocol.EventDaemonFileChangesRequested,
		Payload: mustMarshalRaw(protocol.FileChangesRequestedPayload{
			RuntimeID: runtimeID,
		}),
	})
}

func runtimeGoneFrame(runtimeID string) ([]byte, error) {
	return json.Marshal(protocol.Message{
		Type: protocol.EventDaemonHeartbeatAck,
		Payload: mustMarshalRaw(protocol.DaemonHeartbeatAckPayload{
			RuntimeID:   runtimeID,
			Status:      protocol.HeartbeatStatusRuntimeGone,
			RuntimeGone: true,
		}),
	})
}

func mustMarshalRaw(v any) json.RawMessage {
	data, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return data
}

func (h *Hub) RuntimeConnectionCount(runtimeID string) int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.byRuntime[runtimeID])
}

func (h *Hub) WorkspaceConnectionCount(workspaceID string) int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.byWorkspace[workspaceID])
}

func (h *Hub) UserConnectionCount(userID string) int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.byUser[userID])
}

func (h *Hub) register(c *client) {
	h.mu.Lock()
	h.clients[c] = true
	c.runtimeMu.RLock()
	for runtimeID := range c.runtimes {
		conns := h.byRuntime[runtimeID]
		if conns == nil {
			conns = make(map[*client]bool)
			h.byRuntime[runtimeID] = conns
		}
		conns[c] = true
	}
	c.runtimeMu.RUnlock()
	workspaceIDs := c.identity.AuthorizedWorkspaceIDs()
	for _, workspaceID := range workspaceIDs {
		conns := h.byWorkspace[workspaceID]
		if conns == nil {
			conns = make(map[*client]bool)
			h.byWorkspace[workspaceID] = conns
		}
		conns[c] = true
	}
	if userID := c.identity.UserID; userID != "" {
		conns := h.byUser[userID]
		if conns == nil {
			conns = make(map[*client]bool)
			h.byUser[userID] = conns
		}
		conns[c] = true
	}
	total := len(h.clients)
	h.mu.Unlock()

	M.ConnectsTotal.Add(1)
	M.ActiveConnections.Add(1)
	slog.Info("daemon websocket connected",
		"daemon_id", c.identity.DaemonID,
		"user_id", c.identity.UserID,
		"workspace_id", c.identity.PrimaryWorkspaceID(),
		"workspace_ids", workspaceIDs,
		"runtimes", c.runtimeCount(),
		"client_version", c.identity.ClientVersion,
		"total_clients", total,
	)
}

func (h *Hub) unregister(c *client) {
	h.mu.Lock()
	if !h.clients[c] {
		h.mu.Unlock()
		return
	}
	delete(h.clients, c)
	c.runtimeMu.RLock()
	for runtimeID := range c.runtimes {
		if conns := h.byRuntime[runtimeID]; conns != nil {
			delete(conns, c)
			if len(conns) == 0 {
				delete(h.byRuntime, runtimeID)
			}
		}
	}
	c.runtimeMu.RUnlock()
	workspaceIDs := c.identity.AuthorizedWorkspaceIDs()
	for _, workspaceID := range workspaceIDs {
		if conns := h.byWorkspace[workspaceID]; conns != nil {
			delete(conns, c)
			if len(conns) == 0 {
				delete(h.byWorkspace, workspaceID)
			}
		}
	}
	if userID := c.identity.UserID; userID != "" {
		if conns := h.byUser[userID]; conns != nil {
			delete(conns, c)
			if len(conns) == 0 {
				delete(h.byUser, userID)
			}
		}
	}
	c.sendMu.Lock()
	c.sendClosed = true
	close(c.send)
	c.sendMu.Unlock()
	total := len(h.clients)
	h.mu.Unlock()

	M.DisconnectsTotal.Add(1)
	M.ActiveConnections.Add(-1)
	slog.Info("daemon websocket disconnected",
		"daemon_id", c.identity.DaemonID,
		"user_id", c.identity.UserID,
		"workspace_id", c.identity.PrimaryWorkspaceID(),
		"workspace_ids", workspaceIDs,
		"runtimes", c.runtimeCount(),
		"total_clients", total,
	)
}

func (c *client) readPump() {
	defer func() {
		// Cancel first so async RPC handlers stop before we close the send
		// channel, then unregister (which marks send closed).
		c.cancel()
		c.hub.unregister(c)
		c.conn.Close()
	}()

	// Read limit sized for daemon:rpc_request frames carrying a machine's full
	// runtime_id set (MUL-4257), well above the tiny heartbeat/wakeup frames.
	c.conn.SetReadLimit(64 * 1024)
	c.conn.SetReadDeadline(time.Now().Add(pongWait))
	c.conn.SetPongHandler(func(string) error {
		c.conn.SetReadDeadline(time.Now().Add(pongWait))
		return nil
	})

	for {
		_, raw, err := c.conn.ReadMessage()
		if err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseNormalClosure) {
				slog.Debug("daemon websocket read error", "error", err, "daemon_id", c.identity.DaemonID)
			}
			return
		}
		c.handleFrame(raw)
	}
}

func (c *client) handleFrame(raw []byte) {
	var msg protocol.Message
	if err := json.Unmarshal(raw, &msg); err != nil {
		slog.Debug("daemon websocket invalid frame", "error", err, "daemon_id", c.identity.DaemonID)
		if rec := c.hub.messageKindRecorder(); rec != nil {
			rec.RecordDaemonWSMessageReceived("invalid")
		}
		return
	}
	kind := strings.TrimPrefix(msg.Type, "daemon:")
	if kind == "" {
		kind = "unknown"
	}
	if rec := c.hub.messageKindRecorder(); rec != nil {
		rec.RecordDaemonWSMessageReceived(kind)
	}
	switch msg.Type {
	case protocol.EventDaemonHeartbeat:
		c.handleHeartbeatFrame(msg.Payload)
	case protocol.EventDaemonRPCRequest:
		c.handleRPCFrame(msg.Payload)
	default:
		// Unknown app messages are intentionally ignored for forward
		// compatibility with future daemon → server message types.
	}
}

// handleRPCFrame processes a generic daemon:rpc_request (MUL-4257): it runs the
// registered RPC handler in its own goroutine (so a DB-bound claim does not
// stall the read pump or the next heartbeat) and writes back a
// daemon:rpc_response echoing the request id. A missing handler or a full
// in-flight slot yields a non-2xx response so the daemon falls back to HTTP.
func (c *client) handleRPCFrame(raw json.RawMessage) {
	var req protocol.RPCRequestPayload
	if err := json.Unmarshal(raw, &req); err != nil {
		slog.Debug("daemon websocket rpc invalid payload", "error", err, "daemon_id", c.identity.DaemonID)
		return
	}
	if req.RequestID == "" {
		slog.Debug("daemon websocket rpc missing request_id", "daemon_id", c.identity.DaemonID)
		return
	}
	handler := c.hub.rpcHandler()
	if handler == nil {
		c.sendRPCResponse(req.RequestID, http.StatusServiceUnavailable, nil, "rpc handler unavailable")
		return
	}
	// Bound concurrent handlers; if saturated, tell the daemon to fall back
	// rather than queueing unbounded work on one socket.
	select {
	case c.rpcSem <- struct{}{}:
	default:
		c.sendRPCResponse(req.RequestID, http.StatusTooManyRequests, nil, "too many in-flight rpc requests")
		return
	}
	go func() {
		defer func() { <-c.rpcSem }()
		// Handler panics become a 500 in callRPCHandler. This catches the rest,
		// chiefly AfterRPCResponse cleanup, whose request is already answered.
		defer func() {
			if r := recover(); r != nil {
				slog.Error("daemon websocket rpc cleanup panicked",
					"daemon_id", c.identity.DaemonID,
					"method", req.Method,
					"request_id", req.RequestID,
					"panic", r,
					"stack", string(debug.Stack()))
			}
		}()
		// Bound server-side execution by the caller's requested budget (in
		// addition to the connection ctx), so a slow RPC is cancelled — and its
		// work rolled back — rather than committing after the daemon has already
		// timed out and fallen back to HTTP (MUL-4257). The daemon waits a grace
		// period beyond this budget, so a claim that DID commit before the
		// deadline still reports back in time.
		hctx := c.ctx
		if req.TimeoutMs > 0 {
			var cancel context.CancelFunc
			hctx, cancel = context.WithTimeout(c.ctx, time.Duration(req.TimeoutMs)*time.Millisecond)
			defer cancel()
		}
		completion := &rpcCompletion{}
		hctx = context.WithValue(hctx, rpcCompletionKey{}, completion)
		defer completion.run()
		status, body, err := c.callRPCHandler(hctx, handler, req)
		if err != nil {
			if status < 400 {
				status = http.StatusInternalServerError
			}
			c.sendRPCResponse(req.RequestID, status, nil, err.Error())
			return
		}
		c.sendRPCResponse(req.RequestID, status, body, "")
	}()
}

// callRPCHandler runs handler and reports a panic as an ordinary 500 error, so
// the daemon falls back to HTTP as it does for any failed RPC. RPCs run outside
// the HTTP middleware chain, where nothing else would stop a panic from taking
// down the whole server process.
func (c *client) callRPCHandler(ctx context.Context, handler RPCHandler, req protocol.RPCRequestPayload) (status int, body json.RawMessage, err error) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("daemon websocket rpc handler panicked",
				"daemon_id", c.identity.DaemonID,
				"method", req.Method,
				"request_id", req.RequestID,
				"panic", r,
				"stack", string(debug.Stack()))
			status, body, err = http.StatusInternalServerError, nil, errors.New("internal error")
		}
	}()
	return handler(ctx, c.identity, req.Method, req.Body)
}

func (c *client) sendRPCResponse(requestID string, status int, body json.RawMessage, errMsg string) {
	frame, err := json.Marshal(protocol.Message{
		Type: protocol.EventDaemonRPCResponse,
		Payload: mustMarshalRaw(protocol.RPCResponsePayload{
			RequestID: requestID,
			Status:    status,
			Body:      body,
			Error:     errMsg,
		}),
	})
	if err != nil {
		slog.Debug("daemon websocket rpc response marshal failed", "error", err)
		return
	}
	if !c.trySend(frame) {
		// Send buffer full or connection closing — drop the response; the
		// daemon's per-request timeout fires and it falls back to HTTP. A
		// dropped tasks.claim response strands whatever it committed until
		// the daemon's next claim recovers it, so make the drop visible.
		slog.Warn("daemon websocket rpc response dropped",
			"daemon_id", c.identity.DaemonID, "request_id", requestID, "status", status)
	}
}

// handleHeartbeatFrame validates an inbound daemon:heartbeat and hands it to
// the connection's heartbeat worker. The read pump never waits on the
// heartbeat handler: its store round trips would otherwise hold up every
// later frame on this connection, including tasks.claim RPCs.
func (c *client) handleHeartbeatFrame(raw json.RawMessage) {
	if c.hub.heartbeatHandler() == nil {
		// Server doesn't have a heartbeat handler wired — daemon will time
		// out waiting for an ack and fall back to HTTP heartbeat.
		return
	}

	var payload protocol.DaemonHeartbeatRequestPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		slog.Debug("daemon websocket heartbeat invalid payload", "error", err, "daemon_id", c.identity.DaemonID)
		return
	}
	if payload.RuntimeID == "" {
		slog.Debug("daemon websocket heartbeat missing runtime_id", "daemon_id", c.identity.DaemonID)
		return
	}
	if !c.allowsRuntime(payload.RuntimeID) {
		// The connection authenticated for a fixed runtime set; reject any
		// heartbeat for a runtime the client did not register for.
		slog.Warn("daemon websocket heartbeat for unauthorized runtime",
			"daemon_id", c.identity.DaemonID,
			"runtime_id", payload.RuntimeID)
		return
	}
	c.enqueueHeartbeat(payload)
}

func (c *client) writePump() {
	ticker := time.NewTicker(pingPeriod)
	defer func() {
		ticker.Stop()
		c.conn.Close()
	}()

	for {
		select {
		case message, ok := <-c.send:
			c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if !ok {
				c.conn.WriteMessage(websocket.CloseMessage, []byte{})
				return
			}
			if err := c.conn.WriteMessage(websocket.TextMessage, message); err != nil {
				slog.Debug("daemon websocket write error", "error", err, "daemon_id", c.identity.DaemonID)
				return
			}
		case <-ticker.C:
			c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}
