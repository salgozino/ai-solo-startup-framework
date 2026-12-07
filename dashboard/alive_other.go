//go:build !unix

package dashboard

// pidAlive cannot probe a pid here; a control file is taken as a live run.
func pidAlive(pid int) bool { return pid > 0 }
