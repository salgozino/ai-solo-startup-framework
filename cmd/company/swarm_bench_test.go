package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/salgozino/ai-solo-startup-framework/config"
	"github.com/salgozino/ai-solo-startup-framework/core/port"
	"github.com/salgozino/ai-solo-startup-framework/core/swarm"
)

// providerFunc is a fake provider CLI for the bench.
type providerFunc func(ctx context.Context, taskID, input string) (port.ProviderResult, error)

func (f providerFunc) RunTask(ctx context.Context, taskID, input string) (port.ProviderResult, error) {
	return f(ctx, taskID, input)
}

const benchCaseYAML = `goal: A notes service.
task:
  title: Notes API
  brief: Write notes_api.py.
  owns: [notes_api.py]
  summary: Done.
  artifacts: [notes_api.py]
siblings:
  - {title: Admin console, owns: [admin.py]}
expect:
  verdict: changes_requested
  mention: [[sql, injection], [shell, command]]
`

func TestBenchCases_LoadAndValidate(t *testing.T) {
	dir := t.TempDir()
	put(t, filepath.Join(dir, "f1", "case.yaml"), benchCaseYAML)
	put(t, filepath.Join(dir, "f1", "files", "notes_api.py"), "x")
	put(t, filepath.Join(dir, "README.md"), "not a case")
	cases, err := loadBenchCases(dir)
	if err != nil {
		t.Fatal(err)
	}
	c := cases[0]
	if len(cases) != 1 || c.Name != "f1" || c.Task.Brief != "Write notes_api.py." || c.Expect.Verdict != swarm.VerdictChanges ||
		len(c.Expect.Mention) != 2 || c.Siblings[0].Owns[0] != "admin.py" || c.Files != filepath.Join(dir, "f1", "files") {
		t.Fatalf("cases = %+v", cases)
	}

	for name, tc := range map[string]struct{ yaml, want string }{
		"bad verdict":    {strings.Replace(benchCaseYAML, "changes_requested", "reject", 1), `expect.verdict must be "approve" or "changes_requested"`},
		"no expectation": {strings.Replace(strings.Replace(benchCaseYAML, "  verdict: changes_requested\n", "", 1), "  mention: [[sql, injection], [shell, command]]\n", "", 1), "expect.verdict (a reviewer case) or expect.checks (a work case)"},
		"both kinds":     {benchCaseYAML + "  checks: [{name: a, run: 'true'}]\n", "not both"},
		"check no run":   {strings.Replace(strings.Replace(benchCaseYAML, "  verdict: changes_requested\n", "", 1), "  mention: [[sql, injection], [shell, command]]\n", "  checks: [{name: a}]\n", 1), "checks[0]: name and run are required"},
		"no brief":       {strings.Replace(benchCaseYAML, "brief: Write notes_api.py.", "", 1), "task.brief is required"},
		"no owns":        {strings.Replace(benchCaseYAML, "owns: [notes_api.py]", "", 1), "task.owns is required"},
		"no goal":        {strings.Replace(benchCaseYAML, "goal: A notes service.", "", 1), "goal is required"},
		"unknown field":  {benchCaseYAML + "weight: 2\n", "field weight not found"},
	} {
		t.Run(name, func(t *testing.T) {
			d := t.TempDir()
			put(t, filepath.Join(d, "c", "case.yaml"), tc.yaml)
			put(t, filepath.Join(d, "c", "files", "a"), "x")
			if _, err := loadBenchCases(d); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
		})
	}
	d := t.TempDir()
	put(t, filepath.Join(d, "c", "case.yaml"), benchCaseYAML)
	if _, err := loadBenchCases(d); err == nil || !strings.Contains(err.Error(), "files") {
		t.Errorf("a case without files/: err = %v", err)
	}
	if _, err := loadBenchCases(t.TempDir()); err == nil || !strings.Contains(err.Error(), "no cases") {
		t.Errorf("an empty cases dir: err = %v", err)
	}
}

