//go:build windows

package daemon

import "golang.org/x/sys/windows"

var diskFullErrno error = windows.ERROR_DISK_FULL
