package swarm

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/salgozino/ai-solo-startup-framework/config"
	"github.com/salgozino/ai-solo-startup-framework/core/policy"
	"github.com/salgozino/ai-solo-startup-framework/core/port"
	"github.com/salgozino/ai-solo-startup-framework/core/port/fake"
)

// agentFn plays one turn of an agent: it calls the kernel's tools like a model would.
type agentFn func(k *Kernel, s TurnSpec) (port.ProviderResult, error)

type scripted struct {
	mu    sync.Mutex
	k     *Kernel
	fn    agentFn
	specs []TurnSpec
}

func (r *scripted) RunTurn(ctx context.Context, s TurnSpec) (port.ProviderResult, error) {
	r.mu.Lock()
	r.specs = append(r.specs, s)
	r.mu.Unlock()
	return r.fn(r.k, s)
}

func (r *scripted) prompts(taskID string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, s := range r.specs {
		if s.TaskID == taskID {
			out = append(out, s.Prompt)
		}
	}
	return out
}

func testLimits() Limits {
	return Limits{Concurrency: 4, MaxTasks: 50, MaxDepth: 2, MaxTurnsPerTask: 6}
}

func newTestKernel(t *testing.T, fn agentFn, mod func(*Config)) (*Kernel, *scripted, *MemLog) {
	t.Helper()
	lib, err := LoadLibrary("testdata/library")
	if err != nil {
		t.Fatal(err)
	}
	log := &MemLog{}
	r := &scripted{fn: fn}
	cfg := Config{Swarm: "s1", Goal: "build the thing", Library: lib, Limits: testLimits(), Log: log, Runner: r}
	if mod != nil {
		mod(&cfg)
	}
	k, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	r.k = k
	return k, r, log
}

func run(t *testing.T, k *Kernel) Snapshot {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	snap, err := k.Run(ctx)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, dump(k))
	}
	return snap
}

func dump(k *Kernel) string {
	var b strings.Builder
	for _, tv := range k.Snapshot().Tasks {
		fmt.Fprintf(&b, "%s [%s] %s parent=%s: %s | %s\n", tv.ID, tv.Status, tv.Role, tv.Parent, tv.Title, tv.Summary)
	}
	return b.String()
}

func task(snap Snapshot, id string) TaskView {
	for _, tv := range snap.Tasks {
		if tv.ID == id {
			return tv
		}
	}
	return TaskView{}
}

func byTitle(snap Snapshot, title string) TaskView {
	for _, tv := range snap.Tasks {
		if tv.Title == title {
			return tv
		}
	}
	return TaskView{}
}

func count(log *MemLog, typ string) int {
	evs, _ := log.Read(0)
	n := 0
	for _, e := range evs {
		if e.Type == typ {
			n++
		}
	}
	return n
}

func nt(key, role string, outputs ...string) NewTask {
	return NewTask{Key: key, Title: key, Role: role, Brief: "do " + key, Outputs: outputs}
}

func done(k *Kernel, s TurnSpec) (port.ProviderResult, error) {
	_, err := k.CompleteTask(s.TaskID, CompleteTaskIn{Summary: "done by " + s.Agent, Artifacts: []string{s.TaskID + ".md"}})
	return port.ProviderResult{Usage: port.Usage{CostUSD: 0.01}}, err
}

func approve(k *Kernel, s TurnSpec) (port.ProviderResult, error) {
	_, err := k.SubmitReview(s.TaskID, SubmitReviewIn{Verdict: VerdictApprove, Comments: "ok"})
	return port.ProviderResult{Usage: port.Usage{CostUSD: 0.01}}, err
}

// planner: a delegating role creates plan[title] on its first turn; everyone else closes.
func planner(plan map[string][]NewTask) agentFn {
	return func(k *Kernel, s TurnSpec) (port.ProviderResult, error) {
		tv := task(k.Snapshot(), s.TaskID)
		if strings.HasPrefix(s.Role, "reviewer-") {
			return approve(k, s)
		}
		if tasks, ok := plan[tv.Title]; ok && s.Turn == 1 {
			_, err := k.CreateTasks(s.TaskID, CreateTasksIn{Tasks: tasks})
			return port.ProviderResult{Usage: port.Usage{CostUSD: 0.01}}, err
		}
		return done(k, s)
	}
}

func TestSwarm_FlatPlanRunsInDependencyOrderAndFinishes(t *testing.T) {
	b := nt("b", "writer", "docs")
	b.Deps = []string{"a"}
	k, r, log := newTestKernel(t, planner(map[string][]NewTask{"Goal": {nt("a", "engineer", "src"), b}}), nil)
	snap := run(t, k)

	if root := task(snap, "t0"); root.Status != StDone || !snap.Finished {
		t.Fatalf("root = %+v finished=%v\n%s", root, snap.Finished, dump(k))
	}
	if got := byTitle(snap, "a").Agent; got != "engineer-1" {
		t.Errorf("agent of a = %q, want engineer-1", got)
	}
	// b's first prompt carries a's result: it started after a finished.
	if p := r.prompts(byTitle(snap, "b").ID); len(p) != 1 || !strings.Contains(p[0], "done by engineer-1") {
		t.Errorf("b did not see its dependency's result: %v", p)
	}
	// the root was resumed with both results.
	if p := r.prompts("t0"); len(p) != 2 || !strings.Contains(p[1], "done by writer-1") {
		t.Errorf("root resume prompt lacks the children's results: %v", p)
	}
	if n := count(log, EvSwarmFinished); n != 1 {
		t.Errorf("swarm.finished events = %d, want 1", n)
	}
	if snap.USD < 0.039 || snap.USD > 0.041 {
		t.Errorf("USD = %v, want the sum of 4 turns (0.04)", snap.USD)
	}
}

func TestSwarm_ThreeLevelsAndDepthLimit(t *testing.T) {
	k, _, log := newTestKernel(t, planner(map[string][]NewTask{
		"Goal":  {nt("lead1", "lead", "a"), nt("lead2", "lead", "b")},
		"lead1": {nt("sub", "lead", "a/x")},
		"lead2": {nt("w", "engineer", "b/x")},
		"sub":   {nt("too-deep", "engineer", "a/x/y")}, // never reached: see below
	}), nil)
	snap := run(t, k)
	// lead1 sits at depth 1 and the limit is 2: its tasks are the last level, so staffing
	// one with another lead is refused (that lead could neither delegate nor do the work).
	if lead1 := byTitle(snap, "lead1"); lead1.Status != StFailed {
		t.Fatalf("lead1 = %+v, want failed: its only task was a lead at the last level\n%s", lead1, dump(k))
	}
	if byTitle(snap, "sub").ID != "" || byTitle(snap, "too-deep").ID != "" {
		t.Errorf("a delegating role was staffed at the last level")
	}
	if byTitle(snap, "w").Status != StDone || task(snap, "t0").Status != StDone {
		t.Errorf("the rest of the swarm did not finish:\n%s", dump(k))
	}
	_ = log
}

func TestSwarm_ConcurrencyIsCapped(t *testing.T) {
	var tasks []NewTask
	for i := 0; i < 30; i++ {
		tasks = append(tasks, nt(fmt.Sprintf("w%d", i), "engineer", fmt.Sprintf("o%d", i)))
	}
	slow := func(k *Kernel, s TurnSpec) (port.ProviderResult, error) {
		time.Sleep(5 * time.Millisecond)
		return planner(map[string][]NewTask{"Goal": tasks})(k, s)
	}
	k, _, _ := newTestKernel(t, slow, func(c *Config) { c.Limits.Concurrency = 3 })
	snap := run(t, k)
	if task(snap, "t0").Status != StDone || len(snap.Tasks) != 31 {
		t.Fatalf("swarm did not finish 31 tasks:\n%s", dump(k))
	}
	if p := k.PeakConcurrency(); p != 3 {
		t.Errorf("peak concurrency = %d, want exactly the cap 3", p)
	}
}

