package agent

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// AntigravityHookHelperArg selects the Antigravity hook relay mode of the
// multica binary. agy runs it before every model call of the turn; it forwards
// the hook event to the run's loopback endpoint and prints the hook output agy
// expects.
const AntigravityHookHelperArg = "__multica_antigravity_hook"

// AntigravityHooksFile is the managed hooks file, relative to the run's cwd.
const AntigravityHooksFile = ".agents/hooks.json"

const (
	antigravityHookURLEnv   = "MULTICA_ANTIGRAVITY_HOOK_URL"
	antigravityHookTokenEnv = "MULTICA_ANTIGRAVITY_HOOK_TOKEN"
	// antigravityHookName keys Multica's entry in the workspace hooks.json.
	antigravityHookName           = "multica-steering"
	antigravityHookTimeoutSeconds = 10
	antigravityHookRequestLimit   = 64 << 10
	antigravityHookStdinLimit     = 64 << 20
	// antigravityHookGuidanceLimit bounds one message. It admits the API's
	// largest comment, 65,536 characters of up to four bytes each, plus the
	// daemon's framing, and JSON escaping grows a byte to at most six
	// (\u003c), so the hook reply stays inside the relay's response limit.
	antigravityHookGuidanceLimit = 264 << 10
	antigravityHookEmptyReply    = "{}"
	// antigravityStopScanTimeout bounds the transcript read a Stop event
	// makes, well inside the relay's own deadline, and
	// antigravityStopTranscriptLimit the transcript it reads at all: past
	// either, the turn ends as before.
	antigravityStopScanTimeout     = 2 * time.Second
	antigravityStopTranscriptLimit = 64 << 20
)

// The relay must be able to carry the largest reply the session can build.
const _ = uint(hookRelayResponseLimit - 6*antigravityHookGuidanceLimit - 1024)

// antigravityHookRequest is the subset of agy's hook payload the relay
// forwards: it decides ownership and whether a Stop may end the turn.
type antigravityHookRequest struct {
	ConversationID     string `json:"conversationId"`
	HookEventName      string `json:"hookEventName,omitempty"`
	TerminationReason  string `json:"terminationReason,omitempty"`
	FullyIdle          bool   `json:"fullyIdle,omitempty"`
	ContinuationActive bool   `json:"continuationActive,omitempty"`
}

// antigravitySupplementSession delivers additional guidance through an
// Antigravity workspace hook. agy print mode reads no input after the prompt,
// so a managed .agents/hooks.json runs the multica relay before each model
// call, and the relay asks this session, over a token-protected loopback
// endpoint, for guidance to return as PreInvocation injectSteps userMessage
// entries. agy appends each as a user_input step of the running turn, so the
// model reads it as a message from the user.
//
// A hook response is not delivery: the relay can fail after it, and other
// hooks (global, plugin) can inject user input of their own. Each message
// opens with its own random marker, and counts as delivered only when agy's
// conversation transcript shows a USER_INPUT record carrying that marker. The
// marker leads the text so it survives the transcript's truncated content. The
// daemon delivers one message at a time, so each hook reply carries at most
// one.
type antigravitySupplementSession struct {
	ctx       context.Context
	logger    *slog.Logger
	token     string
	url       string
	server    *http.Server
	hooksPath string
	hooksData []byte

	logPath         string
	expectTextReply bool

	mu             sync.Mutex
	conversationID string
	active         bool
	ended          bool
	stopContinued  bool
	// turnStart is the step index of this run's opening user_input step,
	// replyStep the latest step that streamed visible reply text, and
	// boundaryStep the latest one that supersedes the text before it.
	turnStart    *int
	replyStep    int
	boundaryStep int
	pending      []*antigravitySupplementInput
	inflight     []*antigravitySupplementInput
	closeOnce    sync.Once
}

type antigravitySupplementInput struct {
	ctx    context.Context
	marker string
	text   string
	done   chan error
	// claimed is set while a hook response carries the input; only the stream
	// receipt or the end of the turn settles it then.
	claimed bool
}

