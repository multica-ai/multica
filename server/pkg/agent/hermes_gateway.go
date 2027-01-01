package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
)

// StartHermesTaskGateway owns the foreground gateway for a Windows task home.
// ACP's detached auto-start requires breakaway, which would let tool processes
// escape our kill-on-close job. A foreground owner needs no such exception.
// The caller must first retire any previous owner with StopHermesTaskGateway.
func StartHermesTaskGateway(ctx context.Context, cfg Config, home string) (func(), error) {
	version, err := parseSemver(cfg.CLIVersion)
	if runtime.GOOS != "windows" || home == "" || cfg.Env["HERMES_HOME"] != home ||
		err != nil || version.lessThan(semver{Minor: 22}) {
		return func() {}, nil
	}
	return startHermesTaskGateway(ctx, cfg, home, hermesGatewayReserved)
}

func startHermesTaskGateway(ctx context.Context, cfg Config, home string, reserved func(string) (bool, error)) (func(), error) {
	stop, err := runHermesTaskGateway(ctx, cfg, home, reserved)
	if !errors.Is(err, errHermesNeedsRepair) {
		return stop, err
	}
	// The gateway runs with lazy installs disabled, so a first-use home with no
	// committed dependency environment exits before reserving it, and the ACP
	// child that would commit one only starts after the reservation. Repair
	// once without that flag and start again. See #11605.
	if cfg.Logger != nil {
		cfg.Logger.Info("hermes task gateway has no usable dependency environment; running pm repair", "hermes_home", home)
	}
	if err := repairHermesDependencyEnvironment(ctx, cfg); err != nil {
		return nil, fmt.Errorf("start task Hermes gateway: %w", err)
	}
	return runHermesTaskGateway(ctx, cfg, home, reserved)
}

// errHermesNeedsRepair marks a gateway that exited because Hermes could not
// activate its dependency environment. Hermes reports that on stderr as
// "hermes: <reason>; run `hermes pm repair`".
var errHermesNeedsRepair = errors.New("hermes dependency environment needs repair")

// hermesDependencyRepairTimeout covers a first-use `hermes pm repair`, which
// can spend a couple of minutes committing the managed Python environment.
const hermesDependencyRepairTimeout = 5 * time.Minute

// A profiles/<name> home already pins Hermes to the conversation. An explicit
// default would select its parent root instead. Keep overriding sticky profile
// selection for flat task homes.
func hermesTaskArgs(home string, args ...string) []string {
	if filepath.Base(filepath.Dir(home)) == "profiles" {
		return args
	}
	return append([]string{"--profile", "default"}, args...)
}

func repairHermesDependencyEnvironment(ctx context.Context, cfg Config) error {
	repairCtx, cancel := context.WithTimeout(ctx, hermesDependencyRepairTimeout)
	defer cancel()
	cmd := cfg.commandAt(cfg.ExecutablePath).exec(repairCtx, hermesTaskArgs(cfg.Env["HERMES_HOME"], "pm", "repair")...)
	hideAgentWindow(cmd)
	cmd.Env = append(buildEnv(cfg.Env), "PYTHONIOENCODING=utf-8")
	if err := runOwned(cmd, cfg.Logger); err != nil {
		return fmt.Errorf("hermes pm repair: %w", err)
	}
	return nil
}

func runHermesTaskGateway(ctx context.Context, cfg Config, home string, reserved func(string) (bool, error)) (func(), error) {
	runCtx, cancel := context.WithCancel(ctx)
	cmd := cfg.commandAt(cfg.ExecutablePath).exec(runCtx, hermesTaskArgs(home, "gateway", "run", "--quiet", "--external-supervisor")...)
	hideAgentWindow(cmd)
	cmd.Env = buildEnv(cfg.Env)
	cmd.Env = append(cmd.Env, "HERMES_DISABLE_LAZY_INSTALLS=1", "PYTHONIOENCODING=utf-8", "HERMES_GATEWAY_DETACHED=1")
	cmd.WaitDelay = 2 * time.Second
	cmd.Cancel = func() error {
		signalProcessGroup(cmd, syscall.SIGKILL)
		return nil
	}
	// Keep gateway output out of ACP's protocol and avoid retaining unredacted
	// startup output in task errors. Hermes writes diagnostics in the task home;
	// the stderr tail is only matched for the repair hint once the gateway exits.
	stderr := &tailBuffer{max: 4096}
	cmd.Stderr = stderr
	if err := startOwnedProcessTree(cmd, cfg.Logger); err != nil {
		cancel()
		return nil, fmt.Errorf("start task Hermes gateway: %w", err)
	}
	done := make(chan struct{})
	var waitErr error
	go func() {
		// Stops the gateway's whole tree before reaping it, whether it exited
		// on its own or was cancelled.
		waitErr = waitOwnedProcessTree(cmd)
		close(done)
	}()
	var once sync.Once
	stop := func() { once.Do(func() { cancel(); <-done }) }
	fail := func(err error) (func(), error) {
		stop()
		return nil, fmt.Errorf("start task Hermes gateway: %w", err)
	}
	startup, finish := context.WithTimeout(ctx, 60*time.Second)
	defer finish()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-startup.Done():
			return fail(startup.Err())
		case <-done:
			if waitErr == nil {
				waitErr = errors.New("gateway exited before reserving its task home")
			}
			if strings.Contains(string(stderr.Bytes()), "hermes pm repair") {
				waitErr = fmt.Errorf("%w: %w", errHermesNeedsRepair, waitErr)
			}
			return fail(waitErr)
		case <-tick.C:
			owned, err := reserved(home)
			if err != nil {
				return fail(err)
			}
			if owned {
				// This is a startup reservation, not readiness. ACP performs the
				// authenticated readiness handshake and waits for this owner.
				return stop, nil
			}
		}
	}
}

