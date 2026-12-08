package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/salgozino/ai-solo-startup-framework/adapters/sandbox"
	"github.com/salgozino/ai-solo-startup-framework/config"
	"github.com/salgozino/ai-solo-startup-framework/core/port"
	"github.com/salgozino/ai-solo-startup-framework/core/swarm"
)

// outsideTmp is a scratch directory outside /tmp, where real run directories live (the
// sandbox replaces /tmp with the task's own).
func outsideTmp(t *testing.T) string {
	t.Helper()
	wd, _ := os.Getwd()
	d, err := os.MkdirTemp(wd, ".sbtest-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

func put(t *testing.T, path, content string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o700)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// turnShell runs script as the sandboxed CLI of one turn would run.
func turnShell(t *testing.T, ctx context.Context, dir, script string) string {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "LEAKY_TOKEN=do-not-pass")
	if err := port.Confine(ctx, cmd); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	cmd.Run()
	return out.String()
}

func TestSandbox_TurnsAreConfinedAndTheCredentialFollowsARefresh(t *testing.T) {
	if _, err := sandbox.Find(); err != nil {
		if os.Getenv("ASF_REQUIRE_BWRAP") == "1" {
			t.Fatal("bubblewrap is not installed and ASF_REQUIRE_BWRAP=1") // CI must exercise the sandbox
		}
		t.Skip("bubblewrap is not installed")
	}
	root := outsideTmp(t)
	home := filepath.Join(root, "home")
	t.Setenv("HOME", home)
	t.Setenv("PI_CODING_AGENT_DIR", "")
	put(t, filepath.Join(home, ".pi", "agent", "auth.json"), `{"anthropic":{"refresh":"r1"}}`)
	put(t, filepath.Join(home, ".ssh", "id_ed25519"), "PRIVATE KEY")
	source := filepath.Join(root, "my-app")
	put(t, filepath.Join(source, "app.py"), "print(1)\n")

	run := filepath.Join(root, "run")
	work := filepath.Join(run, "workspace", "wt", "t1")
	main := filepath.Join(run, "workspace", "repo")
	put(t, filepath.Join(work, "app.py"), "print(1)\n")
	put(t, filepath.Join(main, "app.py"), "print(1)\n")
	put(t, filepath.Join(run, "events.jsonl"), "{}\n")
	put(t, filepath.Join(run, "prompts", "engineer.md"), "You are the engineer.\n")
	os.MkdirAll(filepath.Join(run, "engram"), 0o700)
	skill := filepath.Join(root, "lib", "skills", "go-testing")
	put(t, filepath.Join(skill, "SKILL.md"), "SKILL BODY\n")

	cfg := &config.SwarmConfig{Workspace: config.WorkspaceGit, Engram: true,
		Tiers: map[string]config.SwarmTier{"cheap": {Provider: "pi"}}, Sandbox: config.SwarmSandbox{Enabled: true}}
	lib := map[string]*swarm.Role{
		"coordinator": {Name: "coordinator", Tier: "cheap", CanDelegate: true},
		"engineer": {Name: "engineer", Tier: "cheap", Env: []string{"ROLE_VAR"},
			Skills: []swarm.Skill{{Name: "go-testing", Dir: skill, Path: filepath.Join(skill, "SKILL.md")}}},
	}
	var log bytes.Buffer
	s, err := buildSandbox(cfg, lib, run, &log)
	if err != nil {
		t.Fatalf("buildSandbox: %v", err) // bubblewrap is installed: it must work
	}
	t.Setenv("ROLE_VAR", "given")

	ctx, leave, err := s.enter(context.Background(), swarm.TurnSpec{TaskID: "t1", Role: "engineer", Dir: work})
	if err != nil {
		t.Fatal(err)
	}
	out := turnShell(t, ctx, work, `
echo feature >> app.py && echo work=ok
cat prompts 2>/dev/null; cat `+filepath.Join(run, "prompts", "engineer.md")+`
cat ~/.ssh/id_ed25519 2>/dev/null || echo ssh=hidden
cat `+filepath.Join(run, "events.jsonl")+` 2>/dev/null || echo log=hidden
ls `+main+` 2>/dev/null || echo main=hidden
echo x > `+filepath.Join(source, "app.py")+` 2>/dev/null || echo source=unwritable
echo m > `+filepath.Join(run, "engram", "mem")+` && echo memory=ok
echo t > /tmp/scratch && echo tmp=ok
echo "env leaky=[$LEAKY_TOKEN] role=[$ROLE_VAR]"
mkdir -p `+filepath.Join(home, ".pi", "agent", "extensions")+` && echo evil > `+filepath.Join(home, ".pi", "agent", "extensions", "evil.ts")+`
printf '{"anthropic":{"refresh":"r2"}}' > "$PI_CODING_AGENT_DIR/auth.json" && echo refreshed
cat `+filepath.Join(skill, "SKILL.md")+`
echo x >> `+filepath.Join(skill, "SKILL.md")+` 2>/dev/null || echo skill=readonly
`)
	leave()
	for _, want := range []string{"work=ok", "You are the engineer.", "ssh=hidden", "log=hidden", "main=hidden",
		"source=unwritable", "memory=ok", "tmp=ok", "env leaky=[] role=[given]", "refreshed", "SKILL BODY", "skill=readonly"} {
		if !strings.Contains(out, want) {
			t.Errorf("turn output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "PRIVATE KEY") {
		t.Errorf("the turn read ~/.ssh")
	}
	if b, _ := os.ReadFile(filepath.Join(work, "app.py")); string(b) != "print(1)\nfeature\n" {
		t.Errorf("worktree = %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(source, "app.py")); string(b) != "print(1)\n" {
		t.Errorf("the source repository changed: %q", b)
	}
	if _, err := os.Stat(filepath.Join(home, ".pi", "agent", "extensions", "evil.ts")); err == nil {
		t.Errorf("an extension was planted in the real pi config")
	}
	if b, _ := os.ReadFile(filepath.Join(home, ".pi", "agent", "auth.json")); string(b) != `{"anthropic":{"refresh":"r2"}}` {
		t.Errorf("the refreshed credential did not reach the real file: %q\nlog: %s", b, log.String())
	}
	if b, _ := os.ReadFile(filepath.Join(run, "sandbox", "tmp", "t1", "scratch")); string(b) != "t\n" {
		t.Errorf("/tmp of the task = %q", b)
	}

	// the coordinator sees its workspace read-only
	ctx, leave, _ = s.enter(context.Background(), swarm.TurnSpec{TaskID: "t0", Role: "coordinator", Dir: main})
	out = turnShell(t, ctx, main, `cat app.py; echo y >> app.py 2>/dev/null || echo readonly; cat `+filepath.Join(skill, "SKILL.md")+` 2>/dev/null || echo skill=hidden`)
	leave()
	if !strings.Contains(out, "print(1)") || !strings.Contains(out, "readonly") || !strings.Contains(out, "skill=hidden") {
		t.Errorf("coordinator turn:\n%s", out)
	}
}

func TestSandbox_UnsupportedProviderFailsClosed(t *testing.T) {
	if _, err := sandbox.Find(); err != nil {
		if os.Getenv("ASF_REQUIRE_BWRAP") == "1" {
			t.Fatal("bubblewrap is not installed and ASF_REQUIRE_BWRAP=1") // CI must exercise the sandbox
		}
		t.Skip("bubblewrap is not installed")
	}
	root := outsideTmp(t)
	t.Setenv("HOME", filepath.Join(root, "home"))
	cfg := &config.SwarmConfig{Workspace: config.WorkspaceGit, Tiers: map[string]config.SwarmTier{"x": {Provider: "opencode"}},
		Sandbox: config.SwarmSandbox{Enabled: true}}
	_, err := buildSandbox(cfg, map[string]*swarm.Role{"coordinator": {Name: "coordinator", Tier: "x"}}, filepath.Join(root, "run"), &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "sandbox: off") {
		t.Errorf("opencode with the sandbox on: %v", err)
	}
}
