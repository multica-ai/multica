package protocol

// AgentsAPIStop is the durable stop progress for an issue run on Agents API.
type AgentsAPIStop string

const (
	AgentsAPIStopStopping    AgentsAPIStop = "stopping"
	AgentsAPIStopUnconfirmed AgentsAPIStop = "unconfirmed"
	AgentsAPIStopConfirmed   AgentsAPIStop = "confirmed"
)

func (s AgentsAPIStop) Pending() bool {
	return s == AgentsAPIStopStopping || s == AgentsAPIStopUnconfirmed
}

// AgentsAPIStopReport is sent over the existing daemon cancel-ack endpoint.
type AgentsAPIStopReport struct {
	AgentsAPIStop AgentsAPIStop `json:"agents_api_stop,omitempty"`
	SessionID     string        `json:"session_id,omitempty"`
}
