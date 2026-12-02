package cliinstall

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func installerDirs(t *testing.T) (installerDir, releaseDir string) {
	t.Helper()
	root := t.TempDir()
	installerDir = filepath.Join(root, "installers")
	releaseDir = filepath.Join(root, "releases")
	if err := os.MkdirAll(installerDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(releaseDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(installerDir, "install.sh"), "#!/usr/bin/env bash\necho install\n")
	writeFile(t, filepath.Join(installerDir, "install.ps1"), "Write-Host install\n")
	return installerDir, releaseDir
}

func TestLatestTagUsesHighestReleaseDirectory(t *testing.T) {
	installerDir, releaseDir := installerDirs(t)
	for _, tag := range []string{"v0.4.9", "v0.4.10", "v0.4.2", "not-a-tag"} {
		if err := os.MkdirAll(filepath.Join(releaseDir, tag), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(releaseDir, "v0.4.10", ChecksumManifestName), "")

	source := New(Config{
		InstallerDir:  installerDir,
		ReleaseDir:    releaseDir,
		ServerVersion: "0.4.10",
	})
	if got := source.LatestTag(); got != "v0.4.10" {
		t.Fatalf("LatestTag = %q, want v0.4.10", got)
	}
	if !source.Available() {
		t.Fatal("Available = false, want true")
	}
}

func TestInvalidPinDoesNotFallBack(t *testing.T) {
	installerDir, releaseDir := installerDirs(t)
	if err := os.MkdirAll(filepath.Join(releaseDir, "v0.4.10"), 0o755); err != nil {
		t.Fatal(err)
	}
	source := New(Config{
		InstallerDir:  installerDir,
		ReleaseDir:    releaseDir,
		Version:       "latest",
		ServerVersion: "0.4.10",
	})
	if got := source.LatestTag(); got != "" {
		t.Fatalf("LatestTag = %q, want empty for an invalid pin", got)
	}
	if source.Available() {
		t.Fatal("Available = true, want false for an invalid pin")
	}
}

func TestOpenAssetFromReleaseDirectory(t *testing.T) {
	installerDir, releaseDir := installerDirs(t)
	asset := "multica-cli-0.4.10-linux-amd64.tar.gz"
	payload := []byte("archive-bytes")
	writeFile(t, filepath.Join(releaseDir, "v0.4.10", asset), string(payload))

	source := New(Config{InstallerDir: installerDir, ReleaseDir: releaseDir})
	file, _, err := source.OpenAsset("v0.4.10", asset)
	if err != nil {
		t.Fatalf("OpenAsset: %v", err)
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, payload) {
		t.Fatalf("asset = %q, want %q", data, payload)
	}
}

func TestOpenAssetRejectsTraversalAndUnknownNames(t *testing.T) {
	installerDir, releaseDir := installerDirs(t)
	writeFile(t, filepath.Join(releaseDir, "v0.4.10", "secret.txt"), "secret")
	source := New(Config{InstallerDir: installerDir, ReleaseDir: releaseDir})

	for _, tc := range []struct {
		tag  string
		name string
	}{
		{"v0.4.10", "../secret.txt"},
		{"v0.4.10/../../etc/passwd", "checksums.txt"},
		{"v0.4.10", "other.txt"},
		{"../../v0.4.10", "checksums.txt"},
	} {
		if _, _, err := source.OpenAsset(tc.tag, tc.name); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("OpenAsset(%q, %q) err = %v, want os.ErrNotExist", tc.tag, tc.name, err)
		}
	}
}

func TestBundledBinaryServesGeneratedArchiveAndChecksums(t *testing.T) {
	installerDir, releaseDir := installerDirs(t)
	binaryPath := filepath.Join(t.TempDir(), "multica")
	binaryData := []byte("fake-multica-binary")
	if err := os.WriteFile(binaryPath, binaryData, 0o755); err != nil {
		t.Fatal(err)
	}

	source := New(Config{
		InstallerDir:  installerDir,
		ReleaseDir:    releaseDir,
		ServerVersion: "0.4.20",
		BundledBinary: binaryPath,
		GOOS:          "linux",
		GOARCH:        "amd64",
	})
	if got := source.LatestTag(); got != "v0.4.20" {
		t.Fatalf("LatestTag = %q, want v0.4.20", got)
	}
	// The bundled CLI serves direct downloads but is not advertised: doing so
	// on every self-hosted deployment would break macOS / Windows installs.
	if source.Available() {
		t.Fatal("Available = true, want false without a release directory")
	}

	asset := "multica-cli-0.4.20-linux-amd64.tar.gz"
	bundle, _, err := source.OpenAsset("v0.4.20", asset)
	if err != nil {
		t.Fatalf("OpenAsset archive: %v", err)
	}
	defer bundle.Close()
	archive, err := io.ReadAll(bundle)
	if err != nil {
		t.Fatal(err)
	}
	if got := extractMultica(t, archive); !bytes.Equal(got, binaryData) {
		t.Fatalf("archive binary = %q, want %q", got, binaryData)
	}

	checksumFile, _, err := source.OpenAsset("v0.4.20", ChecksumManifestName)
	if err != nil {
		t.Fatalf("OpenAsset checksums: %v", err)
	}
	defer checksumFile.Close()
	manifest, err := io.ReadAll(checksumFile)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(archive)
	want := hex.EncodeToString(sum[:]) + "  " + asset + "\n"
	if string(manifest) != want {
		t.Fatalf("checksums = %q, want %q", manifest, want)
	}

	// The bundle only matches the server's own platform.
	if _, _, err := source.OpenAsset("v0.4.20", "multica-cli-0.4.20-darwin-arm64.tar.gz"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("foreign platform err = %v, want os.ErrNotExist", err)
	}
	// And only the version the server was built with.
	if _, _, err := source.OpenAsset("v0.4.21", asset); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("foreign version err = %v, want os.ErrNotExist", err)
	}
}