// newAntigravityTurnSupplementSession prepares a per-turn steering session
// backed by a managed .agents/hooks.json without starting its own HTTP server.
// Warm ACP processes share one process-scoped antigravityWarmHookRelay whose
// URL and bearer token stay fixed in the child's environment across turns.
func newAntigravityTurnSupplementSession(ctx context.Context, cwd string, hookCommand []string, logger *slog.Logger, logPath string, expectTextReply bool) (*antigravitySupplementSession, error) {
	if strings.TrimSpace(cwd) == "" {
		return nil, errors.New("antigravity hooks require a working directory")
	}
	if len(hookCommand) == 0 || strings.TrimSpace(hookCommand[0]) == "" {
		return nil, errors.New("antigravity hook relay command is not configured")
	}
	hooksData, err := antigravityHooksFileData(hookShellCommand(hookCommand), expectTextReply)
	if err != nil {
		return nil, err
	}
	s := &antigravitySupplementSession{
		ctx:       ctx,
		logger:    logger,
		hooksPath: filepath.Join(cwd, filepath.FromSlash(AntigravityHooksFile)),
		hooksData: hooksData,
	}
	s.logPath, s.expectTextReply = logPath, expectTextReply
	if err := s.writeHooksFile(); err != nil {
		return nil, err
	}
	return s, nil
}

// antigravityWarmHookRelay owns one process-scoped loopback HTTP endpoint for a
// pooled `agy acp` process. Its URL and bearer token live in the child's static
// environment across turns, while each turn attaches and detaches its own
// antigravitySupplementSession (and writes/removes .agents/hooks.json for the
// duration of that turn). When the process is parked or no turn is active, the
// relay answers "{}" so stray hook calls never block agy or leak guidance across
// turns.
type antigravityWarmHookRelay struct {
	logger *slog.Logger
	token  string
	url    string
	server *http.Server

	mu        sync.Mutex
	active    *antigravitySupplementSession
	closeOnce sync.Once
}

func startAntigravityWarmHookRelay(logger *slog.Logger) (*antigravityWarmHookRelay, error) {
	token, err := randomHex(32)
	if err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen for antigravity hooks: %w", err)
	}
	relay := &antigravityWarmHookRelay{
		logger: logger,
		token:  token,
		url:    "http://" + listener.Addr().String() + "/hook",
	}
	relay.server = &http.Server{Handler: relay, ReadHeaderTimeout: hookRelayTimeout}
	go func() { _ = relay.server.Serve(listener) }()
	return relay, nil
}

func (r *antigravityWarmHookRelay) setActive(s *antigravitySupplementSession) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.active = s
	r.mu.Unlock()
}

func (r *antigravityWarmHookRelay) clearActive(s *antigravitySupplementSession) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.active == s {
		r.active = nil
	}
	r.mu.Unlock()
}

func (r *antigravityWarmHookRelay) currentActive() *antigravitySupplementSession {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.active
}

func (r *antigravityWarmHookRelay) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	serveAntigravityHookRequest(w, req, r.token, r.logger, r.currentActive())
}

func (r *antigravityWarmHookRelay) close() {
	if r == nil {
		return
	}
	r.closeOnce.Do(func() {
		r.mu.Lock()
		r.active = nil
		r.mu.Unlock()
		if r.server != nil {
			_ = r.server.Close()
		}
	})
}

func startAntigravitySupplementSession(ctx context.Context, cwd string, hookCommand []string, logger *slog.Logger, logPath string, expectTextReply bool) (*antigravitySupplementSession, error) {
	s, err := newAntigravityTurnSupplementSession(ctx, cwd, hookCommand, logger, logPath, expectTextReply)
	if err != nil {
		return nil, err
	}
	token, err := randomHex(32)
	if err != nil {
		s.removeHooksFile()
		return nil, err
	}
	s.token = token
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		s.removeHooksFile()
		return nil, fmt.Errorf("listen for antigravity hooks: %w", err)
	}
	s.url = "http://" + listener.Addr().String() + "/hook"
	s.server = &http.Server{Handler: s, ReadHeaderTimeout: hookRelayTimeout}
	go func() { _ = s.server.Serve(listener) }()
	return s, nil
}

