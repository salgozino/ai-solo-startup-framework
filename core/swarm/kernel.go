package swarm

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/salgozino/ai-solo-startup-framework/config"
	"github.com/salgozino/ai-solo-startup-framework/core/policy"
	"github.com/salgozino/ai-solo-startup-framework/core/port"
)

// TurnSpec is one provider invocation the kernel asks for.
type TurnSpec struct {
	TaskID, Agent, Role, Prompt string
	// Dir is the working directory of the turn ("" = the process's own).
	Dir  string
	Turn int
}

// Runner executes one turn with the provider configured for the role. While it runs, the
// agent calls back into the kernel through the swarm tools, identified by TaskID.
type Runner interface {
	RunTurn(ctx context.Context, spec TurnSpec) (port.ProviderResult, error)
}

// Workspace gives each task a directory and folds finished work into its parent's.
type Workspace interface {
	// Prepare returns the directory the task's next turn runs in. Idempotent.
	Prepare(t TaskView) (string, error)
	// Checkpoint records the task's work after a turn. It returns the paths the task
	// changed outside the ones it owns: those are not recorded and never reach the parent.
	Checkpoint(t TaskView) (unowned []string, err error)
	// Integrate folds the task's finished work into its parent's workspace. An error
	// (e.g. a merge conflict) fails the task.
	Integrate(t TaskView) error
}

// Config wires a Kernel.
type Config struct {
	Swarm    string
	Goal     string
	Library  map[string]*Role
	RootRole string
	Limits   Limits
	// RequirePlanApproval parks the swarm after the root's first plan until the human
	// approves it.
	RequirePlanApproval bool
	Log                 Log
	Runner              Runner
	Workspace           Workspace // nil: every turn runs in the process's directory
	// Policy, Policies and Gateway classify and execute action intents. With a nil
	// Policy every action is denied (fail closed).
	Policy   *policy.Engine
	Policies map[string]config.Policy
	Gateway  port.Gateway
	// ExtraRules are appended to the rules of every work turn (e.g. how to use the
	// shared memory the composition root wired in).
	ExtraRules []string
	// Seed is where the workspace started (nil: an empty repository). Branch, when set, is
	// the delivery branch fixed by the human; otherwise the coordinator proposes one.
	// SeedFiles (at most a cap, out of SeedFileCount) show the coordinator the tree.
	Seed          *Seed
	Branch        string
	SeedFiles     []string
	SeedFileCount int
	// SeedChanged (at most a cap, out of SeedChangedCount) lists, for a seed with a base, the
	// files changed between the merge base and the seeded commit, shown to planning turns.
	SeedChanged      []string
	SeedChangedCount int
	// OnEvent observes every event after it is logged and applied. It is called with the
	// kernel lock held: it must not call back into the kernel and must not block.
	OnEvent func(Event)
}

// Kernel runs one swarm.
type Kernel struct {
	mu      sync.Mutex
	cfg     Config
	st      *State
	running int
	peak    int
	cancels map[string]context.CancelFunc
	kickCh  chan struct{}
	logErr  error
}

