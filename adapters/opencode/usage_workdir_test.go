package opencode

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
	a := New(pwdBin(t), Options{}, "", "", "")
	res, err := a.RunTask(port.WithWorkDir(context.Background(), dir), "t1", "hi")
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	want, _ := filepath.EvalSymlinks(dir)
	if got := strings.TrimSpace(res.Output); got != want && got != dir {
		t.Fatalf("cwd = %q, want %q", got, dir)
	}
}

func TestParseUsage_SumsStepFinishEvents(t *testing.T) {
	raw := `{"type":"text","part":{"text":"x"}}
{"type":"step_finish","part":{"cost":0.25,"tokens":{"input":4,"output":6,"cache":{"read":8}}}}
{"type":"step_finish","part":{"cost":0.25,"tokens":{"input":1,"output":1,"cache":{"read":2}}}}
`
	want := port.Usage{InputTokens: 5, OutputTokens: 7, CacheReadTokens: 10, CostUSD: 0.5}
	if got := parseUsage([]byte(raw)); got != want {
		t.Fatalf("usage = %+v, want %+v", got, want)
	}
}
