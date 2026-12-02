package handler

import (
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/multica-ai/multica/server/internal/cliinstall"
)

// cliInstallSource returns the deployment's installer/asset source. Production
// sets the field in handler.New; the lazy fallback keeps tests and older
// constructions working.
func (h *Handler) cliInstallSource() *cliinstall.Source {
	if h.CLIInstall != nil {
		return h.CLIInstall
	}
	return cliinstall.FromEnv(h.cfg.ServerVersion)
}

// cliInstallBaseURL is the deployment origin clients use to reach the install
// endpoints. MULTICA_PUBLIC_URL is the documented public API origin; the
// daemon server URL and frontend origin cover split and same-origin
// deployments. Request headers are deliberately not used, matching the
// existing PublicURL contract: a spoofable Host must not end up in a command
// an operator copies into a shell.
func (h *Handler) cliInstallBaseURL() string {
	if v := strings.TrimRight(strings.TrimSpace(h.cfg.PublicURL), "/"); v != "" {
		return v
	}
	if v := normalizePublicURL(os.Getenv("MULTICA_DAEMON_SERVER_URL")); v != "" {
		return v
	}
	return strings.TrimRight(strings.TrimSpace(h.cfg.AppURL), "/")
}

// cliInstallCommands returns the install commands shown by the runtime and
// onboarding surfaces. Explicit operator-supplied commands win; otherwise a
// self-hosted deployment that can serve its own installers points the
// commands at itself. Empty fields keep the historical GitHub commands.
func (h *Handler) cliInstallCommands() (unix, windows string) {
	unix = strings.TrimSpace(os.Getenv("MULTICA_CLI_INSTALL_COMMAND_UNIX"))
	windows = strings.TrimSpace(os.Getenv("MULTICA_CLI_INSTALL_COMMAND_WINDOWS"))
	if unix != "" && windows != "" {
		return unix, windows
	}
	// The managed cloud keeps GitHub; it has no single deployment origin to
	// point at and always has internet access.
	if isOfficialCloudDeployment() {
		return unix, windows
	}
	source := h.cliInstallSource()
	base := h.cliInstallBaseURL()
	if base == "" || !source.Available() {
		return unix, windows
	}
	if unix == "" {
		unix = fmt.Sprintf("curl -fsSL %s/api/cli/install.sh | bash", base)
	}
	if windows == "" {
		windows = fmt.Sprintf("irm %s/api/cli/install.ps1 | iex", base)
	}
	return unix, windows
}

// GetCliInstallScript serves install.sh / install.ps1 with a preamble that
// points the CLI download at this deployment. Public: a machine being added as
// a runtime has no account or token yet.
func (h *Handler) GetCliInstallScript(w http.ResponseWriter, r *http.Request) {
	kind := cliinstall.KindShell
	contentType := "text/x-shellscript; charset=utf-8"
	if strings.HasSuffix(r.URL.Path, ".ps1") {
		kind = cliinstall.KindPowerShell
		contentType = "text/plain; charset=utf-8"
	}

	source := h.cliInstallSource()
	base := h.cliInstallBaseURL()
	script, err := source.InstallerScript(kind, base)
	if err != nil {
		// A deployment that does not host installers must not pretend it
		// does: the caller would pipe an error into a shell. 404 keeps the
		// documented GitHub command the only working path.
		http.NotFound(w, r)
		return
	}

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(script)
}

// GetCliReleaseAsset serves a mirrored release asset laid out as
// /<tag>/<asset>. The install script and `multica update` both understand
// this layout through MULTICA_RELEASE_DOWNLOAD_BASE_URL.
func (h *Handler) GetCliReleaseAsset(w http.ResponseWriter, r *http.Request) {
	tag := chi.URLParam(r, "tag")
	asset := chi.URLParam(r, "asset")

	file, modTime, err := h.cliInstallSource().OpenAsset(tag, asset)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()

	w.Header().Set("Content-Type", releaseAssetContentType(asset))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// Assets are immutable per tag; the installer verifies their SHA-256.
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	http.ServeContent(w, r, asset, modTime, file)
}

func releaseAssetContentType(name string) string {
	switch {
	case strings.HasSuffix(name, ".zip"):
		return "application/zip"
	case strings.HasSuffix(name, ".tar.gz"):
		return "application/gzip"
	case name == cliinstall.ChecksumManifestName:
		return "text/plain; charset=utf-8"
	default:
		return "application/octet-stream"
	}
}