// AntigravityHooksInstallable reports whether a run in cwd can carry Multica's
// managed .agents/hooks.json. Multica never replaces hooks it did not write: a
// workdir with its own keeps them and goes without steering, so the daemon
// must check this before it offers steering for the run.
func AntigravityHooksInstallable(cwd string) error {
	if strings.TrimSpace(cwd) == "" {
		return errors.New("antigravity hooks require a working directory")
	}
	dir := filepath.Join(cwd, ".agents")
	if info, err := os.Stat(dir); err == nil && !info.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("inspect .agents dir: %w", err)
	}
	path := filepath.Join(dir, "hooks.json")
	existing, err := os.ReadFile(path)
	switch {
	case err == nil && !antigravityManagedHooks(existing):
		return fmt.Errorf("workdir already has an unmanaged %s", path)
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("read antigravity hooks: %w", err)
	}
	return nil
}

// antigravityManagedHooks reports whether data is exactly a hooks file Multica
// generated, possibly by an earlier daemon binary. Anything a user added to it
// makes the file theirs.
func antigravityManagedHooks(data []byte) bool {
	var file map[string]antigravityHookConfig
	if json.Unmarshal(data, &file) != nil || len(file) != 1 {
		return false
	}
	hooks := file[antigravityHookName].PreInvocation
	if len(hooks) != 1 || !strings.Contains(hooks[0].Command, AntigravityHookHelperArg) {
		return false
	}
	// Either generation is Multica's: a run expecting a reply adds a Stop handler.
	generated, _ := antigravityHooksFileData(hooks[0].Command, len(file[antigravityHookName].Stop) > 0)
	return bytes.Equal(data, generated)
}

func (s *antigravitySupplementSession) writeHooksFile() error {
	if err := AntigravityHooksInstallable(filepath.Dir(filepath.Dir(s.hooksPath))); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.hooksPath), 0o755); err != nil {
		return fmt.Errorf("create .agents dir: %w", err)
	}
	if err := os.WriteFile(s.hooksPath, s.hooksData, 0o600); err != nil {
		return fmt.Errorf("write antigravity hooks: %w", err)
	}
	return nil
}

func (s *antigravitySupplementSession) removeHooksFile() {
	current, err := os.ReadFile(s.hooksPath)
	if err != nil || !bytes.Equal(current, s.hooksData) {
		return
	}
	if err := os.Remove(s.hooksPath); err != nil && s.logger != nil {
		s.logger.Warn("antigravity hooks cleanup failed", "path", s.hooksPath, "error", err)
	}
}

// env returns the variables agy passes on to the hook relay.
func (s *antigravitySupplementSession) env() []string {
	return []string{antigravityHookURLEnv + "=" + s.url, antigravityHookTokenEnv + "=" + s.token}
}

// activate opens delivery once the CLI reports the conversation it is running.
func (s *antigravitySupplementSession) activate(conversationID string) {
	if s == nil || conversationID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended || s.conversationID != "" {
		return
	}
	s.conversationID = conversationID
	s.active = true
}

func (s *antigravitySupplementSession) ready() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.active && !s.ended && s.ctx.Err() == nil
}