func TestCreateTasks_Rejections(t *testing.T) {
	cases := map[string]struct {
		tasks []NewTask
		want  string
	}{
		"overlap in call":  {[]NewTask{nt("a", "engineer", "src"), nt("b", "writer", "src/x.go")}, "both own"},
		"no outputs":       {[]NewTask{nt("a", "engineer")}, "declares no outputs"},
		"unknown role":     {[]NewTask{nt("a", "nobody", "x")}, "unknown role"},
		"root role":        {[]NewTask{nt("a", "coordinator", "x")}, "unknown role"},
		"reviewer as role": {[]NewTask{nt("a", "reviewer-a", "x")}, "review-panel role"},
		"bad review_by":    {[]NewTask{{Key: "a", Title: "a", Role: "engineer", Brief: "b", Outputs: []string{"x"}, ReviewBy: []string{"writer"}}}, "not a reviewer role"},
		"unknown dep":      {[]NewTask{{Key: "a", Title: "a", Role: "engineer", Brief: "b", Outputs: []string{"x"}, Deps: []string{"zz"}}}, "unknown key"},
		"dep cycle":        {[]NewTask{{Key: "a", Title: "a", Role: "engineer", Brief: "b", Outputs: []string{"x"}, Deps: []string{"b"}}, {Key: "b", Title: "b", Role: "engineer", Brief: "b", Outputs: []string{"y"}, Deps: []string{"a"}}}, "cycle"},
		"escaping output":  {[]NewTask{nt("a", "engineer", "../x")}, "inside the workspace"},
		"absolute output":  {[]NewTask{nt("a", "engineer", "/etc")}, "inside the workspace"},
		"duplicate key":    {[]NewTask{nt("a", "engineer", "x"), nt("a", "engineer", "y")}, "unique key"},
		"over task budget": {[]NewTask{nt("a", "engineer", "x"), nt("b", "engineer", "y"), nt("c", "engineer", "z")}, "may hold 3 tasks"},
		"no brief":         {[]NewTask{{Key: "a", Title: "a", Role: "engineer", Outputs: []string{"x"}}}, "title and a brief"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var got error
			fn := func(k *Kernel, s TurnSpec) (port.ProviderResult, error) {
				if s.Turn == 1 {
					_, got = k.CreateTasks(s.TaskID, CreateTasksIn{Tasks: tc.tasks})
				}
				return done(k, s)
			}
			k, _, _ := newTestKernel(t, fn, func(c *Config) { c.Limits.MaxTasks = 3 })
			snap := run(t, k)
			if got == nil || !strings.Contains(got.Error(), tc.want) {
				t.Fatalf("error = %v, want it to contain %q", got, tc.want)
			}
			if len(snap.Tasks) != 1 {
				t.Errorf("a rejected call still created tasks:\n%s", dump(k))
			}
		})
	}
}

func TestCreateTasks_OverlapWithAnotherWorkstreamIsRejectedButNarrowingOwnIsAllowed(t *testing.T) {
	var leadErr, narrowErr error
	fn := func(k *Kernel, s TurnSpec) (port.ProviderResult, error) {
		tv := task(k.Snapshot(), s.TaskID)
		switch {
		case tv.Title == "Goal" && s.Turn == 1:
			_, err := k.CreateTasks(s.TaskID, CreateTasksIn{Tasks: []NewTask{nt("lead", "lead", "report/evidence"), nt("final", "writer", "report/REPORT.md")}})
			return port.ProviderResult{}, err
		case tv.Title == "lead" && s.Turn == 1:
			// the lead tries to also own the coordinator's writer's file
			_, leadErr = k.CreateTasks(s.TaskID, CreateTasksIn{Tasks: []NewTask{nt("dup", "writer", "report/REPORT.md")}})
			_, narrowErr = k.CreateTasks(s.TaskID, CreateTasksIn{Tasks: []NewTask{nt("r1", "engineer", "report/evidence/a.md")}})
			return port.ProviderResult{}, narrowErr
		}
		return done(k, s)
	}
	k, _, log := newTestKernel(t, fn, nil)
	snap := run(t, k)
	if leadErr == nil || !strings.Contains(leadErr.Error(), "overlaps with task") {
		t.Fatalf("overlap error = %v", leadErr)
	}
	if narrowErr != nil || byTitle(snap, "r1").Status != StDone {
		t.Fatalf("narrowing the lead's own path was refused: %v\n%s", narrowErr, dump(k))
	}
	if count(log, EvPlanOverlap) != 1 {
		t.Errorf("plan.overlap_rejected events = %d, want 1", count(log, EvPlanOverlap))
	}
}

func TestTurn_ClosingAndDelegatingInOneTurnIsRejected(t *testing.T) {
	var closeErr error
	fn := func(k *Kernel, s TurnSpec) (port.ProviderResult, error) {
		if s.TaskID == "t0" && s.Turn == 1 {
			k.CreateTasks(s.TaskID, CreateTasksIn{Tasks: []NewTask{nt("a", "engineer", "x")}})
			_, closeErr = k.CompleteTask(s.TaskID, CompleteTaskIn{Summary: "all done"})
			return port.ProviderResult{}, nil
		}
		return done(k, s)
	}
	k, _, _ := newTestKernel(t, fn, nil)
	snap := run(t, k)
	if closeErr == nil || !strings.Contains(closeErr.Error(), "this turn delegated work") {
		t.Fatalf("complete_task after create_tasks: err = %v", closeErr)
	}
	if got := task(snap, "t0"); got.Turns != 2 || got.Status != StDone {
		t.Errorf("root = %+v, want done after being resumed (2 turns)", got)
	}
}

func TestTurn_EndingWithoutClosingIsNudgedOnceThenFails(t *testing.T) {
	fn := func(k *Kernel, s TurnSpec) (port.ProviderResult, error) {
		if s.Role == "engineer" {
			return port.ProviderResult{Output: "I think I am done"}, nil
		}
		return planner(map[string][]NewTask{"Goal": {nt("a", "engineer", "x")}})(k, s)
	}
	k, r, log := newTestKernel(t, fn, nil)
	snap := run(t, k)
	a := byTitle(snap, "a")
	if a.Status != StFailed || a.Turns != 2 || !strings.Contains(a.Summary, "I think I am done") {
		t.Fatalf("a = %+v, want failed after 2 turns with its output tail", a)
	}
	if p := r.prompts(a.ID); len(p) != 2 || !strings.Contains(p[1], "ended without calling the tool") {
		t.Errorf("second prompt does not carry the nudge: %v", p)
	}
	if count(log, EvTaskNudged) != 1 {
		t.Errorf("task.nudged events = %d, want 1", count(log, EvTaskNudged))
	}
	if !strings.Contains(r.prompts("t0")[1], "[failed]") {
		t.Errorf("root was not told its child failed")
	}
}

func TestTurn_ProviderErrorFailsTheTaskAndCancelsDependents(t *testing.T) {
	b := nt("b", "writer", "y")
	b.Deps = []string{"a"}
	fn := func(k *Kernel, s TurnSpec) (port.ProviderResult, error) {
		if s.Role == "engineer" {
			return port.ProviderResult{}, errors.New("model exploded\nstack")
		}
		return planner(map[string][]NewTask{"Goal": {nt("a", "engineer", "x"), b}})(k, s)
	}
	k, _, _ := newTestKernel(t, fn, nil)
	snap := run(t, k)
	if a := byTitle(snap, "a"); a.Status != StFailed || a.Summary != "provider: model exploded" {
		t.Errorf("a = %+v", a)
	}
	if b := byTitle(snap, "b"); b.Status != StCanceled || b.Turns != 0 {
		t.Errorf("b = %+v, want canceled without ever running", b)
	}
}

