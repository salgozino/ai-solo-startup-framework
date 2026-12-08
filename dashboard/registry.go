// Package dashboard serves the swarm dashboard: one long-lived web server that shows every
// swarm run, live or finished, and lets the operator act on live ones.
//
// Reads never depend on a swarm's process: every view is a projection of the run's
// events.jsonl (core/swarm Projection, the kernel's own rules), tailed while the run is
// live. Only actions go to the run's control API, found through its control file.
package dashboard

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/salgozino/ai-solo-startup-framework/core/swarm"
	"github.com/salgozino/ai-solo-startup-framework/transport/swarmapi"
)

// Run states as the dashboard shows them.
const (
	StateRunning     = "running"     // live, no gate closed
	StatePaused      = "paused"      // live, a gate is closed (plan, budget, operator)
	StateInterrupted = "interrupted" // not finished and no live process: resume it from the CLI
	StateFinished    = "finished"
)

// Registry discovers runs and keeps one projection per run, updated incrementally.
type Registry struct {
	// Roots are directories whose subdirectories are run directories (.swarm/runs).
	Roots []string
	// Alive reports whether a pid is a running process; nil uses the OS.
	Alive func(pid int) bool

	mu   sync.Mutex
	runs map[string]*run
}

type run struct {
	mu     sync.Mutex
	key    string
	dir    string
	tail   *swarm.LogTailer
	proj   *swarm.Projection
	events []swarm.Event
	err    string
}

// RunSummary is one line of the runs list.
type RunSummary struct {
	Key         string    `json:"key"`
	Dir         string    `json:"dir"`
	Name        string    `json:"name"`
	Swarm       string    `json:"swarm"`
	Goal        string    `json:"goal"`
	State       string    `json:"state"`
	Outcome     string    `json:"outcome,omitempty"` // the root's status once finished
	Live        bool      `json:"live"`
	Gate        string    `json:"gate,omitempty"`
	GateReason  string    `json:"gate_reason,omitempty"`
	GateKind    string    `json:"gate_kind,omitempty"`
	USD         float64   `json:"usd"`
	MaxUSD      float64   `json:"max_usd"`
	WallS       float64   `json:"wall_s"` // the wall-clock limit in seconds, 0 = none
	ActiveS     float64   `json:"active_s"`
	Tasks       int       `json:"tasks"`
	TasksDone   int       `json:"tasks_done"`
	TasksFailed int       `json:"tasks_failed"`
	Running     int       `json:"running"`
	Pending     int       `json:"pending"` // inbox items: decisions waiting for the human
	StartedAt   time.Time `json:"started_at"`
	LastAt      time.Time `json:"last_at"`
	ResumeCmd   string    `json:"resume_cmd,omitempty"`
	Seq         int64     `json:"seq"`
	Error       string    `json:"error,omitempty"`
	// A run seeded from a repository: where it started and the branch it is delivered on.
	Seed          *swarm.Seed `json:"seed,omitempty"`
	Branch        string      `json:"branch,omitempty"`
	BranchFixed   bool        `json:"branch_fixed,omitempty"`
	Delivered     string      `json:"delivered,omitempty"`
	DeliveryError string      `json:"delivery_error,omitempty"`
}

// PlanTask is one task of a plan awaiting approval.
type PlanTask struct {
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	Role     string   `json:"role"`
	Brief    string   `json:"brief"`
	Outputs  []string `json:"outputs"`
	Deps     []string `json:"deps"`
	ReviewBy []string `json:"review_by"`
}

// InboxItem is one decision the human owes a run.
type InboxItem struct {
	RunKey     string     `json:"run_key"`
	RunName    string     `json:"run_name"`
	Goal       string     `json:"goal"`
	Live       bool       `json:"live"`
	Kind       string     `json:"kind"` // plan | budget | action
	Task       string     `json:"task,omitempty"`
	Agent      string     `json:"agent,omitempty"`
	Title      string     `json:"title,omitempty"`
	IntentKind string     `json:"intent_kind,omitempty"`
	Body       string     `json:"body,omitempty"`
	Reason     string     `json:"reason,omitempty"`
	GateKind   string     `json:"gate_kind,omitempty"`
	Plan       []PlanTask `json:"plan,omitempty"`
	Branch     string     `json:"branch,omitempty"` // plan: the delivery branch named so far
	Since      time.Time  `json:"since"`
}

// Inbox kinds.
const (
	InboxPlan   = "plan"
	InboxBudget = "budget"
	InboxAction = "action"
)