// New builds a Kernel. If the log already holds events the swarm is recovered from them
// (Goal and Limits then come from the log, not from cfg); otherwise it is started fresh.
func New(cfg Config) (*Kernel, error) {
	if cfg.RootRole == "" {
		cfg.RootRole = "coordinator"
	}
	root, ok := cfg.Library[cfg.RootRole]
	switch {
	case cfg.Log == nil || cfg.Runner == nil:
		return nil, errors.New("swarm: Log and Runner are required")
	case !ok:
		return nil, fmt.Errorf("swarm: root role %q is not in the library", cfg.RootRole)
	case !root.CanDelegate:
		return nil, fmt.Errorf("swarm: root role %q must have can_delegate: true", cfg.RootRole)
	}
	k := &Kernel{cfg: cfg, st: newState(), cancels: map[string]context.CancelFunc{}, kickCh: make(chan struct{}, 1)}
	events, err := cfg.Log.Read(0)
	if err != nil {
		return nil, err
	}
	if len(events) > 0 {
		for _, e := range events {
			k.st.apply(e)
		}
		k.recover()
		return k, k.logErr
	}
	switch {
	case strings.TrimSpace(cfg.Goal) == "":
		return nil, errors.New("swarm: goal is required")
	case cfg.Limits.Concurrency < 1 || cfg.Limits.MaxTasks < 1 || cfg.Limits.MaxTurnsPerTask < 1 || cfg.Limits.MaxDepth < 0:
		return nil, errors.New("swarm: limits.concurrency, max_tasks and max_turns_per_task must be at least 1")
	case cfg.Limits.Reserve < 0 || cfg.Limits.Reserve >= 1:
		return nil, errors.New("swarm: limits.reserve must be in [0, 1)")
	}
	lim := cfg.Limits
	k.st.Swarm = cfg.Swarm
	k.emit(EvSwarmStarted, nil, Data{Goal: cfg.Goal, Limits: &lim, Seed: cfg.Seed, Branch: cfg.Branch})
	k.emit(EvTaskCreated, &Task{ID: "t0"}, Data{Title: "Goal", Role: cfg.RootRole, Brief: cfg.Goal, Kind: KindWork})
	return k, k.logErr
}

// recover repairs what a crash left half-done. Callers hold no lock (construction time).
func (k *Kernel) recover() {
	k.emit(evSwarmRecovered, nil, Data{})
	for _, id := range k.st.Order {
		t := k.st.Tasks[id]
		if t.Status != StRunning {
			continue
		}
		// Children the interrupted turn already created stay: the turn counts as a
		// delegation instead of running again and creating them twice.
		var created []string
		for _, cid := range k.st.Order {
			if c := k.st.Tasks[cid]; c.Parent == t.ID && c.Kind == KindWork && c.CreatedTurn == t.Turns && !Terminal(c.Status) {
				created = append(created, cid)
			}
		}
		if len(created) > 0 {
			k.emit(EvTaskWaiting, t, Data{On: created, Reason: "recovered"})
			continue
		}
		k.emit(evTurnInterrupted, t, Data{})
	}
}

func (k *Kernel) kick() {
	select {
	case k.kickCh <- struct{}{}:
	default:
	}
}

// emit logs one event and applies it. Callers hold k.mu (or own the kernel exclusively).
func (k *Kernel) emit(typ string, t *Task, d Data) {
	e := Event{Seq: k.st.Seq + 1, TS: time.Now().UTC(), Swarm: k.st.Swarm, Type: typ, Data: d}
	if t != nil {
		e.Task, e.Agent = t.ID, t.Agent
	}
	if err := k.cfg.Log.Append(e); err != nil && k.logErr == nil {
		k.logErr = fmt.Errorf("swarm: event log: %w", err)
	}
	k.st.apply(e)
	if k.cfg.OnEvent != nil {
		k.cfg.OnEvent(e)
	}
}

func (k *Kernel) role(t *Task) *Role { return k.cfg.Library[t.Role] }

func (k *Kernel) maxTurns(t *Task) int {
	if r := k.role(t); r != nil && r.MaxTurns > 0 {
		return r.MaxTurns
	}
	return k.st.Limits.MaxTurnsPerTask
}

func (k *Kernel) elapsed() time.Duration {
	if k.st.runningTurns == 0 {
		return k.st.Active
	}
	return k.st.Active + time.Since(k.st.LastTS)
}

