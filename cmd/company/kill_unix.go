//go:build unix

package main

import "syscall"

// killTree kills pid and, when it leads its own process group (the adapters start the
// agent CLIs that way), the whole group with it.
func killTree(pid int) {
	if pgid, err := syscall.Getpgid(pid); err == nil && pgid == pid {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
}
