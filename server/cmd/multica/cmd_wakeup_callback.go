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
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/internal/wakeupcallback"
)

// Report-back without polling. A wakeup with a callback condition fires when
// something outside the run reports that the work ended, instead of the agent
// checking back on a timer:
//
//   --until-exit -- CMD ARGS   the daemon runs CMD past this turn and reports
//                              its exit code, signal or deadline when it ends
//   --until-callback           a hook (CI step, script, Claude Code Stop hook)
//                              reports with the token written to
//                              --callback-token-file

const (
	// callbackTokenEnv lets a hook pass the token from a secret store
	// instead of a file. It is read, never printed.
	callbackTokenEnv = "MULTICA_WAKEUP_CALLBACK_TOKEN"
	// callbackDeadlineGrace is how long after a job's own timeout the
	// wakeup still waits before it wakes the agent about a report that never
	// came (the daemon was down, say).
	callbackDeadlineGrace = 10 * time.Minute
	defaultJobTimeout     = time.Hour
	defaultCallbackWait   = 24 * time.Hour
)

func addCallbackFlags(c *cobra.Command) {
	f := c.Flags()
	f.Bool("until-exit", false, "Condition: the command after -- ends. The daemon runs it past this turn and wakes you with its exit code (or signal, or deadline), a log tail and the log path")
	f.String("timeout", "", "With --until-exit: stop the command after this long, e.g. 45m (default 1h, at most 168h)")
	f.Bool("until-callback", false, "Condition: a hook reports back with the single-use token written to --callback-token-file (see `multica wakeup callback --help`)")
	f.String("callback-token-file", "", "With --until-callback: write the token to this new file (mode 0600); it is never printed")
	f.String("callback-label", "", "With --until-callback: what the hook reports on, shown with the wakeup (up to 200 characters)")
}

// callbackArgs splits positional arguments from the command after --.
func callbackArgs(positional int) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		dash := cmd.ArgsLenAtDash()
		if dash < 0 {
			return cobra.ExactArgs(positional)(cmd, args)
		}
		if dash != positional {
			return fmt.Errorf("accepts %d arg(s) before --, received %d", positional, dash)
		}
		return nil
	}
}

// callbackPlan is the callback half of a wakeup create.
type callbackPlan struct {
	exit      bool
	argv      []string
	timeout   time.Duration
	tokenFile string
	label     string
	dir       string
}

// callbackPlanFromFlags reads the callback flags, or returns nil when none is
// set. positional is how many arguments precede --.
func callbackPlanFromFlags(cmd *cobra.Command, args []string, positional int) (*callbackPlan, error) {
	exit, _ := cmd.Flags().GetBool("until-exit")
	callback, _ := cmd.Flags().GetBool("until-callback")
	timeout, _ := cmd.Flags().GetString("timeout")
	tokenFile, _ := cmd.Flags().GetString("callback-token-file")
	label, _ := cmd.Flags().GetString("callback-label")
	var argv []string
	if dash := cmd.ArgsLenAtDash(); dash >= 0 {
		argv = args[dash:]
	}
	switch {
	case exit && callback:
		return nil, fmt.Errorf("use --until-exit or --until-callback, not both")
	case !exit && len(argv) > 0:
		return nil, fmt.Errorf("a command after -- needs --until-exit")
	case !exit && timeout != "":
		return nil, fmt.Errorf("--timeout requires --until-exit")
	case !callback && (tokenFile != "" || label != ""):
		return nil, fmt.Errorf("--callback-token-file and --callback-label require --until-callback")
	case !exit && !callback:
		return nil, nil
	}
	if exit {
		if len(argv) == 0 {
			return nil, fmt.Errorf("--until-exit needs the command after --, e.g. --until-exit -- make test")
		}
		if os.Getenv("MULTICA_DAEMON_PORT") == "" || os.Getenv("MULTICA_TOKEN") == "" {
			return nil, fmt.Errorf("--until-exit runs the command under the daemon, so it works only inside a daemon task")
		}
		d := defaultJobTimeout
		if timeout != "" {
			parsed, err := time.ParseDuration(timeout)
			if err != nil || parsed < time.Second || parsed%time.Second != 0 || parsed > 7*24*time.Hour {
				return nil, fmt.Errorf("--timeout takes a whole-second duration between 1s and 168h, e.g. 45m")
			}
			d = parsed
		}
		dir, err := os.Getwd()
		if err != nil {
			return nil, fmt.Errorf("get working directory: %w", err)
		}
		return &callbackPlan{exit: true, argv: argv, timeout: d, dir: dir, label: shellQuoteArgs(argv)}, nil
	}
	if tokenFile == "" {
		return nil, fmt.Errorf("--until-callback needs --callback-token-file: the token is written there and never printed")
	}
	abs, err := filepath.Abs(tokenFile)
	if err != nil {
		return nil, err
	}
	if _, err := os.Lstat(abs); err == nil {
		return nil, fmt.Errorf("--callback-token-file %s already exists; give a new path", abs)
	}
	if info, err := os.Stat(filepath.Dir(abs)); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("the folder for --callback-token-file does not exist: %s", filepath.Dir(abs))
	}
	return &callbackPlan{tokenFile: abs, label: label}, nil
}