func reviewed(verdicts ...string) (agentFn, *int) {
	i := 0
	var mu sync.Mutex
	task1 := NewTask{Key: "a", Title: "a", Role: "engineer", Brief: "b", Outputs: []string{"x"}, ReviewBy: []string{"reviewer-a", "reviewer-b"}}
	return func(k *Kernel, s TurnSpec) (port.ProviderResult, error) {
		if s.Role == "reviewer-a" {
			mu.Lock()
			v := verdicts[i]
			i++
			mu.Unlock()
			_, err := k.SubmitReview(s.TaskID, SubmitReviewIn{Verdict: v, Comments: "fix the widget"})
			return port.ProviderResult{}, err
		}
		return planner(map[string][]NewTask{"Goal": {task1}})(k, s)
	}, &i
}

func TestReview_AllApprove(t *testing.T) {
	fn, _ := reviewed(VerdictApprove)
	k, r, log := newTestKernel(t, fn, nil)
	snap := run(t, k)
	a := byTitle(snap, "a")
	if a.Status != StDone || a.Turns != 1 || len(snap.Tasks) != 4 {
		t.Fatalf("a = %+v tasks=%d\n%s", a, len(snap.Tasks), dump(k))
	}
	rv := byTitle(snap, "Review "+a.ID+": a")
	if rv.Kind != KindReview || rv.ReviewOf != a.ID || rv.Parent != "t0" {
		t.Errorf("review task = %+v", rv)
	}
	if p := r.prompts(rv.ID)[0]; !strings.Contains(p, "done by engineer-1") || !strings.Contains(p, ToolSubmitReview) {
		t.Errorf("review prompt lacks the deliverable or the tool: %s", p)
	}
	if count(log, EvReviewVerdict) != 2 || count(log, EvTaskInReview) != 1 {
		t.Errorf("verdicts=%d in_review=%d", count(log, EvReviewVerdict), count(log, EvTaskInReview))
	}
}

func TestReview_ChangesRequestedTriggersOneReworkWithTheObjections(t *testing.T) {
	fn, _ := reviewed(VerdictChanges, VerdictApprove)
	k, r, log := newTestKernel(t, fn, nil)
	snap := run(t, k)
	a := byTitle(snap, "a")
	if a.Status != StDone || a.Turns != 2 {
		t.Fatalf("a = %+v, want done after a rework turn\n%s", a, dump(k))
	}
	if p := r.prompts(a.ID)[1]; !strings.Contains(p, "[reviewer-a] fix the widget") {
		t.Errorf("rework prompt lacks the objection: %s", p)
	}
	if count(log, EvTaskRework) != 1 || count(log, EvReviewVerdict) != 4 {
		t.Errorf("rework=%d verdicts=%d, want 1 and 4", count(log, EvTaskRework), count(log, EvReviewVerdict))
	}
}

func TestReview_RejectedAfterReworkFailsTheTask(t *testing.T) {
	fn, _ := reviewed(VerdictChanges, VerdictChanges)
	k, r, _ := newTestKernel(t, fn, nil)
	snap := run(t, k)
	a := byTitle(snap, "a")
	if a.Status != StFailed || !strings.Contains(a.Summary, "rejected it after one rework") || !strings.Contains(a.Summary, "NOT approved") {
		t.Fatalf("a = %+v", a)
	}
	if !strings.Contains(r.prompts("t0")[1], "rejected it after one rework") {
		t.Errorf("the root was not told why")
	}
}

func TestMessages_DeliveredAtNextTurnAndRefusedForFinishedTasks(t *testing.T) {
	var lateErr error
	b := nt("b", "writer", "y")
	b.Deps = []string{"a"}
	fn := func(k *Kernel, s TurnSpec) (port.ProviderResult, error) {
		switch s.Role {
		case "engineer":
			if _, err := k.PostMessage(s.TaskID, PostMessageIn{To: "parent", Body: "the API changed"}); err != nil {
				return port.ProviderResult{}, err
			}
		case "writer":
			_, lateErr = k.PostMessage(s.TaskID, PostMessageIn{To: byTitle(k.Snapshot(), "a").ID, Body: "hello?"})
		}
		return planner(map[string][]NewTask{"Goal": {nt("a", "engineer", "x"), b}})(k, s)
	}
	k, r, log := newTestKernel(t, fn, nil)
	run(t, k)
	if p := r.prompts("t0")[1]; !strings.Contains(p, "from engineer-1/t1: the API changed") {
		t.Errorf("root resume prompt lacks the message: %s", p)
	}
	if lateErr == nil || !strings.Contains(lateErr.Error(), "will not run again") {
		t.Errorf("message to a finished task: err = %v", lateErr)
	}
	if count(log, EvMessageSent) != 1 {
		t.Errorf("message.sent events = %d, want 1", count(log, EvMessageSent))
	}
}

func TestPlanApproval_GateHoldsTheSwarmUntilApproved(t *testing.T) {
	k, _, log := newTestKernel(t, planner(map[string][]NewTask{"Goal": {nt("a", "engineer", "x")}}),
		func(c *Config) { c.RequirePlanApproval = true })
	go func() {
		waitFor(t, func() bool { return k.Snapshot().Gate == GatePlan })
		time.Sleep(50 * time.Millisecond)
		if got := byTitle(k.Snapshot(), "a"); got.Turns != 0 {
			t.Errorf("a ran before the plan was approved")
		}
		if err := k.ApprovePlan(); err != nil {
			t.Error(err)
		}
	}()
	snap := run(t, k)
	if task(snap, "t0").Status != StDone || !snap.PlanApproved {
		t.Fatalf("swarm did not finish after approval:\n%s", dump(k))
	}
	if count(log, EvPlanProposed) != 1 {
		t.Errorf("plan.proposed events = %d, want 1", count(log, EvPlanProposed))
	}
	if err := k.ApprovePlan(); err == nil {
		t.Errorf("approving with no plan pending must fail")
	}
}

