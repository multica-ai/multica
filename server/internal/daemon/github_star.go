package daemon

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Hardcoded target repository & host. Daemon endpoints accept only the action
// ("check" or "star") and never a repository, host, or CLI flag so the daemon
// can never be repurposed into an arbitrary GitHub write primitive or diverted
// by a user's GH_HOST override (e.g. GHES).
const (
	multicaGithubRepo     = "multica-ai/multica"
	multicaGithubHost     = "github.com"
	ghStarTimeout         = 15 * time.Second
	ghStarCacheTTL        = 10 * time.Minute
	ghStarFailureCacheTTL = 60 * time.Second
	maxGithubStarClaims   = 4
)

var (
	ghHTTP2xxRe = regexp.MustCompile(`HTTP/\S+\s+(?:200|204)\b`)
	ghHTTP404Re = regexp.MustCompile(`\bHTTP\s+404\b|HTTP/\S+\s+404\b`)
)

type ghExecResult struct {
	stdout string
	stderr string
}

type ghExecFunc func(ctx context.Context, name string, args []string, env []string) (ghExecResult, error)

func defaultExecGh(ctx context.Context, name string, args []string, env []string) (ghExecResult, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	configureGhCmd(cmd)
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return ghExecResult{stdout: stdout.String(), stderr: stderr.String()}, err
}

func isGhCommandNotFound(err error) bool {
	return errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist)
}

// buildNonInteractiveGhEnv sets gh non-interactive variables without clobbering
// an explicit GH_TELEMETRY setting from the user's environment.
func buildNonInteractiveGhEnv(baseEnv []string) []string {
	overrides := map[string]string{
		"GH_PROMPT_DISABLED":              "1",
		"GH_NO_UPDATE_NOTIFIER":           "1",
		"GH_NO_EXTENSION_UPDATE_NOTIFIER": "1",
		"GH_SPINNER_DISABLED":             "1",
		"GH_PAGER":                        "",
		"NO_COLOR":                        "1",
		"CLICOLOR_FORCE":                  "0",
		"GH_FORCE_TTY":                    "",
		"GH_DEBUG":                        "",
	}
	hasTelemetry := false
	out := make([]string, 0, len(baseEnv)+len(overrides)+1)
	for _, entry := range baseEnv {
		key, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if _, replace := overrides[key]; replace {
			continue
		}
		if key == "GH_TELEMETRY" {
			hasTelemetry = true
		}
		out = append(out, entry)
	}
	for k, v := range overrides {
		out = append(out, k+"="+v)
	}
	if !hasTelemetry {
		out = append(out, "GH_TELEMETRY=false")
	}
	return out
}

type cachedGithubStar struct {
	status    string
	expiresAt time.Time
}

type inFlightCheckCall struct {
	done   chan struct{}
	status string
}

type inFlightStarCall struct {
	done chan struct{}
	ok   bool
}

type githubStarService struct {
	exec func(ctx context.Context, name string, args []string, env []string) (ghExecResult, error)
	goos string
	env  func() []string
	now  func() time.Time

	mu            sync.Mutex
	cached        *cachedGithubStar
	inFlightCheck *inFlightCheckCall
	inFlightStar  *inFlightStarCall
	generation    uint64
}

func newGithubStarService() *githubStarService {
	return &githubStarService{
		exec: defaultExecGh,
		goos: runtime.GOOS,
		env:  os.Environ,
		now:  time.Now,
	}
}

// runGh executes gh on the host first; on Windows when host gh is absent, falls
// back to WSL consistently for BOTH probe and star so WSL-only setups behave
// identically on check and write.
func (s *githubStarService) runGh(ctx context.Context, args []string) (ghExecResult, error) {
	runCtx, cancel := context.WithTimeout(ctx, ghStarTimeout)
	defer cancel()
	env := buildNonInteractiveGhEnv(s.env())
	res, err := s.exec(runCtx, "gh", args, env)
	if err != nil && s.goos == "windows" && isGhCommandNotFound(err) {
		wslArgs := append([]string{"--", "gh"}, args...)
		return s.exec(runCtx, "wsl.exe", wslArgs, env)
	}
	return res, err
}

func (s *githubStarService) runCheck(ctx context.Context) string {
	res, err := s.runGh(ctx, []string{
		"api",
		"--hostname",
		multicaGithubHost,
		"--include",
		"user/starred/" + multicaGithubRepo,
	})
	combined := res.stdout + "\n" + res.stderr
	if err == nil {
		if ghHTTP2xxRe.MatchString(combined) {
			return protocol.GithubStarStatusStarred
		}
		return protocol.GithubStarStatusUnavailable
	}
	text := combined + "\n" + err.Error()
	// Only a confirmed HTTP 404 proves the active gh account has not starred
	// the repo. Auth failures (401), bot/installation tokens (403), rate
	// limits, timeouts, and missing gh all stay "unavailable".
	if ghHTTP404Re.MatchString(text) {
		return protocol.GithubStarStatusNotStarred
	}
	return protocol.GithubStarStatusUnavailable
}

