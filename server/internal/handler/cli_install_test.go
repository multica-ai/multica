package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/cliinstall"
)

func newCLIInstallFixture(t *testing.T) (*Handler, *cliinstall.Source) {
	t.Helper()
	root := t.TempDir()
	installerDir := filepath.Join(root, "installers")
	releaseDir := filepath.Join(root, "releases")
	if err := os.MkdirAll(installerDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(releaseDir, "v0.4.20"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"install.sh":  "#!/usr/bin/env bash\necho install\n",
		"install.ps1": "Write-Host install\n",
	} {
		if err := os.WriteFile(filepath.Join(installerDir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(releaseDir, "v0.4.20", "checksums.txt"), []byte("abc  multica-cli-0.4.20-linux-amd64.tar.gz\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	source := cliinstall.New(cliinstall.Config{
		InstallerDir:  installerDir,
		ReleaseDir:    releaseDir,
		ServerVersion: "0.4.20",
		GOOS:          "linux",
		GOARCH:        "amd64",
	})
	h := &Handler{
		cfg: Config{
			PublicURL:     "https://multica.internal",
			AppURL:        "https://multica.internal",
			ServerVersion: "0.4.20",
		},
		CLIInstall: source,
	}
	return h, source
}

func getConfigForTest(t *testing.T, h *Handler) AppConfig {
	t.Helper()
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/config", nil)
	h.GetConfig(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GetConfig: status %d, body %s", w.Code, w.Body.String())
	}
	var cfg AppConfig
	if err := json.Unmarshal(w.Body.Bytes(), &cfg); err != nil {
		t.Fatalf("decode config: %v", err)
	}
	return cfg
}

func TestGetConfigAdvertisesPlatformCLIInstallCommands(t *testing.T) {
	t.Setenv("MULTICA_CLI_INSTALL_COMMAND_UNIX", "")
	t.Setenv("MULTICA_CLI_INSTALL_COMMAND_WINDOWS", "")
	t.Setenv("MULTICA_APP_URL", "https://multica.internal")

	h, _ := newCLIInstallFixture(t)
	cfg := getConfigForTest(t, h)
	if cfg.CLIInstallCommandUnix != "curl -fsSL https://multica.internal/api/cli/install.sh | bash" {
		t.Fatalf("cli_install_command_unix = %q", cfg.CLIInstallCommandUnix)
	}
	if cfg.CLIInstallCommandWindows != "irm https://multica.internal/api/cli/install.ps1 | iex" {
		t.Fatalf("cli_install_command_windows = %q", cfg.CLIInstallCommandWindows)
	}
}

func TestGetConfigPrefersOperatorInstallCommands(t *testing.T) {
	t.Setenv("MULTICA_APP_URL", "https://multica.internal")
	t.Setenv("MULTICA_CLI_INSTALL_COMMAND_UNIX", "bash /srv/mirror/install.sh")
	t.Setenv("MULTICA_CLI_INSTALL_COMMAND_WINDOWS", "powershell -File C:\\mirror\\install.ps1")

	h, _ := newCLIInstallFixture(t)
	cfg := getConfigForTest(t, h)
	if cfg.CLIInstallCommandUnix != "bash /srv/mirror/install.sh" {
		t.Fatalf("cli_install_command_unix = %q", cfg.CLIInstallCommandUnix)
	}
	if cfg.CLIInstallCommandWindows != "powershell -File C:\\mirror\\install.ps1" {
		t.Fatalf("cli_install_command_windows = %q", cfg.CLIInstallCommandWindows)
	}
}

func TestGetConfigOmitsPlatformCommandsWithoutInstaller(t *testing.T) {
	t.Setenv("MULTICA_CLI_INSTALL_COMMAND_UNIX", "")
	t.Setenv("MULTICA_CLI_INSTALL_COMMAND_WINDOWS", "")
	t.Setenv("MULTICA_APP_URL", "https://multica.internal")

	h := &Handler{cfg: Config{PublicURL: "https://multica.internal", AppURL: "https://multica.internal"}}
	cfg := getConfigForTest(t, h)
	if cfg.CLIInstallCommandUnix != "" || cfg.CLIInstallCommandWindows != "" {
		t.Fatalf("commands = %q / %q, want empty", cfg.CLIInstallCommandUnix, cfg.CLIInstallCommandWindows)
	}
}

func TestGetConfigOmitsPlatformCommandsWithOnlyBundledCLI(t *testing.T) {
	t.Setenv("MULTICA_CLI_INSTALL_COMMAND_UNIX", "")
	t.Setenv("MULTICA_CLI_INSTALL_COMMAND_WINDOWS", "")
	t.Setenv("MULTICA_APP_URL", "https://multica.internal")

	root := t.TempDir()
	installerDir := filepath.Join(root, "installers")
	if err := os.MkdirAll(installerDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"install.sh":  "#!/usr/bin/env bash\n",
		"install.ps1": "Write-Host install\n",
	} {
		if err := os.WriteFile(filepath.Join(installerDir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	binaryPath := filepath.Join(root, "multica")
	if err := os.WriteFile(binaryPath, []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The bundled Linux CLI matches the server's own platform, but an empty
	// release directory must not switch the dialog away from GitHub: macOS and
	// Windows clients would have no archive to download.
	source := cliinstall.New(cliinstall.Config{
		InstallerDir:  installerDir,
		ServerVersion: "0.4.20",
		BundledBinary: binaryPath,
		GOOS:          "linux",
		GOARCH:        "amd64",
	})
	h := &Handler{
		cfg: Config{PublicURL: "https://multica.internal", AppURL: "https://multica.internal"},
		CLIInstall: source,
	}
	cfg := getConfigForTest(t, h)
	if cfg.CLIInstallCommandUnix != "" || cfg.CLIInstallCommandWindows != "" {
		t.Fatalf("commands = %q / %q, want empty until assets are mirrored", cfg.CLIInstallCommandUnix, cfg.CLIInstallCommandWindows)
	}
}

func TestGetConfigKeepsGitHubCommandsOnManagedCloud(t *testing.T) {
	t.Setenv("MULTICA_CLI_INSTALL_COMMAND_UNIX", "")
	t.Setenv("MULTICA_CLI_INSTALL_COMMAND_WINDOWS", "")
	t.Setenv("MULTICA_APP_URL", "https://multica.ai")
	t.Setenv("FRONTEND_ORIGIN", "https://multica.ai")

	h, _ := newCLIInstallFixture(t)
	h.cfg.AppURL = "https://multica.ai"
	cfg := getConfigForTest(t, h)
	if cfg.CLIInstallCommandUnix != "" || cfg.CLIInstallCommandWindows != "" {
		t.Fatalf("managed cloud commands = %q / %q, want empty", cfg.CLIInstallCommandUnix, cfg.CLIInstallCommandWindows)
	}
}

func TestGetCliInstallScriptInjectsDeploymentMirror(t *testing.T) {
	t.Setenv("MULTICA_APP_URL", "https://multica.internal")
	h, _ := newCLIInstallFixture(t)

	for _, tc := range []struct {
		path    string
		content string
	}{
		{"/api/cli/install.sh", `MULTICA_RELEASE_DOWNLOAD_BASE_URL="${MULTICA_RELEASE_DOWNLOAD_BASE_URL:-https://multica.internal/api/cli/releases}"`},
		{"/api/cli/install.ps1", `$env:MULTICA_RELEASE_DOWNLOAD_BASE_URL = "https://multica.internal/api/cli/releases"`},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		h.GetCliInstallScript(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status %d", tc.path, w.Code)
		}
		if !strings.Contains(w.Body.String(), tc.content) {
			t.Fatalf("%s: body missing %q:\n%s", tc.path, tc.content, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), `MULTICA_CLI_VERSION`) {
			t.Fatalf("%s: body missing version pin", tc.path)
		}
	}
}

func TestGetCliReleaseAssetServesMirrorFile(t *testing.T) {
	h, _ := newCLIInstallFixture(t)
	req := withURLParam(httptest.NewRequest(http.MethodGet, "/api/cli/releases/v0.4.20/checksums.txt", nil), "tag", "v0.4.20")
	req = withURLParam(req, "asset", "checksums.txt")
	w := httptest.NewRecorder()
	h.GetCliReleaseAsset(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d, body %s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Fatalf("content type = %q", got)
	}
	if !strings.Contains(w.Body.String(), "multica-cli-0.4.20-linux-amd64.tar.gz") {
		t.Fatalf("body = %q", w.Body.String())
	}
}

func TestGetCliReleaseAssetRejectsTraversal(t *testing.T) {
	h, _ := newCLIInstallFixture(t)
	req := withURLParam(httptest.NewRequest(http.MethodGet, "/api/cli/releases/v0.4.20/..%2f..%2fetc%2fpasswd", nil), "tag", "v0.4.20")
	req = withURLParam(req, "asset", "../../etc/passwd")
	w := httptest.NewRecorder()
	h.GetCliReleaseAsset(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("status %d, want 404", w.Code)
	}
}
