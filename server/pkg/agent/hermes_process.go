package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// hermesProcess is one long-lived `hermes acp` process owned by the warm
// session pool. A pooled process outlives the turn that spawned it: volatile
// per-task credentials arrive through the task-env overlay file
// (MULTICA_TASK_ENV_FILE) rather than the process environment, stdout keeps
// flowing through one reader goroutine for the life of the process, and each
// turn attaches a fresh hermesClient (its own pending-RPC table, usage
// accumulator, streaming gate and channels) to the shared stdin.
//
// The ACP transport keeps the live session inside the process, so a follow-up
// turn of the same conversation is another session/resume + session/prompt on
// the existing connection instead of a cold start.
type hermesProcess struct {
	pooled      bool
	fingerprint string
	sessionID   string
	cmd         *exec.Cmd
	stdin       io.WriteCloser
	readerDone  chan struct{}
	stderrDone  chan struct{}
	waitDone    chan struct{}
	spawnCancel context.CancelFunc
	depSync     *hermesDepSyncWatcher
	stderr      *hermesStderrRouter
	sessionDir  string
	taskEnvFile string
	logger      *slog.Logger

	initMu      sync.Mutex
	initialized bool
	initResult  json.RawMessage

	turnMu sync.Mutex
	turn   *hermesTurn

	closed    atomic.Bool
	closeOnce sync.Once
}

// hermesStderrRouter forwards the process's stderr to whichever turn's
// provider-error sniffer is active. A pooled process emits stderr across
// turns; only the slice written while a turn is attached belongs to that
// turn's provider-error promotion.
type hermesStderrRouter struct {
	mu      sync.Mutex
	sniffer *acpProviderErrorSniffer
}

func (r *hermesStderrRouter) Write(p []byte) (int, error) {
	r.mu.Lock()
	s := r.sniffer
	if s != nil {
		_, _ = s.Write(p)
	}
	r.mu.Unlock()
	return len(p), nil
}

// begin installs a fresh sniffer for the turn that is starting.
func (r *hermesStderrRouter) begin() *acpProviderErrorSniffer {
	s := newACPProviderErrorSniffer("hermes")
	r.mu.Lock()
	r.sniffer = s
	r.mu.Unlock()
	return s
}

// end finalises the active sniffer (flushing any partial trailing line) and
// detaches it so the next turn starts clean.
func (r *hermesStderrRouter) end() *acpProviderErrorSniffer {
	r.mu.Lock()
	s := r.sniffer
	if s != nil {
		s.Finalize()
	}
	r.sniffer = nil
	r.mu.Unlock()
	return s
}

func (p *hermesProcess) Fingerprint() string { return p.fingerprint }

// Alive reports whether the process can take another turn. The stdout reader
// closing means the child exited (or its pipe ended), so a process whose
// reader is done counts as dead even before Wait returns.
func (p *hermesProcess) Alive() bool {
	if p.closed.Load() {
		return false
	}
	select {
	case <-p.readerDone:
		return false
	default:
		return true
	}
}

// deliverLine routes one stdout frame to the attached turn's client while
// holding turnMu, so once detachTurn returns no frame can reach a turn whose
// channels are being closed.
func (p *hermesProcess) deliverLine(line string) {
	p.turnMu.Lock()
	if p.turn != nil {
		p.turn.client.handleLine(line)
	}
	p.turnMu.Unlock()
}

func (p *hermesProcess) attachTurn(t *hermesTurn) bool {
	p.turnMu.Lock()
	defer p.turnMu.Unlock()
	if p.closed.Load() {
		return false
	}
	p.turn = t
	return true
}

func (p *hermesProcess) detachTurn(t *hermesTurn) {
	p.turnMu.Lock()
	if p.turn == t {
		p.turn = nil
	}
	p.turnMu.Unlock()
}