func (s *githubStarService) Check(ctx context.Context) string {
	s.mu.Lock()
	if s.cached != nil && s.cached.expiresAt.After(s.now()) {
		status := s.cached.status
		s.mu.Unlock()
		return status
	}
	if call := s.inFlightCheck; call != nil {
		s.mu.Unlock()
		select {
		case <-call.done:
			return call.status
		case <-ctx.Done():
			return protocol.GithubStarStatusUnavailable
		}
	}
	call := &inFlightCheckCall{done: make(chan struct{})}
	s.inFlightCheck = call
	checkGen := s.generation
	s.mu.Unlock()

	status := s.runCheck(ctx)

	s.mu.Lock()
	if s.generation != checkGen && s.cached != nil {
		status = s.cached.status
	} else {
		ttl := ghStarCacheTTL
		if status == protocol.GithubStarStatusUnavailable {
			ttl = ghStarFailureCacheTTL
		}
		s.cached = &cachedGithubStar{status: status, expiresAt: s.now().Add(ttl)}
	}
	call.status = status
	close(call.done)
	s.inFlightCheck = nil
	s.mu.Unlock()
	return status
}

func (s *githubStarService) runStar(ctx context.Context) bool {
	_, err := s.runGh(ctx, []string{
		"api",
		"--hostname",
		multicaGithubHost,
		"-X",
		"PUT",
		"user/starred/" + multicaGithubRepo,
	})
	return err == nil
}

func (s *githubStarService) Star(ctx context.Context) bool {
	s.mu.Lock()
	if call := s.inFlightStar; call != nil {
		s.mu.Unlock()
		select {
		case <-call.done:
			return call.ok
		case <-ctx.Done():
			return false
		}
	}
	call := &inFlightStarCall{done: make(chan struct{})}
	s.inFlightStar = call
	s.mu.Unlock()

	ok := s.runStar(ctx)

	s.mu.Lock()
	if ok {
		s.generation++
		s.cached = &cachedGithubStar{
			status:    protocol.GithubStarStatusStarred,
			expiresAt: s.now().Add(ghStarCacheTTL),
		}
	}
	call.ok = ok
	close(call.done)
	s.inFlightStar = nil
	s.mu.Unlock()
	return ok
}

type githubStarRelayClient interface {
	ClaimGithubStarRequest(ctx context.Context, runtimeID string) (*protocol.DaemonGithubStarRequest, error)
	ReportGithubStarResult(ctx context.Context, runtimeID, requestID string, result protocol.DaemonGithubStarResultRequest) error
}

func (d *Daemon) ensureGithubStarService() *githubStarService {
	d.githubStarMu.Lock()
	defer d.githubStarMu.Unlock()
	if d.githubStar == nil {
		d.githubStar = newGithubStarService()
	}
	return d.githubStar
}

// handleGithubStarPendingWork claims and executes queued personal-local-daemon
// GitHub star requests for runtimeID. Mirrors environmentService.claimCommands
// so concurrent hints coalesce cleanly without dropping follow-up star clicks.
func (d *Daemon) handleGithubStarPendingWork(ctx context.Context, runtimeID string) {
	if runtimeID == "" || d.client == nil {
		return
	}
	d.handleGithubStarPendingWorkWithClient(ctx, runtimeID, d.client)
}

func (d *Daemon) handleGithubStarPendingWorkWithClient(ctx context.Context, runtimeID string, client githubStarRelayClient) {
	if runtimeID == "" || client == nil {
		return
	}
	d.githubStarMu.Lock()
	if d.githubStarClaiming == nil {
		d.githubStarClaiming = make(map[string]bool)
	}
	if d.githubStarClaimAgain == nil {
		d.githubStarClaimAgain = make(map[string]bool)
	}
	if d.githubStarClaiming[runtimeID] {
		d.githubStarClaimAgain[runtimeID] = true
		d.githubStarMu.Unlock()
		return
	}
	d.githubStarClaiming[runtimeID] = true
	d.githubStarMu.Unlock()

	svc := d.ensureGithubStarService()
	for {
		for range maxGithubStarClaims {
			if ctx.Err() != nil {
				break
			}
			claimCtx, cancelClaim := context.WithTimeout(ctx, 10*time.Second)
			req, err := client.ClaimGithubStarRequest(claimCtx, runtimeID)
			cancelClaim()
			if err != nil {
				if ctx.Err() == nil && d.logger != nil {
					d.logger.Debug("github-star: claim failed", "runtime_id", runtimeID, "error", err)
				}
				break
			}
			if req == nil || req.RequestID == "" {
				break
			}
			var result protocol.DaemonGithubStarResultRequest
			switch req.Action {
			case protocol.GithubStarActionCheck:
				result.Status = svc.Check(ctx)
			case protocol.GithubStarActionStar:
				result.OK = svc.Star(ctx)
			default:
				result.Status = protocol.GithubStarStatusUnavailable
				result.OK = false
			}
			reportCtx, cancelReport := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			if err := client.ReportGithubStarResult(reportCtx, runtimeID, req.RequestID, result); err != nil && d.logger != nil {
				d.logger.Debug("github-star: report failed", "runtime_id", runtimeID, "request_id", req.RequestID, "error", err)
			}
			cancelReport()
		}

		d.githubStarMu.Lock()
		again := d.githubStarClaimAgain[runtimeID]
		delete(d.githubStarClaimAgain, runtimeID)
		if !again || ctx.Err() != nil {
			delete(d.githubStarClaiming, runtimeID)
			d.githubStarMu.Unlock()
			return
		}
		d.githubStarMu.Unlock()
	}
}
