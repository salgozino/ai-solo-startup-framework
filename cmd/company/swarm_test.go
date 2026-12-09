package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/salgozino/ai-solo-startup-framework/config"
	"github.com/salgozino/ai-solo-startup-framework/core/address"
	"github.com/salgozino/ai-solo-startup-framework/core/port"
	"github.com/salgozino/ai-solo-startup-framework/core/port/fake"
	"github.com/salgozino/ai-solo-startup-framework/core/swarm"
	"github.com/salgozino/ai-solo-startup-framework/transport/swarmapi"
)

// scriptedAgent is a provider stand-in that plays a role by calling the kernel's tools
// and writing files in the turn's working directory, like a real agent CLI would.
type scriptedAgent struct {
	role   *swarm.Role
	kernel func() *swarm.Kernel
	play   func(a *scriptedAgent, ctx context.Context, taskID, input string) (port.ProviderResult, error)
}

func (a *scriptedAgent) RunTask(ctx context.Context, taskID, input string) (port.ProviderResult, error) {
	return a.play(a, ctx, taskID, input)
}
func (a *scriptedAgent) Complete(string, port.TaskResult) error { return nil }
func (a *scriptedAgent) CompleteError(string, error) error      { return nil }
func (a *scriptedAgent) SendTask(context.Context, address.A2AAddress, string, map[string]any, *port.TaskOptions) (string, error) {
	return "", nil
}
func (a *scriptedAgent) Capabilities() port.ProviderCapabilities { return port.ProviderCapabilities{} }

