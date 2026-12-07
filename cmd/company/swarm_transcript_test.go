package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/salgozino/ai-solo-startup-framework/core/port"
	"github.com/salgozino/ai-solo-startup-framework/core/port/fake"
	"github.com/salgozino/ai-solo-startup-framework/core/swarm"
)

// Every turn's steps land in <run>/turns/<task>-<turn>.jsonl, with secrets from the
// environment and credential-shaped strings masked and long output cut.
func TestSwarm_RecordsARedactedTranscriptPerTurn(t *testing.T) {
	t.Setenv("ACME_API_KEY", "acme-secret-0123456789")
	cfgPath := swarmFixture(t, "plan_approval: false\n")
	dir := filepath.Join(t.TempDir(), "run")
	play := func(a *scriptedAgent, ctx context.Context, taskID, input string) (port.ProviderResult, error) {
		if a.role.Name == "coordinator" {
			port.ObserveTranscript(ctx, port.TranscriptEntry{Kind: port.TranscriptToolCall, Tool: "bash", Input: `{"command":"echo $ACME_API_KEY"}`})
			port.ObserveTranscript(ctx, port.TranscriptEntry{Kind: port.TranscriptToolResult, Tool: "bash", Output: "acme-secret-0123456789\n" + strings.Repeat("x", 20<<10)})
			port.ObserveTranscript(ctx, port.TranscriptEntry{Kind: port.TranscriptText, Text: "done"})
		}
		_, err := a.kernel().CompleteTask(taskID, swarm.CompleteTaskIn{Summary: "ok"})
		return port.ProviderResult{}, err
	}
	err := startSwarm(context.Background(), runFile{Config: cfgPath, Swarm: "swarm-t", Goal: "g"}, dir, &syncBuf{},
		swarmOptions{providerFor: withPlay(play), gatewayOverride: &fake.Gateway{}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "turns", "t0-1.jsonl")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
	s := string(b)
	if strings.Contains(s, "acme-secret-0123456789") {
		t.Errorf("the secret reached the transcript")
	}
	if strings.Count(s, "\n") != 3 || !strings.Contains(s, "<REDACTED>") || !strings.Contains(s, `"truncated":true`) || !strings.Contains(s, `"text":"done"`) {
		t.Errorf("transcript:\n%.400s", s)
	}
	if len(b) > 20<<10 {
		t.Errorf("output not truncated: %d bytes", len(b))
	}
}
