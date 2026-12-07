package pi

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
	a := New(pwdBin(t), Options{}, "", "", nil)
	res, err := a.RunTask(port.WithWorkDir(context.Background(), dir), "t1", "hi")
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	want, _ := filepath.EvalSymlinks(dir)
	if got := strings.TrimSpace(res.Output); got != want && got != dir {
		t.Fatalf("cwd = %q, want %q", got, dir)
	}
}

func TestParseStream_SumsUsageOfAssistantMessages(t *testing.T) {
	stream := `{"type":"session"}
{"type":"message_end","message":{"role":"user","content":[],"usage":{"input":999}}}
{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"a"}],"usage":{"input":10,"output":2,"cacheRead":100,"cost":{"total":0.01}}}}
{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"b"}],"usage":{"input":5,"output":3,"cacheRead":50,"cost":{"total":0.02}}}}
`
	res, err := parseStream(strings.NewReader(stream), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	want := port.Usage{InputTokens: 15, OutputTokens: 5, CacheReadTokens: 150, CostUSD: 0.03}
	if res.usage != want {
		t.Fatalf("usage = %+v, want %+v", res.usage, want)
	}
}

func TestToolsAllowlist_BuiltinToolsCanBeNarrowed(t *testing.T) {
	if got := New("pi", Options{}, "", "", nil).toolsAllowlist(false); got != "read,bash,edit,write" {
		t.Errorf("default allowlist = %q", got)
	}
	a := New("pi", Options{BuiltinTools: []string{"read"}, PolicyActionKinds: []string{"create_tasks"}}, "", "", nil)
	if got := a.toolsAllowlist(true); got != "read,mcp__framework__create_tasks,mcp__framework__finish_task" {
		t.Errorf("narrowed allowlist = %q", got)
	}
}
