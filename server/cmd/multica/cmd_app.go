package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/spf13/cobra"
)

type childExitError struct {
	code int
}

func (e *childExitError) Error() string { return "" }

var appCmd = &cobra.Command{
	Use:   "app",
	Short: "Inspect and invoke Connected Apps available to this run",
	Long: "Inspect the Connected Apps attached to the current task and invoke CLI-backed apps (such as Feishu / Lark) " +
		"through Multica's on-demand local authentication proxy.",
}

var appListCmd = &cobra.Command{
	Use:   "list",
	Short: "List Connected Apps attached to the current run",
	Args:  cobra.NoArgs,
	RunE:  runAppList,
}

var appFeishuCmd = &cobra.Command{
	Use:                "feishu [args...]",
	Aliases:            []string{"lark"},
	Short:              "Invoke Feishu / Lark CLI through Multica's managed auth proxy",
	Long:               "Lazily activates Multica's local Feishu / Lark auth proxy and runs the verified official lark-cli binary for the active task.",
	DisableFlagParsing: true,
	RunE:               runAppFeishu,
}

func init() {
	appListCmd.Flags().String("output", "table", "Output format: table or json")
	appCmd.AddCommand(appListCmd)
	appCmd.AddCommand(appFeishuCmd)
}

type daemonCLIAppListResponse struct {
	Apps []struct {
		ToolkitSlug    string `json:"toolkit_slug"`
		ToolkitName    string `json:"toolkit_name"`
		Provider       string `json:"provider"`
		ServerName     string `json:"server_name"`
		AccountScope   string `json:"account_scope,omitempty"`
		Level          string `json:"level,omitempty"`
		AccountStatus  string `json:"account_status,omitempty"`
		MCPUnavailable bool   `json:"mcp_unavailable,omitempty"`
	} `json:"apps"`
}

type daemonCLIAppActivateResponse struct {
	App        string            `json:"app"`
	BinaryPath string            `json:"binary_path"`
	Env        map[string]string `json:"env"`
}

type daemonCLIAppErrorResponse struct {
	Code           string `json:"code"`
	Error          string `json:"error"`
	MCPUnavailable bool   `json:"mcp_unavailable,omitempty"`
}

func daemonAppEndpoint(path string) (endpoint, token string, err error) {
	daemonPort := strings.TrimSpace(os.Getenv("MULTICA_DAEMON_PORT"))
	if daemonPort == "" {
		return "", "", fmt.Errorf("MULTICA_DAEMON_PORT not set (this command is intended to be run by an agent inside a daemon task)")
	}
	token = strings.TrimSpace(os.Getenv("MULTICA_TOKEN"))
	if token == "" {
		return "", "", fmt.Errorf("MULTICA_TOKEN not set (requires an active task credential)")
	}
	return fmt.Sprintf("http://127.0.0.1:%s%s", daemonPort, path), token, nil
}

func runAppList(cmd *cobra.Command, _ []string) error {
	endpoint, token, err := daemonAppEndpoint("/apps/cli/list")
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)

	httpClient := &http.Client{Timeout: 15 * time.Second}
	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("contact daemon app endpoint: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("read daemon response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		msg := strings.TrimSpace(string(body))
		if msg == "" {
			msg = resp.Status
		}
		return fmt.Errorf("list connected apps failed: %s", msg)
	}

	var listResp daemonCLIAppListResponse
	if err := json.Unmarshal(body, &listResp); err != nil {
		return fmt.Errorf("decode connected apps list: %w", err)
	}
	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, listResp)
	}
	if len(listResp.Apps) == 0 {
		fmt.Fprintln(os.Stdout, "No connected apps attached to this run.")
		return nil
	}
	rows := make([][]string, 0, len(listResp.Apps))
	for _, app := range listResp.Apps {
		channel := "mcp:" + app.ServerName
		if app.Provider == "multica_cli" {
			channel = "cli:multica app " + app.ToolkitSlug
		} else if app.MCPUnavailable {
			channel = "mcp:unavailable"
		}
		rows = append(rows, []string{app.ToolkitSlug, app.ToolkitName, channel, app.AccountScope, app.Level, app.AccountStatus})
	}
	cli.PrintTable(os.Stdout, []string{"APP", "NAME", "CHANNEL", "ACCOUNT", "LEVEL", "STATUS"}, rows)
	return nil
}

// larkGlobalValueFlags lists lark-cli top-level flags that consume the
// following argument token so subcommand detection never confuses a flag value
// with the subcommand name.
var larkGlobalValueFlags = map[string]bool{
	"-a":          true,
	"--as":        true,
	"--identity":  true,
	"-p":          true,
	"--profile":   true,
	"--brand":     true,
	"-f":          true,
	"--format":    true,
	"-o":          true,
	"--output":    true,
	"--config":    true,
	"--app-id":    true,
	"--log-level": true,
}

