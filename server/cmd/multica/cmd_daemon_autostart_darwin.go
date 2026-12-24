//go:build darwin

package main

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
)

func platformAutostartSupported() bool { return true }

// platformAutostartRefreshAllowed is unconditional on macOS: launchd has no
// cgroup-style cleanup that could punish a rewrite, and a file at our path
// is only ever rewritten when it carries our marker.
func platformAutostartRefreshAllowed(string) bool { return true }

// launchctl runs `launchctl <args>`. A variable so tests never act on the
// developer's real launchd domain.
var launchctl = func(args ...string) error {
	return exec.Command("launchctl", args...).Run()
}

// launchdServiceTarget is the profile's job in this user's GUI domain.
func launchdServiceTarget(profile string) string {
	return "gui/" + strconv.Itoa(os.Getuid()) + "/" + launchAgentLabel(profile)
}

// platformDaemonUnderOwnSupervisor reports whether THIS process was started
// by a loaded Multica LaunchAgent that restarts it on a non-zero exit — only
// such plists carry launchAgentJobEnv. The foreground daemon's binary-update
// handoff then exits with daemonHandoffExitStatus and launchd starts the new
// binary from the registered stable path, instead of this process spawning
// a successor from a binary Homebrew may already have deleted. A job still
// loaded from an older plist lacks the variable and keeps the spawn handoff.
//
// No launchctl query here: the check runs at handoff time, when spawning
// anything from a deleted binary is exactly what can fail.
func platformDaemonUnderOwnSupervisor(profile string) bool {
	return os.Getenv(launchAgentJobEnv) == launchAgentLabel(profile)
}

// platformPreventSupervisorRestart boots the profile's job out of launchd
// before a forced stop kills the daemon: KeepAlive restarts a job killed by
// a signal, which would undo `daemon stop --force`. bootout returns at once,
// sends SIGTERM and stops supervising; the plist stays on disk, so the next
// login starts the daemon again. A job that is not loaded makes bootout
// fail, which is fine to ignore.
func platformPreventSupervisorRestart(profile string) {
	_ = launchctl("bootout", launchdServiceTarget(profile))
}

// launchAgentsDir is where launchd loads per-user login agents from. Files
// dropped here are picked up at the next login without an explicit
// `launchctl load`, which is what makes the plist the registration itself.
func launchAgentsDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents"), nil
}

func launchAgentPath(profile string) (string, error) {
	dir, err := launchAgentsDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, launchAgentLabel(profile)+".plist"), nil
}

// platformWriteAutostart renders (or refreshes) the profile's LaunchAgent.
// The content comparison keeps every `daemon start` after the first a
// read-only no-op unless the executable or PATH snapshot actually changed.
func platformWriteAutostart(profile string, spec autostartSpec) (autostartState, bool, error) {
	label := launchAgentLabel(profile)
	path, err := launchAgentPath(profile)
	if err != nil {
		return autostartState{}, false, err
	}
	content := launchAgentPlistContent(spec, label)

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return autostartState{}, false, err
	}
	previous, readErr := os.ReadFile(path)
	// Second line of defense behind the shared guard: never overwrite a file
	// at our path that lacks the Multica marker — it is the user's own agent.
	if readErr == nil && !launchAgentManaged(previous) {
		return autostartState{
			Mechanism: autostartMechanismLaunchd,
			Location:  path,
		}, false, errAutostartUnmanaged
	}
	changed := readErr != nil || string(previous) != content
	if changed {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			return autostartState{}, false, err
		}
	}

	// Best-effort `launchctl enable`: it clears a per-label disable someone
	// may have set with `launchctl disable` and does not start anything.
	// Failure is not an error — the plist alone still loads at next login.
	_ = launchctl("enable", launchdServiceTarget(profile))

	return autostartState{
		Present:   true, // a plist in LaunchAgents runs at login; presence is enablement
		Enabled:   true,
		Managed:   true,
		Mechanism: autostartMechanismLaunchd,
		Location:  path,
		Command:   autostartCommandDisplay(spec),
	}, changed, nil
}

// platformRemoveAutostart deletes the LaunchAgent — on macOS the plist's
// presence IS the enablement, so removing it is what stops the next login
// from starting the daemon.
//
// Deliberately WITHOUT `launchctl bootout`: bootout would terminate the
// process launchd is supervising right now, and disable means "don't start
// at the next login", not "kill the current session". launchd keeps the
// already-running process going when the plist disappears; only the next
// login (where the file is gone) starts nothing. Mirrors the Linux disable,
// which unlinks the unit while keeping it (and its restart policy) for the
// running service.
func platformRemoveAutostart(profile string) (autostartState, bool, error) {
	path, err := launchAgentPath(profile)
	if err != nil {
		return autostartState{}, false, err
	}

	if _, statErr := os.Stat(path); statErr != nil {
		if errors.Is(statErr, fs.ErrNotExist) {
			return autostartState{
				Mechanism: autostartMechanismLaunchd,
				Location:  path,
			}, false, nil
		}
		return autostartState{}, false, statErr
	}

	if err := os.Remove(path); err != nil {
		return autostartState{}, false, err
	}
	return autostartState{
		Mechanism: autostartMechanismLaunchd,
		Location:  path,
	}, true, nil
}

// platformReadAutostart treats the plist's presence as "enabled" — the file
// in ~/Library/LaunchAgents is what launchd honors at login.
func platformReadAutostart(profile string) (autostartState, error) {
	path, err := launchAgentPath(profile)
	if err != nil {
		return autostartState{}, err
	}
	content, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return autostartState{Mechanism: autostartMechanismLaunchd, Location: path}, nil
	}
	if err != nil {
		return autostartState{}, err
	}
	return autostartState{
		Present:   true, // the plist's presence is what launchd honors
		Enabled:   true,
		Managed:   launchAgentManaged(content),
		Mechanism: autostartMechanismLaunchd,
		Location:  path,
		Command:   launchAgentStoredCommand(content),
	}, nil
}
