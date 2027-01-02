package agent

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"syscall"
	"time"
)

// OpenCode 2.4 stopped waiting for plugins in /api/model. A cold response can
// succeed before a provider has registered its models or reasoning variants.
var openCodeColdCatalogVersion = semver{Major: 2, Minor: 4}

var (
	// openCodeCatalogPluginWaitTimeout bounds how long OpenCode v2 model
	// discovery waits for /api/plugin to publish activated plugins on a cold
	// start. Custom providers with remote discovery can take 6-12s+ before
	// registering their models and reasoning variants (see #14476). Warm starts
	// and failed server plugins still return on the first non-empty /api/plugin
	// response without waiting out this budget.
	openCodeCatalogPluginWaitTimeout = 20 * time.Second

	// openCodeCatalogSnapshotHeadroom is reserved from an outer probe deadline
	// when waiting for plugins so a plugin-wait timeout still leaves time to
	// read the best available /api/model snapshot.
	openCodeCatalogSnapshotHeadroom = 3 * time.Second

	// openCodeCatalogPluginPollInterval controls how often /api/plugin is
	// polled while waiting for initial plugin activation.
	openCodeCatalogPluginPollInterval = 25 * time.Millisecond
)

// discoverOpenCodeV2Models returns the catalog and whether its readiness or
// metadata could not be verified.
//
// Every 2.x reads the plugin inventory and the catalog from one server. 2.4+
// needs it to wait for activation, and on all of them a failed model plugin
// leaves /api/model answering with the remaining models, which only the
// inventory reveals.
func discoverOpenCodeV2Models(ctx context.Context, runtimeCmd Command) ([]Model, bool) {
	directory := runtimeCmd.probeDir
	if directory == "" {
		var err error
		directory, err = os.Getwd()
		if err != nil {
			return nil, true
		}
	}
	query := "?" + url.Values{"location[directory]": {directory}}.Encode()
	server, standalone := opencodeConnectionFromArgs(runtimeCmd.Prefix)
	// An explicitly selected server is shared by every request already.
	get := func(ctx context.Context, path string) ([]byte, error) {
		cmd := runtimeCmd.exec(ctx, "api", "GET", path+query)
		hideAgentWindow(cmd)
		return outputOwned(cmd, runtimeCmd.logger)
	}

	if server == "" {
		// Each `api --standalone` call starts a new server. Keep one private
		// server alive so the model read sees the plugins the probe checked.
		if standalone {
			// `serve` is already private and does not take --standalone.
			runtimeCmd.Prefix = slices.DeleteFunc(slices.Clone(runtimeCmd.Prefix), func(arg string) bool {
				return arg == "--standalone"
			})
		}
		endpoint, password, stop, err := startOpenCodeModelServer(ctx, runtimeCmd)
		if err != nil {
			return nil, true
		}
		defer stop()
		client := &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
		get = func(ctx context.Context, path string) ([]byte, error) {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+path+query, nil)
			if err != nil {
				return nil, err
			}
			req.SetBasicAuth("opencode", password)
			resp, err := client.Do(req)
			if err != nil {
				return nil, err
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return nil, fmt.Errorf("OpenCode catalog request returned HTTP %d", resp.StatusCode)
			}
			return io.ReadAll(resp.Body)
		}
	}
	incomplete := !waitForOpenCodeCatalogPlugins(ctx, get)
	raw, err := get(ctx, "/api/model")
	if err != nil {
		return nil, true
	}
	models := parseOpenCodeV2Models(raw)
	return models, incomplete || models == nil
}

// openCodeCatalogPluginWaitBudget returns the plugin-wait timeout for ctx,
// reserving headroom before ctx's deadline (when set) so /api/model can still
// read the best available snapshot if plugin activation times out.
func openCodeCatalogPluginWaitBudget(ctx context.Context) time.Duration {
	budget := openCodeCatalogPluginWaitTimeout
	if budget <= 0 {
		return 0
	}
	if deadline, ok := ctx.Deadline(); ok {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return 0
		}
		headroom := min(openCodeCatalogSnapshotHeadroom, remaining/4)
		if headroom < 0 {
			headroom = 0
		}
		if available := remaining - headroom; available < budget {
			budget = available
		}
	}
	return budget
}

