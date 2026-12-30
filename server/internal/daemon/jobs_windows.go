//go:build windows

package daemon

import (
	"os"
	"os/exec"
	"strings"

	"golang.org/x/sys/windows"
)

func setJobProcessGroup(*exec.Cmd) {}

func jobProcessGroup(int) int { return 0 }

// stopJob ends the job's process. Windows has no polite stop for a console
// process the daemon did not attach to, so both steps terminate it.
func stopJob(p *os.Process, _ int, _ bool) {
	if p != nil {
		_ = p.Kill()
	}
}

// jobAlive reports whether the job's process is still running.
func jobAlive(pid, _ int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	const stillActive = 259
	return code == stillActive
}

func executableCandidates(path string) []string {
	if strings.Contains(strings.ToLower(path[strings.LastIndexAny(path, `\/`)+1:]), ".") {
		return []string{path}
	}
	exts := strings.Split(os.Getenv("PATHEXT"), ";")
	if len(exts) == 1 && exts[0] == "" {
		exts = []string{".com", ".exe", ".bat", ".cmd"}
	}
	out := []string{path}
	for _, ext := range exts {
		if ext != "" {
			out = append(out, path+strings.ToLower(ext))
		}
	}
	return out
}

func isExecutable(os.FileInfo) bool { return true }