func (s *antigravitySupplementSession) supplement(ctx context.Context, text string) error {
	nonce, err := randomHex(8)
	if err != nil {
		return err
	}
	marker := cursorGuidanceTagPrefix + nonce + "]"
	text = marker + "\n" + text
	if len(text) > antigravityHookGuidanceLimit {
		return fmt.Errorf("antigravity guidance is %d bytes, limit %d", len(text), antigravityHookGuidanceLimit)
	}
	input := &antigravitySupplementInput{ctx: ctx, marker: marker, text: text, done: make(chan error, 1)}
	s.mu.Lock()
	if err := ctx.Err(); err != nil {
		s.mu.Unlock()
		return err
	}
	if s.ended || s.ctx.Err() != nil {
		s.mu.Unlock()
		return context.Canceled
	}
	if !s.active {
		s.mu.Unlock()
		return errors.New("antigravity turn has not started")
	}
	s.pending = append(s.pending, input)
	s.mu.Unlock()
	select {
	case err := <-input.done:
		return err
	case <-ctx.Done():
	case <-s.ctx.Done():
	}
	// Serialize cancellation with hook delivery: once a hook carries the input
	// it may already be in agy's trajectory, so only the receipt or the end of
	// the turn decides the outcome; otherwise withdraw it so a later hook
	// cannot deliver it after this call has reported failure.
	s.mu.Lock()
	if input.claimed {
		s.mu.Unlock()
		return <-input.done
	}
	defer s.mu.Unlock()
	select {
	case err := <-input.done:
		return err
	default:
	}
	if i := slices.Index(s.pending, input); i >= 0 {
		s.pending = slices.Delete(s.pending, i, i+1)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.ctx.Err()
}

// prepareHook claims the oldest pending guidance for one hook response. Only
// the run's own conversation may consume it: subagents run their own
// conversations and their model calls fire the same hook.
func (s *antigravitySupplementSession) prepareHook(req antigravityHookRequest) (*antigravitySupplementInput, map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.active || s.ended || s.ctx.Err() != nil || req.ConversationID != s.conversationID {
		return nil, map[string]any{}
	}
	for len(s.pending) > 0 {
		input := s.pending[0]
		s.pending[0] = nil
		s.pending = s.pending[1:]
		if err := input.ctx.Err(); err != nil {
			input.done <- err
			continue
		}
		input.claimed = true
		s.inflight = append(s.inflight, input)
		return input, map[string]any{"injectSteps": []map[string]string{{"userMessage": input.text}}}
	}
	return nil, map[string]any{}
}

// openTurn records the step index of the run's opening user_input step, the
// transcript record a Stop check reads the current turn from.
func (s *antigravitySupplementSession) openTurn(index int) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.turnStart == nil {
		s.turnStart = &index
	}
}

// observeStep follows, by the rules of finalDeliverable, whether the streamed
// turn has a reply to deliver: visible text with no boundary step after it. A
// Stop then needs no transcript read to know the turn has an answer.
func (s *antigravitySupplementSession) observeStep(step *antigravityStreamStepUpdate) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	indexed := step.StepIndex != nil && *step.StepIndex >= 0
	switch {
	case isAntigravityReplyBoundary(step.StepType):
		if indexed {
			s.boundaryStep = max(s.boundaryStep, *step.StepIndex)
		}
	case step.StepType != "agent_response" || strings.TrimSpace(step.TextDelta) == "" || isAntigravityRetryNotice(step.TextDelta):
	case indexed:
		s.replyStep = max(s.replyStep, *step.StepIndex)
	default:
		// Text without a step index is always delivered.
		s.replyStep = math.MaxInt
	}
}

// stopEligible reports, with s.mu held, whether a Stop event may still be
// continued, and returns the turn it would read.
func (s *antigravitySupplementSession) stopEligible(req antigravityHookRequest) (string, int, bool) {
	if !s.expectTextReply || !s.active || s.ended || s.ctx.Err() != nil || req.ConversationID != s.conversationID ||
		s.stopContinued || s.replyStep > s.boundaryStep || s.turnStart == nil {
		return "", 0, false
	}
	return s.conversationID, *s.turnStart, true
}

