// Package wakeupcallback holds what the server, the CLI and the daemon share
// about wakeup callbacks: the credential's shape and the outcome a callback
// reports. A callback is how something outside an agent run (a supervised
// command ending, a CI step, a hook) wakes the rule that waits for it.
package wakeupcallback

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// TokenPrefix marks a wakeup callback credential so scanners and people can
// tell it apart from other tokens. A token is the prefix plus 32 random bytes
// in URL-safe base64 without padding.
const TokenPrefix = "mwc_"

// TokenHeader is where a callback carries its credential: never the URL, so
// it stays out of access logs and shell history.
const TokenHeader = "Authorization"

// Path is the server route a callback is posted to.
const Path = "/api/wakeups/callback"

// NewToken returns a fresh credential and the hash the server keeps.
func NewToken() (string, []byte, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", nil, fmt.Errorf("rand: %w", err)
	}
	token := TokenPrefix + base64.RawURLEncoding.EncodeToString(b)
	return token, Hash(token), nil
}

// Hash is the SHA-256 of a token: the only form the server stores.
func Hash(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// WellFormed reports whether s looks like a callback token, without saying
// whether it is valid.
func WellFormed(s string) bool {
	rest, ok := strings.CutPrefix(s, TokenPrefix)
	if !ok || len(rest) != 43 {
		return false
	}
	_, err := base64.RawURLEncoding.DecodeString(rest)
	return err == nil
}

// Outcome statuses.
const (
	// StatusExited: the command ended on its own with an exit code.
	StatusExited = "exited"
	// StatusSignaled: the command was ended by a signal (POSIX).
	StatusSignaled = "signaled"
	// StatusTimedOut: the command outlived its deadline and was stopped.
	StatusTimedOut = "timed_out"
	// StatusFailedToStart: the command could not be started at all.
	StatusFailedToStart = "failed_to_start"
	// StatusLost: the supervisor restarted while the command ran, so how it
	// ended was not observed.
	StatusLost = "lost"
	// StatusReported: a hook reported an outcome of its own.
	StatusReported = "reported"
)

var statuses = []string{StatusExited, StatusSignaled, StatusTimedOut, StatusFailedToStart, StatusLost, StatusReported}

// Limits keep a callback small: it is shown to the woken agent as data.
const (
	MaxSummaryRunes = 500
	MaxCommandRunes = 1000
	MaxPathBytes    = 1024
	MaxLogTailBytes = 8192
	MaxDetailsBytes = 4096
	MaxBodyBytes    = 64 << 10
)

// Outcome is what a callback reports. Every field is optional except Status,
// which defaults to "reported" for a hook that sends nothing else.
type Outcome struct {
	Status  string `json:"status"`
	Success *bool  `json:"success,omitempty"`
	// ExitCode is the code the operating system reported. On Windows it is
	// the unsigned 32-bit value, so an NTSTATUS such as 0xC000013A reads as
	// 3221225786 here and as ExitCodeHex below.
	ExitCode     *int64 `json:"exit_code,omitempty"`
	ExitCodeHex  string `json:"exit_code_hex,omitempty"`
	ExitCodeName string `json:"exit_code_name,omitempty"`
	// Signal names the POSIX signal that ended the command, e.g. SIGKILL.
	Signal     string     `json:"signal,omitempty"`
	CoreDumped bool       `json:"core_dumped,omitempty"`
	Summary    string     `json:"summary,omitempty"`
	Command    string     `json:"command,omitempty"`
	JobID      string     `json:"job_id,omitempty"`
	OS         string     `json:"os,omitempty"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	EndedAt    *time.Time `json:"ended_at,omitempty"`
	// DurationSeconds is how long the command ran.
	DurationSeconds *float64 `json:"duration_seconds,omitempty"`
	LogPath         string   `json:"log_path,omitempty"`
	LogTail         string   `json:"log_tail,omitempty"`
	// Details is any small JSON object a hook wants to pass along.
	Details json.RawMessage `json:"details,omitempty"`
}

// ErrInvalid wraps every validation failure.
var ErrInvalid = errors.New("invalid callback outcome")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// Parse reads and normalizes a callback body. An empty body is a bare
// "it happened" from a hook.
func Parse(body []byte) (Outcome, error) {
	var o Outcome
	if len(bytes.TrimSpace(body)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&o); err != nil {
			return o, invalid("body must be a JSON object with the documented fields: %v", err)
		}
	}
	return o, o.Normalize()
}

// Normalize checks the limits, trims what is too long where trimming keeps
// the meaning (the end of a log), and fills Success for an exit code.
func (o *Outcome) Normalize() error {
	if o.Status == "" {
		o.Status = StatusReported
	}
	known := false
	for _, s := range statuses {
		known = known || s == o.Status
	}
	if !known {
		return invalid("status must be one of %s", strings.Join(statuses, ", "))
	}
	if o.Status == StatusSignaled && o.Signal == "" {
		return invalid("a signaled outcome names its signal")
	}
	if len(o.Signal) > 32 || len(o.ExitCodeHex) > 32 || len(o.ExitCodeName) > 64 || len(o.JobID) > 64 || len(o.OS) > 32 {
		return invalid("signal, exit_code_hex, exit_code_name, job_id or os is too long")
	}
	if utf8.RuneCountInString(o.Summary) > MaxSummaryRunes {
		return invalid("summary is limited to %d characters", MaxSummaryRunes)
	}
	if utf8.RuneCountInString(o.Command) > MaxCommandRunes {
		o.Command = string([]rune(o.Command)[:MaxCommandRunes-1]) + "…"
	}
	if len(o.LogPath) > MaxPathBytes {
		return invalid("log_path is limited to %d bytes", MaxPathBytes)
	}
	o.LogTail = TailBytes(o.LogTail, MaxLogTailBytes)
	if len(o.Details) > 0 {
		if len(o.Details) > MaxDetailsBytes {
			return invalid("details is limited to %d bytes", MaxDetailsBytes)
		}
		var obj map[string]any
		if json.Unmarshal(o.Details, &obj) != nil {
			return invalid("details must be a JSON object")
		}
	}
	if o.Success == nil {
		var ok bool
		switch {
		case o.Status == StatusExited && o.ExitCode != nil:
			ok = *o.ExitCode == 0
			o.Success = &ok
		case o.Status != StatusExited && o.Status != StatusReported:
			o.Success = &ok
		}
	}
	return nil
}

// TailBytes keeps the last max bytes of s, cut at a line or rune boundary.
func TailBytes(s string, max int) string {
	s = strings.ToValidUTF8(s, "�")
	if len(s) <= max {
		return s
	}
	cut := s[len(s)-max:]
	if i := strings.IndexByte(cut, '\n'); i >= 0 && i < len(cut)-1 {
		return cut[i+1:]
	}
	for len(cut) > 0 && !utf8.RuneStart(cut[0]) {
		cut = cut[1:]
	}
	return cut
}