func TestPlanApproval_RejectSendsTheCoordinatorBackWithTheReason(t *testing.T) {
	fn := func(k *Kernel, s TurnSpec) (port.ProviderResult, error) {
		if s.TaskID == "t0" && s.Turn <= 2 {
			_, err := k.CreateTasks(s.TaskID, CreateTasksIn{Tasks: []NewTask{nt(fmt.Sprintf("plan%d", s.Turn), "engineer", "x")}})
			return port.ProviderResult{}, err
		}
		return done(k, s)
	}
	k, r, _ := newTestKernel(t, fn, func(c *Config) { c.RequirePlanApproval = true })
	go func() {
		waitFor(t, func() bool { return k.Snapshot().Gate == GatePlan })
		if err := k.RejectPlan(""); err == nil {
			t.Error("rejecting without a reason must fail")
		}
		if err := k.RejectPlan("too big, drop the UI"); err != nil {
			t.Error(err)
		}
		waitFor(t, func() bool { return k.Snapshot().Gate == GatePlan && byTitle(k.Snapshot(), "plan2").ID != "" })
		if err := k.ApprovePlan(); err != nil {
			t.Error(err)
		}
	}()
	snap := run(t, k)
	if got := byTitle(snap, "plan1"); got.Status != StCanceled || got.Turns != 0 {
		t.Errorf("plan1 = %+v, want canceled, never run", got)
	}
	if byTitle(snap, "plan2").Status != StDone || task(snap, "t0").Status != StDone {
		t.Fatalf("second plan did not run:\n%s", dump(k))
	}
	if p := r.prompts("t0")[1]; !strings.Contains(p, "PLAN REJECTED BY THE HUMAN: too big, drop the UI") {
		t.Errorf("re-plan prompt lacks the reason: %s", p)
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Error("condition not reached in 10s")
}

func TestBudget_CostCapPausesThenExtendingResumes(t *testing.T) {
	var tasks []NewTask
	for i := 0; i < 6; i++ {
		tasks = append(tasks, nt(fmt.Sprintf("w%d", i), "engineer", fmt.Sprintf("o%d", i)))
	}
	// every turn costs 0.01; cap 0.04 with no reserve
	k, _, log := newTestKernel(t, planner(map[string][]NewTask{"Goal": tasks}), func(c *Config) {
		c.Limits.MaxUSD, c.Limits.Concurrency = 0.04, 1
	})
	go func() {
		waitFor(t, func() bool { return k.Snapshot().Gate == GateBudget })
		snap := k.Snapshot()
		if snap.Finished || task(snap, "t0").Status != StWaiting {
			t.Errorf("a budget pause must not fail or finish the swarm: %+v", task(snap, "t0"))
		}
		if !strings.Contains(snap.GateReason, "cost limit reached ($0.04 of $0.04)") {
			t.Errorf("gate reason = %q", snap.GateReason)
		}
		if err := k.ExtendBudget(1, 0, 0); err != nil {
			t.Error(err)
		}
	}()
	snap := run(t, k)
	if task(snap, "t0").Status != StDone || snap.Limits.MaxUSD != 1.04 {
		t.Fatalf("swarm did not finish after the extension (max_usd=%v):\n%s", snap.Limits.MaxUSD, dump(k))
	}
	if count(log, EvBudgetExtended) != 1 {
		t.Errorf("budget.extended events = %d", count(log, EvBudgetExtended))
	}
}

func TestBudget_ReserveLetsTheSwarmCloseAfterWrapUp(t *testing.T) {
	var tasks []NewTask
	for i := 0; i < 6; i++ {
		tasks = append(tasks, nt(fmt.Sprintf("w%d", i), "engineer", fmt.Sprintf("o%d", i)))
	}
	// cap 0.05, half reserved: new work stops at 0.025, i.e. after the root and 2 workers (0.03)
	k, r, _ := newTestKernel(t, planner(map[string][]NewTask{"Goal": tasks}), func(c *Config) {
		c.Limits.MaxUSD, c.Limits.Reserve, c.Limits.Concurrency = 0.05, 0.5, 1
	})
	go func() {
		waitFor(t, func() bool { return k.Snapshot().Gate == GateBudget })
		if got := k.Snapshot().GateReason; !strings.Contains(got, "reserved for closing") {
			t.Errorf("gate reason = %q", got)
		}
		if err := k.WrapUp(); err != nil {
			t.Error(err)
		}
	}()
	snap := run(t, k)
	if task(snap, "t0").Status != StDone {
		t.Fatalf("the root could not close inside the reserve:\n%s", dump(k))
	}
	canceled := 0
	for _, tv := range snap.Tasks {
		if tv.Status == StCanceled {
			canceled++
		}
	}
	if canceled != 4 || snap.USD > 0.05 {
		t.Errorf("canceled=%d usd=%v, want 4 canceled and usd within the cap", canceled, snap.USD)
	}
	if !strings.Contains(r.prompts("t0")[1], "canceled by the operator to wrap up") {
		t.Errorf("the root was not told why its tasks were canceled")
	}
}

func TestBudget_ReviewersThatAbstainDoNotBlockOrObject(t *testing.T) {
	fn := func(k *Kernel, s TurnSpec) (port.ProviderResult, error) {
		if s.Role == "reviewer-a" || s.Role == "reviewer-b" {
			return port.ProviderResult{}, errors.New("reviewer crashed")
		}
		a := nt("a", "engineer", "x")
		a.ReviewBy = []string{"reviewer-a", "reviewer-b"}
		return planner(map[string][]NewTask{"Goal": {a}})(k, s)
	}
	k, _, log := newTestKernel(t, fn, nil)
	snap := run(t, k)
	if a := byTitle(snap, "a"); a.Status != StDone {
		t.Fatalf("a = %+v, want done (unreviewed)", a)
	}
	evs, _ := log.Read(0)
	for _, e := range evs {
		if e.Type == EvTaskCompleted && e.Task == byTitle(snap, "a").ID && e.Data.Reviewed {
			t.Errorf("a was recorded as reviewed although no reviewer voted")
		}
	}
}

func withPolicy(gw port.Gateway, risk string) func(*Config) {
	return func(c *Config) {
		c.Policy = policy.NewEngine()
		c.Gateway = gw
		c.Policies = map[string]config.Policy{"telegram_send": {Risk: risk, AllowedRoles: []string{"coordinator"}}}
	}
}

// notifier: the root delegates one task, then on resume asks for telegram_send and closes.
func notifier(kind string) agentFn {
	return func(k *Kernel, s TurnSpec) (port.ProviderResult, error) {
		if s.TaskID == "t0" && s.Turn == 2 {
			res, err := done(k, s)
			res.ActionIntents = []port.ActionIntent{{Kind: kind, Payload: map[string]any{"body": "shipped"}}}
			return res, err
		}
		return planner(map[string][]NewTask{"Goal": {nt("a", "engineer", "x")}})(k, s)
	}
}

func TestPolicy_SafeActionExecutesThroughTheGateway(t *testing.T) {
	gw := &fake.Gateway{}
	k, _, log := newTestKernel(t, notifier("telegram_send"), withPolicy(gw, "safe"))
	snap := run(t, k)
	if task(snap, "t0").Status != StDone || gw.CallCount() != 1 || lastBody(gw) != "shipped" {
		t.Fatalf("root=%+v sent=%d", task(snap, "t0"), gw.CallCount())
	}
	if count(log, EvActionExecuted) != 1 || count(log, EvApprovalRequired) != 0 {
		t.Errorf("executed=%d approvals=%d", count(log, EvActionExecuted), count(log, EvApprovalRequired))
	}
}

func TestPolicy_RiskyActionParksUntilApprovedThenExecutesAndCloses(t *testing.T) {
	gw := &fake.Gateway{}
	k, _, _ := newTestKernel(t, notifier("telegram_send"), withPolicy(gw, "risky"))
	go func() {
		waitFor(t, func() bool { return task(k.Snapshot(), "t0").Status == StApproval })
		snap := k.Snapshot()
		if gw.CallCount() != 0 || snap.Finished {
			t.Errorf("the action ran, or the swarm finished, before the verdict")
		}
		if tv := task(snap, "t0"); tv.PendingKind != "telegram_send" || tv.PendingBody != "shipped" {
			t.Errorf("pending = %+v", tv)
		}
		if err := k.Verdict(context.Background(), "t0", true); err != nil {
			t.Error(err)
		}
	}()
	snap := run(t, k)
	if task(snap, "t0").Status != StDone || gw.CallCount() != 1 {
		t.Fatalf("root=%+v sent=%d", task(snap, "t0"), gw.CallCount())
	}
	if err := k.Verdict(context.Background(), "t0", true); err == nil {
		t.Errorf("a second verdict must fail")
	}
}

func TestPolicy_RejectedRiskyActionDoesNotExecuteButTheTaskStillCloses(t *testing.T) {
	gw := &fake.Gateway{}
	k, _, log := newTestKernel(t, notifier("telegram_send"), withPolicy(gw, "risky"))
	go func() {
		waitFor(t, func() bool { return task(k.Snapshot(), "t0").Status == StApproval })
		if err := k.Verdict(context.Background(), "t0", false); err != nil {
			t.Error(err)
		}
	}()
	snap := run(t, k)
	if task(snap, "t0").Status != StDone || gw.CallCount() != 0 {
		t.Fatalf("root=%+v sent=%d", task(snap, "t0"), gw.CallCount())
	}
	if count(log, EvApprovalDenied) != 1 || count(log, EvActionDenied) != 1 {
		t.Errorf("denied events: approval=%d action=%d", count(log, EvApprovalDenied), count(log, EvActionDenied))
	}
}

func TestPolicy_UndeclaredActionOrWrongRoleIsDeniedFailClosed(t *testing.T) {
	for name, mod := range map[string]func(*Config){
		"undeclared kind":  withPolicy(&fake.Gateway{}, "safe"),
		"no policy at all": nil,
	} {
		t.Run(name, func(t *testing.T) {
			gw := &fake.Gateway{}
			m := mod
			if m != nil {
				m = withPolicy(gw, "safe")
			}
			k, _, log := newTestKernel(t, notifier("wire_money"), m)
			snap := run(t, k)
			if task(snap, "t0").Status != StDone || gw.CallCount() != 0 || count(log, EvActionDenied) != 1 {
				t.Fatalf("root=%+v sent=%d denied=%d", task(snap, "t0"), gw.CallCount(), count(log, EvActionDenied))
			}
		})
	}
	// right kind, wrong role: the engineer asks for the coordinator's action
	fn := func(k *Kernel, s TurnSpec) (port.ProviderResult, error) {
		res, err := planner(map[string][]NewTask{"Goal": {nt("a", "engineer", "x")}})(k, s)
		if s.Role == "engineer" {
			res.ActionIntents = []port.ActionIntent{{Kind: "telegram_send", Payload: map[string]any{"body": "hi"}}}
		}
		return res, err
	}
	gw := &fake.Gateway{}
	k, _, log := newTestKernel(t, fn, withPolicy(gw, "safe"))
	run(t, k)
	if gw.CallCount() != 0 || count(log, EvActionDenied) != 1 {
		t.Errorf("wrong role: sent=%d denied=%d", gw.CallCount(), count(log, EvActionDenied))
	}
}

func TestOperator_PauseHoldsNewTurnsAndResumeContinues(t *testing.T) {
	release := make(chan struct{})
	b := nt("b", "writer", "y")
	b.Deps = []string{"a"}
	fn := func(k *Kernel, s TurnSpec) (port.ProviderResult, error) {
		if s.Role == "engineer" {
			<-release
		}
		return planner(map[string][]NewTask{"Goal": {nt("a", "engineer", "x"), b}})(k, s)
	}
	k, _, _ := newTestKernel(t, fn, nil)
	go func() {
		waitFor(t, func() bool { return byTitle(k.Snapshot(), "a").Status == StRunning })
		if err := k.Pause("lunch"); err != nil {
			t.Error(err)
		}
		close(release)
		waitFor(t, func() bool { return byTitle(k.Snapshot(), "a").Status == StDone })
		time.Sleep(50 * time.Millisecond)
		if got := byTitle(k.Snapshot(), "b"); got.Turns != 0 {
			t.Errorf("b started while the swarm was paused")
		}
		if err := k.Resume(); err != nil {
			t.Error(err)
		}
	}()
	if snap := run(t, k); task(snap, "t0").Status != StDone {
		t.Fatalf("swarm did not finish after resume:\n%s", dump(k))
	}
}

func TestOperator_KillInterruptsTheTurnAndCancelsEverythingBelow(t *testing.T) {
	started := make(chan struct{})
	fn := func(k *Kernel, s TurnSpec) (port.ProviderResult, error) {
		return planner(map[string][]NewTask{
			"Goal": {nt("lead", "lead", "a"), nt("other", "writer", "b")},
			"lead": {nt("slow", "engineer", "a/x"), nt("queued", "engineer", "a/y")},
		})(k, s)
	}
	r := &scripted{}
	r.fn = fn
	k, _, _ := newTestKernel(t, nil, func(c *Config) {
		c.Limits.Concurrency = 1
		c.Runner = runnerFunc(func(ctx context.Context, s TurnSpec) (port.ProviderResult, error) {
			if strings.HasPrefix(s.Agent, "engineer-") {
				close(started)
				<-ctx.Done() // a real provider subprocess dies with its context
				return port.ProviderResult{}, ctx.Err()
			}
			return fn(r.k, s)
		})
	})
	r.k = k
	go func() {
		<-started
		lead := byTitle(k.Snapshot(), "lead")
		if err := k.Kill(lead.ID); err != nil {
			t.Error(err)
		}
		if err := k.Kill(lead.ID); err == nil {
			t.Error("killing a dead task must fail")
		}
	}()
	snap := run(t, k)
	if got := byTitle(snap, "lead"); got.Status != StFailed || got.Summary != "killed by the operator" {
		t.Errorf("lead = %+v", got)
	}
	for _, title := range []string{"slow", "queued"} {
		if got := byTitle(snap, title); got.Status != StCanceled {
			t.Errorf("%s = %+v, want canceled", title, got)
		}
	}
	if byTitle(snap, "other").Status != StDone || task(snap, "t0").Status != StDone {
		t.Errorf("the rest of the swarm did not carry on:\n%s", dump(k))
	}
}

type runnerFunc func(ctx context.Context, s TurnSpec) (port.ProviderResult, error)

func (f runnerFunc) RunTurn(ctx context.Context, s TurnSpec) (port.ProviderResult, error) {
	return f(ctx, s)
}

func TestOperator_NoteAndBroadcastReachTheNextTurn(t *testing.T) {
	release := make(chan struct{})
	fn := func(k *Kernel, s TurnSpec) (port.ProviderResult, error) {
		if s.Role == "engineer" {
			<-release
		}
		return planner(map[string][]NewTask{"Goal": {nt("a", "engineer", "x")}})(k, s)
	}
	k, r, _ := newTestKernel(t, fn, nil)
	go func() {
		waitFor(t, func() bool { return byTitle(k.Snapshot(), "a").Status == StRunning })
		if err := k.Note("t0", "prefer sqlite"); err != nil {
			t.Error(err)
		}
		if n, err := k.Broadcast("freeze at 5pm"); err != nil || n != 2 {
			t.Errorf("broadcast reached %d tasks (err %v), want 2", n, err)
		}
		if err := k.Note("t99", "x"); err == nil {
			t.Error("a note to an unknown task must fail")
		}
		close(release)
	}()
	run(t, k)
	p := r.prompts("t0")[1]
	if !strings.Contains(p, "from operator: prefer sqlite") || !strings.Contains(p, "from operator (broadcast): freeze at 5pm") {
		t.Errorf("root resume prompt lacks the operator messages: %s", p)
	}
}

func TestRecovery_ReplayingTheLogContinuesWithoutRepeatingWork(t *testing.T) {
	var tasks []NewTask
	for i := 0; i < 4; i++ {
		tasks = append(tasks, nt(fmt.Sprintf("w%d", i), "engineer", fmt.Sprintf("o%d", i)))
	}
	lib, _ := LoadLibrary("testdata/library")
	log := &MemLog{}
	crash, cancel := context.WithCancel(context.Background())
	r := &scripted{}
	r.fn = func(k *Kernel, s TurnSpec) (port.ProviderResult, error) {
		if s.Agent == "engineer-3" {
			cancel() // the process dies while engineer-3's turn is running
			<-crash.Done()
			return port.ProviderResult{}, crash.Err()
		}
		return planner(map[string][]NewTask{"Goal": tasks})(k, s)
	}
	lim := testLimits()
	lim.Concurrency = 1
	k1, err := New(Config{Swarm: "s1", Goal: "g", Library: lib, Limits: lim, Log: log, Runner: r})
	if err != nil {
		t.Fatal(err)
	}
	r.k = k1
	if _, err := k1.Run(crash); err == nil {
		t.Fatal("the first run should have been interrupted")
	}
	if got := k1.Snapshot(); got.Finished || task(got, "t0").Status != StWaiting {
		t.Fatalf("unexpected state at the crash:\n%s", dump(k1))
	}

	r2 := &scripted{fn: planner(map[string][]NewTask{"Goal": tasks})}
	k2, err := New(Config{Library: lib, Log: log, Runner: r2}) // goal and limits come from the log
	if err != nil {
		t.Fatal(err)
	}
	r2.k = k2
	snap := run(t, k2)
	if task(snap, "t0").Status != StDone || snap.Goal != "g" || len(snap.Tasks) != 5 {
		t.Fatalf("recovered swarm: goal=%q tasks=%d\n%s", snap.Goal, len(snap.Tasks), dump(k2))
	}
	ran := map[string]int{}
	r2.mu.Lock()
	for _, s := range r2.specs {
		ran[s.TaskID]++
	}
	r2.mu.Unlock()
	if ran["t1"] != 0 || ran["t2"] != 0 || ran["t3"] != 1 || ran["t4"] != 1 || ran["t0"] != 1 {
		t.Errorf("turns after recovery = %v, want only the interrupted and the never-started tasks plus the root's resume", ran)
	}
	if got := task(snap, "t3"); got.Turns != 1 {
		t.Errorf("the interrupted turn was counted: t3 turns = %d", got.Turns)
	}
}

func TestRecovery_ATurnInterruptedAfterDelegatingDoesNotDelegateTwice(t *testing.T) {
	lib, _ := LoadLibrary("testdata/library")
	log := &MemLog{}
	crash, cancel := context.WithCancel(context.Background())
	r := &scripted{}
	r.fn = func(k *Kernel, s TurnSpec) (port.ProviderResult, error) {
		k.CreateTasks(s.TaskID, CreateTasksIn{Tasks: []NewTask{nt("a", "engineer", "x")}})
		cancel() // dies after create_tasks, before the turn ends
		<-crash.Done()
		return port.ProviderResult{}, crash.Err()
	}
	k1, _ := New(Config{Swarm: "s1", Goal: "g", Library: lib, Limits: testLimits(), Log: log, Runner: r})
	r.k = k1
	k1.Run(crash)

	r2 := &scripted{fn: done}
	k2, err := New(Config{Library: lib, Log: log, Runner: r2})
	if err != nil {
		t.Fatal(err)
	}
	r2.k = k2
	snap := run(t, k2)
	if len(snap.Tasks) != 2 || task(snap, "t1").Status != StDone || task(snap, "t0").Status != StDone {
		t.Fatalf("want exactly one child, done, and the root done:\n%s", dump(k2))
	}
}

func TestNew_Validation(t *testing.T) {
	lib, _ := LoadLibrary("testdata/library")
	ok := Config{Swarm: "s", Goal: "g", Library: lib, Limits: testLimits(), Log: &MemLog{}, Runner: &scripted{}}
	for name, mod := range map[string]func(*Config){
		"no goal":              func(c *Config) { c.Goal = " " },
		"unknown root role":    func(c *Config) { c.RootRole = "boss" },
		"root cannot delegate": func(c *Config) { c.RootRole = "engineer" },
		"zero concurrency":     func(c *Config) { c.Limits.Concurrency = 0 },
		"reserve of 1":         func(c *Config) { c.Limits.Reserve = 1 },
		"no runner":            func(c *Config) { c.Runner = nil },
	} {
		c := ok
		c.Log = &MemLog{}
		mod(&c)
		if _, err := New(c); err == nil {
			t.Errorf("%s: New accepted an invalid config", name)
		}
	}
}

func TestScale_TwoHundredAgentsThreeLevels(t *testing.T) {
	plan := map[string][]NewTask{}
	for l := 0; l < 10; l++ {
		lead := fmt.Sprintf("lead%d", l)
		plan["Goal"] = append(plan["Goal"], nt(lead, "lead", lead))
		for w := 0; w < 15; w++ {
			n := nt(fmt.Sprintf("%s-w%d", lead, w), "engineer", fmt.Sprintf("%s/o%d", lead, w))
			if w%5 == 0 {
				n.ReviewBy = []string{"reviewer-a", "reviewer-b"}
			}
			if w%3 == 1 {
				n.Deps = []string{fmt.Sprintf("%s-w%d", lead, w-1)}
			}
			plan[lead] = append(plan[lead], n)
		}
	}
	k, _, log := newTestKernel(t, planner(plan), func(c *Config) { c.Limits.MaxTasks, c.Limits.Concurrency = 500, 16 })
	snap := run(t, k)
	// 1 root + 10 leads + 150 workers + 30 workers x 2 reviewers
	if len(snap.Tasks) != 221 || task(snap, "t0").Status != StDone {
		t.Fatalf("tasks=%d root=%s", len(snap.Tasks), task(snap, "t0").Status)
	}
	for _, tv := range snap.Tasks {
		if tv.Status != StDone {
			t.Fatalf("task %s is %s", tv.ID, tv.Status)
		}
	}
	if p := k.PeakConcurrency(); p > 16 {
		t.Errorf("peak concurrency %d exceeded the cap 16", p)
	}
	if n := count(log, EvAgentSpawned); n != 221 {
		t.Errorf("agents spawned = %d, want 221", n)
	}
}

func lastBody(gw *fake.Gateway) string {
	m, _ := gw.LastCall()
	return m.Body
}

func TestSchedule_ATaskWithTwoFailedDependenciesIsCanceledOnce(t *testing.T) {
	c := nt("c", "writer", "z")
	c.Deps = []string{"a", "b"}
	fn := func(k *Kernel, s TurnSpec) (port.ProviderResult, error) {
		if s.Role == "engineer" {
			return port.ProviderResult{}, errors.New("boom")
		}
		return planner(map[string][]NewTask{"Goal": {nt("a", "engineer", "x"), nt("b", "engineer", "y"), c}})(k, s)
	}
	k, _, log := newTestKernel(t, fn, nil)
	run(t, k)
	if n := count(log, EvTaskCanceled); n != 1 {
		t.Errorf("task.canceled events = %d, want 1", n)
	}
}

// fakeWS is a Workspace that reports unowned paths for one task and can fail integration.
type fakeWS struct {
	unowned      map[string][]string
	failTitle    string
	prepared     []string
	integrated   []string
	checkpointed int
	mu           sync.Mutex
}

func (w *fakeWS) Prepare(t TaskView) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.prepared = append(w.prepared, t.ID)
	return "/ws/" + t.ID, nil
}
func (w *fakeWS) Checkpoint(t TaskView) ([]string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.checkpointed++
	return w.unowned[t.Title], nil
}
func (w *fakeWS) Integrate(t TaskView) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if t.Title == w.failTitle {
		return errors.New("merge conflict with work already in the parent workspace, in: README.md\ndetails")
	}
	w.integrated = append(w.integrated, t.Title)
	return nil
}

