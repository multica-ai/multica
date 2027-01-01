package substratebridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// This file is the M2 internal port of the go.ate.dev/substrate ate-api/v1
// surface the bridge needs. The substrate module declares go 1.27 (the
// Multica server pins go 1.26), so rather than adding the module dependency
// the bridge compiles against these hand-ported types. Field names and
// JSON shapes mirror api/ateapi/v1/ateapi.proto@v1.0.0; the mapping notes
// below call out the proto source of each type so the M5 adapter can swap
// this file for generated bindings without touching run logic.
//
// Transport: the real ate-api is gRPC. The M2 port speaks HTTP+JSON against
// Config.AteURL; M5's adapter (real substrate control plane) replaces the
// client while keeping the AteAPI interface. Types here are therefore a
// stable seam, not a wire commitment.

// AteAPI is the subset of the AteAPI gRPC surface the bridge uses. The
// methods map 1:1 onto AteAPI/ateapi.proto service RPCs of the same name.
type AteAPI interface {
	// CreateActorTemplate creates a new ActorTemplate revision. Creating a
	// template whose name already exists is ErrAlreadyExists; templates are
	// immutable, so the bridge treats that error as "revision already
	// compiled" and reuses it (compile.go).
	CreateActorTemplate(ctx context.Context, req *CreateActorTemplateRequest) (*ActorTemplate, error)
	// GetActorTemplate returns a template revision.
	GetActorTemplate(ctx context.Context, req *GetActorTemplateRequest) (*ActorTemplate, error)
	// CreateActor creates an actor pinned to a template revision.
	CreateActor(ctx context.Context, req *CreateActorRequest) (*Actor, error)
	// GetActor returns the actor, including its status (state, template ref).
	GetActor(ctx context.Context, req *GetActorRequest) (*Actor, error)
	// DeleteActor deletes the actor and its durable volumes.
	DeleteActor(ctx context.Context, req *DeleteActorRequest) error
	// ResumeActor boots the actor. It returns only after every container's
	// wakeup probe has answered HTTP 200 (proto: "ResumeActor returns only
	// after the probe answers HTTP 200"), so a successful return is the
	// platform-side readiness barrier the bridge relies on. For a suspended
	// actor it resumes from the latest snapshot; for a never-resumed actor
	// it cold-boots from the template image.
	ResumeActor(ctx context.Context, req *ResumeActorRequest) (*ResumeActorResponse, error)
	// SuspendActor suspends the actor and captures a snapshot per its
	// template's snapshot_config. Options select the durability mode.
	SuspendActor(ctx context.Context, req *SuspendActorRequest) error
	// UpsertActorEgressPolicy sets the actor's singleton egress policy
	// (proto: "There is only ever one EgressPolicy per Actor, named
	// default, and it is created under the parent Actor."). The bridge
	// upserts it right after creating the actor, before the first resume.
	UpsertActorEgressPolicy(ctx context.Context, req *UpsertActorEgressPolicyRequest) (*EgressPolicy, error)
}

// Sentinel errors the AteAPI implementations return; the M5 gRPC adapter
// maps codes.NotFound and codes.AlreadyExists onto these.
var (
	ErrNotFound       = errors.New("substrate: not found")
	ErrAlreadyExists  = errors.New("substrate: already exists")
	ErrFailedPrecond  = errors.New("substrate: failed precondition")
	ErrActorCrashed   = errors.New("substrate: actor crashed")
	ErrUnimplemented  = errors.New("substrate: unimplemented")
	errUnresumable    = errors.New("substrate: actor is not resumable")
	errSessionExpired = errors.New("substrate: actor session expired")
)

