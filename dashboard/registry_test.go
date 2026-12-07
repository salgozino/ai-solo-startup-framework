package dashboard

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/salgozino/ai-solo-startup-framework/core/port"
	"github.com/salgozino/ai-solo-startup-framework/core/swarm"
	"github.com/salgozino/ai-solo-startup-framework/transport/swarmapi"
)

var t0 = time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)

// logRun writes events (Seq and TS filled in) to <root>/<name>/events.jsonl.
func logRun(t *testing.T, root, name string, events ...swarm.Event) string {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := swarm.OpenFileLog(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	for i, e := range events {
		e.Seq = int64(i + 1)
		if e.TS.IsZero() {
			e.TS = t0.Add(time.Duration(i) * time.Second)
		}
		e.Swarm = "swarm-" + name
		if err := l.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func e(typ, task string, d swarm.Data) swarm.Event {
	return swarm.Event{Type: typ, Task: task, Data: d}
}

func started(goal string, maxUSD float64) []swarm.Event {
	lim := swarm.Limits{Concurrency: 2, MaxTasks: 10, MaxUSD: maxUSD, Wall: 30 * time.Minute}
	return []swarm.Event{
		e(swarm.EvSwarmStarted, "", swarm.Data{Goal: goal, Limits: &lim}),
		e(swarm.EvTaskCreated, "t0", swarm.Data{Title: "Goal", Role: "coordinator", Kind: swarm.KindWork}),
	}
}

func planned() []swarm.Event {
	return []swarm.Event{
		e(swarm.EvTurnStarted, "t0", swarm.Data{Turn: 1}),
		e(swarm.EvTaskCreated, "t1", swarm.Data{Title: "Write the code", Role: "engineer", Parent: "t0", Depth: 1, Brief: "write app.go", Outputs: []string{"app.go"}}),
		e(swarm.EvTaskCreated, "t2", swarm.Data{Title: "Write the docs", Role: "writer", Parent: "t0", Depth: 1, Outputs: []string{"README.md"}, Deps: []string{"t1"}, ReviewBy: []string{"reviewer-qa"}}),
		e(swarm.EvTaskWaiting, "t0", swarm.Data{On: []string{"t1", "t2"}}),
		e(swarm.EvTurnEnded, "t0", swarm.Data{}),
		e(swarm.EvPlanProposed, "t0", swarm.Data{Tasks: []string{"t1", "t2"}}),
		e(swarm.EvSwarmPaused, "", swarm.Data{Gate: swarm.GatePlan, Reason: "the coordinator's plan awaits your approval"}),
	}
}

func fixture(t *testing.T) (root string, reg *Registry, keys map[string]string) {
	t.Helper()
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	root = t.TempDir()
	keys = map[string]string{}
	key := func(name, dir string) {
		k, _ := swarmapi.RunKey(dir)
		keys[name] = k
	}

	// finished
	fin := append(started("ship it", 1), e(swarm.EvTurnStarted, "t0", swarm.Data{Turn: 1}),
		e(swarm.EvTurnUsage, "t0", swarm.Data{Usage: usage(0.25)}),
		e(swarm.EvTaskCompleted, "t0", swarm.Data{Summary: "shipped"}),
		e(swarm.EvTurnEnded, "t0", swarm.Data{}),
		e(swarm.EvSwarmFinished, "", swarm.Data{Status: swarm.StDone}))
	key("finished", logRun(t, root, "finished", fin...))

	// live, at the plan gate, with a coordinator parked on a risky action too
	live := append(started("build an app", 5), planned()...)
	live = append(live, e(swarm.EvApprovalRequired, "t0", swarm.Data{Intent: &swarm.Intent{Kind: "telegram_send", Payload: map[string]any{"body": "hello"}}}))
	dir := logRun(t, root, "live", live...)
	key("live", dir)
	if err := swarmapi.WriteControl(swarmapi.ControlFile{Run: dir, Addr: "127.0.0.1:1", Token: "tok", PID: os.Getpid()}); err != nil {
		t.Fatal(err)
	}

	// a control file whose process is gone: interrupted, not live
	stale := append(started("stale", 1), e(swarm.EvTurnStarted, "t0", swarm.Data{Turn: 1}))
	dir = logRun(t, root, "stale", stale...)
	key("stale", dir)
	swarmapi.WriteControl(swarmapi.ControlFile{Run: dir, Addr: "127.0.0.1:2", Token: "tok", PID: 999999})

	// budget gate, interrupted (no control file)
	bud := append(started("over budget", 0.5), e(swarm.EvSwarmPaused, "", swarm.Data{Gate: swarm.GateBudget, Reason: "cost limit reached", Kind: swarm.LimitCost}))
	key("budget", logRun(t, root, "budget", bud...))

	// not a run: no events.jsonl
	os.MkdirAll(filepath.Join(root, "empty"), 0o700)

	reg = &Registry{Roots: []string{root}, Alive: func(pid int) bool { return pid == os.Getpid() }}
	return root, reg, keys
}

func TestRegistry_OverviewClassifiesRunsAndCollectsTheInbox(t *testing.T) {
	_, reg, keys := fixture(t)
	runs, inbox := reg.Overview()
	if len(runs) != 4 {
		t.Fatalf("runs = %d, want 4: %+v", len(runs), runs)
	}
	by := map[string]RunSummary{}
	for _, r := range runs {
		by[r.Name] = r
	}
	if f := by["finished"]; f.State != StateFinished || f.Outcome != swarm.StDone || f.USD != 0.25 || f.Live || f.Pending != 0 {
		t.Errorf("finished = %+v", f)
	}
	if l := by["live"]; l.State != StatePaused || !l.Live || l.Gate != swarm.GatePlan || l.Pending != 2 || l.Tasks != 3 || l.MaxUSD != 5 || l.WallS != 1800 {
		t.Errorf("live = %+v", l)
	}
	if s := by["stale"]; s.State != StateInterrupted || s.Live || s.ResumeCmd != "company swarm resume --run "+s.Dir {
		t.Errorf("stale = %+v", s)
	}
	if b := by["budget"]; b.State != StateInterrupted || b.GateKind != swarm.LimitCost || b.Pending != 1 {
		t.Errorf("budget = %+v", b)
	}
	if by["live"].Key != keys["live"] {
		t.Errorf("key = %s, want the control-file key %s", by["live"].Key, keys["live"])
	}

	if len(inbox) != 3 {
		t.Fatalf("inbox = %+v", inbox)
	}
	kinds := map[string]InboxItem{}
	for _, it := range inbox {
		kinds[it.Kind] = it
	}
	plan := kinds[InboxPlan]
	if !plan.Live || len(plan.Plan) != 2 || plan.Plan[1].Title != "Write the docs" || plan.Plan[1].ReviewBy[0] != "reviewer-qa" || plan.Plan[0].Brief != "write app.go" {
		t.Errorf("plan item = %+v", plan)
	}
	if a := kinds[InboxAction]; a.Task != "t0" || a.IntentKind != "telegram_send" || a.Body != "hello" || a.Since.IsZero() {
		t.Errorf("action item = %+v", a)
	}
	if b := kinds[InboxBudget]; b.Live || b.GateKind != swarm.LimitCost || b.Reason != "cost limit reached" {
		t.Errorf("budget item = %+v", b)
	}
}

func TestRegistry_TailsALiveRunIncrementally(t *testing.T) {
	_, reg, keys := fixture(t)
	v, err := reg.Run(keys["live"])
	if err != nil {
		t.Fatal(err)
	}
	seq := v.Summary.Seq
	l, err := swarm.OpenFileLog(filepath.Join(v.Summary.Dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	l.Append(swarm.Event{Seq: seq + 1, TS: t0.Add(time.Minute), Type: swarm.EvSwarmResumed, Data: swarm.Data{Gate: swarm.GatePlan, Verdict: "approved"}})
	l.Close()
	evs, err := reg.Events(keys["live"], seq)
	if err != nil || len(evs) != 1 || evs[0].Type != swarm.EvSwarmResumed {
		t.Fatalf("events after %d: %+v, %v", seq, evs, err)
	}
	v, _ = reg.Run(keys["live"])
	if v.Summary.State != StateRunning { // the gate opened; a parked task is not a gate
		t.Errorf("state after approval = %s", v.Summary.State)
	}
	if v.Snapshot.Gate != "" || !v.Snapshot.PlanApproved || len(v.Inbox) != 1 || v.Inbox[0].Kind != InboxAction {
		t.Errorf("after approval: gate %q approved %v inbox %+v", v.Snapshot.Gate, v.Snapshot.PlanApproved, v.Inbox)
	}
	if _, err := reg.Run("nope"); err != ErrNoRun {
		t.Errorf("unknown key: %v", err)
	}
}

func TestRegistry_ControlOnlyForLiveRuns(t *testing.T) {
	_, reg, keys := fixture(t)
	reg.Overview()
	if cf, err := reg.Control(keys["live"]); err != nil || cf.Token != "tok" {
		t.Errorf("live control: %+v, %v", cf, err)
	}
	for _, name := range []string{"stale", "finished", "budget"} {
		if _, err := reg.Control(keys[name]); err == nil {
			t.Errorf("%s: control must be refused", name)
		}
	}
}

func TestRegistry_FindsALiveRunOutsideTheRoots(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	elsewhere := logRun(t, t.TempDir(), "elsewhere", started("far away", 1)...)
	swarmapi.WriteControl(swarmapi.ControlFile{Run: elsewhere, Addr: "127.0.0.1:1", Token: "x", PID: os.Getpid()})
	reg := &Registry{Roots: []string{t.TempDir()}}
	runs, _ := reg.Overview()
	if len(runs) != 1 || runs[0].Dir != elsewhere || runs[0].State != StateRunning {
		t.Errorf("runs = %+v", runs)
	}
}

func usage(usd float64) *portUsage { return &portUsage{CostUSD: usd} }

type portUsage = port.Usage
