package daemon

import (
	"cmp"
	"slices"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Login homes are per agent. Only the runtime owner can request this
// in-memory snapshot, including the shell command for each missing login.
type mcpLoginScope struct{ runtime, agent string }

type mcpLoginStatus struct {
	mu     sync.Mutex
	agents map[mcpLoginScope]*mcpLoginState
}

type mcpLoginState struct {
	run     time.Time
	missing map[string]protocol.RuntimeMcpLogin
}

// A late notification (especially Cursor's final auth-file check) from an
// older run must not undo a newer login. Keep the watermark even when empty.
func (s *mcpLoginStatus) update(scope mcpLoginScope, run time.Time, apply func(map[string]protocol.RuntimeMcpLogin)) {
	if scope.agent == "" || scope.runtime == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.agents == nil {
		s.agents = make(map[mcpLoginScope]*mcpLoginState)
	}
	state := s.agents[scope]
	if state == nil {
		state = &mcpLoginState{missing: make(map[string]protocol.RuntimeMcpLogin)}
		s.agents[scope] = state
	}
	if run.Before(state.run) {
		return
	}
	state.run = run
	apply(state.missing)
}

// Removed servers never send a ready event. Reconcile outstanding actions
// against the effective task config before Codex starts, outside the lock.
func (s *mcpLoginStatus) beginCodex(scope mcpLoginScope, run time.Time, home string) {
	var pending bool
	s.update(scope, run, func(missing map[string]protocol.RuntimeMcpLogin) {
		pending = len(missing) > 0
	})
	if !pending || home == "" {
		return
	}
	if configured := execenv.CodexMcpLoginServers(home); configured != nil {
		s.update(scope, run, func(missing map[string]protocol.RuntimeMcpLogin) {
			for server := range missing {
				if !configured[server] {
					delete(missing, server)
				}
			}
		})
	}
}

func (s *mcpLoginStatus) codex(scope mcpLoginScope, run time.Time, login codexMcpLogin, server string, needed bool) {
	var action protocol.RuntimeMcpLogin
	if needed {
		action = login.action(server)
	}
	s.update(scope, run, func(missing map[string]protocol.RuntimeMcpLogin) {
		if action.Server == "" {
			delete(missing, server)
			return
		}
		missing[server] = action
	})
}

func (s *mcpLoginStatus) cursor(scope mcpLoginScope, run time.Time, notice cursorMcpLoginNotice) {
	s.update(scope, run, func(missing map[string]protocol.RuntimeMcpLogin) {
		clear(missing)
		for _, server := range notice.Servers {
			missing[server] = protocol.RuntimeMcpLogin{Server: server, Command: notice.loginCommand(server)}
		}
	})
}

func (s *mcpLoginStatus) snapshot(runtimeID string) []protocol.RuntimeMcpLogin {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]protocol.RuntimeMcpLogin, 0)
	for scope, state := range s.agents {
		if scope.runtime != runtimeID {
			continue
		}
		for _, action := range state.missing {
			action.AgentID = scope.agent
			out = append(out, action)
		}
	}
	slices.SortFunc(out, func(a, b protocol.RuntimeMcpLogin) int {
		return cmp.Or(cmp.Compare(a.Server, b.Server), cmp.Compare(a.AgentID, b.AgentID))
	})
	return out
}
