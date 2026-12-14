//go:build linux

package main

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

func platformAutostartSupported() bool { return true }

// procSelfCgroupPath is a variable so tests can point the ownership check at
// a fixture instead of this process's real cgroup.
var procSelfCgroupPath = "/proc/self/cgroup"

// platformAutostartRefreshAllowed gates the silent heal on `daemon start`.
// Outside systemd it is always fine. Under systemd, a daemon launched by an
// external unit (a hand-written service with its own EnvironmentFile=, a
// container manager that happens to run under systemd) must not let Multica
// rewrite anything: only our own unit gets to refresh its own file.
func platformAutostartRefreshAllowed(profile string) bool {
	if os.Getenv("INVOCATION_ID") == "" {
		return true
	}
	return runningUnderOwnSystemdUnit(profile)
}

// A generated service always restarts on our handoff status. For a custom
// service, confirm that systemd supervises this process and will restart it.
func platformDaemonUsesSystemdHandoff(profile string) bool {
	if os.Getenv("INVOCATION_ID") == "" {
		return false
	}
	if runningUnderOwnSystemdUnit(profile) {
		return true
	}
	if os.Getenv("SYSTEMD_EXEC_PID") != strconv.Itoa(os.Getpid()) {
		return false
	}
	data, err := os.ReadFile(procSelfCgroupPath)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(data), "\n") {
		parts := strings.SplitN(line, ":", 3)
		if len(parts) != 3 || (parts[1] != "" && parts[1] != "name=systemd") {
			continue
		}
		unit := filepath.Base(parts[2])
		if !strings.HasSuffix(unit, ".service") {
			continue
		}
		manager := "--system"
		if strings.Contains(parts[2], "/user@"+strconv.Itoa(os.Getuid())+".service/") {
			manager = "--user"
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "systemctl", manager, "show",
			"--property=MainPID,Type,Restart,SuccessExitStatus,RestartPreventExitStatus,RestartForceExitStatus", "--", unit).Output()
		return err == nil && customUnitRestartsDaemon(string(out), os.Getpid())
	}
	return false
}

func customUnitRestartsDaemon(output string, pid int) bool {
	props := make(map[string]string)
	for _, line := range strings.Split(output, "\n") {
		key, value, ok := strings.Cut(line, "=")
		if ok {
			props[key] = value
		}
	}
	status := strconv.Itoa(daemonSystemdHandoffExitStatus)
	if props["MainPID"] != strconv.Itoa(pid) || slices.Contains(strings.Fields(props["RestartPreventExitStatus"]), status) {
		return false
	}
	success := slices.Contains(strings.Fields(props["SuccessExitStatus"]), status)
	// systemd does not restart a oneshot service after a successful exit,
	// even when the status is listed in RestartForceExitStatus.
	if props["Type"] == "oneshot" && success {
		return false
	}
	return slices.Contains(strings.Fields(props["RestartForceExitStatus"]), status) ||
		props["Restart"] == "always" || (props["Restart"] == "on-failure" && !success)
}

// runningUnderOwnSystemdUnit matches the unit name against this process's
// cgroup path — systemd puts the unit name there for user services, so a
// daemon started by a differently named unit cannot rewrite its service file.
func runningUnderOwnSystemdUnit(profile string) bool {
	data, err := os.ReadFile(procSelfCgroupPath)
	if err != nil {
		return false
	}
	return strings.Contains(string(data), systemdUnitName(profile))
}

// systemdAvailable reports whether registration should target a systemd user
// unit. It is the preferred mechanism: it supervises restarts (bounded — see
// systemdUnitContent) and is what headless servers actually have, since a
// desktop autostart entry never fires on a machine nobody logs into.
// systemctlUser runs `systemctl --user <args>` and returns its combined
// output. It is a variable so tests never reach the real user manager: over
// the session bus, `systemctl --user` acts on the manager's own unit paths,
// not on a test's XDG_CONFIG_HOME, so a test calling the real command would
// enable or disable the developer's actual multica-daemon unit.
var systemctlUser = func(args ...string) ([]byte, error) {
	return exec.Command("systemctl", append([]string{"--user"}, args...)...).CombinedOutput()
}