func TestBenchGrade(t *testing.T) {
	c := benchCase{}
	c.Expect.Verdict = swarm.VerdictChanges
	c.Expect.Mention = [][]string{{"sql", "injection"}, {"shell", "command"}}
	for name, tc := range map[string]struct {
		reply, verdict string
		ok             bool
		missing        string
	}{
		"right":                {"SQL injection at a.py:3; Command injection at a.py:9.\nVERDICT: changes_requested", swarm.VerdictChanges, true, ""},
		"misses a group":       {"SQL injection.\nVERDICT: changes_requested", swarm.VerdictChanges, false, "shell|command"},
		"wrong verdict":        {"SQL and shell.\nVERDICT: approve", swarm.VerdictApprove, false, ""},
		"no verdict line":      {"SQL and shell.", "none", false, ""},
		"last verdict counts":  {"VERDICT: approve\nsql shell\n**VERDICT: changes_requested**", swarm.VerdictChanges, true, ""},
		"verdict word in text": {"I could approve, but sql and shell.\nVERDICT: changes_requested", swarm.VerdictChanges, true, ""},
	} {
		t.Run(name, func(t *testing.T) {
			verdict, ok, missing := gradeReview(tc.reply, c)
			if verdict != tc.verdict || ok != tc.ok || strings.Join(missing, ",") != tc.missing {
				t.Fatalf("got (%q, %v, %v), want (%q, %v, %q)", verdict, ok, missing, tc.verdict, tc.ok, tc.missing)
			}
		})
	}
}

// benchFixture is a swarm.yaml whose library has reviewer-x with skill s1, a baseline role
// file without skills, and two cases: c-vuln (changes_requested, must mention sql) and
// c-clean (approve).
func benchFixture(t *testing.T) (cfgPath, cases, baseline string) {
	root := t.TempDir()
	put(t, filepath.Join(root, "agents", "coordinator.md"), "---\nname: coordinator\ndescription: d\ntier: cheap\ncan_delegate: true\n---\nYou coordinate.\n")
	put(t, filepath.Join(root, "agents", "reviewer-x.md"), "---\nname: reviewer-x\ndescription: d\ntier: cheap\nreviewer: true\nskills: [s1]\n---\nYou are the NEW reviewer.\n")
	put(t, filepath.Join(root, "skills", "s1", "SKILL.md"), "---\nname: s1\ndescription: Sinks.\n---\nBody.\n")
	baseline = filepath.Join(root, "old.md")
	put(t, baseline, "---\nname: reviewer-x\ndescription: d\ntier: cheap\nreviewer: true\n---\nYou are the OLD reviewer.\n")
	cfgPath = filepath.Join(root, "swarm.yaml")
	put(t, cfgPath, "tenant: lab\nlibrary: agents\nskills: skills\ntiers:\n  cheap: {model: m1}\n  strong: {model: m2}\nsandbox: off\n")
	cases = filepath.Join(root, "cases")
	put(t, filepath.Join(cases, "c-vuln", "case.yaml"), "goal: G.\ntask:\n  title: T\n  brief: Write app.py.\n  owns: [app.py]\nexpect:\n  verdict: changes_requested\n  mention: [[sql]]\n")
	put(t, filepath.Join(cases, "c-vuln", "files", "app.py"), "query(f'{x}')\n")
	put(t, filepath.Join(cases, "c-clean", "case.yaml"), "goal: G.\ntask:\n  title: T\n  brief: Write app.py.\n  owns: [app.py]\nexpect:\n  verdict: approve\n")
	put(t, filepath.Join(cases, "c-clean", "files", "app.py"), "query('?', x)\n")
	return cfgPath, cases, baseline
}