func (p *hermesProcess) getInit() (json.RawMessage, bool) {
	p.initMu.Lock()
	defer p.initMu.Unlock()
	return p.initResult, p.initialized
}

func (p *hermesProcess) setInit(result json.RawMessage) {
	p.initMu.Lock()
	p.initResult = result
	p.initialized = true
	p.initMu.Unlock()
}

// kill terminates the process tree. It does not wait; Close reaps it.
func (p *hermesProcess) kill() {
	if p.spawnCancel != nil {
		p.spawnCancel()
	}
}

// Close stops the process, joins its readers and removes its private session
// directory. Idempotent.
func (p *hermesProcess) Close() bool {
	p.closeOnce.Do(func() {
		p.closed.Store(true)
		_ = p.stdin.Close()
		if p.spawnCancel != nil {
			p.spawnCancel()
		}
		if p.waitDone != nil {
			<-p.waitDone
		}
		if p.readerDone != nil {
			<-p.readerDone
		}
		if p.stderrDone != nil {
			<-p.stderrDone
		}
		if p.cmd != nil {
			releaseProcessGroup(p.cmd)
		}
		if p.sessionDir != "" {
			_ = os.RemoveAll(p.sessionDir)
		}
	})
	return true
}

func (p *hermesProcess) clearTaskEnv() {
	if p.taskEnvFile != "" {
		_ = ClearTaskEnvFile(p.taskEnvFile)
	}
}

// readStdout routes every stdout frame to the attached turn for the life of
// the process. Returning closes readerDone, which marks the process dead.
func (p *hermesProcess) readStdout(r io.ReadCloser) {
	defer close(p.readerDone)
	scanner := newAgentStreamScanner(r)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		p.deliverLine(line)
	}
	// The stream ended: fail whatever turn is attached so its in-flight
	// request returns instead of waiting for its timeout.
	p.turnMu.Lock()
	t := p.turn
	if t != nil {
		t.client.closeAllPending(fmt.Errorf("hermes process exited"))
	}
	p.turnMu.Unlock()
}

// hermesTurn is the per-turn state attached to a (possibly pooled) process: a
// fresh hermesClient bound to the process stdin, the turn's channels and its
// deliverable tracker.
type hermesTurn struct {
	opts         ExecOptions
	msgCh        chan Message
	resCh        chan Result
	client       *hermesClient
	streaming    atomic.Bool
	turnActivity atomic.Int64
	promptDone   chan hermesPromptResult
	activity     chan struct{}
	supplements  *hermesSupplementSession
	deliverable  *acpDeliverableTracker
}

func newHermesTurn(b *hermesBackend, proc *hermesProcess, opts ExecOptions, msgCh chan Message, resCh chan Result) *hermesTurn {
	turn := &hermesTurn{
		opts:        opts,
		msgCh:       msgCh,
		resCh:       resCh,
		promptDone:  make(chan hermesPromptResult, 1),
		activity:    make(chan struct{}, 1),
		supplements: newHermesSupplementSession(),
		deliverable: &acpDeliverableTracker{},
	}
	c := &hermesClient{
		cfg:                        b.cfg,
		stdin:                      proc.stdin,
		pending:                    make(map[int]*pendingRPC),
		pendingTools:               make(map[string]*pendingToolCall),
		toolStartCarriesFinalInput: b.cfg.BuiltinRuntime,
		acceptNotification: func(string) bool {
			return turn.streaming.Load()
		},
		acceptUpdate:   turn.supplements.acceptUpdate,
		onNotification: turn.supplements.observeNotification,
		onActivity: func() {
			select {
			case turn.activity <- struct{}{}:
			default:
			}
		},
		onMessage: func(msg Message) {
			if !turn.streaming.Load() {
				return
			}
			turn.turnActivity.Add(1)
			turn.deliverable.observe(msg)
			trySend(msgCh, msg)
		},
		onPromptDone: func(result hermesPromptResult) {
			if !turn.streaming.Load() {
				return
			}
			select {
			case turn.promptDone <- result:
			default:
			}
		},
		onUsage: opts.OnUsage,
	}
	turn.supplements.client = c
	turn.client = c
	return turn
}