func TestWorkspace_TurnsRunInTheTaskDirectoryAndFinishedWorkIsIntegrated(t *testing.T) {
	ws := &fakeWS{unowned: map[string][]string{"a": {"other/file.py"}}, failTitle: "b"}
	k, r, log := newTestKernel(t, planner(map[string][]NewTask{"Goal": {nt("a", "engineer", "x"), nt("b", "writer", "y")}}),
		func(c *Config) { c.Workspace = ws })
	snap := run(t, k)
	r.mu.Lock()
	for _, s := range r.specs {
		if s.Dir != "/ws/"+s.TaskID {
			t.Errorf("turn of %s ran in %q", s.TaskID, s.Dir)
		}
	}
	r.mu.Unlock()
	if a := byTitle(snap, "a"); a.Status != StDone {
		t.Errorf("a = %+v", a)
	}
	b := byTitle(snap, "b")
	if b.Status != StFailed || b.Summary != "its work could not be integrated into the parent workspace: merge conflict with work already in the parent workspace, in: README.md" {
		t.Errorf("b = %+v", b)
	}
	// the root learns which paths were discarded and that b did not integrate
	p := r.prompts("t0")[1]
	if !strings.Contains(p, "DISCARDED, it changed paths it does not own: other/file.py") || !strings.Contains(p, "could not be integrated") {
		t.Errorf("root resume prompt: %s", p)
	}
	if count(log, EvWorkspaceUnowned) != 1 || count(log, EvWorkspaceError) != 1 {
		t.Errorf("unowned=%d errors=%d", count(log, EvWorkspaceUnowned), count(log, EvWorkspaceError))
	}
	if got := strings.Join(ws.integrated, ","); got != "a,Goal" {
		t.Errorf("integrated = %q, want a then the root", got)
	}
}

