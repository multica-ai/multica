//go:build unix

package agent

import (
	"os"
	"syscall"
)

// A path replaced by a FIFO after Stat must not block in open.
const antigravityACPSettingsOpenFlags = os.O_RDONLY | syscall.O_NONBLOCK
