// Package contentscreen redacts credentials from text people write before the
// server stores it. Issue descriptions and chat messages are screened on every
// create and edit, so a token or password pasted into one never reaches the
// database, its revision history, search or the realtime broadcast.
//
// Screening is off unless the operator turns it on. The built-in screen
// replaces the credentials pkg/redact recognises (Builtin), with the detector
// and placeholders comment secret scanning uses. An operator can add an
// external screen, an HTTP endpoint that sees the text after the built-in
// screen has run and returns it redacted (HTTP). When the external screen is
// configured and fails, the write is refused rather than stored unscreened,
// unless the operator chose to fail open.
//
// Comments are secret scanning's: its workspace setting decides whether a
// credential in a comment is reported or redacted, so the built-in screen
// leaves comments alone. Only a configured external screen sees comment
// text, before secret scanning does.
package contentscreen

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Kind names the field being written. External screens receive it so they can
// apply different rules per field.
type Kind string

const (
	KindIssueDescription Kind = "issue_description"
	// KindComment covers comments, task messages and plugin comments. The
	// built-in screen skips it: Secret scanning owns comment detection.
	KindComment     Kind = "comment"
	KindChatMessage Kind = "chat_message"
)

// Request is one write to screen. Texts are screened together and answered in
// the same order; empty strings are passed through.
type Request struct {
	Kind        Kind
	WorkspaceID string
	// AuthorType is "member", "agent", "plugin" or "system"; AuthorID is the
	// matching id. Both are informational.
	AuthorType string
	AuthorID   string
	Texts      []string
}

// Result holds the screened texts, in request order, and how many credentials
// were replaced across all of them.
type Result struct {
	Texts      []string
	Redactions int
}

// Screener redacts credentials from text. Implementations must return exactly
// one text per input text, and must be safe for concurrent use.
type Screener interface {
	Screen(ctx context.Context, req Request) (Result, error)
}

// ErrUnavailable wraps every failure of a configured screen. A write that
// meets it is refused: storing the text unscreened is what the screen exists
// to prevent.
var ErrUnavailable = errors.New("content screening is unavailable")

// Apply screens the strings behind texts in place. A nil Screener leaves them
// untouched, which is the behavior with screening off. Nil pointers are
// skipped. On error nothing is modified.
func Apply(ctx context.Context, s Screener, req Request, texts ...*string) error {
	if s == nil {
		return nil
	}
	targets := make([]*string, 0, len(texts))
	req.Texts = make([]string, 0, len(texts))
	for _, t := range texts {
		if t == nil {
			continue
		}
		targets = append(targets, t)
		req.Texts = append(req.Texts, *t)
	}
	if len(targets) == 0 {
		return nil
	}
	res, err := s.Screen(ctx, req)
	if err != nil {
		return err
	}
	if len(res.Texts) != len(targets) {
		return fmt.Errorf("%w: screen returned %d texts for %d", ErrUnavailable, len(res.Texts), len(targets))
	}
	for i, t := range targets {
		*t = res.Texts[i]
	}
	return nil
}

// Pipeline runs the built-in screen and then, when configured, the external
// one. The external screen only ever sees text the built-in screen has
// already redacted. Comments skip the built-in screen (see the package doc).
type Pipeline struct {
	External Screener
	// FailOpen stores the built-in result when the external screen fails,
	// instead of refusing the write.
	FailOpen bool
	Logger   *slog.Logger
}

func (p *Pipeline) Screen(ctx context.Context, req Request) (Result, error) {
	res := Result{Texts: req.Texts}
	if req.Kind != KindComment {
		res = Builtin{}.screen(req.Texts)
	}
	if p.External != nil && hasText(res.Texts) {
		extReq := req
		extReq.Texts = res.Texts
		ext, err := p.External.Screen(ctx, extReq)
		if err == nil && len(ext.Texts) != len(res.Texts) {
			err = fmt.Errorf("%w: external screen returned %d texts for %d", ErrUnavailable, len(ext.Texts), len(res.Texts))
		}
		switch {
		case err == nil:
			res = Result{Texts: ext.Texts, Redactions: res.Redactions + ext.Redactions}
		case p.FailOpen:
			p.logger().Warn("content screen: external screen failed; storing the built-in result",
				"kind", string(req.Kind), "workspace_id", req.WorkspaceID, "error", err)
		default:
			if !errors.Is(err, ErrUnavailable) {
				err = fmt.Errorf("%w: %v", ErrUnavailable, err)
			}
			p.logger().Error("content screen: external screen failed; write refused",
				"kind", string(req.Kind), "workspace_id", req.WorkspaceID, "error", err)
			return Result{}, err
		}
	}
	if res.Redactions > 0 {
		p.logger().Info("content screen: redacted credentials",
			"kind", string(req.Kind), "workspace_id", req.WorkspaceID, "count", res.Redactions)
	}
	return res, nil
}