// hermesGatewayStopTimeout bounds one retirement, retries included.
const hermesGatewayStopTimeout = 30 * time.Second

// StopHermesTaskGateway retires the gateway of a daemon-created Hermes home and
// returns nil only once Hermes reports it stopped and it has released the home.
// Gateway-backed ACP detaches its execution owner from the stdio process; it
// must exit before the next task inherits this conversation's home, otherwise
// tool shells retain the preceding task's credentials. In-process ACP creates
// no gateway records, so older Hermes versions need no extra invocation.
func StopHermesTaskGateway(cfg Config, home string) error {
	return stopHermesTaskGateway(cfg, home, hermesGatewayStopTimeout)
}

func stopHermesTaskGateway(cfg Config, home string, timeout time.Duration) error {
	if home == "" || cfg.Env["HERMES_HOME"] != home {
		return nil
	}
	found := false
	for _, name := range []string{"gateway.pid", "gateway.lock"} {
		fi, err := os.Lstat(filepath.Join(home, name))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if !fi.Mode().IsRegular() {
			return fmt.Errorf("refusing to stop Hermes through non-local %s", name)
		}
		found = true
	}
	if !found {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	stop := func(interrupt bool) ([]byte, error) {
		args := hermesTaskArgs(home, "gateway", "stop")
		if interrupt {
			args = append(args, "--yes")
		}
		cmd := cfg.commandAt(cfg.ExecutablePath).exec(ctx, args...)
		hideAgentWindow(cmd)
		cmd.Env = buildEnv(cfg.Env)
		cmd.Env = append(cmd.Env, "HERMES_DISABLE_LAZY_INSTALLS=1")
		return combinedOutputOwned(cmd, cfg.Logger)
	}
	// One answer from Hermes does not settle it. It exits 1 with "not
	// confirmed" while it still sees a gateway it could not stop itself, such
	// as one already shutting down, and exits 0 after waiting 10s even for a
	// gateway that outlived the wait. Ask again until it reports success and the
	// home is released. Missing records prove nothing: a gateway removes its PID
	// file before it exits. See #11907.
	for {
		output, err := stop(true)
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 2 &&
			strings.HasSuffix(strings.TrimSpace(string(output)), "error: unrecognized arguments: --yes") {
			// Old in-process ACP has no interrupt flag. A downgraded conversation
			// can retain a gateway lock from a newer release; only retry parser errors.
			output, err = stop(false)
		}
		stopping := ctx.Err() != nil || strings.Contains(string(output), "Gateway stop was not confirmed")
		if err == nil {
			var reserved bool
			if reserved, err = hermesGatewayReserved(home); err == nil {
				if !reserved {
					return nil
				}
				stopping, err = true, errors.New("the gateway still holds its task home")
			}
		}
		if stopping {
			select {
			case <-time.After(250 * time.Millisecond):
				continue
			case <-ctx.Done():
				err = fmt.Errorf("still running after %s: %w", timeout, err)
			}
		}
		if cfg.Logger != nil {
			// Hermes explains itself only in its output, which stays out of the
			// task error because it names host paths and processes.
			cfg.Logger.Warn("hermes gateway stop failed", "hermes_home", home, "error", err,
				"output", strings.TrimSpace(string(output)))
		}
		return fmt.Errorf("stop task Hermes gateway: %w", err)
	}
}