// Discover finds run directories under the roots and in the live control files, and drops
// runs whose directory is gone.
func (r *Registry) Discover() {
	found := map[string]string{} // key -> dir
	add := func(dir string) {
		if _, err := os.Stat(filepath.Join(dir, "events.jsonl")); err != nil {
			return
		}
		abs, err := filepath.Abs(dir)
		if err != nil {
			return
		}
		if key, err := swarmapi.RunKey(abs); err == nil {
			found[key] = abs
		}
	}
	for _, root := range r.Roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				add(filepath.Join(root, e.Name()))
			}
		}
	}
	if cfs, err := swarmapi.ListControls(); err == nil {
		for _, cf := range cfs {
			add(cf.Run)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.runs == nil {
		r.runs = map[string]*run{}
	}
	for key, dir := range found {
		if _, ok := r.runs[key]; !ok {
			r.runs[key] = &run{key: key, dir: dir, tail: swarm.NewLogTailer(filepath.Join(dir, "events.jsonl")), proj: swarm.NewProjection()}
		}
	}
	for key := range r.runs {
		if _, ok := found[key]; !ok {
			delete(r.runs, key)
		}
	}
}

// get returns the run with key, discovering runs once if it is not known yet.
func (r *Registry) get(key string) *run {
	r.mu.Lock()
	ru := r.runs[key]
	r.mu.Unlock()
	if ru != nil {
		return ru
	}
	r.Discover()
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.runs[key]
}

func (r *Registry) all() []*run {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*run, 0, len(r.runs))
	for _, ru := range r.runs {
		out = append(out, ru)
	}
	return out
}

// refresh folds the events appended since the last read. Callers hold ru.mu.
func (ru *run) refresh() {
	evs, err := ru.tail.Next()
	for _, e := range evs {
		ru.proj.Apply(e)
		ru.events = append(ru.events, e)
	}
	ru.err = ""
	if err != nil {
		ru.err = err.Error()
	}
}

// control returns the run's control file when its process is alive.
func (r *Registry) control(dir string) (swarmapi.ControlFile, bool) {
	cf, err := swarmapi.ReadControl(dir)
	if err != nil || cf.Addr == "" {
		return cf, false
	}
	alive := r.Alive
	if alive == nil {
		alive = pidAlive
	}
	return cf, alive(cf.PID)
}

// ErrNoRun is returned for an unknown run key.
var ErrNoRun = errors.New("no such run")

// View is a run's full state for the run page.
type View struct {
	Summary  RunSummary     `json:"summary"`
	Snapshot swarm.Snapshot `json:"snapshot"`
	Inbox    []InboxItem    `json:"inbox"`
}

// Run refreshes and returns one run.
func (r *Registry) Run(key string) (View, error) {
	ru := r.get(key)
	if ru == nil {
		return View{}, ErrNoRun
	}
	ru.mu.Lock()
	defer ru.mu.Unlock()
	ru.refresh()
	snap := ru.proj.Snapshot()
	_, live := r.control(ru.dir)
	inbox := inboxOf(ru, snap, live)
	return View{Summary: summarize(ru, snap, live, len(inbox)), Snapshot: snap, Inbox: inbox}, nil
}

// Events returns a run's events with Seq > after, refreshing first.
func (r *Registry) Events(key string, after int64) ([]swarm.Event, error) {
	ru := r.get(key)
	if ru == nil {
		return nil, ErrNoRun
	}
	ru.mu.Lock()
	defer ru.mu.Unlock()
	ru.refresh()
	i := sort.Search(len(ru.events), func(i int) bool { return ru.events[i].Seq > after })
	return append([]swarm.Event(nil), ru.events[i:]...), nil
}

// Dir returns a run's directory.
func (r *Registry) Dir(key string) (string, error) {
	ru := r.get(key)
	if ru == nil {
		return "", ErrNoRun
	}
	return ru.dir, nil
}

// Control returns the control file of a live run.
func (r *Registry) Control(key string) (swarmapi.ControlFile, error) {
	ru := r.get(key)
	if ru == nil {
		return swarmapi.ControlFile{}, ErrNoRun
	}
	cf, live := r.control(ru.dir)
	if !live {
		return cf, errors.New("this run is not live: resume it from the CLI to act on it")
	}
	return cf, nil
}