// spawnHermesProcess starts a pooled `hermes acp` process: volatile per-task
// credentials are stripped from its static environment and travel through a
// private overlay file instead, and its lifetime is independent of the turn
// context so it can be parked after the turn.
func (b *hermesBackend) spawnHermesProcess(execPath string, opts ExecOptions, fingerprint string) (*hermesProcess, error) {
	sessionDir, taskEnvFile, childEnv, err := prepareWarmSessionDir("hermes", b.cfg.Env)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*hermesProcess, error) {
		_ = os.RemoveAll(sessionDir)
		return nil, err
	}

	hermesArgs := hermesCLIArgs(b.cfg.LaunchPrefix, opts.CustomArgs, b.cfg.Logger)
	spawnCtx, spawnCancel := context.WithCancel(context.Background())
	cmd := b.cfg.commandAt(execPath).exec(spawnCtx, hermesArgs...)
	hideAgentWindow(cmd)
	cmd.WaitDelay = 10 * time.Second
	b.cfg.logAgentCommand(cmd, newAgentCommandLogArgs(hermesArgs, trustAgentCommandPositional(hermesACPIndex(hermesArgs), hermesACPSubcommand)))
	if opts.Cwd != "" {
		cmd.Dir = opts.Cwd
	}
	env := buildEnv(childEnv)
	// Enable yolo mode so Hermes auto-approves all tool executions. Static for
	// the life of the process, so it stays in the pooled environment.
	env = append(env, "HERMES_YOLO_MODE=1")
	cmd.Env = env

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		spawnCancel()
		return fail(fmt.Errorf("hermes stdout pipe: %w", err))
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		spawnCancel()
		return fail(fmt.Errorf("hermes stdin pipe: %w", err))
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		spawnCancel()
		return fail(fmt.Errorf("hermes stderr pipe: %w", err))
	}

	if err := startOwnedProcessTree(cmd, b.cfg.Logger); err != nil {
		spawnCancel()
		return fail(fmt.Errorf("start hermes: %w", err))
	}

	depSync := newHermesDepSyncWatcher(b.cfg.Logger, b.cfg.Env["HERMES_HOME"])
	router := &hermesStderrRouter{}
	stderrSink := io.MultiWriter(newLogWriter(b.cfg.Logger, "[hermes:stderr] "), router, depSync)
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		_, _ = io.Copy(stderrSink, stderr)
	}()

	proc := &hermesProcess{
		pooled:      true,
		fingerprint: fingerprint,
		cmd:         cmd,
		stdin:       stdin,
		readerDone:  make(chan struct{}),
		stderrDone:  stderrDone,
		waitDone:    make(chan struct{}),
		spawnCancel: spawnCancel,
		depSync:     depSync,
		stderr:      router,
		sessionDir:  sessionDir,
		taskEnvFile: taskEnvFile,
		logger:      b.cfg.Logger,
	}
	go func() {
		defer close(proc.waitDone)
		_ = waitOwnedProcessLeader(cmd)
	}()
	go proc.readStdout(stdout)
	b.cfg.Logger.Info("hermes acp started", "warm_pool", true, "pid", cmd.Process.Pid, "cwd", opts.Cwd)
	return proc, nil
}