// budgetBlocks returns why a turn may not start for budget reasons, or "". Both limits
// stop NEW work first and leave room to close: a turn that resumes delegated work may
// spend the cost reserve, and is not held by the wall clock at all. Without that, a swarm
// paused on the clock could never be wrapped up (found by a real run): closing is bounded
// anyway, by turn_timeout and by the number of tasks waiting.
func (k *Kernel) budgetBlocks(resume bool) string {
	lim := k.st.Limits
	if !resume && lim.Wall > 0 && k.elapsed() >= lim.Wall {
		return fmt.Sprintf("%s (%s)", wallReason, lim.Wall)
	}
	if lim.MaxUSD > 0 {
		limit := lim.MaxUSD
		if !resume {
			limit = lim.MaxUSD * (1 - lim.Reserve)
		}
		if k.st.USD >= limit {
			if resume || lim.Reserve == 0 {
				return fmt.Sprintf("cost limit reached ($%.2f of $%.2f)", k.st.USD, lim.MaxUSD)
			}
			return fmt.Sprintf("cost limit for new work reached ($%.2f of $%.2f; the rest is reserved for closing)", k.st.USD, lim.MaxUSD)
		}
	}
	return ""
}

// Run drives the swarm until the root task is terminal or ctx ends. It returns the final
// snapshot; ctx cancellation leaves the swarm resumable from its log.
func (k *Kernel) Run(ctx context.Context) (Snapshot, error) {
	for {
		k.mu.Lock()
		if k.logErr != nil {
			err := k.logErr
			k.mu.Unlock()
			return Snapshot{}, err
		}
		root := k.st.Root()
		if Terminal(root.Status) && k.running == 0 {
			if !k.st.Finished {
				k.emit(EvSwarmFinished, root, Data{Status: root.Status, Summary: root.Summary, SwarmUSD: k.st.USD, WallS: k.elapsed().Seconds()})
			}
			snap := k.snapshotLocked()
			k.mu.Unlock()
			return snap, nil
		}
		k.schedule(ctx)
		k.mu.Unlock()
		select {
		case <-k.kickCh:
		case <-time.After(250 * time.Millisecond):
		case <-ctx.Done():
			k.mu.Lock()
			for _, cancel := range k.cancels {
				cancel()
			}
			k.mu.Unlock()
			// Let the canceled turns log their end; whatever is still running after the
			// grace period is repaired by recovery.
			for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
				k.mu.Lock()
				n := k.running
				k.mu.Unlock()
				if n == 0 {
					break
				}
			}
			return k.Snapshot(), ctx.Err()
		}
	}
}

// schedule starts every turn that may start now and resolves finished review panels.
// Callers hold k.mu.
func (k *Kernel) schedule(ctx context.Context) {
	blocked := ""
	waitingHuman := false
	for changed := true; changed; {
		changed = false
		for _, id := range k.st.Order {
			t := k.st.Tasks[id]
			switch t.Status {
			case StApproval:
				waitingHuman = true
			case StPending:
				if p := k.st.Tasks[t.Parent]; p != nil && p.Status != StWaiting {
					if Terminal(p.Status) {
						k.emit(EvTaskCanceled, t, Data{Reason: "parent " + p.ID + " is " + p.Status})
						changed = true
					}
					continue // the creator's turn has not ended yet
				}
				ready := true
				for _, dep := range t.Deps {
					switch ds := k.st.Tasks[dep].Status; {
					case ds == StFailed || ds == StCanceled:
						k.emit(EvTaskCanceled, t, Data{Reason: "dependency " + dep + " " + ds})
						changed, ready = true, false
					case ds != StDone:
						ready = false
					}
					if t.Status != StPending {
						break // canceled once is enough
					}
				}
				if ready && t.Status == StPending {
					blocked = k.tryStart(ctx, t, false, blocked)
				}
			case StWaiting:
				if k.st.allTerminal(t.WaitOn) {
					blocked = k.tryStart(ctx, t, true, blocked)
				}
			case StReview:
				if k.st.allTerminal(t.Reviews) {
					k.resolveReview(t)
					changed = true
				}
			}
		}
	}
	if k.running > 0 || k.st.Gate != "" || waitingHuman || Terminal(k.st.Root().Status) {
		return
	}
	if blocked != "" {
		kind := LimitCost
		if strings.HasPrefix(blocked, wallReason) {
			kind = LimitWall
		}
		k.emit(EvSwarmPaused, nil, Data{Gate: GateBudget, Kind: kind, Reason: blocked})
		return
	}
	// Nothing runs, nothing can start, nobody is being waited for: a kernel bug or a
	// dependency cycle. Fail loudly instead of idling forever.
	k.emit(EvTaskFailed, k.st.Root(), Data{Reason: "swarm stalled: no task can run"})
}