func (p *callbackPlan) condition() map[string]any {
	c := map[string]any{"type": "callback"}
	if p.label != "" {
		label := p.label
		if r := []rune(label); len(r) > 200 {
			label = string(r[:199]) + "…"
		}
		c["label"] = label
	}
	return c
}

// deadline is how long the wakeup waits: a job's timeout plus grace, or the
// default wait for a hook.
func (p *callbackPlan) deadline() time.Duration {
	if p.exit {
		return p.timeout + callbackDeadlineGrace
	}
	return defaultCallbackWait
}

// complete hands the new wakeup's token to the daemon (--until-exit) or to
// the token file (--until-callback), and takes the token out of the printed
// row. On failure it calls withdraw so no wakeup is left waiting for a report
// that cannot come.
func (p *callbackPlan) complete(ctx context.Context, kind string, row map[string]any, withdraw func() error) error {
	token, _ := row["callback_token"].(string)
	delete(row, "callback_token")
	fail := func(err error) error {
		if werr := withdraw(); werr != nil {
			return fmt.Errorf("%w (and the wakeup could not be withdrawn: %v)", err, werr)
		}
		return fmt.Errorf("%w; the wakeup was withdrawn", err)
	}
	if !wakeupcallback.WellFormed(token) {
		return fail(fmt.Errorf("the server did not return a callback token; it may not support callback wakeups yet"))
	}
	if !p.exit {
		f, err := os.OpenFile(p.tokenFile, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return fail(fmt.Errorf("write --callback-token-file: %w", err))
		}
		_, err = f.WriteString(token + "\n")
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(p.tokenFile)
			return fail(fmt.Errorf("write --callback-token-file: %w", err))
		}
		row["callback_token_file"] = p.tokenFile
		return nil
	}
	var resp struct {
		Job map[string]any `json:"job"`
	}
	err := callDaemonLocal(ctx, "/jobs/start", map[string]any{
		"token": token, "argv": p.argv, "dir": p.dir, "path": os.Getenv("PATH"),
		"timeout_seconds": int64(p.timeout / time.Second), "label": p.label,
		"wakeup_kind": kind, "wakeup_id": strVal(row, "id"),
	}, &resp, 30*time.Second, "jobs")
	if err != nil {
		return fail(fmt.Errorf("start the command under the daemon: %w", err))
	}
	row["job"] = resp.Job
	return nil
}