// hermesWarmFingerprint hashes every session-immutable launch input. It omits
// ResumeSessionID so the process a first turn spawned and the follow-up turn
// that resumes its session share one key. The per-conversation HERMES_HOME
// overlay's config/.env are hashed as config files, so a different overlay (or
// a changed derived config) is a fingerprint mismatch.
func (b *hermesBackend) hermesWarmFingerprint(execPath string, opts ExecOptions) string {
	optsForFP := opts
	optsForFP.ResumeSessionID = ""
	var configFiles []string
	if home := b.cfg.Env["HERMES_HOME"]; home != "" {
		configFiles = append(configFiles, filepath.Join(home, "config.yaml"), filepath.Join(home, ".env"))
	}
	return computeWarmSessionFingerprint(WarmSessionFingerprintInput{
		Provider:      "hermes",
		Executable:    execPath,
		LaunchPrefix:  b.cfg.LaunchPrefix,
		Args:          hermesCLIArgs(b.cfg.LaunchPrefix, optsForFP.CustomArgs, b.cfg.Logger),
		Cwd:           opts.Cwd,
		Model:         opts.Model,
		ThinkingLevel: opts.ThinkingLevel,
		McpConfig:     opts.McpConfig,
		ConfigFiles:   configFiles,
		BriefHash:     opts.WarmPoolBriefHash,
		Env:           b.cfg.Env,
		ExtraFlags:    []string{fmt.Sprintf("supplement=%t", opts.EnableTaskSupplement)},
	})
}

// acquireHermesWarmProcess checks out the process parked for sessionID and
// hands it this task's credentials, or returns nil when the run must spawn.
func (b *hermesBackend) acquireHermesWarmProcess(sessionID, fingerprint string) *hermesProcess {
	if sessionID == "" || b.cfg.WarmPool == nil {
		return nil
	}
	acquired := b.cfg.WarmPool.Acquire("hermes", sessionID, fingerprint)
	if acquired == nil {
		return nil
	}
	proc, ok := acquired.(*hermesProcess)
	if !ok {
		acquired.Close()
		return nil
	}
	if err := WriteTaskEnvFile(proc.taskEnvFile, b.cfg.Env); err != nil {
		b.cfg.Logger.Warn("warm hermes: failed to refresh task env overlay; evicting", "error", err)
		proc.Close()
		return nil
	}
	return proc
}

// executePooledHermes runs a turn on a warm Hermes process: acquire the
// process parked for the resumed session, or spawn a fresh pooled one. The
// process is parked back after a healthy turn; any unhealthy turn closes it so
// the next one cold-starts.
func (b *hermesBackend) executePooledHermes(ctx context.Context, prompt string, opts ExecOptions) (*Session, error) {
	execPath := b.cfg.ExecutablePath
	if execPath == "" {
		execPath = "hermes"
	}
	if _, err := exec.LookPath(execPath); err != nil {
		return nil, fmt.Errorf("hermes executable not found at %q: %w", execPath, err)
	}
	mcpServers, err := buildACPMcpServers(opts.McpConfig, b.cfg.Logger)
	if err != nil {
		return nil, fmt.Errorf("hermes: invalid mcp_config: %w", err)
	}

	timeout := opts.Timeout
	runCtx, cancel := runContext(ctx, timeout)

	fingerprint := b.hermesWarmFingerprint(execPath, opts)

	var proc *hermesProcess
	warmHit := false
	if b.cfg.WarmPool != nil && opts.ResumeSessionID != "" {
		proc = b.acquireHermesWarmProcess(opts.ResumeSessionID, fingerprint)
		warmHit = proc != nil
	}
	if proc == nil {
		proc, err = b.spawnHermesProcess(execPath, opts, fingerprint)
		if err != nil {
			cancel()
			return nil, err
		}
	}

	msgCh := make(chan Message, 256)
	resCh := make(chan Result, 1)
	turn := newHermesTurn(b, proc, opts, msgCh, resCh)
	// A fresh sniffer per turn; stderr written while this turn is attached
	// belongs to this turn's provider-error promotion.
	proc.stderr.begin()

	if warmHit {
		b.cfg.Logger.Info("hermes warm session reused",
			"pid", proc.cmd.Process.Pid,
			"session_id", proc.sessionID,
			"cwd", opts.Cwd,
			"model", opts.Model,
		)
		trySend(msgCh, Message{Type: MessageStatus, Status: "running", SessionID: proc.sessionID})
	}
	if !proc.attachTurn(turn) {
		proc.stderr.end()
		cancel()
		proc.Close()
		return nil, fmt.Errorf("hermes warm process closed before the turn attached")
	}

	go b.runHermesPooledTurn(runCtx, cancel, proc, turn, prompt, mcpServers, timeout)

	session := &Session{Messages: msgCh, Result: resCh}
	if opts.EnableTaskSupplement {
		session.Supplement = turn.supplements.send
		session.SupplementReady = turn.supplements.ready
	}
	return session, nil
}

