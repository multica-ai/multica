package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"time"
)

// OpenCodeSupportsTaskSupplement excludes runs that use the non-steerable run
// transport. The ACP handshake must additionally advertise steering support.
// cfg.Env must carry the agent's custom_env: it can force the run transport.
func OpenCodeSupportsTaskSupplement(cfg Config, opts ExecOptions) bool {
	acp, _ := opencodeUsesACP(cfg, opts)
	return acp && SupportsTaskSupplement("opencode", cfg.CLIVersion)
}

// opencodeSupplementSession delivers guidance to a running OpenCode turn
// through the `_session/steering` ACP extension (anomalyco/opencode#54394).
//
// Observed contract (OpenCode >= 2.2.7):
//   - initialize advertises `_meta.steering.supported`.
//   - The handler checks whether the session has an active turn. If it has, the
//     text is queued for the loop's next step and the reply is `injected`;
//     otherwise the reply is `promptRequired` and nothing is submitted.
//   - The turn registers as active only once OpenCode has processed the
//     session/prompt, which is after the frame reaches its stdin. Steering is
//     therefore opened on the first turn activity (a streamed chunk or tool
//     call), not on the prompt write, so a message queued before the run
//     started is not refused as `promptRequired` by a turn that is starting.
//   - `injected` is provider acceptance, not proof the model consumed it: if
//     the turn goes idle between OpenCode's check and its submit, the text
//     waits for a next prompt that this run never sends.
type opencodeSupplementSession struct {
	ctx       context.Context
	request   acpRequestFn
	sessionID string
	supported bool
	// sent publishes sessionID and supported: both are written before the
	// session/prompt frame and never change afterwards.
	sent atomic.Bool
	// started is set by the first turn activity after the prompt was written.
	started atomic.Bool
	// ended never resets, including when the prompt response arrives before
	// the write callback runs.
	ended atomic.Bool
}

func opencodeSteeringSupported(result json.RawMessage) bool {
	var init struct {
		Meta struct {
			Steering struct {
				Supported bool `json:"supported"`
			} `json:"steering"`
		} `json:"_meta"`
	}
	return json.Unmarshal(result, &init) == nil && init.Meta.Steering.Supported
}

// observeUpdate marks the turn as running. Session-level updates such as
// available_commands_update can arrive before the turn starts, so only turn
// activity counts.
func (s *opencodeSupplementSession) observeUpdate(updateType string) {
	if s.sent.Load() && hermesTurnActivity(updateType) {
		s.started.Store(true)
	}
}

func (s *opencodeSupplementSession) ready() bool {
	return s.sent.Load() && s.started.Load() && !s.ended.Load() && s.ctx.Err() == nil && s.supported
}

func (s *opencodeSupplementSession) send(ctx context.Context, text string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !s.ready() {
		return fmt.Errorf("opencode turn is not active: %w", ErrSupplementTurnEnded)
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	response, err := s.request(rpcCtx, "_session/steering", map[string]any{
		"sessionId": s.sessionID,
		"prompt":    []map[string]any{{"type": "text", "text": text}},
	})
	if err != nil {
		return fmt.Errorf("opencode _session/steering failed: %w", err)
	}
	var result struct {
		Outcome string `json:"outcome"`
	}
	if err := json.Unmarshal(response, &result); err != nil {
		return fmt.Errorf("opencode _session/steering returned an invalid result: %w", err)
	}
	switch result.Outcome {
	case "injected":
		return nil
	case "promptRequired":
		// The turn had started, so an idle session means it has finished.
		// Steering an idle session must not start a replacement turn.
		s.ended.Store(true)
		return fmt.Errorf("opencode has no running turn: %w", ErrSupplementTurnEnded)
	default:
		return fmt.Errorf("opencode _session/steering returned unexpected outcome %q", result.Outcome)
	}
}