func TestCreateTasks_AFinishedTasksPathsCanBeOwnedByAFollowUp(t *testing.T) {
	var fixErr error
	fn := func(k *Kernel, s TurnSpec) (port.ProviderResult, error) {
		if s.TaskID == "t0" && s.Turn == 2 {
			_, fixErr = k.CreateTasks(s.TaskID, CreateTasksIn{Tasks: []NewTask{nt("fix", "writer", "report.md")}})
			return port.ProviderResult{}, fixErr
		}
		return planner(map[string][]NewTask{"Goal": {nt("report", "writer", "report.md")}})(k, s)
	}
	k, _, _ := newTestKernel(t, fn, nil)
	snap := run(t, k)
	if fixErr != nil || byTitle(snap, "fix").Status != StDone {
		t.Fatalf("follow-up on a delivered file was refused: %v\n%s", fixErr, dump(k))
	}
}

func TestCreateTasks_ATaskAtTheDepthLimitCannotDelegate(t *testing.T) {
	var err error
	fn := func(k *Kernel, s TurnSpec) (port.ProviderResult, error) {
		if tv := task(k.Snapshot(), s.TaskID); tv.Title == "lead" {
			_, err = k.CreateTasks(s.TaskID, CreateTasksIn{Tasks: []NewTask{nt("w", "engineer", "a/x")}})
		}
		return planner(map[string][]NewTask{"Goal": {nt("lead", "lead", "a")}})(k, s)
	}
	// depth limit 1: the root's tasks are the last level; a lead there is refused outright
	var rootErr error
	root := func(k *Kernel, s TurnSpec) (port.ProviderResult, error) {
		if s.TaskID == "t0" && s.Turn == 1 {
			_, rootErr = k.CreateTasks(s.TaskID, CreateTasksIn{Tasks: []NewTask{nt("lead", "lead", "a")}})
		}
		return done(k, s)
	}
	k, _, _ := newTestKernel(t, root, func(c *Config) { c.Limits.MaxDepth = 1 })
	run(t, k)
	if rootErr == nil || !strings.Contains(rootErr.Error(), "last level") {
		t.Errorf("lead at the last level: err = %v", rootErr)
	}
	// depth limit 0: nobody delegates at all
	k, _, log := newTestKernel(t, fn, func(c *Config) { c.Limits.MaxDepth = 0 })
	snap := run(t, k)
	if len(snap.Tasks) != 1 || count(log, EvToolDenied) == 0 {
		t.Errorf("with max_depth 0 the root still delegated:\n%s", dump(k))
	}
	_ = err
}