// answerStop answers a Stop event. agy retries an empty model reply itself,
// but one of pure whitespace ends the turn and a person waiting in a direct
// chat sees nothing. A run that expects a reply continues such a turn once,
// in the same process; every other stop is allowed. The transcript is read
// without s.mu, so guidance delivery and the end of the turn never wait on
// it, and the decision is checked again before it is taken.
func (s *antigravitySupplementSession) answerStop(ctx context.Context, req antigravityHookRequest) map[string]any {
	if req.ContinuationActive || req.TerminationReason != "NO_TOOL_CALL" || !req.FullyIdle {
		return map[string]any{}
	}
	s.mu.Lock()
	conversationID, start, ok := s.stopEligible(req)
	s.mu.Unlock()
	if !ok {
		return map[string]any{}
	}
	ctx, cancel := context.WithTimeout(ctx, antigravityStopScanTimeout)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	if !antigravityWhitespaceOnlyTurn(ctx, readAntigravityAppDataDir(s.logPath), conversationID, start) || ctx.Err() != nil {
		return map[string]any{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if again, _, ok := s.stopEligible(req); !ok || again != conversationID {
		return map[string]any{}
	}
	s.stopContinued = true
	return map[string]any{"decision": "continue", "reason": "Your turn ended with whitespace-only output and no visible reply. Provide your response to the user now."}
}

// antigravityWhitespaceOnlyTurn reports whether the transcript's current turn
// ends on a whitespace-only model reply, with no text left to deliver and no
// attachment upload. agy writes each step to the transcript before the Stop
// hook. The turn opens at the USER_INPUT record of the run's opening step;
// guidance injected later in the run belongs to the same turn, so an upload
// before it still counts. Text counts by readAntigravityTranscriptOutput's
// rules: narration before a tool, wakeup or guidance record is not the reply,
// and neither is agy's empty-output retry notice. Anything the check
// cannot read with certainty — no app data dir, no opening record, a record
// of the turn that does not decode, a transcript or line over the limit, a
// cancelled read — answers false, so the turn ends as before.
func antigravityWhitespaceOnlyTurn(ctx context.Context, appDataDir, conversationID string, start int) bool {
	if appDataDir == "" || conversationID == "" {
		return false
	}
	f, err := os.Open(filepath.Join(appDataDir, "brain", conversationID, ".system_generated", "logs", "transcript.jsonl"))
	if err != nil {
		return false
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || info.Size() > antigravityStopTranscriptLimit {
		return false
	}
	reader := bufio.NewReaderSize(io.LimitReader(f, antigravityStopTranscriptLimit), antigravityTranscriptLineLimit)
	var opened, blank, visible, uploaded, long bool
	for {
		if ctx.Err() != nil {
			return false
		}
		line, err := reader.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			// A line over the limit cannot be read: before the turn it may
			// be the opening record, inside it any step.
			if opened {
				return false
			}
			long = true
			continue
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return false
		}
		if long {
			long = false
		} else if len(bytes.TrimSpace(line)) > 0 {
			var rec antigravityStopRecord
			if json.Unmarshal(line, &rec) != nil {
				if opened {
					return false
				}
			} else if rec.Type == "USER_INPUT" && rec.StepIndex != nil && *rec.StepIndex == start {
				opened, blank, visible, uploaded = true, false, false, false
			} else if opened && rec.Type == "PLANNER_RESPONSE" && rec.Source == "MODEL" && rec.Status == "DONE" {
				// agy omits content from a step that only calls tools.
				var text *string
				if len(rec.Content) > 0 && json.Unmarshal(rec.Content, &text) != nil {
					return false
				}
				reply := ""
				if text != nil {
					reply = *text
				}
				if len(rec.ToolCalls) > 0 {
					visible = false
				} else if strings.TrimSpace(reply) != "" && !isAntigravityRetryNotice(reply) {
					visible = true
				}
				blank = len(rec.ToolCalls) == 0 && reply != "" && strings.TrimSpace(reply) == ""
				for _, call := range rec.ToolCalls {
					if call.Name != "run_command" {
						continue
					}
					upload, known := antigravityCommandUploads(call.Args.CommandLine)
					if !known {
						return false
					}
					uploaded = uploaded || upload
				}
			} else if rec.Type != "" && rec.Type != "PLANNER_RESPONSE" && rec.Type != "CHECKPOINT" {
				blank, visible = false, false
			}
		}
		if err != nil {
			break
		}
	}
	return opened && blank && !visible && !uploaded
}

// antigravityStopRecord is the part of a transcript record a Stop check reads.
type antigravityStopRecord struct {
	antigravityTranscriptRecord
	StepIndex *int `json:"step_index"`
	ToolCalls []struct {
		Name string `json:"name"`
		Args struct {
			CommandLine *string `json:"CommandLine"`
		} `json:"args"`
	} `json:"tool_calls"`
}

// antigravityCommandUploads reports whether a transcripted run_command ran the
// CLI's upload subcommand: `attachment` and `upload` as two adjacent shell
// words, however the binary is named or quoted. A search whose terms or file
// names merely contain the words is no upload; the chat prompt itself names
// the command, so only a tool call counts. agy stores CommandLine as a JSON
// string literal of its own and truncates a long one. known is false when the
// command cannot be read with certainty: a missing or empty command, a
// truncated one, or one that names `attachment` where the words cannot be
// split reliably (an unbalanced quote, a command substitution inside double
// quotes).
func antigravityCommandUploads(commandLine *string) (upload, known bool) {
	if commandLine == nil || strings.TrimSpace(*commandLine) == "" {
		return false, false
	}
	command := *commandLine
	if strings.HasPrefix(command, `"`) && json.Unmarshal([]byte(*commandLine), &command) != nil {
		return false, false
	}
	words, ok := antigravityShellWords(command)
	if !ok {
		return false, !strings.Contains(command, "attachment")
	}
	for i := 0; i+1 < len(words); i++ {
		if words[i] == "attachment" && words[i+1] == "upload" {
			return true, true
		}
	}
	return false, true
}

// antigravityShellWords splits a command line into shell words, with quotes
// and escapes removed and operators, redirections and substitutions breaking
// words. ok is false for an unterminated quote, a trailing escape, or a
// command substitution inside double quotes, whose words it does not split.
func antigravityShellWords(command string) (words []string, ok bool) {
	var word strings.Builder
	inWord := false
	flush := func() {
		if inWord {
			words = append(words, word.String())
			word.Reset()
			inWord = false
		}
	}
	for i := 0; i < len(command); i++ {
		c := command[i]
		switch {
		case c == '\\':
			if i+1 == len(command) {
				return nil, false
			}
			i++
			if command[i] != '\n' {
				word.WriteByte(command[i])
				inWord = true
			}
		case c == '\'':
			end := strings.IndexByte(command[i+1:], '\'')
			if end < 0 {
				return nil, false
			}
			word.WriteString(command[i+1 : i+1+end])
			inWord = true
			i += end + 1
		case c == '"':
			inWord = true
			for i++; ; i++ {
				if i == len(command) {
					return nil, false
				}
				if command[i] == '"' {
					break
				}
				if command[i] == '`' || command[i] == '$' && i+1 < len(command) && command[i+1] == '(' {
					return nil, false
				}
				if command[i] == '\\' && i+1 < len(command) && strings.IndexByte("\"\\$`\n", command[i+1]) >= 0 {
					i++
				}
				word.WriteByte(command[i])
			}
		case strings.IndexByte(" \t\r\n;&|()<>`$", c) >= 0:
			flush()
		default:
			word.WriteByte(c)
			inWord = true
		}
	}
	flush()
	return words, true
}

// unclaim returns guidance whose hook response never left this process to the
// head of the queue for the next model call.
func (s *antigravitySupplementSession) unclaim(input *antigravitySupplementInput) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.Index(s.inflight, input)
	if input == nil || i < 0 {
		return
	}
	s.inflight = slices.Delete(s.inflight, i, i+1)
	input.claimed = false
	switch {
	case input.ctx.Err() != nil:
		input.done <- input.ctx.Err()
	case s.ended:
		input.done <- context.Canceled
	default:
		s.pending = append([]*antigravitySupplementInput{input}, s.pending...)
	}
}

// awaitingReceipt reports whether injected guidance is waiting for the
// user_input step it should become.
func (s *antigravitySupplementSession) awaitingReceipt() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.inflight) > 0
}

