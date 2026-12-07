package claudecode

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
