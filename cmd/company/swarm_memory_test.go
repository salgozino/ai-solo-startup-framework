package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/salgozino/ai-solo-startup-framework/adapters/gitworkspace"
	"github.com/salgozino/ai-solo-startup-framework/core/port/fake"
)

// fakeEngram installs a stand-in for the engram CLI that records its arguments, one per
// line, and its ENGRAM_DATA_DIR. It returns the record file.
func fakeEngram(t *testing.T, fail bool) string {
	t.Helper()
	dir := t.TempDir()
	rec := filepath.Join(dir, "calls.txt")
	exit := "0"
	if fail {
		exit = "3"
	}
	script := "#!/bin/sh\n{ echo \"DATA_DIR=$ENGRAM_DATA_DIR\"; echo \"NO_UPDATE=$ENGRAM_NO_UPDATE_CHECK\"; for a in \"$@\"; do printf '%s\\n--\\n' \"$a\"; done; } >> " + rec + "\necho 'Saved observation #42'\nexit " + exit + "\n"
	bin := filepath.Join(dir, "engram")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	prev := engramPath
	engramPath = func() (string, error) { return bin, nil }
	t.Cleanup(func() { engramPath = prev })
	t.Setenv("ENGRAM_DATA_DIR", "/should/not/leak")
	return rec
}

func TestMemorySummary_ASeededRunIsSavedUnderTheRepositorysName(t *testing.T) {
	rec := fakeEngram(t, false)
	src := project(t) // a git repository named after its temp dir
	seed, err := gitworkspace.InspectSource(src, "")
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := swarmFixture(t, "plan_approval: false\n")
	dir := filepath.Join(t.TempDir(), "run-a")
	out := &syncBuf{}
	rf := runFile{Config: cfgPath, Swarm: "swarm-run-a", Goal: "add a farewell", Seed: &seed}
	if err := startSwarm(context.Background(), rf, dir, out, swarmOptions{providerFor: withPlay(seedPlay("feat/farewell", false, nil)), gatewayOverride: &fake.Gateway{}}); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	b, _ := os.ReadFile(rec)
	call := string(b)
	repoName := strings.ToLower(filepath.Base(src))
	for _, want := range []string{"DATA_DIR=\n", "NO_UPDATE=1", "save\n--", "--project\n--\n" + repoName + "\n", "--topic\n--\nswarm/run-a\n",
		"--type\n--\nsession_summary\n", "Swarm run run-a ended done: add a farewell", "## Goal\nadd a farewell",
		"Status: done", "farewell added", "delivered as local branch feat/farewell in " + src, "Run directory: " + dir} {
		if !strings.Contains(call, want) {
			t.Errorf("engram call lacks %q:\n%s", want, call)
		}
	}
	if !strings.Contains(out.String(), "memory: summary saved to Engram project "+repoName) {
		t.Errorf("output:\n%s", out.String())
	}
}

func TestMemorySummary_AFailedRunIsSavedTooAndAnEngramFailureDoesNotFailTheRun(t *testing.T) {
	rec := fakeEngram(t, true)
	src := project(t)
	seed, _ := gitworkspace.InspectSource(src, "")
	cfgPath := swarmFixture(t, "plan_approval: false\nlimits:\n  max_turns_per_task: 1\n")
	out := &syncBuf{}
	rf := runFile{Config: cfgPath, Swarm: "swarm-b", Goal: "g", Seed: &seed}
	err := startSwarm(context.Background(), rf, filepath.Join(t.TempDir(), "run-b"), out, swarmOptions{providerFor: withPlay(seedPlay("", true, nil)), gatewayOverride: &fake.Gateway{}})
	if err == nil || !strings.Contains(err.Error(), "ended failed") {
		t.Fatalf("the run should end failed (and only for that): %v", err)
	}
	b, _ := os.ReadFile(rec)
	if !strings.Contains(string(b), "Status: failed") {
		t.Errorf("a failed run must be summarized too:\n%s", b)
	}
	if !strings.Contains(out.String(), "memory: could not save the summary") {
		t.Errorf("the engram failure is not reported:\n%s", out.String())
	}
}