// inflightMarkers lists the markers of guidance a hook has injected.
func (s *antigravitySupplementSession) inflightMarkers() []string {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	markers := make([]string, len(s.inflight))
	for i, input := range s.inflight {
		markers[i] = input.marker
	}
	return markers
}

// receipt settles the injected guidance a transcript USER_INPUT record
// carries the marker of.
func (s *antigravitySupplementSession) receipt(marker string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.inflight, func(input *antigravitySupplementInput) bool { return input.marker == marker })
	if i < 0 {
		return
	}
	s.inflight[i].done <- nil
	s.inflight = slices.Delete(s.inflight, i, i+1)
}

func (s *antigravitySupplementSession) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	serveAntigravityHookRequest(w, r, s.token, s.logger, s)
}

func serveAntigravityHookRequest(w http.ResponseWriter, r *http.Request, token string, logger *slog.Logger, session *antigravitySupplementSession) {
	if r.Method != http.MethodPost || r.URL.Path != "/hook" {
		http.NotFound(w, r)
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var req antigravityHookRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, antigravityHookRequestLimit)).Decode(&req); err != nil {
		http.Error(w, "invalid hook request", http.StatusBadRequest)
		return
	}
	var claimed *antigravitySupplementInput
	reply := map[string]any{}
	if session != nil {
		if req.HookEventName == "Stop" {
			reply = session.answerStop(r.Context(), req)
		} else {
			claimed, reply = session.prepareHook(req)
		}
	}
	body, err := json.Marshal(reply)
	if err == nil {
		w.Header().Set("Content-Type", "application/json")
		_, err = w.Write(body)
	}
	if err != nil {
		if session != nil {
			session.unclaim(claimed)
		}
		if logger != nil {
			logger.Warn("antigravity hook response failed", "error", err)
		}
	}
}