func (b *hermesBackend) runHermesPooledTurn(runCtx context.Context, cancel context.CancelFunc, proc *hermesProcess, turn *hermesTurn, prompt string, mcpServers []any, timeout time.Duration) {
	opts := turn.opts
	c := turn.client
	startTime := time.Now()

	turnDone := make(chan struct{})
	go func() {
		select {
		case <-runCtx.Done():
			// The turn may be ending normally right now; only kill while no
			// completion has been signalled.
			select {
			case <-turnDone:
			default:
				proc.kill()
			}
		case <-turnDone:
		}
	}()

	var result Result
	func() {
		finalStatus := "completed"
		var finalError string
		var sessionID string
		var resumeRejected, resumeLanded bool
		var promptStopReason string
		effectiveModel := strings.TrimSpace(opts.Model)
		var sessionCurrentModel string

		// 1. Initialize handshake. A pooled process initializes once; warm hits
		// reuse the stored result (including its MCP capabilities).
		initResult, initialized := proc.getInit()
		if !initialized {
			initRes, err := c.request(runCtx, "initialize", map[string]any{
				"protocolVersion": 1,
				"clientInfo": map[string]any{
					"name":    "multica-agent-sdk",
					"version": "0.2.0",
				},
				"clientCapabilities": map[string]any{},
			})
			if proc.depSync != nil {
				proc.depSync.Finish(err == nil)
			}
			if err != nil {
				result = Result{Status: "failed", Error: fmt.Sprintf("hermes initialize failed: %v", err), DurationMs: time.Since(startTime).Milliseconds()}
				return
			}
			initResult = initRes
			proc.setInit(initRes)
		} else if proc.depSync != nil {
			proc.depSync.Finish(true)
		}

		var mcpDropNotice string
		mcpServers, mcpDropNotice = filterACPMcpServersForTurn(mcpServers, extractACPMcpCapabilities(initResult), "hermes", b.cfg)

		// 2. Create or resume a session.
		cwd := opts.Cwd
		if cwd == "" {
			cwd = "."
		}
		var sessionResult json.RawMessage

		if opts.ResumeSessionID != "" {
			response, err := c.request(runCtx, "session/resume", map[string]any{
				"cwd":        cwd,
				"sessionId":  opts.ResumeSessionID,
				"mcpServers": mcpServers,
			})
			if err != nil {
				status, errText, rejected := classifyACPResumeFailure(runCtx, "hermes", "session/resume", err, timeout, b.cfg.Logger)
				result = Result{Status: status, Error: errText, DurationMs: time.Since(startTime).Milliseconds(), ResumeRejected: rejected}
				return
			}
			sessionResult = response
			sessionID, resumeLanded = resolveHermesResumedSessionID(opts.ResumeSessionID, response)
			if !resumeLanded {
				b.cfg.Logger.Warn("agent returned a different session id on resume — original was likely lost; continuing with the new id",
					"backend", "hermes",
					"requested", opts.ResumeSessionID,
					"actual", sessionID,
				)
			}
			sessionCurrentModel = extractACPCurrentModelID(response)
			if effectiveModel == "" {
				effectiveModel = sessionCurrentModel
			}
		} else {
			response, err := c.request(runCtx, "session/new", buildHermesSessionParams(cwd, opts.Model, mcpServers))
			if err != nil {
				result = Result{Status: "failed", Error: fmt.Sprintf("hermes session/new failed: %v", err), DurationMs: time.Since(startTime).Milliseconds()}
				return
			}
			sessionResult = response
			sessionID = extractACPSessionID(response)
			if sessionID == "" {
				result = Result{Status: "failed", Error: "hermes session/new returned no session ID", DurationMs: time.Since(startTime).Milliseconds()}
				return
			}
			sessionCurrentModel = extractACPCurrentModelID(response)
			if effectiveModel == "" {
				effectiveModel = sessionCurrentModel
			}
		}

		c.sessionID = sessionID
		c.usageMu.Lock()
		c.usageModel = effectiveModel
		c.usageMu.Unlock()
		b.cfg.Logger.Info("hermes session created", "session_id", sessionID)

		// 3. Apply a model override for this turn.
		effortStateIsCurrent := true
		if opts.Model != "" && acpModelIDsEquivalent(effectiveModel, sessionCurrentModel) {
			b.cfg.Logger.Info("hermes session already on requested model; skipping redundant set_model",
				"model", opts.Model,
				"session_model", sessionCurrentModel,
				"session_id", sessionID,
			)
		} else if opts.Model != "" {
			modelResult, err := c.request(runCtx, "session/set_model", map[string]any{
				"sessionId": sessionID,
				"modelId":   opts.Model,
			})
			if err != nil {
				b.cfg.Logger.Warn("hermes set_session_model failed", "error", err, "requested_model", opts.Model)
				if setupFailureWithholdsSessionID(opts) {
					sessionID = ""
				} else if isACPSessionNotFound(err) {
					b.cfg.Logger.Warn("resumed session not found at set_model time; clearing session id so the daemon retries fresh",
						"backend", "hermes",
						"session_id", sessionID,
					)
					sessionID = ""
					resumeRejected = true
				}
				result = Result{
					Status:         "failed",
					Error:          fmt.Sprintf("hermes could not switch to model %q: %v", opts.Model, err),
					DurationMs:     time.Since(startTime).Milliseconds(),
					SessionID:      sessionID,
					ResumeRejected: resumeRejected,
				}
				return
			}
			b.cfg.Logger.Info("hermes session model set", "model", opts.Model)
			if opts.ThinkingLevel != "" {
				options, err := acpOptionsAfterModelSwitch(runCtx, c.request, sessionID, opts.Model, sessionResult, modelResult)
				if err != nil {
					b.cfg.Logger.Warn("hermes could not refresh model options", "error", err, "requested_model", opts.Model)
				}
				if options != nil {
					sessionResult = options
				} else {
					effortStateIsCurrent = false
				}
			}
		}

		// 3b. Apply a persisted thinking override through whichever effort
		// option this session advertises.
		applyACPEffortOption(runCtx, c.request, "hermes", b.cfg.Logger,
			sessionID, sessionResult, opts.ThinkingLevel, effortStateIsCurrent)

		// 4. Send the prompt and wait for PromptResponse.
		trySend(turn.msgCh, Message{Type: MessageStatus, Status: "running", SessionID: sessionID})

		turn.streaming.Store(true)
		_, err := c.requestAndNotifySent(runCtx, "session/prompt", map[string]any{
			"sessionId": sessionID,
			"prompt": []map[string]any{
				{"type": "text", "text": hermesTurnTextWithFallback(prompt, opts.FreshFallbackPrompt, opts.ResumeExpected, resumeLanded, opts.ResumeContinuityNotice) + mcpDropNotice},
			},
		}, func() {
			if opts.EnableTaskSupplement {
				turn.supplements.open(sessionID)
			}
		})
		turn.supplements.stop()
		if err != nil {
			if runCtx.Err() == context.DeadlineExceeded {
				finalStatus = "timeout"
				finalError = fmt.Sprintf("hermes timed out after %s", timeout)
			} else if runCtx.Err() == context.Canceled {
				finalStatus = "aborted"
				finalError = "execution cancelled"
			} else {
				finalStatus = "failed"
				finalError = fmt.Sprintf("hermes session/prompt failed: %v", err)
				if opts.ResumeSessionID != "" && isACPSessionNotFound(err) {
					b.cfg.Logger.Warn("resumed session not found at prompt time; clearing session id so the daemon retries fresh",
						"backend", "hermes",
						"session_id", sessionID,
					)
					sessionID = ""
					resumeRejected = true
				}
			}
		} else {
			select {
			case pr := <-turn.promptDone:
				promptStopReason = pr.stopReason
				if pr.stopReason == "cancelled" {
					finalStatus = "aborted"
					finalError = "hermes cancelled the prompt"
				}
				c.mergeUsage(pr.usage)
			default:
			}
			waitForHermesNotificationQuiescence(runCtx, turn.activity, proc.readerDone)
		}

		duration := time.Since(startTime)
		b.cfg.Logger.Info("hermes finished", "pid", proc.cmd.Process.Pid, "status", finalStatus, "duration", duration.Round(time.Millisecond).String())

		sniffer := proc.stderr.end()
		turn.streaming.Store(false)

		finalOutput, providerErrorOutput := turn.deliverable.result()
		finalStatus, finalError = promoteACPResultOnProviderError(finalStatus, finalError, providerErrorOutput, sniffer)

		if hermesResumeSessionLost(opts.ResumeSessionID, promptStopReason, turn.turnActivity.Load()) {
			b.cfg.Logger.Warn("resumed session refused with no agent activity; treating it as gone and clearing the session id so the daemon retries fresh",
				"backend", "hermes",
				"session_id", sessionID,
			)
			if finalStatus == "completed" {
				finalStatus = "failed"
				finalError = hermesResumeLostError
			}
			sessionID = ""
			resumeRejected = true
		}
		finalStatus, finalError = failACPRunOnStopReason("hermes", finalStatus, finalError, promptStopReason)

		if finalStatus == "failed" && opts.ResumeSessionID != "" && sniffer != nil && sniffer.isPoisonedHistory() {
			resumeRejected = true
		}

		u := c.accumulatedUsage()
		var usageMap map[string]TokenUsage
		if acpUsagePresent(u) {
			model := effectiveModel
			if model == "" {
				model = "unknown"
			}
			usageMap = map[string]TokenUsage{model: u}
		}

		result = Result{
			Status:         finalStatus,
			Output:         finalOutput,
			Error:          finalError,
			DurationMs:     duration.Milliseconds(),
			SessionID:      sessionID,
			ResumeRejected: resumeRejected,
			Usage:          usageMap,
		}
	}()

	// Detach the turn so the reader can no longer reach its channels, check
	// for a wedged RPC while still attached, then close or park the process.
	hasPending := false
	proc.turnMu.Lock()
	t := proc.turn
	proc.turnMu.Unlock()
	if t != nil {
		t.client.mu.Lock()
		hasPending = len(t.client.pending) > 0
		t.client.mu.Unlock()
	}

	close(turnDone)
	turn.streaming.Store(false)
	turn.supplements.stop()
	proc.detachTurn(turn)
	proc.stderr.end()
	proc.clearTaskEnv()

	parked := proc.pooled &&
		result.Status == "completed" &&
		result.Error == "" &&
		!result.ResumeRejected &&
		runCtx.Err() == nil &&
		result.SessionID != "" &&
		!hasPending &&
		proc.Alive()
	if parked {
		proc.sessionID = result.SessionID
		if !b.cfg.WarmPool.Park("hermes", result.SessionID, proc) {
			proc.Close()
		}
	} else {
		proc.Close()
	}
	cancel()

	turn.resCh <- result
	close(turn.resCh)
	close(turn.msgCh)
}
