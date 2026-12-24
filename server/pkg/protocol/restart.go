package protocol

// RestartInstance is advertised only by standalone CLI processes. ID is
// generated once per boot and stays the same across network reconnects.
type RestartInstance struct {
	ID          string `json:"id"`
	Profile     string `json:"profile"`
	PID         int    `json:"pid"`
	ActiveTasks int64  `json:"active_tasks"`
}

// A restart carries no command, arguments, target version or environment.
type PendingRestart struct {
	ID          string `json:"id"`
	InstanceID  string `json:"instance_id"`
	WorkspaceID string `json:"workspace_id"`
	OwnerID     string `json:"owner_id"`
}

// RestartRegistration describes the requesting workspace only. Never send
// local paths, the config file, or diagnostics from other workspaces.
type RestartRegistration struct {
	Registered int      `json:"registered"`
	Failed     []string `json:"failed,omitempty"`
	Fallback   []string `json:"fallback,omitempty"`
	Incomplete bool     `json:"incomplete"`
}

type RestartReport struct {
	Status       string               `json:"status"`
	Instance     RestartInstance      `json:"instance"`
	Receipt      string               `json:"receipt,omitempty"`
	Registration *RestartRegistration `json:"registration,omitempty"`
}

type RestartGrant struct {
	ID      string `json:"id"`
	Receipt string `json:"receipt"`
}
