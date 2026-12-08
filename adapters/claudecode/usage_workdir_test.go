package claudecode

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/salgozino/ai-solo-startup-framework/core/port"
)

// A CLI stand-in that prints its working directory: the adapters' raw-text fallback
// returns it as Output.
func pwdBin(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "pwd-cli")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\npwd\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestRunTask_WorkDirFromContext(t *testing.T) {
	dir := t.TempDir()
	a := New(pwdBin(t), Options{}, "", "")
	res, err := a.RunTask(port.WithWorkDir(context.Background(), dir), "t1", "hi")
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	want, _ := filepath.EvalSymlinks(dir)
	if got := strings.TrimSpace(res.Output); got != want && got != dir {
		t.Fatalf("cwd = %q, want %q", got, dir)
	}
}

func TestParseUsage_ReadsResultLine(t *testing.T) {
	raw := `{"type":"assistant","message":{"content":[{"type":"text","text":"x"}]}}
{"type":"result","total_cost_usd":0.5,"usage":{"input_tokens":7,"output_tokens":9,"cache_read_input_tokens":11}}
`
	want := port.Usage{InputTokens: 7, OutputTokens: 9, CacheReadTokens: 11, CostUSD: 0.5}
	if got := parseUsage([]byte(raw)); got != want {
		t.Fatalf("usage = %+v, want %+v", got, want)
	}
	if got := parseUsage([]byte("plain text")); got != (port.Usage{}) {
		t.Fatalf("usage of non-stream = %+v, want zero", got)
	}
}

func TestRunTask_BuiltinToolsAreGrantedAndTheListIsTerminated(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "echo-cli")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := New(bin, Options{BuiltinTools: []string{"Read", "Bash"}}, "", "").RunTask(context.Background(), "t1", "hi")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Output, "--allowedTools Read Bash --output-format stream-json") {
		t.Errorf("argv = %q", res.Output)
	}
	res, _ = New(bin, Options{}, "", "").RunTask(context.Background(), "t1", "hi")
	if strings.Contains(res.Output, "--allowedTools") {
		t.Errorf("no grant was configured, argv = %q", res.Output)
	}
}

// A canceled turn is interrupted first, so the CLI can still print its result line: that
// line is the only place claude reports cost. The stand-in behaves like the real CLI on
// SIGINT (verified on 2.1.330) and its child must not outlive it.
func TestRunTask_CanceledTurnIsInterruptedAndStillReportsItsCost(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "slow-claude")
	childPid := filepath.Join(dir, "child.pid")
	script := `#!/bin/sh
trap 'echo "{\"type\":\"result\",\"subtype\":\"error_during_execution\",\"total_cost_usd\":0.0123,\"usage\":{\"input_tokens\":4,\"output_tokens\":88}}"; exit 130' INT
sleep 60 &
echo $! > ` + childPid + `
echo '{"type":"assistant","message":{"content":[{"type":"text","text":"working"}]}}'
wait
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for i := 0; i < 200; i++ { // cancel once the CLI is up and has started its child
			if _, err := os.Stat(childPid); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	res, err := New(bin, Options{}, "", "").RunTask(ctx, "t1", "hi")
	if err == nil {
		t.Fatal("a canceled turn must return an error")
	}
	want := port.Usage{InputTokens: 4, OutputTokens: 88, CostUSD: 0.0123}
	if res.Usage != want {
		t.Errorf("usage of the canceled turn = %+v, want %+v", res.Usage, want)
	}
	if d := time.Since(start); d > interruptGrace+3*time.Second {
		t.Errorf("cancel took %s", d)
	}
	// the CLI's child is in the killed group
	raw, _ := os.ReadFile(childPid)
	pid, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
	for i := 0; i < 100 && syscall.Kill(pid, 0) == nil; i++ {
		time.Sleep(100 * time.Millisecond)
	}
	if syscall.Kill(pid, 0) == nil {
		t.Errorf("the CLI's child process %d outlived the canceled turn", pid)
	}
}

func TestRunTask_AddDirsArePassedAndTheListIsTerminated(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "echo-cli")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := New(bin, Options{BuiltinTools: []string{"Read"}, AddDirs: []string{"/s/a", "/s/b"}}, "", "").RunTask(context.Background(), "t1", "hi")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Output, "--allowedTools Read --add-dir /s/a /s/b --output-format stream-json") {
		t.Errorf("argv = %q", res.Output)
	}
	res, _ = New(bin, Options{}, "", "").RunTask(context.Background(), "t1", "hi")
	if strings.Contains(res.Output, "--add-dir") {
		t.Errorf("no extra directory was configured, argv = %q", res.Output)
	}
}