// Which limit closed the budget gate (Data.Kind of swarm.paused).
const (
	LimitCost = "cost"
	LimitWall = "wall"
)

const wallReason = "wall-clock limit for new work reached"

// tryStart starts t's next turn when the gate, the pool and the budget allow it. It
// returns the budget reason that blocked it (or the reason passed in).
func (k *Kernel) tryStart(ctx context.Context, t *Task, resume bool, blocked string) string {
	if k.st.Gate != "" || k.running >= k.st.Limits.Concurrency {
		return blocked
	}
	if why := k.budgetBlocks(resume); why != "" {
		return why
	}
	k.startTurn(ctx, t, resume)
	return blocked
}

func (k *Kernel) view(t *Task) TaskView {
	return TaskView{ID: t.ID, Parent: t.Parent, Title: t.Title, Role: t.Role, Kind: t.Kind, ReviewOf: t.ReviewOf,
		Status: t.Status, Agent: t.Agent, Depth: t.Depth, Outputs: t.Outputs}
}

// startTurn runs one provider turn for t in its own goroutine. Callers hold k.mu.
func (k *Kernel) startTurn(ctx context.Context, t *Task, resume bool) {
	if t.Agent == "" {
		t.Agent = fmt.Sprintf("%s-%d", t.Role, k.st.instances[t.Role]+1)
		k.emit(EvAgentSpawned, t, Data{Role: t.Role, Depth: t.Depth})
	}
	dir := ""
	if k.cfg.Workspace != nil {
		var err error
		if dir, err = k.cfg.Workspace.Prepare(k.view(t)); err != nil {
			k.emit(EvWorkspaceError, t, Data{Error: err.Error()})
			k.emit(EvTaskFailed, t, Data{Reason: "workspace: " + err.Error()})
			return
		}
	}
	prompt := k.prompt(t, resume) // before turn.started: that event consumes the inbox
	k.emit(EvTurnStarted, t, Data{Turn: t.Turns + 1, Resumed: resume})
	k.running++
	if k.running > k.peak {
		k.peak = k.running
	}
	tctx, cancel := context.WithCancel(ctx)
	if d := k.st.Limits.TurnTimeout; d > 0 {
		tctx, cancel = context.WithTimeout(ctx, d)
	}
	k.cancels[t.ID] = cancel
	spec := TurnSpec{TaskID: t.ID, Agent: t.Agent, Role: t.Role, Prompt: prompt, Dir: dir, Turn: t.Turns}
	turn := t.Turns
	// Usage is logged as the provider reports it, not only when the turn ends: a turn
	// that is killed, or a process that dies, has still spent it.
	var reported port.Usage
	tctx = port.WithUsageObserver(tctx, func(u port.Usage) {
		k.mu.Lock()
		defer k.mu.Unlock()
		reported = reported.Add(u)
		k.emit(EvTurnUsage, t, Data{Turn: turn, Usage: &u})
	})
	go func() {
		res, err := k.cfg.Runner.RunTurn(tctx, spec)
		cancel()
		k.mu.Lock()
		defer k.mu.Unlock()
		defer k.kick()
		delete(k.cancels, t.ID)
		k.running--
		total := res.Usage
		if total == (port.Usage{}) {
			total = reported // the provider returned nothing on its way out
		}
		// Only what was not already logged is added now.
		usage := port.Usage{InputTokens: max(total.InputTokens-reported.InputTokens, 0), OutputTokens: max(total.OutputTokens-reported.OutputTokens, 0),
			CacheReadTokens: max(total.CacheReadTokens-reported.CacheReadTokens, 0), CostUSD: max(total.CostUSD-reported.CostUSD, 0)}
		d := Data{Turn: turn, Usage: &usage, TurnUsage: &total, SwarmUSD: k.st.USD + usage.CostUSD}
		if err != nil {
			d.Error = err.Error()
		}
		k.emit(EvTurnEnded, t, d)
		if k.cfg.Workspace != nil {
			unowned, werr := k.cfg.Workspace.Checkpoint(k.view(t))
			if werr != nil {
				k.emit(EvWorkspaceError, t, Data{Error: werr.Error()})
			}
			if len(unowned) > 0 {
				k.emit(EvWorkspaceUnowned, t, Data{Outputs: unowned})
			}
		}
		if t.Status != StRunning {
			return // killed while it ran
		}
		if ctx.Err() != nil {
			return // the process is stopping: leave the turn for recovery
		}
		if err != nil {
			k.emit(EvTaskFailed, t, Data{Reason: "provider: " + firstLine(err.Error())})
			return
		}
		var intents []Intent
		for _, in := range res.ActionIntents {
			intents = append(intents, Intent{Kind: in.Kind, Payload: in.Payload})
		}
		k.runIntents(ctx, t, intents, t.closing, tail(res.Output, 300))
	}()
}