// ResourceMetadata is the common resource metadata shared by all Substrate
// resources (proto ResourceMetadata): name, uid, version and timestamps.
type ResourceMetadata struct {
	Name      string `json:"name,omitempty"`
	UID       string `json:"uid,omitempty"`
	Version   int64  `json:"version,omitempty"`
	CreatedAt string `json:"created_at,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

// ObjectRef references a Substrate resource by its atespace and name
// (proto ObjectRef).
type ObjectRef struct {
	Atespace string `json:"atespace,omitempty"`
	Name     string `json:"name,omitempty"`
}

// EnvVar is one environment variable of a container (proto EnvVar). The
// proto caps value at 32KiB; the compiler enforces the same bound.
type EnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// WakeupProbe is an HTTP GET readiness probe the platform runs against a
// container while resuming it (proto WakeupProbe): ResumeActor returns only
// after the probe answers 200.
type WakeupProbe struct {
	HTTPGet *WakeupProbeHTTPGet `json:"http_get"`
}

// WakeupProbeHTTPGet is the HTTP GET probe spec (proto WakeupProbeHTTPGet).
type WakeupProbeHTTPGet struct {
	Path string `json:"path"`
	Port int    `json:"port"`
	// TimeoutSeconds is bounded 1..3600 by the proto.
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
}

// Volume is one volume of a container (proto Volume). The union tag picks
// the source kind; the bridge uses only DurableDirVolumeSource — the
// per-issue workdir that persists across resumes and participates in
// snapshots (design note: "per-issue workdir → DurableDir + VOLUMES
// snapshots").
type Volume struct {
	Name string `json:"name"`

	// DurableDir is set when this volume is a DurableDirVolumeSource.
	DurableDir *DurableDirVolumeSource `json:"durable_dir,omitempty"`
}

// DurableDirVolumeSource marks a directory as durable (proto
// DurableDirVolumeSource): it persists across resumes and is carried in
// snapshots.
type DurableDirVolumeSource struct {
	// Path within the container filesystem, e.g. /data.
	Path string `json:"path,omitempty"`
}

// SnapshotConfig is the template's snapshot policy (proto SnapshotConfig).
// The PoC pins preferred_fidelity to VOLUMES: cold-boot on resume with the
// durable volume restored — the actor keeps its workdir across runs without
// depending on memory-capture fidelity.
type SnapshotConfig struct {
	// PreferredFidelity is a SnapshotFidelity value name
	// ("SNAPSHOT_FIDELITY_VOLUMES" in the PoC; MEMORY/ROOTFS are not used
	// by M2 — see doc.go for the rationale).
	PreferredFidelity string `json:"preferred_fidelity"`
}

// Resources is the container resource request (proto Resources). Both
// fields are required by the proto.
type Resources struct {
	CpuMillicores int64 `json:"cpu_millicores"`
	MemoryBytes   int64 `json:"memory_bytes"`
}

// EgressRule mirrors proto EgressRule: the union of HTTP, HTTPS
// (intercepted) and TLS passthrough allows. The PoC bridge issues only
// HTTPS rules.
type EgressRule struct {
	// HTTPS allows HTTPS traffic to the named hosts, intercepted by the
	// gateway so policy is enforced per request.
	HTTPS *EgressHTTPSRule `json:"https,omitempty"`
	// HTTP allows cleartext HTTP to the named hosts.
	HTTP *EgressHTTPRule `json:"http,omitempty"`
}

// EgressHTTPSRule mirrors proto HttpsRule: host patterns plus an
// optional path allow-list.
type EgressHTTPSRule struct {
	HostPatterns []string `json:"host_patterns,omitempty"`
}

// EgressHTTPRule mirrors proto HttpRule: host patterns plus an optional
// path allow-list.
type EgressHTTPRule struct {
	HostPatterns []string `json:"host_patterns,omitempty"`
}

// ActorTemplate is one immutable revision of the actor template (proto
// ActorTemplate). All fields except the golden egress policy are required
// by the proto; the compiler always sets them.
type ActorTemplate struct {
	Metadata ResourceMetadata `json:"metadata"`

	// WorkerSelector constrains which substrate workers may host actors
	// created from this template (proto worker_selector).
	WorkerSelector map[string]string `json:"worker_selector,omitempty"`

	// Containers: 1..10 containers, each with a digest-pinned image, its
	// own env (literal values only), wakeup probe and mounts.
	Containers []*Container `json:"containers"`

	// Volumes: 0..32 volumes; the PoC uses exactly one durable dir.
	Volumes []*Volume `json:"volumes,omitempty"`

	// SnapshotConfig is required by the proto.
	SnapshotConfig *SnapshotConfig `json:"snapshot_config"`

	// Resources is required by the proto.
	Resources *Resources `json:"resources"`

	// GoldenEgressPolicy optionally sets the egress baseline baked into
	// every actor created from this template (proto golden_egress_policy).
	GoldenEgressPolicy *EgressPolicyTemplate `json:"golden_egress_policy,omitempty"`
}

// EgressPolicyTemplate mirrors proto EgressPolicyTemplate: the rule set
// compiled into a template as its golden egress policy.
type EgressPolicyTemplate struct {
	Rules []*EgressRule `json:"rules"`
}

// EgressPolicy is the actor's singleton egress policy (proto EgressPolicy):
// created via UpsertActorEgressPolicy under the parent actor, named
// "default".
type EgressPolicy struct {
	Metadata ResourceMetadata     `json:"metadata"`
	Spec     EgressPolicyTemplate `json:"spec"`
}

// Container is one container of a template/actor (proto Container). The
// image must be digest-pinned (M4 pins it; M2 accepts what the bridge is
// configured with and digests the resolved reference).
type Container struct {
	Name    string    `json:"name"`
	Image   string    `json:"image"`
	Command []string  `json:"command,omitempty"`
	Args    []string  `json:"args,omitempty"`
	Env     []*EnvVar `json:"env,omitempty"`
	Mounts  []*Volume `json:"mounts,omitempty"`
	// WakeupProbe is required for at least one container when the bridge
	// relies on ResumeActor readiness semantics (it does).
	WakeupProbe *WakeupProbe `json:"wakeup_probe,omitempty"`
}

// ActorState names the actor lifecycle states (proto ActorState).
const (
	ActorStateUnspecified = "ACTOR_STATE_UNSPECIFIED"
	ActorStateResuming    = "ACTOR_STATE_RESUMING"
	ActorStateRunning     = "ACTOR_STATE_RUNNING"
	ActorStateSuspending  = "ACTOR_STATE_SUSPENDING"
	ActorStateSuspended   = "ACTOR_STATE_SUSPENDED"
	ActorStateCrashed     = "ACTOR_STATE_CRASHED"
	ActorStateDeleting    = "ACTOR_STATE_DELETING"
	ActorStateReverting   = "ACTOR_STATE_REVERTING"
)

// Actor is one substrate actor (proto Actor): created from a template
// revision, optionally with a per-actor worker selector override, carrying
// an immutable source_tag for lineage.
type Actor struct {
	Metadata ResourceMetadata `json:"metadata"`

	// ActorTemplate references the template revision the actor is pinned
	// to. Required by the proto.
	ActorTemplate ObjectRef `json:"actor_template"`

	// WorkerSelector optionally overrides the template's selector for this
	// actor (applies on the next ResumeActor, per the proto).
	WorkerSelector map[string]string `json:"worker_selector,omitempty"`

	// SourceTag is immutable and reserved for platform lineage (proto:
	// "source_tag is immutable once set"), so the bridge never sets it —
	// Multica's ownership is carried by the actor name namespace and this
	// doc, not by user-mutable metadata.
	SourceTag string `json:"source_tag,omitempty"`

	Status *ActorStatus `json:"status,omitempty"`
}

// ActorStatus is the observed actor state (proto ActorStatus).
type ActorStatus struct {
	State string `json:"state,omitempty"`
}

// DurabilityMode names the SuspendActor snapshot durability modes (proto
// DurabilityMode). ASYNCHRONOUS returns once the snapshot reaches local
// durable storage; SYNCHRONOUS waits for remote durability. The PoC
// suspends asynchronously at the turn boundary and synchronously on
// shutdown.
const (
	DurabilityAsync    = "DURABILITY_MODE_ASYNCHRONOUS"
	DurabilitySync     = "DURABILITY_MODE_SYNCHRONOUS"
	DurabilityUnparsed = "DURABILITY_MODE_UNSPECIFIED"
)

// Request/response shapes (proto requests with the same names).
type CreateActorTemplateRequest struct {
	ActorTemplate *ActorTemplate `json:"actor_template"`
	Atespace      string         `json:"atespace"`
}
type GetActorTemplateRequest struct {
	ObjectRef ObjectRef `json:"object_ref"`
}
type CreateActorRequest struct {
	Actor    *Actor  `json:"actor"`
	Atespace string  `json:"atespace"`
	Wait     *WaitOp `json:"wait,omitempty"`
}
type GetActorRequest struct {
	ObjectRef ObjectRef `json:"object_ref"`
}
type DeleteActorRequest struct {
	ObjectRef ObjectRef `json:"object_ref"`
}
type ResumeActorRequest struct {
	ObjectRef ObjectRef `json:"object_ref"`
}
type ResumeActorResponse struct {
	// Resumed is true when the actor was resumed from an existing snapshot
	// and false when it cold-booted (proto ResumeActorResponse.resumed).
	Resumed bool `json:"resumed"`
}
type SuspendActorRequest struct {
	ObjectRef ObjectRef       `json:"object_ref"`
	Options   *SuspendOptions `json:"options,omitempty"`
}
type SuspendOptions struct {
	DurabilityMode string `json:"durability_mode,omitempty"`
}
type UpsertActorEgressPolicyRequest struct {
	Actor    ObjectRef     `json:"actor"`
	Egress   *EgressPolicy `json:"egress_policy"`
	Atespace string        `json:"atespace"`
}

// WaitOp mirrors proto WaitOp: requests wait for the operation to reach a
// terminal state (WAIT_OP_RESULT_WAIT) before returning.
type WaitOp struct {
	// Wait is always true on bridge calls: every write must be durable
	// before the bridge proceeds.
	Wait bool `json:"wait,omitempty"`
}

// EgressPolicyName is the singleton egress policy resource name every
// actor carries (proto: "named default").
const EgressPolicyName = "default"

// AteClientConfig configures the HTTP transport of the M2 AteAPI client.
type AteClientConfig struct {
	// BaseURL is the AteAPI endpoint, e.g. https://ate.example.com.
	BaseURL string
	// Token authenticates the bridge to the control plane (M2 bearer
	// token; M5 wiring finalizes the credential).
	Token string
	// HTTPClient is optional; http.DefaultClient is used when nil.
	HTTPClient *http.Client
	// Timeout is the default per-call deadline applied when the caller's
	// context carries none. A caller deadline (e.g. ResumeActor's
	// ResumeTimeout) always wins: the transport never truncates a call
	// short of what the run logic asked for (W6). Default: 30s.
	Timeout time.Duration
}

// NewAteClient builds the M2 HTTP transport of AteAPI. It is deliberately
// small: JSON over POST with bearer auth, non-2xx mapped to the sentinel
// errors above. The M5 adapter replaces it; the bridge's run logic never
// sees the transport.
func NewAteClient(cfg AteClientConfig) AteAPI {
	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	client := cfg.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	// W6: a client-level Timeout would truncate calls to its own ceiling
	// and silently override a longer caller deadline (e.g. ResumeTimeout).
	// Per-call deadlines come solely from the caller's context instead.
	if client.Timeout != 0 {
		cl := *client
		cl.Timeout = 0
		client = &cl
	}
	return &ateClient{cfg: cfg, http: client, timeout: timeout}
}

type ateClient struct {
	cfg     AteClientConfig
	http    *http.Client
	timeout time.Duration
}

// call performs one AteAPI request. The path mirrors the gRPC method names
// (POST /v1/…/:method); the M5 adapter finalizes the real wire shape.
func (c *ateClient) call(ctx context.Context, method string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("ate: encode %s: %w", method, err)
	}
	// W6: the caller's deadline wins when present (ResumeActor derives a
	// 2-minute budget from ResumeTimeout); the client default only applies
	// to contexts without one.
	callCtx := ctx
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		callCtx, cancel = context.WithTimeout(ctx, c.timeout)
		defer cancel()
	}
	url := strings.TrimRight(c.cfg.BaseURL, "/") + method
	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("ate: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if c.cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.cfg.Token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("ate: %s: %w", method, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return fmt.Errorf("ate: %s: read response: %w", method, err)
	}
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return ErrNotFound
	case resp.StatusCode == http.StatusConflict:
		return ErrAlreadyExists
	case resp.StatusCode >= 400:
		return fmt.Errorf("ate: %s: status %d: %s", method, resp.StatusCode, strings.TrimSpace(string(data)))
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("ate: %s: decode response: %w", method, err)
		}
	}
	return nil
}

func (c *ateClient) CreateActorTemplate(ctx context.Context, req *CreateActorTemplateRequest) (*ActorTemplate, error) {
	var out ActorTemplate
	if err := c.call(ctx, "/v1/actorTemplates:create", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
func (c *ateClient) GetActorTemplate(ctx context.Context, req *GetActorTemplateRequest) (*ActorTemplate, error) {
	var out ActorTemplate
	if err := c.call(ctx, "/v1/actorTemplates:get", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
func (c *ateClient) CreateActor(ctx context.Context, req *CreateActorRequest) (*Actor, error) {
	var out Actor
	if err := c.call(ctx, "/v1/actors:create", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
func (c *ateClient) GetActor(ctx context.Context, req *GetActorRequest) (*Actor, error) {
	var out Actor
	if err := c.call(ctx, "/v1/actors:get", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
func (c *ateClient) DeleteActor(ctx context.Context, req *DeleteActorRequest) error {
	return c.call(ctx, "/v1/actors:delete", req, nil)
}
func (c *ateClient) ResumeActor(ctx context.Context, req *ResumeActorRequest) (*ResumeActorResponse, error) {
	var out ResumeActorResponse
	if err := c.call(ctx, "/v1/actors:resume", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
func (c *ateClient) SuspendActor(ctx context.Context, req *SuspendActorRequest) error {
	return c.call(ctx, "/v1/actors:suspend", req, nil)
}
func (c *ateClient) UpsertActorEgressPolicy(ctx context.Context, req *UpsertActorEgressPolicyRequest) (*EgressPolicy, error) {
	var out EgressPolicy
	if err := c.call(ctx, "/v1/actors:upsertEgressPolicy", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// FakeAte is the in-memory AteAPI double used by the bridge tests and by
// cmd/substrate-runtime's --check dry-run. It is not wired into production
// claim paths. Calls are recorded for assertions; ResumeActor returns
// immediately unless resumeDelay is set; failures can be injected per
// method.
type FakeAte struct {
	mu          sync.Mutex
	templates   map[string]*ActorTemplate
	actors      map[string]*actorRecord
	Calls       []string
	ResumeDelay time.Duration
	// Failures maps method name → error, returned (and consumed) by the
	// next call to that method.
	Failures map[string]error

	// Resume concurrency observability (W1 test support).
	activeResumes int32
	maxResumes    int32
}

type actorRecord struct {
	actor     *Actor
	suspended bool
}

// NewFakeAte returns an empty FakeAte.
func NewFakeAte() *FakeAte {
	return &FakeAte{
		templates: map[string]*ActorTemplate{},
		actors:    map[string]*actorRecord{},
		Failures:  map[string]error{},
	}
}

func (f *FakeAte) method(ctx context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, name)
	if err := f.Failures[name]; err != nil {
		delete(f.Failures, name)
		return err
	}
	return nil
}

func (f *FakeAte) CreateActorTemplate(_ context.Context, req *CreateActorTemplateRequest) (*ActorTemplate, error) {
	if err := f.method(context.Background(), "CreateActorTemplate"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	key := req.Atespace + "/" + req.ActorTemplate.Metadata.Name
	if _, ok := f.templates[key]; ok {
		return nil, ErrAlreadyExists
	}
	cp := *req.ActorTemplate
	req.ActorTemplate.Metadata.UID = "tpl-" + req.ActorTemplate.Metadata.Name
	req.ActorTemplate.Metadata.Version = 1
	f.templates[key] = req.ActorTemplate
	return &cp, nil
}

func (f *FakeAte) GetActorTemplate(_ context.Context, req *GetActorTemplateRequest) (*ActorTemplate, error) {
	if err := f.method(context.Background(), "GetActorTemplate"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	key := req.ObjectRef.Atespace + "/" + req.ObjectRef.Name
	tpl, ok := f.templates[key]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *tpl
	return &cp, nil
}

func (f *FakeAte) CreateActor(_ context.Context, req *CreateActorRequest) (*Actor, error) {
	if err := f.method(context.Background(), "CreateActor"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	key := req.Atespace + "/" + req.Actor.Metadata.Name
	if _, ok := f.actors[key]; ok {
		return nil, ErrAlreadyExists
	}
	req.Actor.Metadata.UID = "actor-" + req.Actor.Metadata.Name
	req.Actor.Metadata.Version = 1
	f.actors[key] = &actorRecord{actor: req.Actor, suspended: true}
	cp := *req.Actor
	return &cp, nil
}

func (f *FakeAte) GetActor(_ context.Context, req *GetActorRequest) (*Actor, error) {
	if err := f.method(context.Background(), "GetActor"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	key := req.ObjectRef.Atespace + "/" + req.ObjectRef.Name
	rec, ok := f.actors[key]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *rec.actor
	cp.Status = &ActorStatus{}
	if rec.suspended {
		cp.Status.State = ActorStateSuspended
	} else {
		cp.Status.State = ActorStateRunning
	}
	return &cp, nil
}

func (f *FakeAte) DeleteActor(_ context.Context, req *DeleteActorRequest) error {
	if err := f.method(context.Background(), "DeleteActor"); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	key := req.ObjectRef.Atespace + "/" + req.ObjectRef.Name
	if _, ok := f.actors[key]; !ok {
		return ErrNotFound
	}
	delete(f.actors, key)
	return nil
}

func (f *FakeAte) ResumeActor(ctx context.Context, req *ResumeActorRequest) (*ResumeActorResponse, error) {
	if err := f.method(ctx, "ResumeActor"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	rec, ok := f.actors[req.ObjectRef.Atespace+"/"+req.ObjectRef.Name]
	if !ok {
		f.mu.Unlock()
		return nil, ErrNotFound
	}
	resumed := rec.suspended && rec.actor.Metadata.UID != ""
	rec.suspended = false
	f.activeResumes++
	if f.activeResumes > f.maxResumes {
		f.maxResumes = f.activeResumes
	}
	f.mu.Unlock()
	if f.ResumeDelay > 0 {
		select {
		case <-time.After(f.ResumeDelay):
		case <-ctx.Done():
			f.mu.Lock()
			f.activeResumes--
			f.mu.Unlock()
			return nil, ctx.Err()
		}
	}
	f.mu.Lock()
	f.activeResumes--
	f.mu.Unlock()
	return &ResumeActorResponse{Resumed: resumed}, nil
}

// ConcurrentResumes returns the peak number of concurrently in-flight
// ResumeActor calls (W1 test support).
func (f *FakeAte) PeakConcurrentResumes() int32 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.maxResumes
}

func (f *FakeAte) SuspendActor(_ context.Context, req *SuspendActorRequest) error {
	if err := f.method(context.Background(), "SuspendActor"); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	rec, ok := f.actors[req.ObjectRef.Atespace+"/"+req.ObjectRef.Name]
	if !ok {
		return ErrNotFound
	}
	rec.suspended = true
	return nil
}

func (f *FakeAte) UpsertActorEgressPolicy(_ context.Context, req *UpsertActorEgressPolicyRequest) (*EgressPolicy, error) {
	if err := f.method(context.Background(), "UpsertActorEgressPolicy"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	key := req.Atespace + "/" + req.Actor.Name
	if _, ok := f.actors[key]; !ok {
		return nil, ErrNotFound
	}
	return &EgressPolicy{Metadata: ResourceMetadata{Name: EgressPolicyName}, Spec: req.Egress.Spec}, nil
}

// ActorNames returns the names of all actors known to the fake (test
// assertion helper).
func (f *FakeAte) ActorNames() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	names := make([]string, 0, len(f.actors))
	for k := range f.actors {
		names = append(names, k)
	}
	return names
}

// TemplateNames returns the names of all templates known to the fake.
func (f *FakeAte) TemplateNames() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	names := make([]string, 0, len(f.templates))
	for k := range f.templates {
		names = append(names, k)
	}
	return names
}