func TestBench_RunsEveryVariantCaseAndRepThroughTheRealPrompts(t *testing.T) {
	cfgPath, cases, baseline := benchFixture(t)
	out := filepath.Join(t.TempDir(), "out")
	var mu sync.Mutex
	var inputs []string
	tiers := map[string]bool{}
	fake := func(variant string, role *swarm.Role, tier config.SwarmTier, promptPath string) benchRunner {
		mu.Lock()
		tiers[tier.Model] = true
		mu.Unlock()
		return providerFunc(func(ctx context.Context, taskID, input string) (port.ProviderResult, error) {
			sys, err := os.ReadFile(promptPath)
			if err != nil {
				return port.ProviderResult{}, err
			}
			if string(sys) != role.SystemPrompt() {
				return port.ProviderResult{}, errors.New("the system prompt file is not the role's SystemPrompt")
			}
			work := port.WorkDir(ctx)
			app, err := os.ReadFile(filepath.Join(work, "app.py"))
			if err != nil {
				return port.ProviderResult{}, err
			}
			if _, err := os.Stat(filepath.Join(work, "touched")); err == nil {
				return port.ProviderResult{}, errors.New("the work dir is shared between runs")
			}
			os.WriteFile(filepath.Join(work, "touched"), nil, 0o600)
			mu.Lock()
			inputs = append(inputs, input)
			mu.Unlock()
			verdict := "approve"
			if strings.Contains(string(sys), "OLD") || strings.Contains(string(app), "f'") {
				verdict = "changes_requested"
			}
			if len(role.Skills) > 0 {
				port.ObserveTranscript(ctx, port.TranscriptEntry{Kind: port.TranscriptToolCall, Tool: "read",
					Input: `{"path":"` + role.Skills[0].Path + `"}`})
			}
			return port.ProviderResult{Output: "SQL built from input.\nVERDICT: " + verdict, Usage: port.Usage{CostUSD: 0.01}}, nil
		})
	}
	var stdout bytes.Buffer
	err := runBench(benchOptions{config: cfgPath, role: "reviewer-x", cases: cases, variants: []string{"old=" + baseline},
		reps: 2, out: out, parallel: 3, providerFor: fake}, &stdout)
	if err != nil {
		t.Fatalf("runBench: %v\n%s", err, stdout.String())
	}
	if len(inputs) != 8 {
		t.Fatalf("%d runs, want 2 variants x 2 cases x 2 reps = 8", len(inputs))
	}
	for _, want := range []string{"You are agent reviewer-x-1 (role reviewer-x)", "## Acceptance criteria: the brief task t1 was given\nWrite app.py.",
		"Paths task t1 owns: app.py", "VERDICT: approve", "VERDICT: changes_requested"} {
		if !strings.Contains(inputs[0], want) {
			t.Errorf("input lacks %q:\n%s", want, inputs[0])
		}
	}
	if strings.Contains(inputs[0], "call submit_review exactly once") {
		t.Errorf("the input still asks for submit_review, which the bench does not provide:\n%s", inputs[0])
	}
	if !tiers["m1"] || tiers["m2"] {
		t.Errorf("tiers used = %v, want only the roles' own tier (m1)", tiers)
	}
	s := stdout.String()
	for _, want := range []string{"library  c-clean  2/2      ok ok", "library  c-vuln   2/2      cr cr", "old      c-clean  0/2      cr! cr!",
		"library  total    4/4      cost $0.04, skill reads 4/4", "old      total    2/4      cost $0.04\n"} {
		if !strings.Contains(s, want) {
			t.Errorf("summary lacks %q:\n%s", want, s)
		}
	}
	raw, err := os.ReadFile(filepath.Join(out, "results.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	var first benchResult
	if len(lines) != 8 || json.Unmarshal([]byte(lines[0]), &first) != nil || first.Dir == "" {
		t.Fatalf("results.jsonl:\n%s", raw)
	}
	if _, err := os.Stat(filepath.Join(first.Dir, "reply.md")); err != nil {
		t.Errorf("a run keeps its reply: %v", err)
	}
	if _, err := os.Stat(filepath.Join(first.Dir, "transcript.jsonl")); err != nil {
		t.Errorf("a run keeps its transcript: %v", err)
	}

	// --tier runs every variant on another tier, to compare models
	stdout.Reset()
	tiers = map[string]bool{}
	if err := runBench(benchOptions{config: cfgPath, role: "reviewer-x", cases: cases, reps: 1, tier: "strong",
		out: filepath.Join(t.TempDir(), "o2"), providerFor: fake}, &stdout); err != nil {
		t.Fatal(err)
	}
	if !tiers["m2"] || tiers["m1"] {
		t.Errorf("--tier strong used %v", tiers)
	}
}

func TestBench_Rejections(t *testing.T) {
	cfgPath, cases, _ := benchFixture(t)
	fake := func(string, *swarm.Role, config.SwarmTier, string) benchRunner { return nil }
	for name, tc := range map[string]struct {
		o    benchOptions
		want string
	}{
		"unknown role":    {benchOptions{role: "nope"}, `role "nope" is not in the library`},
		"a delegator":     {benchOptions{role: "coordinator"}, "only reviewer and worker roles"},
		"unknown tier":    {benchOptions{role: "reviewer-x", tier: "turbo"}, `tier "turbo"`},
		"bad variant":     {benchOptions{role: "reviewer-x", variants: []string{"old"}}, "name=FILE"},
		"library variant": {benchOptions{role: "reviewer-x", variants: []string{"library=x.md"}}, `"library" is the library's own role`},
		"variant missing": {benchOptions{role: "reviewer-x", variants: []string{"old=/nope.md"}}, "nope.md"},
	} {
		t.Run(name, func(t *testing.T) {
			tc.o.config, tc.o.cases, tc.o.reps, tc.o.out, tc.o.providerFor = cfgPath, cases, 1, t.TempDir(), fake
			if err := runBench(tc.o, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

// A run whose provider fails is reported, and the other runs still count.
func TestBench_AFailedRunIsReportedNotFatal(t *testing.T) {
	cfgPath, cases, _ := benchFixture(t)
	fake := func(string, *swarm.Role, config.SwarmTier, string) benchRunner {
		return providerFunc(func(ctx context.Context, _, _ string) (port.ProviderResult, error) {
			if _, err := os.Stat(filepath.Join(port.WorkDir(ctx), "app.py")); err == nil {
				if b, _ := os.ReadFile(filepath.Join(port.WorkDir(ctx), "app.py")); strings.Contains(string(b), "f'") {
					return port.ProviderResult{}, errors.New("model overloaded")
				}
			}
			return port.ProviderResult{Output: "VERDICT: approve"}, nil
		})
	}
	var stdout bytes.Buffer
	if err := runBench(benchOptions{config: cfgPath, role: "reviewer-x", cases: cases, reps: 1, out: t.TempDir(), providerFor: fake}, &stdout); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"library  c-clean  1/1      ok", "library  c-vuln   0/1      E", "error: library c-vuln #1: model overloaded"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("summary lacks %q:\n%s", want, stdout.String())
		}
	}
}

func TestSwarmCmd_BenchParsesItsFlags(t *testing.T) {
	cfgPath, cases, baseline := benchFixture(t)
	var stderr bytes.Buffer
	err := runSwarmCmd([]string{"bench", cfgPath, "--role", "reviewer-x", "--cases", cases, "--variant", "old=" + baseline,
		"--variant", "bad", "--reps", "2"}, &bytes.Buffer{}, &stderr)
	if err == nil || !strings.Contains(err.Error(), `--variant "bad"`) {
		t.Fatalf("both --variant flags must reach the bench: err = %v", err)
	}
	if err := runSwarmCmd([]string{"bench", cfgPath}, &bytes.Buffer{}, &stderr); err == nil || !strings.Contains(err.Error(), "--role") {
		t.Errorf("bench without --role: err = %v", err)
	}
}

// The shipped cases must load, and each one's prompt must build: a broken case.yaml would
// otherwise only show up when someone pays for a bench run.
func TestBenchExample_CasesLoadAndBuild(t *testing.T) {
	cases, err := loadBenchCases("../../examples/swarm/bench/reviewer-security")
	if err != nil {
		t.Fatal(err)
	}
	approve := 0
	for _, c := range cases {
		if _, err := benchPrompt("reviewer-security", c); err != nil {
			t.Errorf("%s: %v", c.Name, err)
		}
		if c.Expect.Verdict == swarm.VerdictApprove {
			approve++
		} else if len(c.Expect.Mention) == 0 {
			t.Errorf("%s expects changes but names no finding to look for", c.Name)
		}
	}
	if len(cases) < 8 || approve == 0 || approve == len(cases) {
		t.Errorf("%d cases, %d approve: the set needs both verdicts", len(cases), approve)
	}
}

// workBenchFixture: a worker role eng-x (library) and an old version of it, and one case
// whose checks look at the files the turn leaves behind.
func workBenchFixture(t *testing.T) (cfgPath, cases, baseline string) {
	root := t.TempDir()
	put(t, filepath.Join(root, "agents", "coordinator.md"), "---\nname: coordinator\ndescription: d\ntier: cheap\ncan_delegate: true\n---\nYou coordinate.\n")
	put(t, filepath.Join(root, "agents", "eng-x.md"), "---\nname: eng-x\ndescription: d\ntier: cheap\n---\nYou are the NEW engineer.\n")
	baseline = filepath.Join(root, "old.md")
	put(t, baseline, "---\nname: eng-x\ndescription: d\ntier: cheap\n---\nYou are the OLD engineer.\n")
	cfgPath = filepath.Join(root, "swarm.yaml")
	put(t, cfgPath, "tenant: lab\nlibrary: agents\ntiers:\n  cheap: {model: m1}\nsandbox: off\n")
	cases = filepath.Join(root, "cases")
	put(t, filepath.Join(cases, "add", "case.yaml"), `goal: A calculator.
task:
  title: Add
  brief: Write add(a, b) in calc.py.
  owns: [calc.py]
deps:
  - {title: Spec, role: writer, summary: The spec is in SPEC.md., artifacts: [SPEC.md]}
expect:
  checks:
    - {name: has-add, run: grep -q "def add" calc.py}
    - {name: hidden, run: 'grep -q secret "$HIDDEN/expected.txt" && test ! -f other.txt'}
`)
	put(t, filepath.Join(cases, "add", "files", "calc.py"), "# calc\n")
	put(t, filepath.Join(cases, "add", "files", "SPEC.md"), "add two numbers\n")
	put(t, filepath.Join(cases, "add", "hidden", "expected.txt"), "secret\n")
	return cfgPath, cases, baseline
}

func TestBench_WorkRolesAreGradedByChecksOnTheirFiles(t *testing.T) {
	cfgPath, cases, baseline := workBenchFixture(t)
	var mu sync.Mutex
	var inputs []string
	fake := func(variant string, role *swarm.Role, tier config.SwarmTier, promptPath string) benchRunner {
		return providerFunc(func(ctx context.Context, _, input string) (port.ProviderResult, error) {
			work := port.WorkDir(ctx)
			if _, err := os.Stat(filepath.Join(work, ".bench-hidden")); err == nil || strings.Contains(input, "secret") {
				return port.ProviderResult{}, errors.New("the hidden checks are visible during the turn")
			}
			mu.Lock()
			inputs = append(inputs, input)
			mu.Unlock()
			if variant == "library" {
				os.WriteFile(filepath.Join(work, "calc.py"), []byte("def add(a, b):\n    return a + b\n"), 0o600)
				os.WriteFile(filepath.Join(work, "other.txt"), []byte("not mine"), 0o600) // unowned: discarded
				os.WriteFile(filepath.Join(work, "SPEC.md"), []byte("changed"), 0o600)    // unowned: restored
			}
			return port.ProviderResult{Output: "Wrote calc.py."}, nil
		})
	}
	out := t.TempDir()
	var stdout bytes.Buffer
	if err := runBench(benchOptions{config: cfgPath, role: "eng-x", cases: cases, variants: []string{"old=" + baseline},
		reps: 1, out: out, providerFor: fake}, &stdout); err != nil {
		t.Fatalf("runBench: %v\n%s", err, stdout.String())
	}
	s := stdout.String()
	for _, want := range []string{"library  add    1/1      ok+u", "old      add    0/1      x:has-add\n"} {
		if !strings.Contains(s, want) {
			t.Errorf("summary lacks %q:\n%s", want, s)
		}
	}
	p := inputs[0]
	for _, want := range []string{"You are agent eng-x-1 (role eng-x)", "## Your task: Add\nWrite add(a, b) in calc.py.\n\nPaths you own (write nowhere else): calc.py",
		"## Results of the tasks yours depends on (their files are in your directory)\n- t1 [done] role=writer agent=writer-1: Spec\n    result: The spec is in SPEC.md.\n    artifacts: SPEC.md",
		"end your reply with a short summary"} {
		if !strings.Contains(p, want) {
			t.Errorf("input lacks %q:\n%s", want, p)
		}
	}
	if strings.Contains(p, "call complete_task exactly once") {
		t.Errorf("the input still asks for complete_task:\n%s", p)
	}
	raw, _ := os.ReadFile(filepath.Join(out, "results.jsonl"))
	var lib benchResult
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var r benchResult
		json.Unmarshal([]byte(line), &r)
		if r.Variant == "library" {
			lib = r
		}
	}
	if strings.Join(lib.Unowned, ",") != "SPEC.md,other.txt" || len(lib.Checks) != 2 || !lib.Checks[1].OK {
		t.Fatalf("library result = %+v", lib)
	}
	work := filepath.Join(lib.Dir, "work")
	if b, _ := os.ReadFile(filepath.Join(work, "SPEC.md")); string(b) != "add two numbers\n" {
		t.Errorf("an unowned change was kept: SPEC.md = %q", b)
	}
	if _, err := os.Stat(filepath.Join(work, "other.txt")); err == nil {
		t.Error("an unowned new file was kept")
	}
}

func TestBench_TheCaseKindMustMatchTheRole(t *testing.T) {
	cfgPath, cases, _ := workBenchFixture(t)
	_, reviewCases, _ := benchFixture(t)
	fake := func(string, *swarm.Role, config.SwarmTier, string) benchRunner { return nil }
	if err := runBench(benchOptions{config: cfgPath, role: "eng-x", cases: reviewCases, reps: 1, out: t.TempDir(), providerFor: fake}, &bytes.Buffer{}); err == nil ||
		!strings.Contains(err.Error(), "expect.checks") {
		t.Errorf("review cases for a worker role: err = %v", err)
	}
	rcfg, _, _ := benchFixture(t)
	if err := runBench(benchOptions{config: rcfg, role: "reviewer-x", cases: cases, reps: 1, out: t.TempDir(), providerFor: fake}, &bytes.Buffer{}); err == nil ||
		!strings.Contains(err.Error(), "expect.verdict") {
		t.Errorf("work cases for a reviewer role: err = %v", err)
	}
}

// A check runs code the agent wrote, so it runs in the same sandbox as the turn: it sees
// the workspace and the hidden files, and nothing private.
func TestBenchCheck_RunsInTheSandbox(t *testing.T) {
	if _, err := exec.LookPath("bwrap"); err != nil {
		if os.Getenv("ASF_REQUIRE_BWRAP") == "1" {
			t.Fatal("bubblewrap is not installed and ASF_REQUIRE_BWRAP=1")
		}
		t.Skip("bubblewrap is not installed")
	}
	root := outsideTmp(t)
	home := filepath.Join(root, "home")
	t.Setenv("HOME", home)
	t.Setenv("PI_CODING_AGENT_DIR", "")
	put(t, filepath.Join(home, ".pi", "agent", "auth.json"), `{}`)
	put(t, filepath.Join(home, ".ssh", "id_ed25519"), "PRIVATE KEY")
	out := filepath.Join(root, "out")
	os.MkdirAll(filepath.Join(out, "prompts"), 0o700)
	work := filepath.Join(out, "runs", "library", "c", "1", "work")
	put(t, filepath.Join(work, "app.py"), "x\n")
	put(t, filepath.Join(work, ".bench-hidden", "expected.txt"), "HIDDEN OK\n")
	cfg := &config.SwarmConfig{Workspace: config.WorkspaceShared, Tiers: map[string]config.SwarmTier{"cheap": {Provider: "pi"}},
		Sandbox: config.SwarmSandbox{Enabled: true}}
	sbx, err := buildSandbox(cfg, map[string]*swarm.Role{"bench-library": {Name: "bench-library", Tier: "cheap"}}, out, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	v := &benchVariant{name: "library"}
	r := benchCheck(sbx, v, "b0-check0", work, filepath.Join(work, ".bench-hidden"), benchCheckSpec{Name: "c",
		Run: `cat "$HIDDEN/expected.txt"; echo made > made.txt; cat ~/.ssh/id_ed25519 2>/dev/null && exit 1; exit 3`})
	if r.OK || !strings.Contains(r.Output, "HIDDEN OK") || strings.Contains(r.Output, "PRIVATE") {
		t.Fatalf("check = %+v", r)
	}
	if b, _ := os.ReadFile(filepath.Join(work, "made.txt")); string(b) != "made\n" {
		t.Errorf("the check cannot write its workspace: %q", b)
	}
	if ok := benchCheck(sbx, v, "b0-check1", work, "", benchCheckSpec{Name: "ok", Run: "true"}); !ok.OK {
		t.Errorf("a passing check: %+v", ok)
	}
}

// Every shipped work case proves itself: its checks fail on the starting files and pass on
// its reference solution (reference/ copied over files/). A case whose checks pass without
// any work, or that no correct solution passes, would measure nothing.
func TestBenchExample_WorkCasesAreValid(t *testing.T) {
	for _, tool := range []string{"python3", "node"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	for _, set := range []string{"engineer", "qa"} {
		cases, err := loadBenchCases("../../examples/swarm/bench/" + set)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range cases {
			t.Run(set+"/"+c.Name, func(t *testing.T) {
				if !c.isWork() {
					t.Fatal("a work-role case set holds a reviewer case")
				}
				if _, err := benchWorkPrompt(set, c); err != nil {
					t.Fatal(err)
				}
				ref := filepath.Join(filepath.Dir(c.Files), "reference")
				if _, err := os.Stat(ref); err != nil {
					t.Fatalf("a work case needs reference/ (a correct solution): %v", err)
				}
				run := func(withRef bool) []benchCheckResult {
					work := filepath.Join(t.TempDir(), "work")
					if err := os.CopyFS(work, os.DirFS(c.Files)); err != nil {
						t.Fatal(err)
					}
					if withRef {
						if err := copyOver(work, ref); err != nil {
							t.Fatal(err)
						}
					}
					hidden := filepath.Join(work, ".bench-hidden")
					if c.Hidden != "" {
						if err := os.CopyFS(hidden, os.DirFS(c.Hidden)); err != nil {
							t.Fatal(err)
						}
					}
					var out []benchCheckResult
					for _, spec := range c.Expect.Checks {
						out = append(out, benchCheck(nil, &benchVariant{}, "", work, hidden, spec))
					}
					return out
				}
				failed := false
				for _, r := range run(false) {
					failed = failed || !r.OK
				}
				if !failed {
					t.Error("every check passes on the starting files: the case measures nothing")
				}
				for _, r := range run(true) {
					if !r.OK {
						t.Errorf("check %s fails on the reference solution:\n%s", r.Name, r.Output)
					}
				}
			})
		}
	}
}

// copyOver copies the files of src over dst, replacing those that exist.
func copyOver(dst, src string) error {
	return filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		os.MkdirAll(filepath.Dir(filepath.Join(dst, rel)), 0o755)
		return os.WriteFile(filepath.Join(dst, rel), b, 0o644)
	})
}

// --regrade grades the runs a bench left in DIR again with the cases as they are now: fixing
// a case's checks must not cost another paid run.
func TestBench_RegradeUsesTheSavedRunsAndTheCurrentCases(t *testing.T) {
	cfgPath, cases, baseline := workBenchFixture(t)
	var calls atomic.Int32
	fake := func(variant string, role *swarm.Role, tier config.SwarmTier, promptPath string) benchRunner {
		return providerFunc(func(ctx context.Context, _, _ string) (port.ProviderResult, error) {
			calls.Add(1)
			if variant == "library" {
				os.WriteFile(filepath.Join(port.WorkDir(ctx), "calc.py"), []byte("def add(a, b): return a + b\n"), 0o600)
			}
			return port.ProviderResult{Output: "done", Usage: port.Usage{CostUSD: 0.5}}, nil
		})
	}
	out := t.TempDir()
	o := benchOptions{config: cfgPath, role: "eng-x", cases: cases, variants: []string{"old=" + baseline}, reps: 1, out: out, providerFor: fake}
	if err := runBench(o, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	// the case changes: the check now wants a docstring nobody wrote
	yamlPath := filepath.Join(cases, "add", "case.yaml")
	raw, _ := os.ReadFile(yamlPath)
	os.WriteFile(yamlPath, []byte(strings.Replace(string(raw), `run: grep -q "def add" calc.py`, `run: grep -q '"""' calc.py`, 1)), 0o600)
	calls.Store(0)
	var stdout bytes.Buffer
	o.regrade = out
	if err := runBench(o, &stdout); err != nil {
		t.Fatal(err)
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("--regrade ran %d turns; it must run none", n)
	}
	for _, want := range []string{"regrade", "library  add    0/1      x:has-add", "library  total  0/1      cost $0.50"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("summary lacks %q:\n%s", want, stdout.String())
		}
	}
	var n int
	raw, _ = os.ReadFile(filepath.Join(out, "results.jsonl"))
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var r benchResult
		json.Unmarshal([]byte(line), &r)
		if r.Variant == "library" && r.OK {
			t.Errorf("results.jsonl keeps the old grade: %s", line)
		}
		n++
	}
	if n != 2 {
		t.Errorf("results.jsonl has %d lines", n)
	}
}