// runIntents classifies and executes the action intents of a turn in order, then settles
// the turn. A risky intent parks the task until the human verdict. Callers hold k.mu.
func (k *Kernel) runIntents(ctx context.Context, t *Task, intents []Intent, cl *Close, outputTail string) {
	for len(intents) > 0 {
		in := intents[0]
		intents = intents[1:]
		kind := policy.HardDeny
		token := ""
		if k.cfg.Policy != nil {
			res := k.cfg.Policy.Classify(policy.ActionIntent{Kind: in.Kind}, t.Role, k.cfg.Policies)
			kind, token = res.Kind, res.ApprovalToken
		}
		switch kind {
		case policy.Escalate:
			in := in
			k.emit(EvApprovalRequired, t, Data{Intent: &in, Rest: intents, Close: cl})
			return
		case policy.Permit:
			k.execute(ctx, t, in, token)
		default:
			k.emit(EvActionDenied, t, Data{Kind: in.Kind, Feedback: fmt.Sprintf("SYSTEM: action %s was denied by the risk policy for role %s. It did not happen.", in.Kind, t.Role)})
		}
		if t.Status != StRunning {
			return // killed while the action ran
		}
	}
	k.settle(t, cl, outputTail)
}

// execute performs one permitted action. It releases k.mu around the gateway call.
func (k *Kernel) execute(ctx context.Context, t *Task, in Intent, token string) {
	err := k.cfg.Policy.ValidateToken(token)
	if err == nil && k.cfg.Gateway == nil {
		err = errors.New("no gateway is configured")
	}
	if err == nil {
		body, _ := in.Payload["body"].(string)
		// The task is busy for as long as the call takes. Counting it as running keeps the
		// scheduler from seeing an idle swarm and declaring it stalled, and keeps Run from
		// returning, while the lock is released.
		k.running++
		k.mu.Unlock()
		sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		err = k.cfg.Gateway.Send(sctx, port.OutboundMessage{Channel: "telegram", Body: body})
		cancel()
		k.mu.Lock()
		k.running--
		k.kick()
	}
	if err != nil {
		k.emit(EvActionFailed, t, Data{Kind: in.Kind, Error: err.Error(), Feedback: fmt.Sprintf("SYSTEM: action %s failed: %s", in.Kind, firstLine(err.Error()))})
		return
	}
	k.emit(EvActionExecuted, t, Data{Kind: in.Kind})
}