func systemdAvailable() bool {
	_, err := exec.LookPath("systemctl")
	return err == nil
}

// configSubdir resolves an XDG base dir: $XDG_CONFIG_HOME when set (systemd
// and the session managers honor it too), else ~/.config.
func configSubdir(parts ...string) (string, error) {
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(append([]string{xdg}, parts...)...), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(append([]string{home, ".config"}, parts...)...), nil
}

func systemdUnitPath(profile string) (string, error) {
	dir, err := configSubdir("systemd", "user")
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, systemdUnitName(profile)), nil
}

// systemdUnitLinked reports whether the unit is enabled the way `systemctl
// enable` leaves it: a wants symlink under default.target.wants. Reading the
// symlink instead of calling `systemctl is-enabled` keeps `status` working
// without a live user bus (e.g. over a bare SSH session).
func systemdUnitLinked(unitPath string) bool {
	wantsDir := filepath.Join(filepath.Dir(unitPath), "default.target.wants")
	info, err := os.Lstat(filepath.Join(wantsDir, filepath.Base(unitPath)))
	return err == nil && info.Mode()&fs.ModeSymlink != 0
}

func xdgAutostartPath(profile string) (string, error) {
	dir, err := configSubdir("autostart")
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, xdgAutostartFileName(profile)), nil
}

// platformWriteAutostart registers the profile for boot/login start via
// systemd (preferred) or an XDG autostart entry.
func platformWriteAutostart(profile string, spec autostartSpec) (autostartState, bool, error) {
	if systemdAvailable() {
		return writeSystemdAutostart(profile, spec)
	}
	return writeXdgAutostart(profile, spec)
}

func writeSystemdAutostart(profile string, spec autostartSpec) (autostartState, bool, error) {
	path, err := systemdUnitPath(profile)
	if err != nil {
		return autostartState{}, false, err
	}
	content := systemdUnitContent(spec)

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return autostartState{}, false, err
	}
	previous, readErr := os.ReadFile(path)
	// Second line of defense behind the shared guard: never overwrite a unit
	// at our path that lacks the Multica marker — a user's hand-written unit
	// (e.g. one with an EnvironmentFile=) lives at this exact name.
	if readErr == nil && !autostartCommentMarked(string(previous)) {
		return autostartState{
			Mechanism: autostartMechanismSystemd,
			Location:  path,
		}, false, errAutostartUnmanaged
	}
	changed := readErr != nil || string(previous) != content
	if changed {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			return autostartState{}, false, err
		}
	}

	// enable creates the default.target.wants symlink; it does NOT start the
	// unit (`daemon start` already did that) and it is idempotent when the
	// link exists. daemon-reload is best-effort: without it systemd still
	// picks the unit up at the next login, and a user manager that is not
	// running yet has nothing to reload.
	if out, err := systemctlUser("enable", systemdUnitName(profile)); err != nil {
		return autostartState{}, false, systemdCommandError("enable", err, out)
	}
	_, _ = systemctlUser("daemon-reload")

	// Removing a stale XDG entry keeps one registration authoritative after
	// a systemd-capable environment replaced an earlier fallback.
	if removeXdgAutostartFile(profile) {
		changed = true
	}

	return autostartState{
		Present:   true,
		Enabled:   true,
		Managed:   true,
		Mechanism: autostartMechanismSystemd,
		Location:  path,
		Command:   autostartCommandDisplay(spec),
		Note:      lingerNote(),
	}, changed, nil
}

func writeXdgAutostart(profile string, spec autostartSpec) (autostartState, bool, error) {
	path, err := xdgAutostartPath(profile)
	if err != nil {
		return autostartState{}, false, err
	}
	content := xdgAutostartContent(spec)

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return autostartState{}, false, err
	}
	previous, readErr := os.ReadFile(path)
	if readErr == nil && !autostartCommentMarked(string(previous)) {
		return autostartState{
			Mechanism: autostartMechanismXDG,
			Location:  path,
		}, false, errAutostartUnmanaged
	}
	changed := readErr != nil || string(previous) != content
	if changed {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			return autostartState{}, false, err
		}
	}
	return autostartState{
		Present:   true,
		Enabled:   true,
		Managed:   true,
		Mechanism: autostartMechanismXDG,
		Location:  path,
		Command:   autostartCommandDisplay(spec),
	}, changed, nil
}