// waitForOpenCodeCatalogPlugins uses the same readiness check as opencode
// models: the plugin inventory is published, non-empty, once the first
// activation finishes. It reports whether the catalog read after it can be
// trusted as complete. A failed plugin that may register providers makes the
// snapshot incomplete; that failure is final for this activation, so it is
// reported at once instead of waiting out the budget. Leave time in the outer
// probe to read the best available snapshot.
func waitForOpenCodeCatalogPlugins(ctx context.Context, get func(context.Context, string) ([]byte, error)) bool {
	if ctx.Err() != nil {
		return false
	}
	budget := openCodeCatalogPluginWaitBudget(ctx)
	if budget <= 0 {
		return false
	}
	waitCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	ticker := time.NewTicker(openCodeCatalogPluginPollInterval)
	defer ticker.Stop()
	for {
		if waitCtx.Err() != nil {
			return false
		}
		raw, err := get(waitCtx, "/api/plugin")
		var response struct {
			Data []openCodePluginInfo `json:"data"`
		}
		if err != nil || json.Unmarshal(raw, &response) != nil {
			return false
		}
		if len(response.Data) != 0 {
			return !slices.ContainsFunc(response.Data, openCodePluginFailedCatalog)
		}
		select {
		case <-waitCtx.Done():
			return false
		case <-ticker.C:
		}
	}
}

// openCodePluginInfo is the part of OpenCode 2.4's Plugin.Info that decides
// whether a plugin could have changed the model catalog.
type openCodePluginInfo struct {
	State struct {
		Status string `json:"status"`
	} `json:"state"`
	Features struct {
		Server bool `json:"server"`
		TUI    bool `json:"tui"`
		GUI    bool `json:"gui"`
	} `json:"features"`
}

// openCodePluginFailedCatalog reports a failed plugin that may own providers or
// models. Only server parts can register them; a plugin that declares nothing
// but TUI or GUI parts cannot, so its failure does not make the catalog
// incomplete. Undeclared features are treated as server parts.
func openCodePluginFailedCatalog(plugin openCodePluginInfo) bool {
	if plugin.State.Status != "failed" {
		return false
	}
	uiOnly := !plugin.Features.Server && (plugin.Features.TUI || plugin.Features.GUI)
	return !uiOnly
}

// startOpenCodeModelServer starts an authenticated loopback server on an
// OS-assigned port. The CLI's stdio mode publishes the URL on stdout and
// keeps the server alive while its stdin is open.
func startOpenCodeModelServer(ctx context.Context, runtimeCmd Command) (string, string, func(), error) {
	password := rand.Text()
	cmd := runtimeCmd.exec(ctx, "serve", "--stdio", "--hostname", "127.0.0.1", "--port", "0")
	hideAgentWindow(cmd)
	cmd.Env = append(cmd.Environ(), "OPENCODE_PASSWORD="+password)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return "", "", nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return "", "", nil, err
	}
	if err := startOwnedProcessTree(cmd, runtimeCmd.logger); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return "", "", nil, err
	}
	stop := func() {
		_ = stdin.Close()
		exited := make(chan struct{})
		go func() {
			_ = waitOwnedProcessTree(cmd)
			close(exited)
		}()
		timer := time.NewTimer(time.Second)
		defer timer.Stop()
		select {
		case <-exited:
		case <-timer.C:
			signalProcessGroup(cmd, syscall.SIGKILL)
			<-exited
		}
	}
	stopClosing := context.AfterFunc(ctx, func() { _ = stdout.Close() })
	defer stopClosing()

	scanner := bufio.NewScanner(stdout)
	for scanner.Scan() {
		var startup struct {
			URL string `json:"url"`
		}
		if json.Unmarshal(scanner.Bytes(), &startup) != nil {
			continue
		}
		endpoint, err := url.Parse(startup.URL)
		if err == nil && endpoint.Scheme == "http" && endpoint.Hostname() == "127.0.0.1" && endpoint.Port() != "" {
			go func() { _, _ = io.Copy(io.Discard, stdout) }()
			return "http://" + endpoint.Host, password, stop, nil
		}
	}
	stop()
	return "", "", nil, fmt.Errorf("OpenCode did not report a loopback model server URL")
}