// checkBlockedLarkSubcommand enforces Multica's hard security guardrail on
// lark-cli invocations: agents may never run `config`, `auth`, or
// `event +subscribe` because Multica owns authentication, proxy configuration,
// and long-lived subscriptions centrally.
func checkBlockedLarkSubcommand(args []string) error {
	subcmdIdx := -1
	for i := 0; i < len(args); i++ {
		tok := strings.TrimSpace(args[i])
		if tok == "" {
			continue
		}
		if tok == "--" {
			if i+1 < len(args) {
				subcmdIdx = i + 1
			}
			break
		}
		if strings.HasPrefix(tok, "-") {
			if !strings.Contains(tok, "=") && larkGlobalValueFlags[strings.ToLower(tok)] {
				i++ // skip flag value
			}
			continue
		}
		subcmdIdx = i
		break
	}
	if subcmdIdx < 0 {
		return nil
	}
	subcmd := strings.ToLower(strings.TrimSpace(args[subcmdIdx]))
	switch subcmd {
	case "config":
		return fmt.Errorf("blocked: `lark-cli config` is disabled in Multica-managed runs because Multica manages Feishu / Lark configuration and proxy auth centrally")
	case "auth":
		return fmt.Errorf("blocked: `lark-cli auth` is disabled in Multica-managed runs; use `apps_request_connection` on `multica_apps` to connect or add Feishu / Lark permissions")
	case "event":
		for _, rest := range args[subcmdIdx+1:] {
			norm := strings.ToLower(strings.TrimSpace(rest))
			if norm == "+subscribe" || norm == "subscribe" {
				return fmt.Errorf("blocked: `lark-cli event +subscribe` is disabled in Multica-managed runs")
			}
		}
	}
	return nil
}

func runAppFeishu(_ *cobra.Command, args []string) error {
	if len(args) == 0 {
		fmt.Fprintln(os.Stdout, "Usage: multica app feishu <lark-cli args...>")
		fmt.Fprintln(os.Stdout, "Examples:")
		fmt.Fprintln(os.Stdout, "  multica app feishu skills list")
		fmt.Fprintln(os.Stdout, "  multica app feishu skills read <skill>")
		fmt.Fprintln(os.Stdout, "Blocked subcommands: config, auth, event +subscribe")
		return nil
	}
	if err := checkBlockedLarkSubcommand(args); err != nil {
		return err
	}

	endpoint, token, err := daemonAppEndpoint("/apps/cli/activate")
	if err != nil {
		return err
	}
	payload, _ := json.Marshal(map[string]string{"app": "feishu"})
	// Allow enough time for an on-demand binary download on the very first call.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")

	httpClient := &http.Client{Timeout: 120 * time.Second}
	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("activate Feishu / Lark CLI via daemon: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("read daemon activation response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		var errResp daemonCLIAppErrorResponse
		if json.Unmarshal(body, &errResp) == nil && strings.TrimSpace(errResp.Error) != "" {
			return errors.New(errResp.Error)
		}
		msg := strings.TrimSpace(string(body))
		if msg == "" {
			msg = resp.Status
		}
		return fmt.Errorf("activate Feishu / Lark CLI failed: %s", msg)
	}

	var act daemonCLIAppActivateResponse
	if err := json.Unmarshal(body, &act); err != nil {
		return fmt.Errorf("decode daemon activation response: %w", err)
	}
	if strings.TrimSpace(act.BinaryPath) == "" {
		return fmt.Errorf("daemon returned empty Feishu / Lark CLI binary path")
	}

	child := exec.CommandContext(ctx, act.BinaryPath, args...)
	child.Stdin = os.Stdin
	child.Stdout = os.Stdout
	child.Stderr = os.Stderr
	child.Env = buildManagedCLIAppChildEnv(os.Environ(), act.Env)

	if err := child.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return &childExitError{code: exitErr.ExitCode()}
		}
		return fmt.Errorf("run Feishu / Lark CLI: %w", err)
	}
	return nil
}

// buildManagedCLIAppChildEnv merges daemon-provided proxy env vars onto the
// current environment while stripping any ambient LARKSUITE_CLI_* overrides
// (including legacy LARKSUITE_CLI_AUTH_PROXY which trips official binary guards).
func buildManagedCLIAppChildEnv(base []string, overrides map[string]string) []string {
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		key, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(key)
		if strings.HasPrefix(upper, "LARKSUITE_CLI_") {
			continue
		}
		if _, replaced := overrides[key]; replaced {
			continue
		}
		out = append(out, kv)
	}
	for k, v := range overrides {
		out = append(out, k+"="+v)
	}
	return out
}
