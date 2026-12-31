package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func TestMuseAppTaskPromptRunsCLIWithTaskContext(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell execution")
	}
	cliPath := filepath.Join(t.TempDir(), "task cli's binary")
	script := "#!/bin/sh\nprintf '%s\\n' \"$MULTICA_DAEMON_PORT\" \"$MULTICA_TASK_ID\" \"$MULTICA_AGENT_NAME\" \"$MULTICA_TASK_CONFIG_ROOT\" \"$MULTICA_SERVER_URL\" \"$MULTICA_WORKSPACE_ID\" \"$MULTICA_TOKEN\" \"$*\"\n"
	writeTestExecutable(t, cliPath, []byte(script))
	env := map[string]string{
		"MULTICA_CLI_PATH": cliPath, "MULTICA_DAEMON_PORT": "12345",
		"MULTICA_TASK_ID": "task-current", "MULTICA_AGENT_NAME": "Muse's agent $(exit 99); literal",
		"MULTICA_TASK_CONFIG_ROOT": filepath.Join(t.TempDir(), "task's config"),
		"MULTICA_MUSEAPP_ENDPOINT": "http://untrusted.invalid", "MULTICA_MUSEAPP_TOKEN": "private-receptionist-token",
		"MULTICA_TOKEN": "private-config-token", "OTHER_SECRET": "private-custom-secret",
	}
	opts := ExecOptions{TaskToken: "private-task-token", MulticaServerURL: "http://127.0.0.1:8080", MulticaWorkspaceID: "ws-current"}
	prompt := museappTaskPrompt("check out the repository", env, opts, "linux")
	for _, secret := range []string{opts.TaskToken, env["MULTICA_TOKEN"], env["MULTICA_MUSEAPP_TOKEN"], env["OTHER_SECRET"], env["MULTICA_MUSEAPP_ENDPOINT"]} {
		if strings.Contains(prompt, secret) {
			t.Fatal("credential or unapproved config leaked into task prompt")
		}
	}
	_, rest, ok := strings.Cut(prompt, "```\n")
	if !ok {
		t.Fatal("missing CLI prefix")
	}
	prefix, _, ok := strings.Cut(rest, "\n```")
	if !ok {
		t.Fatal("unterminated CLI prefix")
	}
	cmd := exec.Command("sh", "-c", prefix+" repo checkout https://example.invalid/repo.git")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "MULTICA_TOKEN=mat_current_task"}
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("task CLI: %v: %s", err, output)
	}
	want := strings.Join([]string{env["MULTICA_DAEMON_PORT"], env["MULTICA_TASK_ID"], env["MULTICA_AGENT_NAME"], env["MULTICA_TASK_CONFIG_ROOT"], opts.MulticaServerURL, opts.MulticaWorkspaceID, "mat_current_task", "repo checkout https://example.invalid/repo.git", ""}, "\n")
	if string(output) != want {
		t.Fatalf("task CLI environment = %q, want %q", output, want)
	}
}

func TestMuseAppTaskPromptPowerShellContext(t *testing.T) {
	prompt := museappTaskPrompt("task", map[string]string{"MULTICA_CLI_PATH": `C:\User's Files\multica.exe`, "MULTICA_DAEMON_PORT": "19514"}, ExecOptions{}, "windows")
	if !strings.Contains(prompt, `$env:MULTICA_DAEMON_PORT = '19514'`) || !strings.Contains(prompt, `& 'C:\User''s Files\multica.exe' @args }`) {
		t.Fatalf("missing quoted PowerShell context: %s", prompt)
	}
}

// TestMuseAppTaskPromptSetsWorkdirBeforeExpansion runs the prompt's own setup
// line and CLI prefix in one shell, after a cd into a subdirectory, and checks
// that an argument built from $MULTICA_WORKDIR expands to the run's workdir and
// that the CLI receives the variable.
func TestMuseAppTaskPromptSetsWorkdirBeforeExpansion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell execution")
	}
	workdir := filepath.Join(t.TempDir(), "run's workdir")
	if err := os.MkdirAll(filepath.Join(workdir, "repo"), 0o755); err != nil {
		t.Fatal(err)
	}
	cliPath := filepath.Join(t.TempDir(), "multica")
	writeTestExecutable(t, cliPath, []byte("#!/bin/sh\nprintf '%s\\n' \"$MULTICA_WORKDIR\" \"$*\"\n"))
	for name, env := range map[string]map[string]string{
		"daemon value":    {"MULTICA_CLI_PATH": cliPath, "MULTICA_WORKDIR": workdir},
		"request workdir": {"MULTICA_CLI_PATH": cliPath},
	} {
		t.Run(name, func(t *testing.T) {
			prompt := museappTaskPrompt("task", env, ExecOptions{Cwd: workdir}, "linux")
			blocks := regexp.MustCompile("(?s)```\n(.*?)\n```").FindAllStringSubmatch(prompt, -1)
			if len(blocks) != 2 {
				t.Fatalf("prompt should carry the CLI prefix and the workdir setup: %s", prompt)
			}
			prefix, setup := blocks[0][1], blocks[1][1]
			script := setup + "\ncd repo\n" + prefix + ` issue comment add X --content-file "$MULTICA_WORKDIR/reply.md"`
			cmd := exec.Command("sh", "-c", script)
			cmd.Dir = workdir
			cmd.Env = []string{"PATH=/usr/bin:/bin"}
			output, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("shell: %v: %s", err, output)
			}
			want := workdir + "\nissue comment add X --content-file " + workdir + "/reply.md\n"
			if string(output) != want {
				t.Fatalf("output = %q, want %q", output, want)
			}
		})
	}
}

func TestMuseAppTaskPromptPowerShellWorkdir(t *testing.T) {
	prompt := museappTaskPrompt("task", map[string]string{"MULTICA_CLI_PATH": `C:\multica.exe`, "MULTICA_WORKDIR": `C:\run's dir`}, ExecOptions{}, "windows")
	for _, want := range []string{"$env:MULTICA_WORKDIR = 'C:\\run''s dir'\n```", "$env:MULTICA_WORKDIR = 'C:\\run''s dir'; "} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q: %s", want, prompt)
		}
	}
	if idx := strings.Index(prompt, "Start every shell invocation"); idx < 0 {
		t.Fatalf("prompt lacks the workdir setup instruction: %s", prompt)
	}
}
