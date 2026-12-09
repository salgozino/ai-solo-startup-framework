package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/salgozino/ai-solo-startup-framework/adapters/gitworkspace"
	"github.com/salgozino/ai-solo-startup-framework/core/port"
	"github.com/salgozino/ai-solo-startup-framework/core/port/fake"
	"github.com/salgozino/ai-solo-startup-framework/core/swarm"
)

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// project is the user's existing repository: app.py on branch "work" (checked out).
func project(t *testing.T) string {
	t.Helper()
	src := t.TempDir()
	gitOut(t, src, "init", "-q", "-b", "work")
	os.WriteFile(filepath.Join(src, "app.py"), []byte("def greet():\n    return 'hi'\n"), 0o644)
	gitOut(t, src, "add", ".")
	gitOut(t, src, "commit", "-q", "-m", "app")
	return src
}

// seedPlay: the coordinator proposes branch (if any) and staffs an engineer who edits the
// EXISTING app.py; fail makes the engineer fail instead.
func seedPlay(branch string, fail bool, prompts *[]string) func(*scriptedAgent, context.Context, string, string) (port.ProviderResult, error) {
	return func(a *scriptedAgent, ctx context.Context, taskID, input string) (port.ProviderResult, error) {
		k := a.kernel()
		switch a.role.Name {
		case "coordinator":
			if prompts != nil {
				*prompts = append(*prompts, input)
			}
			if !strings.Contains(input, "have finished") {
				_, err := k.CreateTasks(taskID, swarm.CreateTasksIn{Branch: branch, Tasks: []swarm.NewTask{
					{Key: "code", Title: "Add a farewell", Role: "engineer", Brief: "add bye() to app.py", Outputs: []string{"app.py"}}}})
				return port.ProviderResult{}, err
			}
			_, err := k.CompleteTask(taskID, swarm.CompleteTaskIn{Summary: "farewell added"})
			return port.ProviderResult{}, err
		case "engineer":
			if fail {
				return port.ProviderResult{}, fmt.Errorf("the engineer gave up")
			}
			b, err := os.ReadFile(filepath.Join(port.WorkDir(ctx), "app.py"))
			if err != nil {
				return port.ProviderResult{}, fmt.Errorf("the seeded code is not in my workspace: %w", err)
			}
			os.WriteFile(filepath.Join(port.WorkDir(ctx), "app.py"), append(b, []byte("\ndef bye():\n    return 'bye'\n")...), 0o644)
		}
		_, err := k.CompleteTask(taskID, swarm.CompleteTaskIn{Summary: a.role.Name + " finished"})
		return port.ProviderResult{}, err
	}
}

func seededRun(t *testing.T, src, branch string, play func(*scriptedAgent, context.Context, string, string) (port.ProviderResult, error), extra string) (string, string, error) {
	t.Helper()
	cfgPath := swarmFixture(t, "plan_approval: false\n"+extra)
	dir := filepath.Join(t.TempDir(), "My_Run")
	out := &syncBuf{}
	rf := runFile{Config: cfgPath, Swarm: "swarm-seed", Goal: "add a farewell"}
	// what `swarm run --repo` does before starting
	seed, err := gitworkspace.InspectSource(src, "")
	if err != nil {
		t.Fatal(err)
	}
	rf.Seed, rf.Branch = &seed, branch
	err = startSwarm(context.Background(), rf, dir, out, swarmOptions{providerFor: withPlay(play), gatewayOverride: &fake.Gateway{}})
	return dir, out.String(), err
}

func TestSeededRun_WorksOnTheExistingCodeAndDeliversALocalBranch(t *testing.T) {
	src := project(t)
	os.WriteFile(filepath.Join(src, "notes.txt"), []byte("my wip\n"), 0o644) // uncommitted
	before := gitOut(t, src, "rev-parse", "work")
	var prompts []string
	dir, out, err := seededRun(t, src, "", seedPlay("feat/add-farewell", false, &prompts), "")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "delivered: branch feat/add-farewell in "+src+" (local only, not pushed)") {
		t.Fatalf("output:\n%s", out)
	}
	if got := gitOut(t, src, "show", "feat/add-farewell:app.py"); !strings.Contains(got, "def greet") || !strings.Contains(got, "def bye") {
		t.Errorf("app.py on the branch:\n%s", got)
	}
	if gitOut(t, src, "rev-parse", "--abbrev-ref", "HEAD") != "work" || gitOut(t, src, "rev-parse", "work") != before {
		t.Errorf("the checked-out branch moved")
	}
	if b, _ := os.ReadFile(filepath.Join(src, "notes.txt")); string(b) != "my wip\n" {
		t.Errorf("the user's work in progress changed")
	}
	if !strings.Contains(prompts[0], "copy of the repository "+src) || !strings.Contains(prompts[0], "app.py") {
		t.Errorf("the coordinator was not told about the repository:\n%s", prompts[0])
	}
	var rf runFile
	readJSON(filepath.Join(dir, "run.json"), &rf)
	if rf.Seed == nil || rf.Seed.Repo != src || !rf.Seed.Dirty {
		t.Errorf("run.json seed = %+v", rf.Seed)
	}
	// delivering again by hand never overwrites: it takes the next free name
	var o syncBuf
	if err := deliverByHand(dir, "", &o); err != nil || !strings.Contains(o.String(), "feat/add-farewell-2") {
		t.Errorf("deliver by hand: %v %q", err, o.String())
	}
	evs, _ := swarm.NewLogTailer(filepath.Join(dir, "events.jsonl")).Next()
	delivered := 0
	for _, e := range evs {
		if e.Type == swarm.EvDelivered {
			delivered++
		}
	}
	if delivered != 2 {
		t.Errorf("workspace.delivered events = %d, want 2", delivered)
	}
}

