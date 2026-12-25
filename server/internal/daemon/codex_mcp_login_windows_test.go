//go:build windows

package daemon

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The login command is pasted into the user's own PowerShell session, whose
// CODEX_HOME must be the same afterwards, whether or not it was set.
func TestCodexMcpLoginCommandRestoresCodexHomeInPowerShell(t *testing.T) {
	powershell, err := exec.LookPath("powershell.exe")
	if err != nil {
		t.Skip("no PowerShell host")
	}
	dir := t.TempDir()
	seen := filepath.Join(dir, "seen.txt")
	exe := filepath.Join(dir, "fake-codex.cmd")
	if err := os.WriteFile(exe, []byte("@echo %CODEX_HOME% %*>\""+seen+"\"\r\n@exit /b 1\r\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	l := codexMcpLogin{AuthHome: filepath.Join(dir, "it's here"), Executable: exe, GOOS: "windows"}

	for name, tc := range map[string]struct{ setup, want string }{
		"set":   {`$env:CODEX_HOME = 'C:\mine'; `, `[C:\mine]`},
		"unset": {`Remove-Item Env:CODEX_HOME -ErrorAction SilentlyContinue; `, `[] False`},
	} {
		t.Run(name, func(t *testing.T) {
			script := tc.setup + l.command("canva") + `; "[$env:CODEX_HOME] $(Test-Path Env:CODEX_HOME)"`
			out, err := exec.Command(powershell, "-NoProfile", "-NonInteractive", "-Command", script).CombinedOutput()
			if err != nil {
				t.Fatalf("powershell: %v\n%s", err, out)
			}
			if !strings.Contains(string(out), tc.want) {
				t.Fatalf("CODEX_HOME afterwards = %s, want %s", out, tc.want)
			}
			got, err := os.ReadFile(seen)
			if err != nil {
				t.Fatal(err)
			}
			if want := l.AuthHome + " mcp login canva"; strings.TrimSpace(string(got)) != want {
				t.Fatalf("codex ran with %q, want %q", got, want)
			}
		})
	}
}
