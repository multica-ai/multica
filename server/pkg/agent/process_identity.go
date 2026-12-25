package agent

// ProcessIdentity names one process by birth, so a reused PID never matches.
// Start is the platform start time this package reads for the PID; it is only
// compared with values read the same way on the same host.
type ProcessIdentity struct {
	PID   int    `json:"pid"`
	Start uint64 `json:"start"`
}

// ProcessGroup names a runtime process group so that a later daemon can find
// and stop it after the one that started it died. See ObserveProcessGroups and
// StopProcessGroup.
type ProcessGroup struct {
	// Owner is the process that started the group. While it lives, the group
	// is its business.
	Owner ProcessIdentity `json:"owner"`
	// Leader's PID is also the group ID.
	Leader ProcessIdentity `json:"leader"`
	// Members is empty until a stop begins. It then proves ownership of what
	// is left when the leader exits first.
	Members []ProcessIdentity `json:"members,omitempty"`
	Boot    string            `json:"boot,omitempty"`
	// Scope is the run scope token the group's processes inherited, which
	// also names those that left the group. Empty in records written before
	// run scopes existed.
	Scope string `json:"scope,omitempty"`
}
