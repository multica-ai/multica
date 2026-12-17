package agent

// ProcessIdentity names one process by birth, so a reused PID never matches.
// Start is the platform start time this package reads for the PID; it is only
// compared with values read the same way on the same host.
type ProcessIdentity struct {
	PID   int    `json:"pid"`
	Start uint64 `json:"start"`
}