func shellQuoteArgs(argv []string) string {
	parts := make([]string, len(argv))
	for i, a := range argv {
		if a != "" && !strings.ContainsAny(a, " \t\n'\"\\$`*?[]{}()<>|&;#~") {
			parts[i] = a
			continue
		}
		parts[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return strings.Join(parts, " ")
}

var wakeupCmd = &cobra.Command{
	Use:   "wakeup",
	Short: "Report back to a wakeup from outside an agent run",
}

var wakeupCallbackCmd = &cobra.Command{
	Use:   "callback",
	Short: "Report that the work a callback wakeup waits for has ended",
	Long: "Posts an outcome to the wakeup a callback token belongs to, which wakes its chat or issue at once.\n\n" +
		"The token comes from --token-file (written by `wakeup create --until-callback --callback-token-file`) or the " +
		callbackTokenEnv + " environment variable. It is never taken as an argument. It is single-use: a second call is " +
		"refused (409), as is a call after the wakeup ended or passed its deadline (410). The token file is deleted after a " +
		"delivered call unless --keep-token-file is set.\n\n" +
		"Without the CLI, send the same request yourself:\n\n" +
		"  curl -fsS -X POST \"$MULTICA_SERVER_URL" + wakeupcallback.Path + "\" \\\n" +
		"    -H \"" + wakeupcallback.TokenHeader + ": Bearer $" + callbackTokenEnv + "\" \\\n" +
		"    -H 'Content-Type: application/json' \\\n" +
		"    -d '{\"status\":\"exited\",\"exit_code\":0,\"summary\":\"deploy finished\"}'\n\n" +
		"Fields: status (exited, signaled, timed_out, failed_to_start, lost or reported), success, exit_code, signal, " +
		"summary (500 characters), command, log_path, log_tail (the last 8 KB are kept) and details (a JSON object up to 4 KB).",
	Args: cobra.NoArgs,
	RunE: runWakeupCallback,
}

func init() {
	f := wakeupCallbackCmd.Flags()
	f.String("token-file", "", "File holding the callback token (else $"+callbackTokenEnv+")")
	f.Bool("keep-token-file", false, "Keep the token file after a delivered call")
	f.String("status", "", "exited, signaled, timed_out, failed_to_start, lost or reported (default: exited with --exit-code, else reported)")
	f.String("exit-code", "", "The exit code the work ended with")
	f.String("signal", "", "With --status signaled: the signal, e.g. SIGKILL")
	f.String("summary", "", "One line on how it went (up to 500 characters)")
	f.String("log-file", "", "Send the end of this log file and its path")
	f.Int("tail-bytes", 4096, "With --log-file: how much of the end to send (at most 8192)")
	f.String("details-file", "", "A JSON object (up to 4 KB) to pass along")
	f.String("output", "json", "Output format (json or table)")
	wakeupCmd.AddCommand(wakeupCallbackCmd)
	rootCmd.AddCommand(wakeupCmd)
}

func runWakeupCallback(cmd *cobra.Command, _ []string) error {
	tokenFile, _ := cmd.Flags().GetString("token-file")
	var token string
	switch {
	case tokenFile != "":
		data, err := os.ReadFile(tokenFile)
		if err != nil {
			return fmt.Errorf("read --token-file: %w", err)
		}
		token = strings.TrimSpace(string(data))
	case os.Getenv(callbackTokenEnv) != "":
		token = strings.TrimSpace(os.Getenv(callbackTokenEnv))
	default:
		return fmt.Errorf("give --token-file or set %s", callbackTokenEnv)
	}
	if !wakeupcallback.WellFormed(token) {
		return fmt.Errorf("that is not a wakeup callback token")
	}
	var o wakeupcallback.Outcome
	o.Status, _ = cmd.Flags().GetString("status")
	o.Signal, _ = cmd.Flags().GetString("signal")
	o.Summary, _ = cmd.Flags().GetString("summary")
	if v, _ := cmd.Flags().GetString("exit-code"); v != "" {
		code, err := strconv.ParseInt(v, 0, 64)
		if err != nil {
			return fmt.Errorf("--exit-code takes a number")
		}
		o.ExitCode = &code
		if o.Status == "" {
			o.Status = wakeupcallback.StatusExited
		}
	}
	if logFile, _ := cmd.Flags().GetString("log-file"); logFile != "" {
		tail, _ := cmd.Flags().GetInt("tail-bytes")
		if tail <= 0 || tail > wakeupcallback.MaxLogTailBytes {
			tail = wakeupcallback.MaxLogTailBytes
		}
		data, err := os.ReadFile(logFile)
		if err != nil {
			return fmt.Errorf("read --log-file: %w", err)
		}
		if abs, err := filepath.Abs(logFile); err == nil {
			o.LogPath = abs
		}
		o.LogTail = wakeupcallback.TailBytes(string(data), tail)
	}
	if detailsFile, _ := cmd.Flags().GetString("details-file"); detailsFile != "" {
		data, err := os.ReadFile(detailsFile)
		if err != nil {
			return fmt.Errorf("read --details-file: %w", err)
		}
		o.Details = json.RawMessage(bytes.TrimSpace(data))
	}
	if err := o.Normalize(); err != nil {
		return err
	}
	serverURL := tryResolveServerURL(cmd)
	if serverURL == "" {
		serverURL = strings.TrimSpace(os.Getenv("MULTICA_SERVER_URL"))
	}
	if serverURL == "" {
		return fmt.Errorf("server URL not set: use --server-url or MULTICA_SERVER_URL")
	}
	body, err := json.Marshal(o)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(serverURL, "/")+wakeupcallback.Path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(wakeupcallback.TokenHeader, "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("send callback: %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusAccepted {
		var e struct {
			Error string `json:"error"`
		}
		msg := strings.TrimSpace(string(data))
		if json.Unmarshal(data, &e) == nil && e.Error != "" {
			msg = e.Error
		}
		return fmt.Errorf("callback refused (%d): %s", resp.StatusCode, msg)
	}
	if keep, _ := cmd.Flags().GetBool("keep-token-file"); tokenFile != "" && !keep {
		if err := os.Remove(tokenFile); err != nil && !errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(os.Stderr, "warning: could not delete the used token file: %v\n", err)
		}
	}
	var result map[string]any
	if err := json.Unmarshal(data, &result); err != nil {
		return fmt.Errorf("parse response: %w", err)
	}
	if output, _ := cmd.Flags().GetString("output"); output == "table" {
		cli.PrintTable(os.Stdout, []string{"STATUS", "WAKEUP KIND", "WAKEUP"}, [][]string{{strVal(result, "status"), strVal(result, "wakeup_kind"), strVal(result, "wakeup_id")}})
		return nil
	}
	return cli.PrintJSON(os.Stdout, result)
}
