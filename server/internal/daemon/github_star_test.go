package daemon

import (
	"context"
	"errors"
	"os/exec"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestBuildNonInteractiveGhEnv(t *testing.T) {
	env := buildNonInteractiveGhEnv([]string{"PATH=/usr/bin", "GH_PROMPT_DISABLED=0"})
	want := map[string]string{
		"GH_PROMPT_DISABLED":              "1",
		"GH_NO_UPDATE_NOTIFIER":           "1",
		"GH_NO_EXTENSION_UPDATE_NOTIFIER": "1",
		"GH_SPINNER_DISABLED":             "1",
		"GH_PAGER":                        "",
		"NO_COLOR":                        "1",
		"CLICOLOR_FORCE":                  "0",
		"GH_FORCE_TTY":                    "",
		"GH_DEBUG":                        "",
		"GH_TELEMETRY":                    "false",
	}
	for k, v := range want {
		if !slices.Contains(env, k+"="+v) {
			t.Errorf("env missing %s=%s (got %v)", k, v, env)
		}
	}

	custom := buildNonInteractiveGhEnv([]string{"GH_TELEMETRY=true"})
	if !slices.Contains(custom, "GH_TELEMETRY=true") || slices.Contains(custom, "GH_TELEMETRY=false") {
		t.Errorf("explicit GH_TELEMETRY was clobbered: %v", custom)
	}
}

func TestGithubStarServiceCheckAndCache(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	var calls atomic.Int32
	var gotName string
	var gotArgs []string

	svc := &githubStarService{
		exec: func(_ context.Context, name string, args []string, _ []string) (ghExecResult, error) {
			calls.Add(1)
			gotName = name
			gotArgs = slices.Clone(args)
			return ghExecResult{stdout: "HTTP/2.0 204 No Content\r\n"}, nil
		},
		goos: "darwin",
		env:  func() []string { return nil },
		now:  func() time.Time { return now },
	}

	if got := svc.Check(context.Background()); got != protocol.GithubStarStatusStarred {
		t.Fatalf("Check() = %q, want %q", got, protocol.GithubStarStatusStarred)
	}
	wantArgs := []string{"api", "--hostname", "github.com", "--include", "user/starred/multica-ai/multica"}
	if gotName != "gh" || !reflect.DeepEqual(gotArgs, wantArgs) {
		t.Fatalf("exec = (%q, %v), want (gh, %v)", gotName, gotArgs, wantArgs)
	}
	// Cached within 10 minutes.
	now = now.Add(5 * time.Minute)
	if got := svc.Check(context.Background()); got != protocol.GithubStarStatusStarred {
		t.Fatalf("cached Check() = %q, want %q", got, protocol.GithubStarStatusStarred)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", calls.Load())
	}
	// Re-probes after 10 minutes.
	now = now.Add(6 * time.Minute)
	_ = svc.Check(context.Background())
	if calls.Load() != 2 {
		t.Fatalf("calls after TTL = %d, want 2", calls.Load())
	}
}

func TestGithubStarServiceStatusClassification(t *testing.T) {
	cases := []struct {
		name   string
		res    ghExecResult
		err    error
		want   string
	}{
		{
			name: "confirmed 200 is starred",
			res:  ghExecResult{stdout: "HTTP/1.1 200 OK\r\n"},
			want: protocol.GithubStarStatusStarred,
		},
		{
			name: "confirmed 404 is not_starred",
			res:  ghExecResult{stderr: "gh: Not Found (HTTP 404)"},
			err:  errors.New("exit status 1"),
			want: protocol.GithubStarStatusNotStarred,
		},
		{
			name: "403 bot or installation token stays unavailable",
			res:  ghExecResult{stderr: "gh: Resource not accessible by integration (HTTP 403)"},
			err:  errors.New("exit status 1"),
			want: protocol.GithubStarStatusUnavailable,
		},
		{
			name: "401 unauthenticated stays unavailable",
			res:  ghExecResult{stderr: "HTTP/2.0 401 Unauthorized"},
			err:  errors.New("exit status 1"),
			want: protocol.GithubStarStatusUnavailable,
		},
		{
			name: "missing gh binary stays unavailable",
			err:  exec.ErrNotFound,
			want: protocol.GithubStarStatusUnavailable,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := &githubStarService{
				exec: func(_ context.Context, _ string, _ []string, _ []string) (ghExecResult, error) {
					return tc.res, tc.err
				},
				goos: "linux",
				env:  func() []string { return nil },
				now:  time.Now,
			}
			if got := svc.Check(context.Background()); got != tc.want {
				t.Fatalf("Check() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestGithubStarServiceWindowsWSLFallbackConsistency(t *testing.T) {
	var invocations []string
	svc := &githubStarService{
		exec: func(_ context.Context, name string, args []string, _ []string) (ghExecResult, error) {
			invocations = append(invocations, name+":"+args[0])
			if name == "gh" {
				return ghExecResult{}, exec.ErrNotFound
			}
			if name == "wsl.exe" && slices.Contains(args, "-X") && slices.Contains(args, "PUT") {
				return ghExecResult{}, nil
			}
			return ghExecResult{stderr: "HTTP/2.0 404 Not Found"}, errors.New("exit status 1")
		},
		goos: "windows",
		env:  func() []string { return nil },
		now:  time.Now,
	}

	if got := svc.Check(context.Background()); got != protocol.GithubStarStatusNotStarred {
		t.Fatalf("Check() = %q, want %q", got, protocol.GithubStarStatusNotStarred)
	}
	if ok := svc.Star(context.Background()); !ok {
		t.Fatalf("Star() = false, want true")
	}
	want := []string{"gh:api", "wsl.exe:--", "gh:api", "wsl.exe:--"}
	if !reflect.DeepEqual(invocations, want) {
		t.Fatalf("invocations = %v, want %v", invocations, want)
	}
	if got := svc.Check(context.Background()); got != protocol.GithubStarStatusStarred {
		t.Fatalf("post-star Check() = %q, want %q", got, protocol.GithubStarStatusStarred)
	}
}

func TestGithubStarServiceStaleCheckDoesNotClobberStar(t *testing.T) {
	checkStarted := make(chan struct{})
	releaseCheck := make(chan struct{})

	svc := &githubStarService{
		exec: func(_ context.Context, _ string, args []string, _ []string) (ghExecResult, error) {
			if slices.Contains(args, "PUT") {
				return ghExecResult{}, nil
			}
			close(checkStarted)
			<-releaseCheck
			return ghExecResult{stderr: "HTTP/2.0 404 Not Found"}, errors.New("exit status 1")
		},
		goos: "darwin",
		env:  func() []string { return nil },
		now:  time.Now,
	}

	var wg sync.WaitGroup
	var checkResult string
	wg.Add(1)
	go func() {
		defer wg.Done()
		checkResult = svc.Check(context.Background())
	}()

	<-checkStarted
	if ok := svc.Star(context.Background()); !ok {
		t.Fatalf("Star() = false, want true")
	}
	close(releaseCheck)
	wg.Wait()

	if checkResult != protocol.GithubStarStatusStarred {
		t.Fatalf("in-flight Check() returned %q, want %q after concurrent Star()", checkResult, protocol.GithubStarStatusStarred)
	}
	if got := svc.Check(context.Background()); got != protocol.GithubStarStatusStarred {
		t.Fatalf("subsequent Check() = %q, want %q", got, protocol.GithubStarStatusStarred)
	}
}

type fakeGithubStarRelayClient struct {
	mu       sync.Mutex
	queue    []*protocol.DaemonGithubStarRequest
	reported map[string]protocol.DaemonGithubStarResultRequest
}

func (f *fakeGithubStarRelayClient) ClaimGithubStarRequest(_ context.Context, _ string) (*protocol.DaemonGithubStarRequest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.queue) == 0 {
		return nil, nil
	}
	req := f.queue[0]
	f.queue = f.queue[1:]
	return req, nil
}

func (f *fakeGithubStarRelayClient) ReportGithubStarResult(_ context.Context, _, requestID string, result protocol.DaemonGithubStarResultRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.reported == nil {
		f.reported = make(map[string]protocol.DaemonGithubStarResultRequest)
	}
	f.reported[requestID] = result
	return nil
}

func TestDaemonHandleGithubStarPendingWork(t *testing.T) {
	d := &Daemon{
		githubStar: &githubStarService{
			exec: func(_ context.Context, _ string, args []string, _ []string) (ghExecResult, error) {
				if slices.Contains(args, "PUT") {
					return ghExecResult{}, nil
				}
				return ghExecResult{stderr: "HTTP/2.0 404 Not Found"}, errors.New("exit status 1")
			},
			goos: "darwin",
			env:  func() []string { return nil },
			now:  time.Now,
		},
	}
	client := &fakeGithubStarRelayClient{
		queue: []*protocol.DaemonGithubStarRequest{
			{RequestID: "req-check", Action: protocol.GithubStarActionCheck},
			{RequestID: "req-star", Action: protocol.GithubStarActionStar},
			{RequestID: "req-bogus", Action: "delete_everything"},
		},
	}

	d.handleGithubStarPendingWorkWithClient(context.Background(), "rt-1", client)

	if got := client.reported["req-check"]; got.Status != protocol.GithubStarStatusNotStarred {
		t.Fatalf("req-check reported %+v, want status=not_starred", got)
	}
	if got := client.reported["req-star"]; !got.OK {
		t.Fatalf("req-star reported %+v, want ok=true", got)
	}
	if got := client.reported["req-bogus"]; got.Status != protocol.GithubStarStatusUnavailable || got.OK {
		t.Fatalf("req-bogus reported %+v, want unavailable/false", got)
	}
}