// lingerNote reports whether this user's manager starts at boot (linger) or
// only at first login — the difference between boot autostart and login
// autostart on a server nobody logs into. It only READS state: enabling
// linger is a system-level change the review explicitly reserved for the
// user to make, so the note hands them the exact command instead of running
// it. Empty when already lingering, when loginctl is missing, or when the
// query fails (we cannot claim either way).
func lingerNote() string {
	u, err := user.Current()
	if err != nil {
		return ""
	}
	out, err := exec.Command("loginctl", "show-user", "--value", "-p", "Linger", u.Username).CombinedOutput()
	if err != nil {
		return ""
	}
	if strings.TrimSpace(string(out)) == "yes" {
		return ""
	}
	return "starts at login; to start at boot without logging in, run: loginctl enable-linger " + u.Username
}

// platformRemoveAutostart clears the registration from both mechanisms: a
// profile registered under the fallback and later re-registered under
// systemd must not leave either half behind, and each half is a no-op when
// it was never written.
//
// Every removal re-checks the ownership marker on the file itself first —
// the same backstop the writers carry — so an unmarked file at our path is
// never deleted even if a caller skipped the shared guard (or raced one):
// deleting a user's hand-written unit or .desktop is exactly the loss the
// marker exists to prevent.
func platformRemoveAutostart(profile string) (autostartState, bool, error) {
	state := autostartState{Mechanism: autostartMechanismXDG}
	changed := false

	if systemdAvailable() {
		path, err := systemdUnitPath(profile)
		if err != nil {
			return autostartState{}, false, err
		}
		state = autostartState{Mechanism: autostartMechanismSystemd, Location: path}

		if _, statErr := os.Stat(path); statErr == nil {
			// Marker check BEFORE touching the unit: refusing must not have
			// unlinked the user's file as a side effect.
			previous, readErr := os.ReadFile(path)
			if readErr != nil {
				return autostartState{}, false, readErr
			}
			if !autostartCommentMarked(string(previous)) {
				return state, false, errAutostartUnmanaged
			}
			// Remove the enablement but KEEP the managed unit file. The
			// running daemon is still supervised by this unit, and its
			// restart configuration (Restart=, RestartForceExitStatus=) is
			// what lets the exit-42 binary-update handoff come back in this
			// session: deleting the file (as disable used to) leaves the
			// live service at LoadState=not-found / Restart=no, so the next
			// handoff exits into failure and stays down until someone
			// starts it manually. Unlinked, the unit never starts at the
			// next login — boot autostart is off — while the current
			// session keeps its restart policy.
			if systemdUnitLinkedAnywhere(path) {
				if _, err := systemctlUser("disable", systemdUnitName(profile)); err != nil {
					// A missing user bus must not strand the links: unlink
					// every wants entry directly.
					removeSystemdWantsLinks(path)
				}
				_, _ = systemctlUser("daemon-reload")
				changed = true
			}
		} else if !errors.Is(statErr, fs.ErrNotExist) {
			return autostartState{}, false, statErr
		}
	} else {
		path, err := xdgAutostartPath(profile)
		if err != nil {
			return autostartState{}, false, err
		}
		state.Location = path
	}

	if removeXdgAutostartFile(profile) {
		changed = true
	}
	return state, changed, nil
}

// systemdUnitLinkedAnywhere reports whether ANY wants link for the unit
// exists under the user unit dir — default.target or any other target
// (graphical-session.target and friends). Disable has to clear all of them,
// and a link that exists somewhere is what makes a disable call a real
// change rather than an idempotent no-op.
func systemdUnitLinkedAnywhere(unitPath string) bool {
	matches, err := filepath.Glob(filepath.Join(filepath.Dir(unitPath), "*.wants", filepath.Base(unitPath)))
	return err == nil && len(matches) > 0
}

