package protocol

const (
	// CLIToolLarkCLI is the canonical key for the official Feishu / Lark CLI
	// reported in agent_runtime.metadata.cli_tools and targeted by on-demand
	// ensure hints.
	CLIToolLarkCLI = "lark-cli"

	CLIToolStatusNotInstalled = "not_installed"
	CLIToolStatusDownloading  = "downloading"
	CLIToolStatusVerifying    = "verifying"
	CLIToolStatusReady        = "ready"
	CLIToolStatusFailed       = "failed"

	// CLIToolSourceManaged indicates the binary cached under ~/.multica/bin.
	CLIToolSourceManaged = "managed"
	// CLIToolSourceHostPath indicates an existing official binary found on PATH.
	CLIToolSourceHostPath = "host_path"
	// CLIToolSourceExplicitEnv indicates a binary pointed to by MULTICA_LARK_CLI_PATH.
	CLIToolSourceExplicitEnv = "explicit_env"

	// PendingWorkKindLarkCLIEnsure nudges an online daemon to ensure the
	// official lark-cli binary is available locally and report its status back.
	// Older daemons treat unknown pending work kinds as a harmless heartbeat.
	PendingWorkKindLarkCLIEnsure = "lark_cli_ensure"
)

// CLIToolStatus describes the readiness of an auxiliary CLI binary managed or
// discovered by a daemon host (stored under agent_runtime.metadata.cli_tools).
type CLIToolStatus struct {
	Status    string `json:"status"`
	Version   string `json:"version,omitempty"`
	Source    string `json:"source,omitempty"`
	Step      string `json:"step,omitempty"`
	Error     string `json:"error,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
}