func TestMemorySummary_OffOrNotInstalledSavesNothing(t *testing.T) {
	rec := fakeEngram(t, false)
	cfgPath := swarmFixture(t, "plan_approval: false\nmemory:\n  summary: off\n")
	out := &syncBuf{}
	if err := startSwarm(context.Background(), runFile{Config: cfgPath, Swarm: "s", Goal: "ship the app"}, filepath.Join(t.TempDir(), "r"), out,
		swarmOptions{providerFor: withPlay(seedPlay("", false, nil)), gatewayOverride: &fake.Gateway{}}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(rec); err == nil {
		t.Errorf("summary: off still called engram")
	}
	engramPath = func() (string, error) { return "", exec.ErrNotFound }
	cfgPath = swarmFixture(t, "plan_approval: false\n")
	out = &syncBuf{}
	startSwarm(context.Background(), runFile{Config: cfgPath, Swarm: "s", Goal: "ship the app"}, filepath.Join(t.TempDir(), "r"), out,
		swarmOptions{providerFor: withPlay(seedPlay("", false, nil)), gatewayOverride: &fake.Gateway{}})
	if strings.Contains(out.String(), "memory:") && !strings.Contains(out.String(), "not installed") {
		t.Errorf("output without engram:\n%s", out.String())
	}
}

func TestMemoryProject(t *testing.T) {
	src := project(t)
	seed, _ := gitworkspace.InspectSource(src, "")
	if got := memoryProject(runFile{Seed: &seed}); got != strings.ToLower(filepath.Base(src)) {
		t.Errorf("seeded: %q", got)
	}
	// not seeded: the git repository the command runs from
	t.Chdir(filepath.Join(src))
	os.MkdirAll(filepath.Join(src, "sub"), 0o755)
	t.Chdir(filepath.Join(src, "sub"))
	if got := memoryProject(runFile{}); got != strings.ToLower(filepath.Base(src)) {
		t.Errorf("from inside a repository: %q", got)
	}
	t.Chdir(t.TempDir())
	if got := memoryProject(runFile{}); got != "swarm" {
		t.Errorf("outside a repository: %q", got)
	}
}

// Resuming a run that had already ended changes nothing: no second delivery (it used to
// create <branch>-2) and no second summary.
func TestResumingAnEndedRunDeliversAndSummarizesNothingAgain(t *testing.T) {
	rec := fakeEngram(t, false)
	src := project(t)
	seed, _ := gitworkspace.InspectSource(src, "")
	cfgPath := swarmFixture(t, "plan_approval: false\n")
	dir := filepath.Join(t.TempDir(), "run-c")
	rf := runFile{Config: cfgPath, Swarm: "swarm-run-c", Goal: "add a farewell", Seed: &seed}
	opts := func() swarmOptions {
		return swarmOptions{providerFor: withPlay(seedPlay("feat/once", false, nil)), gatewayOverride: &fake.Gateway{}}
	}
	if err := startSwarm(context.Background(), rf, dir, &syncBuf{}, opts()); err != nil {
		t.Fatal(err)
	}
	out := &syncBuf{}
	if err := startSwarm(context.Background(), rf, dir, out, opts()); err != nil {
		t.Fatalf("resume: %v\n%s", err, out.String())
	}
	if branches := gitOut(t, src, "branch"); strings.Contains(branches, "feat/once-2") {
		t.Errorf("resuming an ended run delivered again:\n%s", branches)
	}
	b, _ := os.ReadFile(rec)
	if n := strings.Count(string(b), "save\n--"); n != 1 {
		t.Errorf("engram save called %d times, want 1", n)
	}
	if !strings.Contains(out.String(), "already ended done") {
		t.Errorf("the resume does not say the run had ended:\n%s", out.String())
	}
}
