package protocol

import (
	"encoding/json"
	"net/url"
	"strings"
)

// OpenclawResult is the terminal payload shared by local and Gateway runs.
// Gateway metadata is transport data, never an assistant's answer.
type OpenclawResult struct {
	Payloads []OpenclawPayload `json:"payloads"`
	Meta     OpenclawMeta      `json:"meta"`
	Failure  string            `json:"-"`
}

type OpenclawPayload struct {
	Text     string `json:"text"`
	MediaURL string `json:"mediaUrl"`
}

type OpenclawMeta struct {
	DurationMs int64          `json:"durationMs"`
	AgentMeta  map[string]any `json:"agentMeta"`
	Aborted    bool           `json:"aborted"`
}

// ParseOpenclawResult accepts both `agent --local --json` and the Gateway's
// {runId,status,result:{payloads,meta}} envelope. Shape checks keep arbitrary
// JSON answers from being mistaken for the transport protocol.
func ParseOpenclawResult(raw []byte) (OpenclawResult, bool) {
	var result OpenclawResult
	if json.Unmarshal(raw, &result) != nil {
		return result, false
	}
	if result.Payloads != nil || result.Meta.DurationMs != 0 {
		return result, true
	}
	var envelope struct {
		RunID  string          `json:"runId"`
		Status string          `json:"status"`
		Result json.RawMessage `json:"result"`
	}
	if json.Unmarshal(raw, &envelope) != nil || envelope.RunID == "" || envelope.Status == "" {
		return result, false
	}
	if envelope.Status != "ok" {
		result.Failure = "OpenClaw Gateway did not return a successful terminal result"
		return result, true
	}
	if json.Unmarshal(envelope.Result, &result) != nil || (result.Payloads == nil && result.Meta.DurationMs == 0) {
		result.Failure = "OpenClaw Gateway returned an invalid terminal result"
	}
	return result, true
}

// Text preserves payload boundaries and shareable media references. Local
// media paths cannot be served by a remote Gateway and are reported explicitly.
func (r OpenclawResult) Text() (string, error) {
	var parts []string
	for _, p := range r.Payloads {
		if p.Text != "" {
			parts = append(parts, p.Text)
		}
		if p.MediaURL != "" {
			u, err := url.Parse(p.MediaURL)
			if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || strings.ContainsAny(p.MediaURL, "\r\n") {
				return "", &OpenclawMediaError{}
			}
			link := strings.NewReplacer("<", "%3C", ">", "%3E").Replace(u.String())
			parts = append(parts, "[Attachment](<"+link+">)")
		}
	}
	return strings.Join(parts, ""), nil
}

type OpenclawMediaError struct{}

func (*OpenclawMediaError) Error() string {
	return "OpenClaw returned an attachment without a shareable HTTP(S) URL; upload the file to Multica before completing the task"
}
