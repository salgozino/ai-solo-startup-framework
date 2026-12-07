//go:build unix

package dashboard

import (
	"errors"
	"syscall"
)

// pidAlive reports whether pid is a running process (signal 0 probes without sending).
func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
