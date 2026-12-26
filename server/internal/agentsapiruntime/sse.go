package agentsapiruntime

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const maxStreamFrameBytes = 32 << 20
const streamReadTimeout = time.Minute // Agents API emits an SSE heartbeat every 15 seconds.

var errStreamIdle = errors.New("ContextDB Agents API event stream stopped sending data")

type streamBody struct {
	io.ReadCloser
	timer *time.Timer
}

func (b streamBody) Read(p []byte) (int, error) {
	// Time only the socket read. Delivering a frame to Multica can take longer.
	b.timer.Reset(streamReadTimeout)
	defer b.timer.Stop()
	return b.ReadCloser.Read(p)
}

type streamFrame struct {
	ID    string
	Event string
	Data  json.RawMessage
}

// streamEvents reads one stream. Resume after the last acknowledged persistent frame.
func (a *api) streamEvents(ctx context.Context, path, after string, onFrame func(streamFrame) error) error {
	query := url.Values{
		"event_deltas[]": {"agent.message", "agent.thinking"},
	}
	if after != "" {
		query.Set("after", after)
	}
	streamCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	req, err := http.NewRequestWithContext(streamCtx, http.MethodGet, a.base+path+"?"+query.Encode(), nil)
	if err != nil {
		return fmt.Errorf("build ContextDB Agents API event stream request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	req.Header.Set("Accept", "text/event-stream")
	if a.workspace != "" {
		req.Header.Set("X-Workspace-ID", a.workspace)
	}

	// Reuse the validated HTTP transport, but omit the normal request timeout
	// so a healthy stream can stay open beyond the 30-second request budget.
	client := *a.client
	client.Timeout = 0
	timer := time.AfterFunc(streamReadTimeout, func() { cancel(errStreamIdle) })
	defer timer.Stop()
	resp, err := client.Do(req)
	timer.Stop()
	if err != nil {
		if cause := context.Cause(streamCtx); cause != nil {
			return cause
		}
		return fmt.Errorf("ContextDB Agents API event stream transport failed")
	}
	resp.Body = streamBody{ReadCloser: resp.Body, timer: timer}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return readAPIError(resp)
	}
	if mediaType := strings.ToLower(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0])); mediaType != "text/event-stream" {
		return fmt.Errorf("ContextDB Agents API event stream returned an invalid content type")
	}
	err = readEventStream(resp.Body, onFrame)
	if cause := context.Cause(streamCtx); cause != nil {
		return cause
	}
	return err
}

func readEventStream(r io.Reader, onFrame func(streamFrame) error) error {
	reader := bufio.NewReaderSize(r, 64<<10)
	var id, event string
	var data []string
	frameBytes := 0

	dispatch := func() error {
		defer func() {
			id, event, data, frameBytes = "", "", nil, 0
		}()
		if len(data) == 0 {
			return nil
		}
		raw := []byte(strings.Join(data, "\n"))
		if !json.Valid(raw) {
			return fmt.Errorf("ContextDB Agents API event stream contains invalid JSON")
		}
		if event == "" {
			event = "message"
		}
		if err := onFrame(streamFrame{ID: id, Event: event, Data: json.RawMessage(raw)}); err != nil {
			return err
		}
		return nil
	}

	for {
		line, err := reader.ReadString('\n')
		if len(line) > 0 {
			frameBytes += len(line)
			if frameBytes > maxStreamFrameBytes {
				return fmt.Errorf("ContextDB Agents API event stream frame exceeds 32 MiB")
			}
			line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
			if line == "" {
				if dispatchErr := dispatch(); dispatchErr != nil {
					return dispatchErr
				}
			} else if !strings.HasPrefix(line, ":") {
				name, value, found := strings.Cut(line, ":")
				if found {
					value = strings.TrimPrefix(value, " ")
				}
				switch name {
				case "id":
					id = value
				case "event":
					if value == "" {
						event = "message"
					} else {
						event = value
					}
				case "data":
					data = append(data, value)
				}
			}
		}
		if errors.Is(err, io.EOF) {
			if dispatchErr := dispatch(); dispatchErr != nil {
				return dispatchErr
			}
			return nil
		}
		if err != nil {
			return fmt.Errorf("read ContextDB Agents API event stream: %w", err)
		}
	}
}
