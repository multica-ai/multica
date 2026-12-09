package protocol

import (
	"io/fs"
	"strings"
	"unicode"
)

const DaemonCapabilityGoogleDriveV1 = "google-drive-v1"

const (
	GoogleDriveFileLimit = 5 << 20
	GoogleDriveRunLimit  = 128 << 20
	GoogleDriveFileCount = 256
	// The transport includes tar headers, padding and PAX metadata.
	GoogleDriveArchiveLimit = GoogleDriveRunLimit + 8<<20
	GoogleDriveSHA256       = "multica.sha256"
	GoogleDriveArchiveEnd   = ".multica-google-drive-complete"
)

type GoogleDriveRetry struct {
	RunID   string `json:"run_id"`
	WorkDir string `json:"work_dir"`
}

// ValidGoogleDrivePath accepts names that can be transferred between Unix and
// Windows without escaping their destination or aliasing a device.
func ValidGoogleDrivePath(name string) bool {
	if name == "." || len(name) > 1024 || !fs.ValidPath(name) ||
		strings.ContainsAny(name, `\:<>"|?*`) || strings.ContainsFunc(name, unicode.IsControl) {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if len(part) > 255 || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return false
		}
		prefix, _, _ := strings.Cut(part, ".")
		switch strings.ToUpper(strings.TrimRight(prefix, " ")) {
		case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$",
			"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9", "COM¹", "COM²", "COM³",
			"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9", "LPT¹", "LPT²", "LPT³":
			return false
		}
	}
	return true
}
