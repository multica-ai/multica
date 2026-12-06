package agent

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"syscall"
	"time"
)

func opencodeDiscoveryConnectionArgs(command Command, args []string) []string {
	server, standalone := opencodeConnectionFromArgs(command.Prefix)
	if server == "" && !standalone {
		return append(args, "--standalone")
	}
	return args
}

func discoverOpenCodeV2Metadata(ctx context.Context, command Command) []Model {
	directory := command.probeDir
	if directory == "" {
		var err error
		directory, err = os.Getwd()
		if err != nil {
			return nil
		}
	}
	query := url.Values{"location[directory]": {directory}}.Encode()
	server, _ := opencodeConnectionFromArgs(command.Prefix)
	if server == "" {
		return discoverOpenCodePrivateModels(ctx, command, query)
	}
	// Keep every request on the caller-selected service and launch profile.
	return pollOpenCodeModels(ctx, query, func(path string) ([]byte, error) {
		cmd := command.exec(ctx, "api", "GET", path)
		hideAgentWindow(cmd)
		return outputOwned(cmd, command.logger)
	})
}

// OpenCode's one-shot model command waits for the first plugin activation.
// Model snapshots alone can be empty or partially populated during startup.
func pollOpenCodeModels(ctx context.Context, query string, request func(string) ([]byte, error)) []Model {
	for ctx.Err() == nil {
		out, err := request("/api/plugin?" + query)
		var plugins struct {
			Data []struct {
				State struct {
					Status string `json:"status"`
				} `json:"state"`
			} `json:"data"`
		}
		ready := err == nil && json.Unmarshal(out, &plugins) == nil && len(plugins.Data) > 0
		for _, plugin := range plugins.Data {
			if plugin.State.Status != "active" {
				ready = false
			}
		}
		if ready {
			out, err = request("/api/model?" + query)
			if err == nil {
				if models := parseOpenCodeV2Models(out); len(models) > 0 {
					return models
				}
			}
		}
		if !opencodeWaitForModels(ctx) {
			break
		}
	}
	return nil
}

func opencodeWaitForModels(ctx context.Context) bool {
	timer := time.NewTimer(250 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func discoverOpenCodePrivateModels(ctx context.Context, command Command, query string) []Model {
	// `serve --stdio` is OpenCode's standalone ownership protocol: it reports
	// a JSON URL and shuts down when stdin closes. Use a per-probe password.
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil
	}
	password := hex.EncodeToString(secret)
	prefix := make([]string, 0, len(command.Prefix))
	for _, arg := range command.Prefix {
		if arg != "--standalone" {
			prefix = append(prefix, arg)
		}
	}
	command.Prefix = prefix
	cmd := command.exec(ctx, "serve", "--stdio", "--hostname", "127.0.0.1", "--port", "0")
	hideAgentWindow(cmd)
	cmd.WaitDelay = probeWaitDelay
	cmd.Env = append(cmd.Environ(), "OPENCODE_PASSWORD="+password)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil
	}
	defer stdout.Close()
	if err := startOwnedProcessTree(cmd, command.logger); err != nil {
		return nil
	}
	ready := make(chan string, 1)
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		scanner := bufio.NewScanner(stdout)
		if scanner.Scan() {
			ready <- scanner.Text()
		}
		close(ready)
		_, _ = io.Copy(io.Discard, stdout)
	}()
	defer func() {
		_ = stdin.Close()
		// Allow the ownership lease to close before forcing the owned tree.
		select {
		case <-drained:
		case <-time.After(opencodeACPExitGrace):
		}
		signalProcessGroup(cmd, syscall.SIGKILL)
		_ = cmd.Wait()
		_ = stdout.Close()
		<-drained
		releaseProcessGroup(cmd)
	}()
	var line string
	select {
	case <-ctx.Done():
		return nil
	case line = <-ready:
	}
	var endpoint struct {
		URL string `json:"url"`
	}
	if json.Unmarshal([]byte(line), &endpoint) != nil {
		return nil
	}
	address, err := url.Parse(endpoint.URL)
	if err != nil || address.Scheme != "http" || address.Hostname() != "127.0.0.1" || address.User != nil {
		return nil
	}
	// A private loopback service must not pass through an environment proxy
	// or redirect its per-probe credential to another endpoint.
	transport := &http.Transport{}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return pollOpenCodeModels(ctx, query, func(path string) ([]byte, error) {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(endpoint.URL, "/")+path, nil)
		if err != nil {
			return nil, err
		}
		request.SetBasicAuth("opencode", password)
		response, err := client.Do(request)
		if err != nil {
			return nil, err
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("opencode catalog HTTP %d", response.StatusCode)
		}
		return io.ReadAll(io.LimitReader(response.Body, 16<<20))
	})
}