func swarmFixture(t *testing.T, extraYAML string) (cfgPath string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	lib := filepath.Join(dir, "agents")
	os.Mkdir(lib, 0o755)
	role := func(name, extra string) {
		body := fmt.Sprintf("---\nname: %s\ndescription: The %s.\ntier: cheap\n%s---\nYou are the %s.\n", name, name, extra, name)
		if err := os.WriteFile(filepath.Join(lib, name+".md"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	role("coordinator", "can_delegate: true\nallowed_actions: [telegram_send]\n")
	role("engineer", "")
	role("writer", "")
	role("reviewer-qa", "reviewer: true\n")
	cfgPath = filepath.Join(dir, "swarm.yaml")
	yaml := "tenant: acme\nlibrary: agents\ntiers:\n  cheap:\n    model: fake\nrisk_policy:\n  telegram_send:\n    risk: risky\n" + extraYAML
	if err := os.WriteFile(cfgPath, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	return cfgPath
}

// teamPlay: the coordinator plans engineer -> writer (reviewed), then asks to notify the
// owner and closes; workers write a file each; the reviewer approves.
func teamPlay(a *scriptedAgent, ctx context.Context, taskID, input string) (port.ProviderResult, error) {
	k := a.kernel()
	res := port.ProviderResult{Usage: port.Usage{CostUSD: 0.01}}
	write := func(name, content string) error {
		return os.WriteFile(filepath.Join(port.WorkDir(ctx), name), []byte(content), 0o644)
	}
	switch a.role.Name {
	case "coordinator":
		if !strings.Contains(input, "have finished") {
			_, err := k.CreateTasks(taskID, swarm.CreateTasksIn{Tasks: []swarm.NewTask{
				{Key: "code", Title: "Write the code", Role: "engineer", Brief: "write app.txt", Outputs: []string{"app.txt"}},
				{Key: "docs", Title: "Write the docs", Role: "writer", Brief: "write README.md", Outputs: []string{"README.md"},
					Deps: []string{"code"}, ReviewBy: []string{"reviewer-qa"}},
			}})
			return res, err
		}
		res.ActionIntents = []port.ActionIntent{{Kind: "telegram_send", Payload: map[string]any{"body": "the app is ready"}}}
		_, err := k.CompleteTask(taskID, swarm.CompleteTaskIn{Summary: "app and docs delivered", Artifacts: []string{"app.txt", "README.md"}})
		return res, err
	case "engineer":
		if err := write("app.txt", "the app\n"); err != nil {
			return res, err
		}
	case "writer":
		// the writer's worktree must already hold the engineer's merged file
		app, err := os.ReadFile(filepath.Join(port.WorkDir(ctx), "app.txt"))
		if err != nil {
			return res, fmt.Errorf("dependency output not in my workspace: %w", err)
		}
		if err := write("README.md", "docs for: "+string(app)); err != nil {
			return res, err
		}
	case "reviewer-qa":
		_, err := k.SubmitReview(taskID, swarm.SubmitReviewIn{Verdict: swarm.VerdictApprove, Comments: "reads well"})
		return res, err
	}
	_, err := k.CompleteTask(taskID, swarm.CompleteTaskIn{Summary: a.role.Name + " finished"})
	return res, err
}

func withPlay(play func(*scriptedAgent, context.Context, string, string) (port.ProviderResult, error)) func(*swarm.Role, func() *swarm.Kernel) port.Provider {
	return func(role *swarm.Role, kernel func() *swarm.Kernel) port.Provider {
		return &scriptedAgent{role: role, kernel: kernel, play: play}
	}
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// cli runs a `company swarm` client command against run dir and returns its stdout.
func cli(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	err := runSwarmCmd(append(args, "--run", dir), &out, &errOut)
	return out.String(), err
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for: %s", what)
}

func TestSwarmCLI_PlanApprovalRiskVerdictAndDeliveryThroughGitWorktrees(t *testing.T) {
	cfgPath := swarmFixture(t, "")
	dir := filepath.Join(t.TempDir(), "run")
	// a control file left in the run directory by an older version is removed at start
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(dir, "control.json")
	os.WriteFile(legacy, []byte(`{"addr":"127.0.0.1:1","token":"legacy"}`), 0o600)
	gw := &fake.Gateway{}
	out := &syncBuf{}
	done := make(chan error, 1)
	go func() {
		done <- startSwarm(context.Background(), runFile{Config: cfgPath, Swarm: "swarm-test", Goal: "ship the app"}, dir, out,
			swarmOptions{providerFor: withPlay(teamPlay), gatewayOverride: gw})
	}()

	// 1. the plan waits for the human
	eventually(t, "the plan gate", func() bool { return strings.Contains(out.String(), "PLAN of 2 tasks awaits you") })
	status, err := cli(t, dir, "status")
	if err != nil || !strings.Contains(status, "PAUSED (plan)") || !strings.Contains(status, "[pending] engineer — Write the code") {
		t.Fatalf("status at the plan gate (err %v):\n%s", err, status)
	}
	// the token is outside the run directory, where the agents work
	cf, err := swarmapi.ReadControl(dir)
	if err != nil || cf.Token == "" || cf.Run != dir {
		t.Fatalf("control file: %+v, %v", cf, err)
	}
	if p, _ := swarmapi.ControlPath(dir); strings.HasPrefix(p, dir) {
		t.Errorf("control file %s is inside the run directory", p)
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Errorf("legacy <run>/control.json still there: %v", err)
	}
	filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			if b, _ := os.ReadFile(p); strings.Contains(string(b), cf.Token) {
				t.Errorf("%s holds the control token", p)
			}
		}
		return nil
	})
	if got, err := cli(t, dir, "approve"); err != nil || !strings.Contains(got, "plan approved") {
		t.Fatalf("approve: %q, %v", got, err)
	}
	if _, err := cli(t, dir, "approve"); err == nil || !strings.Contains(err.Error(), "no plan is awaiting approval") {
		t.Errorf("second approve: err = %v", err)
	}

	// 2. the coordinator's risky action waits for the human
	eventually(t, "the approval request", func() bool { return strings.Contains(out.String(), "APPROVAL NEEDED") })
	if gw.CallCount() != 0 {
		t.Fatalf("telegram_send ran before the verdict")
	}
	status, _ = cli(t, dir, "status")
	if !strings.Contains(status, `wants telegram_send: "the app is ready"`) {
		t.Errorf("status does not show the pending action:\n%s", status)
	}
	if _, err := cli(t, dir, "verdict", "t0", "maybe"); err == nil {
		t.Errorf("a verdict other than approve/reject must be refused")
	}
	if _, err := cli(t, dir, "verdict", "t0", "approve"); err != nil {
		t.Fatal(err)
	}

	// 3. the swarm finishes and the work of both worktrees is in the result directory
	if err := <-done; err != nil {
		t.Fatalf("swarm: %v\n%s", err, out.String())
	}
	if m, _ := gw.LastCall(); gw.CallCount() != 1 || m.Body != "the app is ready" {
		t.Errorf("gateway calls = %d, last = %+v", gw.CallCount(), m)
	}
	result := filepath.Join(dir, "workspace", "repo")
	if b, _ := os.ReadFile(filepath.Join(result, "README.md")); string(b) != "docs for: the app\n" {
		t.Errorf("README.md in the result = %q", b)
	}
	for _, want := range []string{"t2 writer-1 in review by reviewer-qa", "reviewed t2: approve", "FINISHED done", "result: " + result} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	// the control file is gone with the swarm, and clients say so
	if _, err := cli(t, dir, "status"); err == nil || !strings.Contains(err.Error(), "no swarm is running") {
		t.Errorf("status after the end: err = %v", err)
	}
	if _, err := swarmapi.ReadControl(dir); err == nil {
		t.Errorf("the control file outlived the swarm")
	}
}

func TestSwarmCLI_InterruptThenResumeFinishesWithoutRedoingWork(t *testing.T) {
	cfgPath := swarmFixture(t, "plan_approval: false\nrisk_policy:\n  telegram_send:\n    risk: safe\n")
	// the fixture's own risk_policy block comes first; the later one must not duplicate keys
	raw, _ := os.ReadFile(cfgPath)
	fixed := strings.Replace(string(raw), "risk_policy:\n  telegram_send:\n    risk: risky\n", "", 1)
	os.WriteFile(cfgPath, []byte(fixed), 0o600)

	dir := filepath.Join(t.TempDir(), "run")
	ctx, crash := context.WithCancel(context.Background())
	var mu sync.Mutex
	turns := map[string]int{}
	play := func(block bool) func(*scriptedAgent, context.Context, string, string) (port.ProviderResult, error) {
		return func(a *scriptedAgent, c context.Context, taskID, input string) (port.ProviderResult, error) {
			mu.Lock()
			turns[a.role.Name]++
			mu.Unlock()
			if block && a.role.Name == "writer" {
				crash() // the process dies while the writer works
				<-c.Done()
				return port.ProviderResult{}, c.Err()
			}
			return teamPlay(a, c, taskID, input)
		}
	}
	rf := runFile{Config: cfgPath, Swarm: "swarm-test", Goal: "ship the app"}
	out := &syncBuf{}
	gw := &fake.Gateway{}
	err := startSwarm(ctx, rf, dir, out, swarmOptions{providerFor: withPlay(play(true)), gatewayOverride: gw})
	if err == nil || !strings.Contains(out.String(), "company swarm resume --run "+dir) {
		t.Fatalf("first run: err=%v\n%s", err, out.String())
	}

	// resume reads everything from the run directory
	var saved runFile
	if err := readJSON(filepath.Join(dir, "run.json"), &saved); err != nil || saved.Goal != "ship the app" {
		t.Fatalf("run.json = %+v, %v", saved, err)
	}
	out2 := &syncBuf{}
	if err := startSwarm(context.Background(), saved, dir, out2, swarmOptions{providerFor: withPlay(play(false)), gatewayOverride: gw}); err != nil {
		t.Fatalf("resume: %v\n%s", err, out2.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if turns["engineer"] != 1 {
		t.Errorf("the engineer ran %d times; finished work must not be redone", turns["engineer"])
	}
	if turns["writer"] != 2 || turns["coordinator"] != 2 {
		t.Errorf("turns = %v, want the interrupted writer rerun once and the coordinator resumed once", turns)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "workspace", "repo", "README.md")); string(b) != "docs for: the app\n" {
		t.Errorf("README.md after resume = %q", b)
	}
	if gw.CallCount() != 1 {
		t.Errorf("gateway calls = %d, want 1", gw.CallCount())
	}
}

func TestSwarmCLI_OperatorCommands(t *testing.T) {
	cfgPath := swarmFixture(t, "plan_approval: false\nlimits:\n  max_usd: 0.02\n  reserve: 0\n")
	dir := filepath.Join(t.TempDir(), "run")
	out := &syncBuf{}
	done := make(chan error, 1)
	go func() {
		done <- startSwarm(context.Background(), runFile{Config: cfgPath, Swarm: "swarm-test", Goal: "ship the app"}, dir, out,
			swarmOptions{providerFor: withPlay(teamPlay), gatewayOverride: &fake.Gateway{}})
	}()
	// the coordinator and the engineer spend the whole $0.02: the swarm pauses, it does not fail
	eventually(t, "the budget pause", func() bool { return strings.Contains(out.String(), "PAUSED (budget)") })
	if !strings.Contains(out.String(), "company swarm budget --usd N") {
		t.Errorf("the pause line does not say how to continue:\n%s", out.String())
	}
	if got, err := cli(t, dir, "note", "t0", "keep it short"); err != nil || !strings.Contains(got, "reads it at its next turn") {
		t.Errorf("note: %q, %v", got, err)
	}
	if got, err := cli(t, dir, "broadcast", "ship today"); err != nil || !strings.Contains(got, "delivered to 2 tasks") {
		t.Errorf("broadcast: %q, %v", got, err)
	}
	if _, err := cli(t, dir, "kill", "t99"); err == nil || !strings.Contains(err.Error(), "unknown task") {
		t.Errorf("kill of an unknown task: err = %v", err)
	}
	if _, err := cli(t, dir, "budget"); err == nil {
		t.Errorf("budget with nothing to add must be refused")
	}
	evs, err := cli(t, dir, "events")
	if err != nil || !strings.Contains(evs, "note operator -> t0: keep it short") {
		t.Errorf("events (err %v):\n%s", err, evs)
	}
	if got, err := cli(t, dir, "budget", "--usd", "1"); err != nil || !strings.Contains(got, "budget extended") {
		t.Fatalf("budget: %q, %v", got, err)
	}
	eventually(t, "the approval request", func() bool { return strings.Contains(out.String(), "APPROVAL NEEDED") })
	if _, err := cli(t, dir, "verdict", "t0", "reject"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("swarm: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "telegram_send rejected") {
		t.Errorf("output lacks the rejection:\n%s", out.String())
	}
}

func TestSwarmWire_LibraryMismatchesFailBeforeAnythingRuns(t *testing.T) {
	for name, tc := range map[string]struct {
		mutate func(lib, cfg string)
		want   string
	}{
		"tier not declared": {func(lib, _ string) {
			os.WriteFile(filepath.Join(lib, "engineer.md"), []byte("---\nname: engineer\ndescription: d\ntier: turbo\n---\nbody\n"), 0o600)
		}, `uses tier "turbo"`},
		"action not in risk policy": {func(lib, _ string) {
			os.WriteFile(filepath.Join(lib, "engineer.md"), []byte("---\nname: engineer\ndescription: d\ntier: cheap\nallowed_actions: [wire_money]\n---\nbody\n"), 0o600)
		}, `risk_policy does not declare`},
		"no root role": {func(lib, _ string) { os.Remove(filepath.Join(lib, "coordinator.md")) }, `root_role "coordinator"`},
		"skills but no skills dir": {func(lib, _ string) {
			os.WriteFile(filepath.Join(lib, "engineer.md"), []byte("---\nname: engineer\ndescription: d\ntier: cheap\nskills: [go-testing]\n---\nbody\n"), 0o600)
		}, `role "engineer" declares skills but swarm.yaml has no skills:`},
		"skill not found": {func(lib, cfg string) {
			os.MkdirAll(filepath.Join(filepath.Dir(cfg), "skills"), 0o755)
			f, _ := os.OpenFile(cfg, os.O_APPEND|os.O_WRONLY, 0)
			f.WriteString("skills: skills\n")
			f.Close()
			os.WriteFile(filepath.Join(lib, "engineer.md"), []byte("---\nname: engineer\ndescription: d\ntier: cheap\nskills: [go-testing]\n---\nbody\n"), 0o600)
		}, `role "engineer": skill "go-testing"`},
	} {
		t.Run(name, func(t *testing.T) {
			cfgPath := swarmFixture(t, "")
			tc.mutate(filepath.Join(filepath.Dir(cfgPath), "agents"), cfgPath)
			dir := filepath.Join(t.TempDir(), "run")
			err := startSwarm(context.Background(), runFile{Config: cfgPath, Swarm: "s", Goal: "g"}, dir, &syncBuf{},
				swarmOptions{providerFor: withPlay(teamPlay)})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
			if _, statErr := os.Stat(filepath.Join(dir, "events.jsonl")); statErr == nil {
				t.Errorf("an event log was created for a swarm that never started")
			}
		})
	}
}

// The shipped example must load and wire: a broken role file or a tier typo there would
// otherwise only show up when someone runs it against real models.
func TestSwarmExample_LoadsAndWires(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	cfg, err := config.LoadSwarm("../../examples/swarm/swarm.yaml")
	if err != nil {
		t.Fatal(err)
	}
	rt, err := buildSwarm(cfg, t.TempDir(), "swarm-example", "a goal", true, swarmOptions{providerFor: withPlay(teamPlay)})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	if snap := rt.kernel.Snapshot(); len(snap.Tasks) != 1 || snap.Tasks[0].Role != "coordinator" || snap.Limits.MaxUSD != 5 {
		t.Errorf("snapshot = %+v", snap)
	}
}

// The audit config shares the library and must wire too, with its audit roles on their tiers.
func TestSwarmAuditExample_LoadsAndWires(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	cfg, err := config.LoadSwarm("../../examples/swarm/audit.yaml")
	if err != nil {
		t.Fatal(err)
	}
	rt, err := buildSwarm(cfg, t.TempDir(), "swarm-audit", "a goal", true, swarmOptions{providerFor: withPlay(teamPlay)})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	if snap := rt.kernel.Snapshot(); snap.Limits.MaxUSD != 30 || snap.Limits.MaxDepth != 3 {
		t.Errorf("limits = %+v", snap.Limits)
	}
	lib, err := swarm.LoadLibrary(cfg.Library)
	if err != nil {
		t.Fatal(err)
	}
	for role, tier := range map[string]string{"security-lead": "audit-lead", "security-auditor": "auditor"} {
		r, ok := lib[role]
		if !ok || r.Tier != tier {
			t.Errorf("role %s = %+v, want tier %s", role, r, tier)
		}
	}
}

// mapProvider is a one-role provider map whose provider reports a process like an adapter.
func mapProvider(run func(report func(pid int))) map[string]port.Provider {
	return map[string]port.Provider{"engineer": &scriptedAgent{play: func(_ *scriptedAgent, ctx context.Context, _, _ string) (port.ProviderResult, error) {
		run(func(pid int) { port.ObserveProcess(ctx, pid) })
		return port.ProviderResult{}, nil
	}}}
}

func turnSpec(taskID string) swarm.TurnSpec {
	return swarm.TurnSpec{TaskID: taskID, Role: "engineer"}
}

// A gateway token that lives only in a .env next to swarm.yaml must be picked up: before
// this, the swarm refused to start unless the variable had been exported by hand.
func TestSwarmCLI_DotEnvNextToTheConfigSuppliesGatewayCredentials(t *testing.T) {
	const tokenVar, ownerVar = "SWARM_TEST_TG_TOKEN", "SWARM_TEST_TG_OWNER"
	for _, v := range []string{tokenVar, ownerVar} {
		t.Setenv(v, "x")
		os.Unsetenv(v)
	}
	cfgPath := swarmFixture(t, "plan_approval: false\ngateways:\n  telegram:\n    token_env: "+tokenVar+"\n    recipient_env: "+ownerVar+"\n")
	start := func() (string, error) {
		out := &syncBuf{}
		err := startSwarm(context.Background(), runFile{Config: cfgPath, Swarm: "s", Goal: "g"}, filepath.Join(t.TempDir(), "run"), out,
			swarmOptions{providerFor: withPlay(teamPlay)}) // the real telegram gateway is constructed
		return out.String(), err
	}
	if _, err := start(); err == nil || !strings.Contains(err.Error(), tokenVar) {
		t.Fatalf("without the variable the swarm must refuse to start, naming it; err = %v", err)
	}
	envPath := filepath.Join(filepath.Dir(cfgPath), ".env")
	if err := os.WriteFile(envPath, []byte(tokenVar+"=111:not-a-real-token\n"+ownerVar+"=42\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The swarm now starts; cut it off at the plan: this test is about credentials.
	ctx, cancel := context.WithCancel(context.Background())
	out := &syncBuf{}
	done := make(chan error, 1)
	go func() {
		done <- startSwarm(ctx, runFile{Config: cfgPath, Swarm: "s", Goal: "g"}, filepath.Join(t.TempDir(), "run"), out,
			swarmOptions{providerFor: withPlay(func(a *scriptedAgent, c context.Context, _, _ string) (port.ProviderResult, error) {
				if os.Getenv(tokenVar) != "" || os.Getenv(ownerVar) != "" {
					t.Errorf("the gateway credentials are still in the environment the agents inherit")
				}
				cancel()
				<-c.Done()
				return port.ProviderResult{}, c.Err()
			})})
	}()
	<-done
	got := out.String()
	if !strings.Contains(got, "env: loaded "+tokenVar+", "+ownerVar+" from "+envPath) {
		t.Errorf("output does not report the loaded names:\n%s", got)
	}
	if strings.Contains(got, "not-a-real-token") {
		t.Errorf("the output leaks a value from .env:\n%s", got)
	}
	if !strings.Contains(got, "readable by other users (mode 0644)") {
		t.Errorf("no warning for a world-readable .env:\n%s", got)
	}
	if !strings.Contains(got, "coordinator-1 started") {
		t.Errorf("the swarm did not start with the credentials from .env:\n%s", got)
	}
}

// A command that makes the swarm finish (here: the verdict on the root's last action) must
// still get its answer. The run used to close the control API the moment the kernel
// returned, racing the response of the very request that had ended it: the CLI printed
// "not reachable ... EOF" for a command that had worked. Seen in CI.
func TestSwarmCLI_ACommandThatEndsTheSwarmStillGetsItsAnswer(t *testing.T) {
	cfgPath := swarmFixture(t, "plan_approval: false\n")
	// the root asks for its risky action on the first turn and closes: nothing else runs
	play := func(a *scriptedAgent, _ context.Context, taskID, _ string) (port.ProviderResult, error) {
		_, err := a.kernel().CompleteTask(taskID, swarm.CompleteTaskIn{Summary: "done"})
		return port.ProviderResult{ActionIntents: []port.ActionIntent{{Kind: "telegram_send", Payload: map[string]any{"body": "hi"}}}}, err
	}
	for i := 0; i < 40; i++ {
		dir := filepath.Join(t.TempDir(), "run")
		out := &syncBuf{}
		done := make(chan error, 1)
		go func() {
			done <- startSwarm(context.Background(), runFile{Config: cfgPath, Swarm: "s", Goal: "g"}, dir, out,
				swarmOptions{providerFor: withPlay(play), gatewayOverride: &fake.Gateway{}})
		}()
		eventually(t, "the approval request", func() bool { return strings.Contains(out.String(), "APPROVAL NEEDED") })
		if got, err := cli(t, dir, "verdict", "t0", "approve"); err != nil || !strings.Contains(got, "verdict recorded") {
			t.Fatalf("iteration %d: verdict = %q, %v", i, got, err)
		}
		if err := <-done; err != nil {
			t.Fatalf("iteration %d: %v", i, err)
		}
	}
}

// The control API must answer the requests it already accepted before it stops. The
// command that ends a swarm (a verdict, a kill of the root) is still being answered when
// the run tears down; cutting it made the CLI report a failure for a command that worked.
func TestServeControl_StopLetsARequestInFlightFinish(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	inHandler := make(chan struct{})
	stop := serveControl(ln, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(inHandler)
		time.Sleep(300 * time.Millisecond) // still working when stop is called
		w.Write([]byte("answered"))
	}))
	type result struct {
		body string
		err  error
	}
	got := make(chan result, 1)
	go func() {
		resp, err := http.Get("http://" + ln.Addr().String() + "/")
		if err != nil {
			got <- result{err: err}
			return
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		got <- result{string(b), err}
	}()
	<-inHandler
	stop()
	if r := <-got; r.err != nil || r.body != "answered" {
		t.Fatalf("the request in flight was cut: body=%q err=%v", r.body, r.err)
	}
	if _, err := http.Get("http://" + ln.Addr().String() + "/"); err == nil {
		t.Errorf("the API still accepts requests after stop")
	}
}