func TestSeededRun_TheHumansBranchWinsAndAFallbackNameExists(t *testing.T) {
	src := project(t)
	_, out, err := seededRun(t, src, "fix/human", seedPlay("feat/agent", false, nil), "")
	if err != nil || !strings.Contains(out, "delivered: branch fix/human ") {
		t.Fatalf("%v\n%s", err, out)
	}
	_, out, err = seededRun(t, src, "", seedPlay("", false, nil), "")
	if err != nil || !strings.Contains(out, "delivered: branch feat/swarm-my-run ") {
		t.Fatalf("fallback: %v\n%s", err, out)
	}
}

func TestSeededRun_AFailedRunIsNotDeliveredUntilAskedTo(t *testing.T) {
	src := project(t)
	dir, out, err := seededRun(t, src, "", seedPlay("feat/try", true, nil), "limits:\n  max_turns_per_task: 1\n")
	if err == nil {
		t.Fatalf("the run should end failed:\n%s", out)
	}
	if !strings.Contains(out, "not delivered") || strings.Contains(gitOut(t, src, "branch"), "feat/try") {
		t.Fatalf("a failed run was delivered:\n%s", out)
	}
	var o syncBuf
	if err := deliverByHand(dir, "fix/partial", &o); err != nil || !strings.Contains(o.String(), "fix/partial") {
		t.Errorf("deliver by hand: %v %q", err, o.String())
	}
	if err := deliverByHand(dir, "bad name", &o); err == nil {
		t.Errorf("an invalid --branch must be refused")
	}
}

func TestSwarmRunFlags_RepoValidation(t *testing.T) {
	cfgPath := swarmFixture(t, "")
	src := project(t)
	cases := map[string][]string{
		"--branch needs --repo": {"--branch", "feat/x1"},
		"--base needs --repo":   {"--base", "main"},
		"--base \"nope\"":       {"--repo", src, "--base", "nope"},
		"use feat/<slug>":       {"--repo", src, "--branch", "feature/x"},
		"not inside a git repo": {"--repo", t.TempDir()},
		"is not a commit":       {"--repo", src, "--ref", "nope"},
	}
	for want, extra := range cases {
		args := append([]string{"run", cfgPath, "--goal", "g", "--run", filepath.Join(t.TempDir(), "r")}, extra...)
		var o syncBuf
		err := runSwarmCmd(args, &o, &o)
		if err == nil || !strings.Contains(err.Error(), strings.Split(want, " ")[0]) {
			t.Errorf("%v: err = %v", extra, err)
		}
	}
	shared := swarmFixture(t, "workspace: shared\n")
	err := runSwarmCmd([]string{"run", shared, "--goal", "g", "--yes", "--repo", src, "--run", filepath.Join(t.TempDir(), "r")}, &syncBuf{}, &syncBuf{})
	if err == nil || !strings.Contains(err.Error(), "--repo needs workspace: git") {
		t.Errorf("shared workspace: %v", err)
	}
}

func TestSeededRun_ABaseShowsThePlannerTheChangeUnderReview(t *testing.T) {
	src := project(t)
	gitOut(t, src, "checkout", "-q", "-b", "feature/bye")
	os.WriteFile(filepath.Join(src, "bye.py"), []byte("def bye(): pass\n"), 0o644)
	gitOut(t, src, "add", ".")
	gitOut(t, src, "commit", "-q", "-m", "bye")
	base := gitOut(t, src, "rev-parse", "work")
	cfgPath := swarmFixture(t, "plan_approval: false\n")
	seed, err := gitworkspace.InspectSource(src, "feature/bye")
	if err != nil {
		t.Fatal(err)
	}
	if seed, err = gitworkspace.ResolveBase(seed, "work"); err != nil {
		t.Fatal(err)
	}
	var prompts []string
	rf := runFile{Config: cfgPath, Swarm: "swarm-review", Goal: "review the change", Seed: &seed}
	out := &syncBuf{}
	dir := filepath.Join(t.TempDir(), "r")
	if err := startSwarm(context.Background(), rf, dir, out, swarmOptions{providerFor: withPlay(seedPlay("", false, &prompts)), gatewayOverride: &fake.Gateway{}}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"## Files changed since work (1)\nA bye.py\n", "git diff " + base + " " + seed.Commit} {
		if !strings.Contains(prompts[0], want) {
			t.Errorf("planning prompt lacks %q:\n%s", want, prompts[0])
		}
	}
	var saved runFile
	readJSON(filepath.Join(dir, "run.json"), &saved)
	if saved.Seed == nil || saved.Seed.Base != "work" || saved.Seed.BaseCommit != base {
		t.Errorf("run.json seed = %+v, want the base kept for resume", saved.Seed)
	}
}