func (p *Pipeline) logger() *slog.Logger {
	if p.Logger != nil {
		return p.Logger
	}
	return slog.Default()
}

func hasText(texts []string) bool {
	for _, t := range texts {
		if t != "" {
			return true
		}
	}
	return false
}

// unavailable refuses every write. It stands in for a screen whose
// configuration does not parse: the operator asked for screening, so storing
// unscreened text is not an option.
type unavailable struct{ err error }

func (u unavailable) Screen(context.Context, Request) (Result, error) {
	return Result{}, u.err
}

// Config is the operator's choice of screens.
type Config struct {
	// Enabled turns on the built-in screen.
	Enabled bool
	// URL, when set, adds the external screen and implies Enabled.
	URL string
	// Token, when set, is sent to the external screen as a bearer token.
	Token string
	// Timeout bounds one call to the external screen.
	Timeout time.Duration
	// FailOpen stores the built-in result when the external screen fails.
	FailOpen bool
}

// DefaultTimeout bounds one call to the external screen when the operator
// does not set one.
const DefaultTimeout = 5 * time.Second

// Environment variables read by ConfigFromEnv.
const (
	EnvEnabled  = "MULTICA_CONTENT_SCREEN_ENABLED"
	EnvURL      = "MULTICA_CONTENT_SCREEN_URL"
	EnvToken    = "MULTICA_CONTENT_SCREEN_TOKEN"
	EnvTimeout  = "MULTICA_CONTENT_SCREEN_TIMEOUT"
	EnvFailOpen = "MULTICA_CONTENT_SCREEN_FAIL_OPEN"
)

// ConfigFromEnv reads the screen configuration through getenv (os.Getenv in
// the server).
func ConfigFromEnv(getenv func(string) string) (Config, error) {
	cfg := Config{
		URL:     strings.TrimSpace(getenv(EnvURL)),
		Token:   strings.TrimSpace(getenv(EnvToken)),
		Timeout: DefaultTimeout,
	}
	var err error
	if cfg.Enabled, err = parseBool(EnvEnabled, getenv(EnvEnabled)); err != nil {
		return cfg, err
	}
	if cfg.FailOpen, err = parseBool(EnvFailOpen, getenv(EnvFailOpen)); err != nil {
		return cfg, err
	}
	if raw := strings.TrimSpace(getenv(EnvTimeout)); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d <= 0 {
			return cfg, fmt.Errorf("%s must be a positive duration such as 5s, got %q", EnvTimeout, raw)
		}
		cfg.Timeout = d
	}
	return cfg, nil
}

func parseBool(name, raw string) (bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false, nil
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s must be true or false, got %q", name, raw)
	}
	return v, nil
}

// New builds the Screener cfg describes. It returns nil when screening is
// off, which every caller treats as "store the text as written".
func New(cfg Config) (Screener, error) {
	if !cfg.Enabled && cfg.URL == "" {
		return nil, nil
	}
	p := &Pipeline{FailOpen: cfg.FailOpen}
	if cfg.URL != "" {
		ext, err := NewHTTP(HTTPConfig{URL: cfg.URL, Token: cfg.Token, Timeout: cfg.Timeout})
		if err != nil {
			return nil, err
		}
		p.External = ext
	}
	return p, nil
}

// FromEnv reads the configuration and builds the Screener. A configuration
// that does not parse yields a Screener that refuses every screened write, so
// a typo never silently turns screening off; the error says why.
func FromEnv(getenv func(string) string) (Screener, error) {
	cfg, err := ConfigFromEnv(getenv)
	if err == nil {
		var s Screener
		if s, err = New(cfg); err == nil {
			return s, nil
		}
	}
	return unavailable{err: fmt.Errorf("%w: invalid configuration: %v", ErrUnavailable, err)}, err
}

func validEndpoint(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%s must be an http or https URL", EnvURL)
	}
	return nil
}
