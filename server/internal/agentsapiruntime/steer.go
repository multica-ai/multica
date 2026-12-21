package agentsapiruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"
)

// SteerClient sends and reconciles native steering inputs for managed Sessions.
type SteerClient struct {
	remote *api
}

// NewSteerClient uses the managed runtime's public HTTPS endpoint and transport policy.
func NewSteerClient(ctx context.Context, baseURL, token string) (*SteerClient, error) {
	base, err := ManagedBaseURL(baseURL)
	if err != nil {
		return nil, err
	}
	remote, err := newAPI(base, token, "")
	if err != nil {
		return nil, err
	}
	remote.client, err = ManagedHTTPClient(ctx, base)
	if err != nil {
		return nil, err
	}
	return &SteerClient{remote: remote}, nil
}

var errSteerRejected = errors.New("steer rejected")

// IsSteerRejected reports a definite refusal or local preflight failure.
// Other Send errors leave delivery unknown. Reconcile with Recover, never by
// resending or retargeting. A failed history read cannot prove rejection.
func IsSteerRejected(err error) bool { return errors.Is(err, errSteerRejected) }

func validSteerIDs(ids ...string) bool {
	for _, id := range ids {
		if id == "" || id == "." || id == ".." || strings.TrimSpace(id) != id ||
			strings.ContainsAny(id, "/\\\r\n\x00") || !utf8.ValidString(id) {
			return false
		}
	}
	return true
}

// Target returns the public IDs of the primary Thread and its steerable Turn.
func (c *SteerClient) Target(ctx context.Context, sessionID string) (threadID, turnID string, err error) {
	if !validSteerIDs(sessionID) {
		return "", "", fmt.Errorf("%w: invalid session ID", errSteerRejected)
	}
	var page struct {
		Data []struct {
			ID      string          `json:"id"`
			Session string          `json:"session_id"`
			Parent  json.RawMessage `json:"parent_thread_id"`
			Turn    string          `json:"active_turn_id"`
		} `json:"data"`
	}
	// Unfiltered Threads are ordered primary first. A status filter could put
	// an active child first when the primary is idle.
	path := "/sessions/" + url.PathEscape(sessionID) + "/threads?limit=1"
	if err := c.remote.call(ctx, http.MethodGet, path, nil, &page); err != nil {
		return "", "", err
	}
	if page.Data == nil {
		return "", "", errors.New("ContextDB Agents API returned an invalid thread page")
	}
	if len(page.Data) == 0 {
		return "", "", fmt.Errorf("%w: no primary thread", errSteerRejected)
	}
	t := page.Data[0]
	if t.Session != sessionID || string(t.Parent) != "null" || !validSteerIDs(t.ID) {
		return "", "", errors.New("ContextDB Agents API returned an invalid primary thread")
	}
	if !validSteerIDs(t.Turn) {
		return "", "", fmt.Errorf("%w: primary thread has no active turn", errSteerRejected)
	}
	return t.ID, t.Turn, nil
}

const steerMessageLabel = "multica_chat_message_id"

type steerEvent struct {
	ToolUseID      string            `json:"tool_use_id"`
	Result         string            `json:"result"`
	ID             string            `json:"id"`
	Type           string            `json:"type"`
	Mode           string            `json:"mode"`
	ThreadID       string            `json:"session_thread_id"`
	ExpectedTurnID string            `json:"expected_turn_id"`
	Metadata       map[string]string `json:"metadata"`
	InputEventID   string            `json:"input_event_id"`
	Status         string            `json:"status"`
}

func (e steerEvent) matchesMessage(threadID, turnID, messageID string) bool {
	return e.Type == "user.message" && e.Mode == "steer" && e.ThreadID == threadID &&
		e.ExpectedTurnID == turnID && e.Metadata[steerMessageLabel] == messageID
}

// Send submits exactly one input. Its durable echo identifies the input for
// Status; it does not establish native acceptance or consumption.
func (c *SteerClient) Send(ctx context.Context, sessionID, threadID, turnID, messageID, taskID, text string, attachments ...SteerAttachment) (string, error) {
	if !validSteerIDs(sessionID, threadID, turnID, messageID) {
		return "", fmt.Errorf("%w: invalid steer IDs", errSteerRejected)
	}
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("%w: %w", errSteerRejected, err)
	}
	body, err := c.inputBody(ctx, sessionID, threadID, turnID, messageID, taskID, text, attachments)
	if err != nil {
		return "", fmt.Errorf("%w: %w", errSteerRejected, err)
	}
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("%w: %w", errSteerRejected, err)
	}
	var echo struct {
		Data []steerEvent `json:"data"`
	}
	// A non-rewindable body prevents net/http from replaying the keyed POST
	// when a reused connection dies after the remote may have received it.
	err = c.remote.do(ctx, http.MethodPost, sessionEventsPath(sessionID), "application/json",
		io.NopCloser(bytes.NewReader(body)), &echo, "multica:steer:"+messageID)
	if err != nil {
		var remoteErr *apiError
		// An uncoded 409 can mean another body was saved under this message's key.
		if errors.As(err, &remoteErr) && definitelyRejected(err) &&
			(remoteErr.Status != http.StatusConflict || remoteErr.Code != "") {
			return "", fmt.Errorf("%w: %w", errSteerRejected, err)
		}
		return "", err
	}
	if len(echo.Data) != 1 || !echo.Data[0].matchesMessage(threadID, turnID, messageID) || !validSteerIDs(echo.Data[0].ID) {
		return "", errors.New("ContextDB Agents API returned an invalid steer receipt")
	}
	return echo.Data[0].ID, nil
}