func extractMultica(t *testing.T, archive []byte) []byte {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			t.Fatal("multica not found in archive")
		}
		if err != nil {
			t.Fatal(err)
		}
		if hdr.Name == "multica" {
			data, err := io.ReadAll(tr)
			if err != nil {
				t.Fatal(err)
			}
			return data
		}
	}
}

func TestInstallerScriptInjectsPreambleAfterShebang(t *testing.T) {
	installerDir, releaseDir := installerDirs(t)
	writeFile(t, filepath.Join(releaseDir, "v0.4.10", ChecksumManifestName), "")
	source := New(Config{
		InstallerDir: installerDir,
		ReleaseDir:   releaseDir,
	})

	script, err := source.InstallerScript(KindShell, "https://multica.internal/")
	if err != nil {
		t.Fatalf("InstallerScript: %v", err)
	}
	lines := strings.Split(string(script), "\n")
	if lines[0] != "#!/usr/bin/env bash" {
		t.Fatalf("first line = %q, want shebang", lines[0])
	}
	if !strings.Contains(lines[1], `MULTICA_RELEASE_DOWNLOAD_BASE_URL="${MULTICA_RELEASE_DOWNLOAD_BASE_URL:-https://multica.internal/api/cli/releases}"`) {
		t.Fatalf("preamble line = %q", lines[1])
	}
	if !strings.Contains(lines[2], `MULTICA_CLI_VERSION="${MULTICA_CLI_VERSION:-v0.4.10}"`) {
		t.Fatalf("preamble line = %q", lines[2])
	}
	if !strings.Contains(string(script), "echo install") {
		t.Fatal("canonical installer body missing")
	}
}

func TestInstallerScriptRequiresAvailableVersion(t *testing.T) {
	installerDir, _ := installerDirs(t)
	source := New(Config{InstallerDir: installerDir})
	if _, err := source.InstallerScript(KindShell, "https://multica.internal"); err == nil {
		t.Fatal("InstallerScript succeeded without a version")
	}
}
