//go:build !windows

package agent

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// hermesGatewayReserved reports whether a gateway still owns home. Hermes holds
// a flock on gateway.lock for as long as it does and never deletes the file, so
// neither the file nor a missing PID record says anything about the process.
func hermesGatewayReserved(home string) (bool, error) {
	f, err := os.OpenFile(filepath.Join(home, "gateway.lock"), os.O_RDWR|unix.O_NOFOLLOW, 0)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, unix.Flock(int(f.Fd()), unix.LOCK_UN)
}
