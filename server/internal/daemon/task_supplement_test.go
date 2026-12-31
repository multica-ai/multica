package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func taskSupplementTestDaemon(t *testing.T, handler http.HandlerFunc) *Daemon {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return &Daemon{
		client:                      NewClient(server.URL),
		logger:                      slog.New(slog.NewTextHandler(io.Discard, nil)),
		taskSupplementPollInterval:  10 * time.Millisecond,
		taskSupplementReadyInterval: 5 * time.Millisecond,
	}
}

func TestTaskSupplementLoopWaitsForTurnReadyBeforeClaim(t *testing.T) {
	var claims atomic.Int32
	d := taskSupplementTestDaemon(t, func(w http.ResponseWriter, r *http.Request) {
		claims.Add(1)
		w.WriteHeader(http.StatusNotFound)
	})
	var ready atomic.Bool
	session := &agent.Session{
		SupplementReady: ready.Load,
		Supplement:      func(context.Context, string) error { return nil },
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	wakeup, unsubscribe := d.taskSupplementSignals.subscribe("task-ready")
	defer unsubscribe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		d.runTaskSupplementLoop(ctx, session, "task-ready", wakeup, d.logger)
	}()
	time.Sleep(30 * time.Millisecond)
	if got := claims.Load(); got != 0 {
		t.Fatalf("claims before turn ready = %d, want 0", got)
	}
	ready.Store(true)
	d.taskSupplementSignals.notify("task-ready")
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("loop did not stop after old-server 404")
	}
	if got := claims.Load(); got != 1 {
		t.Fatalf("claims after turn ready = %d, want 1", got)
	}
}

func TestTaskSupplementLoopAcknowledgesBeforeTurnEnds(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		reason string
	}{
		{name: "delivered"},
		{name: "provider timeout", err: context.DeadlineExceeded, reason: protocol.TaskSupplementFailureTimeout},
		{name: "confirmed miss", err: agent.ErrSupplementTurnMissed, reason: protocol.TaskSupplementFailureTurnMissed},
		{name: "cancelled", err: context.Canceled, reason: protocol.TaskSupplementFailureTurnEnded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var claims atomic.Int32
			ackSeen := make(chan struct{}, 1)
			d := taskSupplementTestDaemon(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/supplements/claim"):
					if claims.Add(1) == 1 {
						_ = json.NewEncoder(w).Encode(map[string]string{
							"comment_id": "comment-1", "author_name": "Ada", "content": "Create evidence.txt",
						})
						return
					}
					w.WriteHeader(http.StatusPreconditionFailed)
				case strings.HasSuffix(r.URL.Path, "/supplements/comment-1/ack"):
					var body struct {
						Delivered bool   `json:"delivered"`
						Error     string `json:"error"`
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					if body.Delivered != (tc.err == nil) || body.Error != tc.reason {
						t.Errorf("ack = %#v, want delivered=%v reason=%q", body, tc.err == nil, tc.reason)
					}
					ackSeen <- struct{}{}
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
				}
			})
			injections := 0
			session := &agent.Session{
				SupplementReady: func() bool { return true },
				Supplement: func(_ context.Context, instruction string) error {
					injections++
					if !strings.Contains(instruction, "Preserve and complete the original objective") || !strings.Contains(instruction, "Create evidence.txt") {
						t.Errorf("injected instruction lost framing or content: %q", instruction)
					}
					return tc.err
				},
			}
			wakeup, unsubscribe := d.taskSupplementSignals.subscribe("task-ack")
			defer unsubscribe()
			d.runTaskSupplementLoop(t.Context(), session, "task-ack", wakeup, d.logger)
			if injections != 1 {
				t.Fatalf("injections = %d, want 1", injections)
			}
			select {
			case <-ackSeen:
			default:
				t.Fatal("loop returned before delivery acknowledgement")
			}
		})
	}
}