// settle decides what a finished turn means for its task. Callers hold k.mu.
func (k *Kernel) settle(t *Task, cl *Close, outputTail string) {
	var created []string
	for _, id := range k.st.Order {
		if c := k.st.Tasks[id]; c.Parent == t.ID && c.Kind == KindWork && c.CreatedTurn == t.Turns && c.Status == StPending {
			created = append(created, id)
		}
	}
	switch {
	case len(created) > 0:
		k.emit(EvTaskWaiting, t, Data{On: created})
		if t.Parent == "" && !k.st.PlanApproved {
			if k.cfg.RequirePlanApproval {
				k.emit(EvPlanProposed, t, Data{Tasks: created})
				k.emit(EvSwarmPaused, nil, Data{Gate: GatePlan, Reason: "the coordinator's plan awaits your approval"})
			} else {
				k.st.PlanApproved = true
			}
		}
	case cl != nil && t.Kind == KindReview:
		k.emit(EvReviewVerdict, t, Data{ReviewOf: t.ReviewOf, Verdict: cl.Verdict, Summary: cl.Summary})
	case cl != nil && len(t.ReviewBy) > 0:
		var reviews []string
		parent := k.st.Tasks[t.Parent]
		for _, role := range t.ReviewBy {
			id := fmt.Sprintf("t%d", k.st.nextTask)
			d := Data{Title: "Review " + t.ID + ": " + t.Title, Role: role, Kind: KindReview, ReviewOf: t.ID}
			if parent != nil {
				d.Parent, d.Depth = parent.ID, parent.Depth+1
			}
			k.emit(EvTaskCreated, &Task{ID: id}, d)
			reviews = append(reviews, id)
		}
		k.emit(EvTaskInReview, t, Data{Summary: cl.Summary, Artifacts: cl.Artifacts, Reviews: reviews, ReviewBy: t.ReviewBy})
	case cl != nil:
		t.Summary, t.Artifacts = cl.Summary, cl.Artifacts
		k.complete(t, false)
	case t.Nudges < 1 && t.Turns < k.maxTurns(t):
		k.emit(EvTaskNudged, t, Data{Feedback: "SYSTEM: your previous turn ended without calling the tool that closes your task, so its text output was discarded. Call that tool now.", Summary: outputTail})
	default:
		k.emit(EvTaskFailed, t, Data{Reason: "ended its turn without closing the task: " + outputTail})
	}
}

// complete integrates t's work into its parent's workspace and marks it done. Callers hold k.mu.
func (k *Kernel) complete(t *Task, reviewed bool) {
	if k.cfg.Workspace != nil {
		if err := k.cfg.Workspace.Integrate(k.view(t)); err != nil {
			k.emit(EvWorkspaceError, t, Data{Error: err.Error()})
			k.emit(EvTaskFailed, t, Data{Reason: "its work could not be integrated into the parent workspace: " + firstLine(err.Error())})
			return
		}
	}
	k.emit(EvTaskCompleted, t, Data{Summary: t.Summary, Artifacts: t.Artifacts, Reviewed: reviewed})
}

// resolveReview closes a review panel: all approve -> done; otherwise one rework cycle,
// then failed. Callers hold k.mu.
func (k *Kernel) resolveReview(t *Task) {
	// A reviewer that failed or was canceled abstains: only a verdict can object.
	var objections []string
	voted := false
	for _, rid := range t.Reviews {
		r := k.st.Tasks[rid]
		if r.Status != StDone {
			continue
		}
		voted = true
		if r.Verdict != VerdictApprove {
			objections = append(objections, fmt.Sprintf("[%s] %s", r.Role, r.Summary))
		}
	}
	switch {
	case len(objections) == 0:
		k.complete(t, voted)
	case t.Attempt < 1:
		k.emit(EvTaskRework, t, Data{Objections: objections})
	default:
		// The work exists and its parent may want to build on it: integrate it, but
		// report the task as failed so nobody mistakes it for approved.
		note := "its work is in the parent workspace, NOT approved"
		if k.cfg.Workspace != nil {
			if err := k.cfg.Workspace.Integrate(k.view(t)); err != nil {
				note = "its work was NOT integrated: " + firstLine(err.Error())
			}
		}
		k.emit(EvTaskFailed, t, Data{Reason: "review panel rejected it after one rework (" + note + "): " + strings.Join(objections, " | ")})
	}
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return "…" + s[len(s)-n:]
	}
	return s
}