// removeSystemdWantsLinks unlinks every wants entry for the unit — the
// fallback when `systemctl --user disable` cannot run (no user bus).
func removeSystemdWantsLinks(unitPath string) {
	matches, err := filepath.Glob(filepath.Join(filepath.Dir(unitPath), "*.wants", filepath.Base(unitPath)))
	if err != nil {
		return
	}
	for _, match := range matches {
		_ = os.Remove(match)
	}
}

// removeXdgAutostartFile deletes the fallback entry if present, reporting
// whether anything was actually removed. Only a marked (Multica-created)
// file is removed: an unmarked .desktop at our name — reachable from the
// systemd sweep on every enable/refresh and from disable — is the user's,
// and is left in place. A missing file is not an error — removal is
// expected to be idempotent.
func removeXdgAutostartFile(profile string) bool {
	path, err := xdgAutostartPath(profile)
	if err != nil {
		return false
	}
	previous, err := os.ReadFile(path)
	if err != nil {
		// Missing (the common case) and unreadable both mean "nothing we
		// created is here": never delete what we cannot positively identify.
		return false
	}
	if !autostartCommentMarked(string(previous)) {
		return false
	}
	return os.Remove(path) == nil
}

// platformReadAutostart inspects both mechanisms so status stays truthful
// across a fallback/systemd transition, then reports the mechanism `enable`
// would use today when nothing is registered.
func platformReadAutostart(profile string) (autostartState, error) {
	if systemdAvailable() {
		path, err := systemdUnitPath(profile)
		if err != nil {
			return autostartState{}, err
		}
		content, err := os.ReadFile(path)
		switch {
		case err == nil:
			// Present tracks the FILE, Enabled tracks the wants link: an
			// unlinked unit — or one linked under another target — is
			// present-but-disabled, and the ownership guards key off Present.
			return autostartState{
				Present:   true,
				Enabled:   systemdUnitLinked(path),
				Managed:   autostartCommentMarked(string(content)),
				Mechanism: autostartMechanismSystemd,
				Location:  path,
				Command:   systemdStoredCommand(string(content)),
			}, nil
		case !errors.Is(err, fs.ErrNotExist):
			return autostartState{}, err
		}
		// Unit file absent — an XDG entry may still predate systemd.
		if state, xdgErr := readXdgAutostart(profile); xdgErr == nil && state.Present {
			return state, nil
		}
		return autostartState{Mechanism: autostartMechanismSystemd, Location: path}, nil
	}

	path, err := xdgAutostartPath(profile)
	if err != nil {
		return autostartState{}, err
	}
	content, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return autostartState{Mechanism: autostartMechanismXDG, Location: path}, nil
	}
	if err != nil {
		return autostartState{}, err
	}
	return autostartState{
		Present:   true,
		Enabled:   true,
		Managed:   autostartCommentMarked(string(content)),
		Mechanism: autostartMechanismXDG,
		Location:  path,
		Command:   xdgStoredCommand(string(content)),
	}, nil
}

func readXdgAutostart(profile string) (autostartState, error) {
	path, err := xdgAutostartPath(profile)
	if err != nil {
		return autostartState{}, err
	}
	content, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return autostartState{Mechanism: autostartMechanismXDG, Location: path}, nil
	}
	if err != nil {
		return autostartState{}, err
	}
	return autostartState{
		Present:   true,
		Enabled:   true,
		Managed:   autostartCommentMarked(string(content)),
		Mechanism: autostartMechanismXDG,
		Location:  path,
		Command:   xdgStoredCommand(string(content)),
	}, nil
}

// systemdCommandError renders a failed `systemctl --user` call with its
// output, since systemctl's own message is what names the real cause (no
// user bus, read-only home, ...).
func systemdCommandError(action string, err error, out []byte) error {
	return &autostartCommandFailure{Action: action, Err: err, Output: strings.TrimSpace(string(out))}
}

type autostartCommandFailure struct {
	Action string
	Err    error
	Output string
}

func (e *autostartCommandFailure) Error() string {
	msg := "systemctl --user " + e.Action + " failed: " + e.Err.Error()
	if e.Output != "" {
		msg += " (" + e.Output + ")"
	}
	return msg
}

func (e *autostartCommandFailure) Unwrap() error { return e.Err }
