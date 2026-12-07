//go:build unix

package claudecode

import (
	"os/exec"
	"syscall"
	"time"
)

// interruptGrace is how long a canceled claude gets to print its final result line
// before the whole process group is killed.
const interruptGrace = 5 * time.Second

// configureProcessTree puts claude in its own process group and makes cancellation
// two-step: SIGINT to the group first, SIGKILL to the group after interruptGrace.
//
// The SIGINT step is what makes cost accounting exact for a canceled turn: claude reports
// cost only in its final {"type":"result"} line, and on SIGINT it still prints one
// (subtype "error_during_execution", with total_cost_usd). On SIGTERM or SIGKILL it prints
// nothing, and the turn's spend would be unknown. Verified on claude 2.1.330.
//
// The group matters for the kill: claude's own children (a Bash tool's command) would
// otherwise outlive it.
//
// The returned stop function must be called once the process has been waited for, so the
// delayed kill can never hit a recycled process group id.
func configureProcessTree(cmd *exec.Cmd) (stop func()) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var timer *time.Timer
	cmd.Cancel = func() error {
		pgid := cmd.Process.Pid
		timer = time.AfterFunc(interruptGrace, func() { _ = syscall.Kill(-pgid, syscall.SIGKILL) })
		return syscall.Kill(-pgid, syscall.SIGINT)
	}
	// Backstop for a descendant that escaped the group and holds the stdout pipe open.
	cmd.WaitDelay = interruptGrace + 2*time.Second
	return func() {
		if timer != nil {
			timer.Stop()
		}
	}
}