func (c *SteerClient) inputBody(ctx context.Context, sessionID, threadID, turnID, messageID, taskID, text string, attachments []SteerAttachment) ([]byte, error) {
	if len(attachments) == 0 {
		return steerBody(ctx, threadID, turnID, messageID, text, attachments)
	}
	var session struct {
		ID            string `json:"id"`
		EnvironmentID string `json:"environment_id"`
	}
	if err := c.remote.call(ctx, http.MethodGet, "/sessions/"+url.PathEscape(sessionID), nil, &session); err != nil {
		return nil, err
	}
	if session.ID != sessionID || !validSteerIDs(session.EnvironmentID) {
		return nil, errors.New("invalid steer target environment")
	}
	selfHosted, err := c.remote.isSelfHosted(ctx, session.EnvironmentID)
	if err != nil {
		return nil, err
	}
	if !selfHosted {
		return steerBody(ctx, threadID, turnID, messageID, text, attachments)
	}
	var prompt strings.Builder
	prompt.WriteString(text)
	prompt.WriteString("\n\nMessage attachments:\n" + attachmentDownloadInstructions + "\n")
	var previews attachmentPreviews
	for _, a := range attachments {
		if err := previews.add(ctx, taskID, a, &prompt); err != nil {
			return nil, err
		}
	}
	text, blocks := fitAttachmentPreviews(prompt.String(), previews.blocks)
	content := append([]steerContentBlock{{Type: "text", Text: text}}, blocks...)
	return marshalSteerContent(threadID, turnID, messageID, content)
}

// Status returns accepted, applied, rejected or unknown. An empty string with
// nil error means this snapshot contains no matching status yet.
func (c *SteerClient) Status(ctx context.Context, sessionID, inputEventID, expectedTurnID string) (string, error) {
	if !validSteerIDs(sessionID, inputEventID, expectedTurnID) {
		return "", errors.New("invalid steer status IDs")
	}
	var status string
	err := c.history(ctx, sessionID, "session.input_status", func(e steerEvent) error {
		if e.Mode != "steer" || e.InputEventID != inputEventID || e.ExpectedTurnID != expectedTurnID {
			return nil
		}
		switch e.Status {
		case "accepted":
			if status == "" || status == "unknown" {
				status = e.Status
			}
		case "applied", "rejected", "unknown":
			// A late receipt cannot undo confirmed consumption.
			if status != "applied" {
				status = e.Status
			}
		default:
			return errors.New("ContextDB Agents API returned an invalid steer status")
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return status, nil
}

// Recover finds the original durable input after a lost POST response. An
// empty ID with nil error means no match in this snapshot; delivery is still
// unknown. Multiple distinct matches cannot identify the original input.
func (c *SteerClient) Recover(ctx context.Context, sessionID, threadID, expectedTurnID, messageID string) (string, error) {
	if !validSteerIDs(sessionID, threadID, expectedTurnID, messageID) {
		return "", errors.New("invalid steer recovery IDs")
	}
	var inputID string
	err := c.history(ctx, sessionID, "user.message", func(e steerEvent) error {
		if e.matchesMessage(threadID, expectedTurnID, messageID) {
			if !validSteerIDs(e.ID) || (inputID != "" && inputID != e.ID) {
				return errors.New("ContextDB Agents API steer history does not identify a unique input")
			}
			inputID = e.ID
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return inputID, nil
}

func (c *SteerClient) history(ctx context.Context, sessionID, eventType string, visit func(steerEvent) error) error {
	limit := 100
	query := url.Values{"types[]": {eventType}}
	seen := make(map[string]bool)
	for {
		query.Set("limit", strconv.Itoa(limit))
		var page struct {
			Data     []steerEvent `json:"data"`
			HasMore  *bool        `json:"has_more"`
			NextPage string       `json:"next_page"`
		}
		err := c.remote.call(ctx, http.MethodGet, sessionEventsPath(sessionID)+"?"+query.Encode(), nil, &page)
		// A page of saved user messages can exceed the shared HTTP read limit.
		// Page size is independent of the cursor's snapshot and type filter.
		if errors.Is(err, errResponseTooLarge) && limit > 1 {
			limit /= 2
			continue
		}
		if err != nil {
			return err
		}
		if page.Data == nil || page.HasMore == nil {
			return errors.New("ContextDB Agents API returned an invalid history page")
		}
		for _, e := range page.Data {
			if e.Type == eventType {
				if err := visit(e); err != nil {
					return err
				}
			}
		}
		if !*page.HasMore {
			return nil
		}
		if page.NextPage == "" || seen[page.NextPage] {
			return errors.New("ContextDB Agents API returned an invalid history cursor")
		}
		seen[page.NextPage] = true
		query.Set("page", page.NextPage)
	}
}