// Overview discovers, refreshes every run and returns the runs list (latest activity
// first) and the global inbox.
func (r *Registry) Overview() ([]RunSummary, []InboxItem) {
	r.Discover()
	var runs []RunSummary
	var inbox []InboxItem
	for _, ru := range r.all() {
		ru.mu.Lock()
		ru.refresh()
		snap := ru.proj.Snapshot()
		_, live := r.control(ru.dir)
		items := inboxOf(ru, snap, live)
		runs = append(runs, summarize(ru, snap, live, len(items)))
		inbox = append(inbox, items...)
		ru.mu.Unlock()
	}
	sort.Slice(runs, func(i, j int) bool {
		if !runs[i].LastAt.Equal(runs[j].LastAt) {
			return runs[i].LastAt.After(runs[j].LastAt)
		}
		return runs[i].Key < runs[j].Key
	})
	sort.SliceStable(inbox, func(i, j int) bool { return inbox[i].Since.Before(inbox[j].Since) })
	return runs, inbox
}

func summarize(ru *run, snap swarm.Snapshot, live bool, pending int) RunSummary {
	s := RunSummary{Key: ru.key, Dir: ru.dir, Name: filepath.Base(ru.dir), Swarm: snap.Swarm, Goal: snap.Goal,
		Live: live, Gate: snap.Gate, GateReason: snap.GateReason, GateKind: snap.GateKind, USD: snap.USD,
		MaxUSD: snap.Limits.MaxUSD, WallS: snap.Limits.Wall.Seconds(), ActiveS: snap.ActiveS, Tasks: len(snap.Tasks),
		Running: snap.Running, Pending: pending, StartedAt: snap.StartedAt, LastAt: snap.LastAt, Seq: snap.Seq, Error: ru.err,
		Seed: snap.Seed, Branch: snap.Branch, BranchFixed: snap.BranchFixed, Delivered: snap.Delivered, DeliveryError: snap.DeliveryError}
	for _, t := range snap.Tasks {
		switch t.Status {
		case swarm.StDone:
			s.TasksDone++
		case swarm.StFailed:
			s.TasksFailed++
		}
	}
	switch {
	case snap.Finished:
		s.State = StateFinished
		if len(snap.Tasks) > 0 {
			s.Outcome = snap.Tasks[0].Status
		}
	case live && snap.Gate != "":
		s.State = StatePaused
	case live:
		s.State = StateRunning
	default:
		s.State = StateInterrupted
		s.ResumeCmd = "company swarm resume --run " + ru.dir
	}
	return s
}

func inboxOf(ru *run, snap swarm.Snapshot, live bool) []InboxItem {
	if snap.Finished {
		return nil
	}
	base := InboxItem{RunKey: ru.key, RunName: filepath.Base(ru.dir), Goal: snap.Goal, Live: live}
	since := gateSince(ru.events)
	var out []InboxItem
	switch snap.Gate {
	case swarm.GatePlan:
		it := base
		it.Kind, it.Reason, it.Since, it.Branch = InboxPlan, snap.GateReason, since, snap.Branch
		byID := map[string]swarm.TaskView{}
		for _, t := range snap.Tasks {
			byID[t.ID] = t
		}
		if len(snap.Tasks) > 0 {
			for _, id := range snap.Tasks[0].WaitOn {
				t := byID[id]
				it.Plan = append(it.Plan, PlanTask{ID: t.ID, Title: t.Title, Role: t.Role, Brief: t.Brief,
					Outputs: t.Outputs, Deps: t.Deps, ReviewBy: t.ReviewBy})
			}
		}
		out = append(out, it)
	case swarm.GateBudget:
		it := base
		it.Kind, it.Reason, it.GateKind, it.Since = InboxBudget, snap.GateReason, snap.GateKind, since
		out = append(out, it)
	}
	for _, t := range snap.Tasks {
		if t.Status != swarm.StApproval {
			continue
		}
		it := base
		it.Kind, it.Task, it.Agent, it.Title = InboxAction, t.ID, t.Agent, t.Title
		it.IntentKind, it.Body, it.Since = t.PendingKind, t.PendingBody, approvalSince(ru.events, t.ID)
		out = append(out, it)
	}
	return out
}

// gateSince is the time of the last swarm.paused event.
func gateSince(evs []swarm.Event) time.Time {
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Type == swarm.EvSwarmPaused {
			return evs[i].TS
		}
	}
	return time.Time{}
}

func approvalSince(evs []swarm.Event, task string) time.Time {
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Type == swarm.EvApprovalRequired && evs[i].Task == task {
			return evs[i].TS
		}
	}
	return time.Time{}
}
