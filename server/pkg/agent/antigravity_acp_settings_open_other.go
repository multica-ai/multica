//go:build !unix

package agent

import "os"

const antigravityACPSettingsOpenFlags = os.O_RDONLY
