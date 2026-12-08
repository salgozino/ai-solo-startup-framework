//go:build linux

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// orphan starts a process group leader with a child, working in dir, like an agent CLI
// running a tool. It returns the leader's pid and the child's.
func orphan(t *testing.T, dir string) (int, int) {
	t.Helper()
	childFile := filepath.Join(t.TempDir(), "child")
	cmd := exec.Command("sh", "-c", "sleep 60 & echo $! > "+childFile+"; wait")
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go cmd.Wait() //nolint:errcheck // reaped so the pid does not linger as a zombie
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
	var child int
	for i := 0; i < 200 && child == 0; i++ {
		if raw, err := os.ReadFile(childFile); err == nil {
			child, _ = strconv.Atoi(string(raw[:max(len(raw)-1, 0)]))
		}
		time.Sleep(10 * time.Millisecond)
	}
	if child == 0 {
		t.Fatal("the orphan's child never started")
	}
	return cmd.Process.Pid, child
}

func alive(pid int) bool {
	for i := 0; i < 50; i++ {
		if syscall.Kill(pid, 0) != nil {
			return false
		}
		time.Sleep(20 * time.Millisecond)
	}
	return true
}

func TestReapOrphans_KillsOnlyProcessesStillWorkingInsideTheRun(t *testing.T) {
	run := t.TempDir()
	work := filepath.Join(run, "workspace", "wt", "t3")
	pids := filepath.Join(run, "pids")
	for _, d := range []string{work, pids} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	ours, oursChild := orphan(t, work)
	stranger, _ := orphan(t, t.TempDir()) // a recycled pid: some other process, elsewhere
	write := func(task string, pid int) {
		os.WriteFile(filepath.Join(pids, task), []byte(strconv.Itoa(pid)+"\n"), 0o600)
	}
	write("t3", ours)
	write("t4", stranger)
	write("t5", 999999999) // long gone
	os.WriteFile(filepath.Join(pids, "t6"), []byte("garbage"), 0o600)

	reaped := reapOrphans(run)
	if len(reaped) != 1 || reaped[0] != ours {
		t.Fatalf("reaped = %v, want only %d", reaped, ours)
	}
	if alive(ours) || alive(oursChild) {
		t.Errorf("the orphan or its child survived")
	}
	if syscall.Kill(stranger, 0) != nil {
		t.Errorf("a process outside the run directory was killed")
	}
	if left, _ := os.ReadDir(pids); len(left) != 0 {
		t.Errorf("pid files left behind: %d", len(left))
	}
}

func TestRoleRunner_RecordsThePidWhileTheTurnRunsAndClearsItAfter(t *testing.T) {
	cfgPath := swarmFixture(t, "plan_approval: false\n")
	_ = cfgPath
	dir := t.TempDir()
	seen := make(chan string, 1)
	r := &roleRunner{pidDir: dir, providers: nil}
	// exercise the observer wiring directly: what a provider reports lands in the file
	r.providers = mapProvider(func(pid func(int)) {
		pid(4242)
		raw, _ := os.ReadFile(filepath.Join(dir, "t9"))
		seen <- string(raw)
	})
	if _, err := r.RunTurn(t.Context(), turnSpec("t9")); err != nil {
		t.Fatal(err)
	}
	if got := <-seen; got != "4242\n" {
		t.Errorf("pid file during the turn = %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "t9")); err == nil {
		t.Errorf("the pid file outlived the turn")
	}
}