// end closes delivery when the turn reaches its terminal result. Guidance
// still in flight never became a user_input step of this turn.
func (s *antigravitySupplementSession) end() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ended, s.active = true, false
	for _, input := range slices.Concat(s.pending, s.inflight) {
		input.done <- context.Canceled
	}
	s.pending, s.inflight = nil, nil
}

func (s *antigravitySupplementSession) close() {
	if s == nil {
		return
	}
	s.closeOnce.Do(func() {
		s.end()
		if s.server != nil {
			_ = s.server.Close()
		}
		s.removeHooksFile()
	})
}

type antigravityHookEntry struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
}

type antigravityHookConfig struct {
	PreInvocation []antigravityHookEntry `json:"PreInvocation"`
	Stop          []antigravityHookEntry `json:"Stop,omitempty"`
}

func antigravityHooksFileData(command string, withStop bool) ([]byte, error) {
	entry := antigravityHookEntry{Type: "command", Command: command, Timeout: antigravityHookTimeoutSeconds}
	config := antigravityHookConfig{PreInvocation: []antigravityHookEntry{entry}}
	if withStop {
		config.Stop = []antigravityHookEntry{entry}
	}
	file := map[string]antigravityHookConfig{antigravityHookName: config}
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal antigravity hooks: %w", err)
	}
	return append(data, '\n'), nil
}

// RunAntigravityHookRelay is the body of the Antigravity hook command. It
// always prints one JSON object and never fails the hook: a run without
// steering, a stale hooks.json or an unreachable endpoint all answer "{}" so
// the model call proceeds untouched.
func RunAntigravityHookRelay(stdin io.Reader, stdout io.Writer, getenv func(string) string) {
	_, _ = io.WriteString(stdout, antigravityHookRelay(stdin, getenv)+"\n")
}

func antigravityHookRelay(stdin io.Reader, getenv func(string) string) string {
	var req antigravityHookRequest
	if err := json.NewDecoder(io.LimitReader(stdin, antigravityHookStdinLimit)).Decode(&req); err != nil {
		return antigravityHookEmptyReply
	}
	return forwardHookRequest(getenv(antigravityHookURLEnv), getenv(antigravityHookTokenEnv), req, antigravityHookEmptyReply)
}