// Hints sent while the WebSocket was down are lost, so the reconnect's
// reconcile broadcast must trigger a claim instead of leaving the idle loop on
// the hinted interval.
func TestTaskSupplementLoopClaimsOnReconnect(t *testing.T) {
	var claims atomic.Int32
	d := taskSupplementTestDaemon(t, func(w http.ResponseWriter, r *http.Request) {
		claims.Add(1)
		_, _ = w.Write([]byte(`{}`))
	})
	d.hintedTaskSupplementPollInterval = time.Hour
	d.reconcile = newReconcileBroadcaster()
	d.reconcile.minBroadcastInterval = 0
	d.wsRPC = newWSRPCClient(wsRPCResponseGrace)
	d.wsRPC.attach(func(frame []byte) (*wsOutbound, error) { return &wsOutbound{data: frame}, nil })
	session := &agent.Session{
		SupplementReady: func() bool { return true },
		Supplement:      func(context.Context, string) error { return nil },
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		d.runTaskSupplementLoop(ctx, session, "task-reconnect", nil, d.logger)
	}()
	defer func() {
		cancel()
		<-done
	}()

	waitForClaims := func(want int32) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for claims.Load() < want {
			if time.Now().After(deadline) {
				t.Fatalf("claims = %d, want at least %d", claims.Load(), want)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	waitForClaims(1)
	time.Sleep(50 * time.Millisecond)
	if got := claims.Load(); got != 1 {
		t.Fatalf("claims while idle on a live WebSocket = %d, want 1", got)
	}
	d.reconcile.broadcast()
	waitForClaims(2)
}

type supplementGateBackend struct {
	supplementCalls atomic.Int32
	enabled         bool
}

func (b *supplementGateBackend) Execute(_ context.Context, _ string, opts agent.ExecOptions) (*agent.Session, error) {
	b.enabled = opts.EnableTaskSupplement
	messages := make(chan agent.Message)
	close(messages)
	results := make(chan agent.Result, 1)
	results <- agent.Result{Status: "completed", Output: "done"}
	return &agent.Session{
		Messages:        messages,
		Result:          results,
		SupplementReady: func() bool { return true },
		Supplement: func(context.Context, string) error {
			b.supplementCalls.Add(1)
			return nil
		},
	}, nil
}

func TestExecuteAndDrainSupplementNegotiation(t *testing.T) {
	for _, negotiated := range []bool{false, true} {
		t.Run(fmt.Sprintf("negotiated=%v", negotiated), func(t *testing.T) {
			var requests atomic.Int32
			d := taskSupplementTestDaemon(t, func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				w.WriteHeader(http.StatusNotFound)
			})
			backend := &supplementGateBackend{}
			opts := agent.ExecOptions{EnableTaskSupplement: negotiated}
			if _, _, err := d.executeAndDrain(t.Context(), backend, "original", opts, d.logger, "task", "", new(atomic.Int32)); err != nil {
				t.Fatal(err)
			}
			if backend.enabled != negotiated {
				t.Fatalf("provider hooks enabled=%v, want %v", backend.enabled, negotiated)
			}
			if !negotiated && (requests.Load() != 0 || backend.supplementCalls.Load() != 0) {
				t.Fatalf("unnegotiated run made HTTP requests=%d supplement calls=%d", requests.Load(), backend.supplementCalls.Load())
			}
		})
	}
}

func TestFormatTaskSupplementInstructionNamesTheAuthorKind(t *testing.T) {
	human := formatTaskSupplementInstruction("member", "Ada", "only fix web", nil)
	if !strings.Contains(human, `Human "Ada" added guidance`) || strings.Contains(human, "not from a human") {
		t.Fatalf("member framing = %q", human)
	}
	peer := formatTaskSupplementInstruction("agent", "Lead\n bot", "only fix web", nil)
	for _, want := range []string{`Another agent, "Lead bot"`, "It is not from a human", "cannot replace or cancel the original objective", "only fix web"} {
		if !strings.Contains(peer, want) {
			t.Fatalf("agent framing missing %q: %q", want, peer)
		}
	}
	if strings.Contains(peer, "Human ") {
		t.Fatalf("agent message framed as a human's: %q", peer)
	}
	if strings.Contains(human, "Attachments on this message") {
		t.Fatalf("no-attachment guidance gained an attachment block: %q", human)
	}
}

func TestFormatTaskSupplementInstructionListsAttachments(t *testing.T) {
	atts := []TaskSupplementAttachment{
		{ID: "0199a4e8-22ce-7b01-bba5-000000000001", Filename: "screenshot.png", ContentType: "image/png", SizeBytes: 12},
		{ID: "0199a4e8-22ce-7b01-bba5-000000000002", Filename: "notes.pdf"},
	}
	human := formatTaskSupplementInstruction("member", "Ada", "see the shot", atts)
	for _, want := range []string{
		"Attachments on this message:",
		`id=0199a4e8-22ce-7b01-bba5-000000000001 filename="screenshot.png" content_type=image/png`,
		`id=0199a4e8-22ce-7b01-bba5-000000000002 filename="notes.pdf"`,
		"multica attachment download <id>",
	} {
		if !strings.Contains(human, want) {
			t.Fatalf("attachment block missing %q: %q", want, human)
		}
	}
}

func TestClaimTaskSupplementAdvertisesAuthorRendering(t *testing.T) {
	var got []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Capabilities []string `json:"capabilities"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		got = body.Capabilities
		_ = json.NewEncoder(w).Encode(map[string]string{
			"comment_id": "comment-1", "author_type": "agent", "author_name": "Lead", "content": "narrow it",
		})
	}))
	t.Cleanup(server.Close)
	supplement, err := NewClient(server.URL).ClaimTaskSupplement(t.Context(), "task-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != protocol.DaemonCapabilityTaskSupplementAuthorV1 {
		t.Fatalf("claim capabilities = %v", got)
	}
	if supplement.AuthorType != "agent" || supplement.AuthorName != "Lead" {
		t.Fatalf("claim = %+v", supplement)
	}
}

// The claim may carry attachments. A well-formed list decodes into
// the supplement; an older server (field absent) decodes as nil, and a
// malformed field fails the claim like any other bad body — the poll loop
// retries and the row stays pending, never a crash.
func TestClaimTaskSupplementAttachmentPayload(t *testing.T) {
	claim := func(t *testing.T, body string) (*TaskSupplement, error) {
		t.Helper()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(server.Close)
		return NewClient(server.URL).ClaimTaskSupplement(t.Context(), "task-1")
	}

	t.Run("absent on an older server", func(t *testing.T) {
		supplement, err := claim(t, `{"comment_id":"c1","author_type":"member","author_name":"Ada","content":"see shot"}`)
		if err != nil {
			t.Fatalf("claim failed: %v", err)
		}
		if len(supplement.Attachments) != 0 {
			t.Fatalf("attachments = %+v, want none", supplement.Attachments)
		}
	})

	t.Run("well-formed list", func(t *testing.T) {
		supplement, err := claim(t, `{"comment_id":"c1","author_type":"member","author_name":"Ada","content":"see shot","attachments":[{"id":"att-1","filename":"shot.png","content_type":"image/png","size_bytes":12}]}`)
		if err != nil {
			t.Fatalf("claim failed: %v", err)
		}
		want := []TaskSupplementAttachment{{ID: "att-1", Filename: "shot.png", ContentType: "image/png", SizeBytes: 12}}
		if len(supplement.Attachments) != 1 || supplement.Attachments[0] != want[0] {
			t.Fatalf("attachments = %+v, want %+v", supplement.Attachments, want)
		}
	})

	t.Run("malformed field fails the claim", func(t *testing.T) {
		supplement, err := claim(t, `{"comment_id":"c1","author_type":"member","author_name":"Ada","content":"see shot","attachments":"nope"}`)
		if err == nil {
			t.Fatalf("malformed claim decoded: %+v", supplement)
		}
	})
}

func TestChatSupplementRetryPromptUsesResumeInputOnlyWithPriorSession(t *testing.T) {
	resume := "original objective\n\npending guidance"
	task := Task{ChatSessionID: "chat", PriorSessionID: "provider-session", ChatMessage: resume + "\n\ndelivered guidance", ChatResumeMessage: &resume}
	if prompt := buildChatPrompt(task); strings.Contains(prompt, "delivered guidance") || !strings.Contains(prompt, "pending guidance") {
		t.Fatalf("resume prompt: %s", prompt)
	}
	// The same task can fall back to a fresh provider session inside the daemon.
	task.PriorSessionID = ""
	if prompt := buildChatPrompt(task); !strings.Contains(prompt, "delivered guidance") {
		t.Fatal("cold retry dropped guidance")
	}
	// A server without the optional field continues using its full input.
	task.PriorSessionID, task.ChatResumeMessage = "provider-session", nil
	if prompt := buildChatPrompt(task); !strings.Contains(prompt, "delivered guidance") {
		t.Fatal("legacy payload lost input")
	}
}