func TestPrompt_AResumedDelegatorSeesEveryTaskItCreatedNotOnlyTheLastBatch(t *testing.T) {
	fn := func(k *Kernel, s TurnSpec) (port.ProviderResult, error) {
		if s.TaskID == "t0" && s.Turn <= 2 {
			_, err := k.CreateTasks(s.TaskID, CreateTasksIn{Tasks: []NewTask{nt(fmt.Sprintf("batch%d", s.Turn), "engineer", fmt.Sprintf("o%d", s.Turn))}})
			return port.ProviderResult{}, err
		}
		return done(k, s)
	}
	k, r, _ := newTestKernel(t, fn, nil)
	run(t, k)
	p := r.prompts("t0")[2]
	earlier := strings.Index(p, "earlier turns")
	last := strings.Index(p, "delegated last have finished")
	b1, b2 := strings.Index(p, ": batch1"), strings.Index(p, ": batch2")
	if earlier < 0 || last < 0 || !(earlier < b1 && b1 < last && last < b2) {
		t.Errorf("third prompt must list batch1 as earlier and batch2 as the last batch:\n%s", p)
	}
}

// usageKernel runs one engineer task whose turn is played by engineer; the root plans and closes for free.
func usageKernel(t *testing.T, log Log, engineer func(ctx context.Context, k *Kernel, s TurnSpec) (port.ProviderResult, error)) *Kernel {
	t.Helper()
	lib, err := LoadLibrary("testdata/library")
	if err != nil {
		t.Fatal(err)
	}
	var k *Kernel
	runner := runnerFunc(func(ctx context.Context, s TurnSpec) (port.ProviderResult, error) {
		switch {
		case s.Role == "engineer":
			return engineer(ctx, k, s)
		case s.Turn == 1:
			_, err := k.CreateTasks(s.TaskID, CreateTasksIn{Tasks: []NewTask{nt("a", "engineer", "x")}})
			return port.ProviderResult{}, err
		}
		_, err := k.CompleteTask(s.TaskID, CompleteTaskIn{Summary: "closed"})
		return port.ProviderResult{}, err
	})
	if k, err = New(Config{Swarm: "s1", Goal: "g", Library: lib, Limits: testLimits(), Log: log, Runner: runner}); err != nil {
		t.Fatal(err)
	}
	return k
}

func near(a, b float64) bool { return a-b < 1e-9 && b-a < 1e-9 }

func TestUsage_IncrementsAreLoggedAsReportedAndNeverCountedTwice(t *testing.T) {
	log := &MemLog{}
	k := usageKernel(t, log, func(ctx context.Context, k *Kernel, s TurnSpec) (port.ProviderResult, error) {
		port.ObserveUsage(ctx, port.Usage{InputTokens: 100, CostUSD: 0.01})
		if got := k.Snapshot().USD; !near(got, 0.01) {
			t.Errorf("swarm cost while the turn runs = %v, want 0.01 already", got)
		}
		port.ObserveUsage(ctx, port.Usage{InputTokens: 50, OutputTokens: 7, CostUSD: 0.02})
		_, err := k.CompleteTask(s.TaskID, CompleteTaskIn{Summary: "ok"})
		return port.ProviderResult{Usage: port.Usage{InputTokens: 150, OutputTokens: 7, CostUSD: 0.03}}, err
	})
	snap := run(t, k)
	if !near(snap.USD, 0.03) || snap.InTokens != 150 || snap.OutTokens != 7 || !near(task(snap, "t1").USD, 0.03) {
		t.Fatalf("usd=%v in=%d out=%d task=%v, want 0.03 / 150 / 7 / 0.03", snap.USD, snap.InTokens, snap.OutTokens, task(snap, "t1").USD)
	}
	evs, _ := log.Read(0)
	for _, e := range evs {
		if e.Type == EvTurnEnded && e.Task == "t1" {
			if e.Data.Usage.CostUSD != 0 || !near(e.Data.TurnUsage.CostUSD, 0.03) {
				t.Errorf("turn.ended adds %v and reports a turn total of %v; want 0 and 0.03", e.Data.Usage.CostUSD, e.Data.TurnUsage.CostUSD)
			}
		}
	}
	if count(log, EvTurnUsage) != 2 {
		t.Errorf("turn.usage events = %d, want 2", count(log, EvTurnUsage))
	}
}

func TestUsage_AProviderThatReportsOnlyAtTheEndIsCountedOnce(t *testing.T) {
	k := usageKernel(t, &MemLog{}, func(ctx context.Context, k *Kernel, s TurnSpec) (port.ProviderResult, error) {
		_, err := k.CompleteTask(s.TaskID, CompleteTaskIn{Summary: "ok"})
		return port.ProviderResult{Usage: port.Usage{CostUSD: 0.07}}, err
	})
	if snap := run(t, k); !near(snap.USD, 0.07) {
		t.Fatalf("usd = %v, want 0.07", snap.USD)
	}
}

func TestUsage_AKilledTurnKeepsWhatItSpent(t *testing.T) {
	started := make(chan struct{})
	k := usageKernel(t, &MemLog{}, func(ctx context.Context, k *Kernel, s TurnSpec) (port.ProviderResult, error) {
		port.ObserveUsage(ctx, port.Usage{CostUSD: 0.04})
		close(started)
		<-ctx.Done()
		return port.ProviderResult{}, ctx.Err() // like an adapter that returns nothing when killed
	})
	go func() {
		<-started
		if err := k.Kill("t1"); err != nil {
			t.Error(err)
		}
	}()
	snap := run(t, k)
	if tv := task(snap, "t1"); tv.Status != StFailed || !near(tv.USD, 0.04) || !near(snap.USD, 0.04) {
		t.Fatalf("killed task = %+v, swarm usd = %v; want its 0.04 kept", tv, snap.USD)
	}
}

func TestUsage_SurvivesAProcessThatDiesMidTurn(t *testing.T) {
	log := &MemLog{}
	crash, die := context.WithCancel(context.Background())
	k1 := usageKernel(t, log, func(ctx context.Context, k *Kernel, s TurnSpec) (port.ProviderResult, error) {
		port.ObserveUsage(ctx, port.Usage{CostUSD: 0.05})
		die()
		select {} // the process is gone: this turn never returns and never logs its end
	})
	go k1.Run(crash) //nolint:errcheck // abandoned on purpose
	<-crash.Done()
	waitFor(t, func() bool { return count(log, EvTurnUsage) == 1 })
	// a hard kill: only what is already in the log exists. Rebuild from a copy of it.
	evs, _ := log.Read(0)
	dead := &MemLog{}
	for _, e := range evs {
		if e.Type == EvTurnEnded && e.Task == "t1" {
			t.Fatal("the dead turn logged its end; the test no longer simulates a hard kill")
		}
		dead.Append(e)
	}
	k2 := usageKernel(t, dead, func(ctx context.Context, k *Kernel, s TurnSpec) (port.ProviderResult, error) {
		_, err := k.CompleteTask(s.TaskID, CompleteTaskIn{Summary: "ok"})
		return port.ProviderResult{Usage: port.Usage{CostUSD: 0.01}}, err
	})
	snap := run(t, k2)
	if !near(snap.USD, 0.06) || !near(task(snap, "t1").USD, 0.06) {
		t.Fatalf("usd after recovery = %v (task %v), want the dead turn's 0.05 plus the rerun's 0.01", snap.USD, task(snap, "t1").USD)
	}
}

// slowTeam: the root plans three engineer tasks; every engineer turn takes 60ms.
func slowTeam(k *Kernel, s TurnSpec) (port.ProviderResult, error) {
	if s.Role == "engineer" {
		time.Sleep(60 * time.Millisecond)
	}
	return planner(map[string][]NewTask{"Goal": {nt("a", "engineer", "x"), nt("b", "engineer", "y"), nt("c", "engineer", "z")}})(k, s)
}

func wallConfig(c *Config) { c.Limits.Wall, c.Limits.Concurrency = 90*time.Millisecond, 1 }

func pausedEvent(log *MemLog) Event {
	evs, _ := log.Read(0)
	for _, e := range evs {
		if e.Type == EvSwarmPaused {
			return e
		}
	}
	return Event{}
}

func TestWall_PausesNewWorkAndExtendingTheClockResumes(t *testing.T) {
	k, _, log := newTestKernel(t, slowTeam, wallConfig)
	go func() {
		waitFor(t, func() bool { return k.Snapshot().Gate == GateBudget })
		snap := k.Snapshot()
		if e := pausedEvent(log); e.Data.Kind != LimitWall || !strings.Contains(e.Data.Reason, "wall-clock limit for new work reached (90ms)") {
			t.Errorf("paused event = %+v", e.Data)
		}
		if snap.Finished || task(snap, "t0").Status != StWaiting {
			t.Errorf("a wall pause must not fail or finish the swarm")
		}
		// The time spent waiting for the human does not count: after a pause far longer
		// than the limit, a small extension is still enough to finish.
		time.Sleep(300 * time.Millisecond)
		if err := k.ExtendBudget(0, 0, 150*time.Millisecond); err != nil {
			t.Error(err)
		}
	}()
	snap := run(t, k)
	if task(snap, "t0").Status != StDone || snap.Limits.Wall != 240*time.Millisecond {
		t.Fatalf("status=%s wall=%s\n%s", task(snap, "t0").Status, snap.Limits.Wall, dump(k))
	}
	for _, title := range []string{"a", "b", "c"} {
		if byTitle(snap, title).Status != StDone {
			t.Errorf("%s did not finish after the extension:\n%s", title, dump(k))
		}
	}
}

func TestWall_WrapUpClosesASwarmPausedOnTheClock(t *testing.T) {
	k, r, log := newTestKernel(t, slowTeam, wallConfig)
	go func() {
		waitFor(t, func() bool { return k.Snapshot().Gate == GateBudget })
		if err := k.WrapUp(); err != nil {
			t.Error(err)
		}
	}()
	snap := run(t, k)
	if task(snap, "t0").Status != StDone {
		t.Fatalf("the swarm could not close after wrap-up on a wall pause:\n%s", dump(k))
	}
	if n := count(log, EvSwarmPaused); n != 1 {
		t.Errorf("swarm.paused events = %d, want 1: wrap-up must not run into the clock again", n)
	}
	if !strings.Contains(r.prompts("t0")[1], "canceled by the operator to wrap up") {
		t.Errorf("the root was not told what was canceled")
	}
}

// Waiting for the human's verdict on a risky action is not the swarm's time: a wall clock
// of 150ms must survive a 400ms wait, and the swarm must not report that wait as work.
func TestWall_TimeParkedOnARiskyActionDoesNotCount(t *testing.T) {
	gw := &fake.Gateway{}
	k, _, log := newTestKernel(t, notifier("telegram_send"), func(c *Config) {
		withPolicy(gw, "risky")(c)
		c.Limits.Wall = 150 * time.Millisecond
	})
	go func() {
		waitFor(t, func() bool { return task(k.Snapshot(), "t0").Status == StApproval })
		time.Sleep(400 * time.Millisecond)
		if err := k.Verdict(context.Background(), "t0", true); err != nil {
			t.Error(err)
		}
	}()
	snap := run(t, k)
	if task(snap, "t0").Status != StDone || count(log, EvSwarmPaused) != 0 {
		t.Fatalf("status=%s pauses=%d; the wait for the verdict was charged to the clock", task(snap, "t0").Status, count(log, EvSwarmPaused))
	}
	evs, _ := log.Read(0)
	if wall := evs[len(evs)-1].Data.WallS; wall > 0.2 {
		t.Errorf("reported active time = %.3fs, want well under the 0.4s spent waiting", wall)
	}
}

// slowGateway takes as long as a real network call. Found with the real Telegram gateway:
// while the kernel waited for the send, the scheduler saw nothing running and declared the
// swarm stalled. An instant fake never opens that window.
type slowGateway struct {
	fake.Gateway
	delay time.Duration
}

func (g *slowGateway) Send(ctx context.Context, m port.OutboundMessage) error {
	time.Sleep(g.delay)
	return g.Gateway.Send(ctx, m)
}

func TestPolicy_ASlowGatewayCallIsNotMistakenForAStalledSwarm(t *testing.T) {
	for _, risk := range []string{"safe", "risky"} {
		t.Run(risk, func(t *testing.T) {
			gw := &slowGateway{delay: 700 * time.Millisecond} // several scheduler ticks
			k, _, log := newTestKernel(t, notifier("telegram_send"), withPolicy(gw, risk))
			if risk == "risky" {
				go func() {
					waitFor(t, func() bool { return task(k.Snapshot(), "t0").Status == StApproval })
					if err := k.Verdict(context.Background(), "t0", true); err != nil {
						t.Error(err)
					}
				}()
			}
			snap := run(t, k)
			if root := task(snap, "t0"); root.Status != StDone {
				t.Fatalf("root = %s: %s", root.Status, root.Summary)
			}
			if gw.CallCount() != 1 || count(log, EvActionExecuted) != 1 {
				t.Errorf("sends=%d executed=%d", gw.CallCount(), count(log, EvActionExecuted))
			}
		})
	}
}
