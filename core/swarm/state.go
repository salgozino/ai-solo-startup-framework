package swarm

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Task statuses.
const (
	StPending  = "pending"
	StRunning  = "running"
	StWaiting  = "waiting"           // delegated; resumes when every child is terminal
	StReview   = "in_review"         // closed; its review panel is deciding
	StApproval = "awaiting_approval" // a risky action waits for the human verdict
	StDone     = "done"
	StFailed   = "failed"
	StCanceled = "canceled"
)

// Task kinds.
const (
	KindWork   = "work"
	KindReview = "review"
)

// Terminal reports whether a task status is final.
func Terminal(status string) bool {
	return status == StDone || status == StFailed || status == StCanceled
}

// Limits are the hard budgets of a swarm. Reaching MaxUSD or Wall pauses the swarm and
// asks the human; it never fails it.
type Limits struct {
	// Concurrency is the number of turns that may run at once.
	Concurrency int `json:"concurrency"`
	// MaxTasks caps the tasks a swarm may hold, review tasks included.
	MaxTasks int `json:"max_tasks"`
	// MaxDepth is the deepest level that may exist; the root is depth 0.
	MaxDepth int `json:"max_depth"`
	// MaxTurnsPerTask caps the provider turns of one task.
	MaxTurnsPerTask int `json:"max_turns_per_task"`
	// MaxUSD is the cost ceiling; zero means no ceiling.
	MaxUSD float64 `json:"max_usd"`
	// Reserve is the fraction of MaxUSD kept for turns that close delegated work
	// (a lead or the root judging its children's results). New work stops at
	// MaxUSD*(1-Reserve) so the swarm can still finish.
	Reserve float64 `json:"reserve"`
	// Wall is the wall-clock ceiling; zero means none.
	Wall time.Duration `json:"wall"`
	// TurnTimeout bounds one provider turn; zero means none.
	TurnTimeout time.Duration `json:"turn_timeout"`
}

// Msg is one inbox entry, delivered to the task's agent at its next turn.
type Msg struct {
	From string    `json:"from"`
	Body string    `json:"body"`
	At   time.Time `json:"at"`
}

// PendingApproval is the risky action a task is parked on, with what is left to do after
// the verdict.
type PendingApproval struct {
	Intent Intent
	Rest   []Intent
	Close  *Close
}

// Task is one unit of work on the board.
type Task struct {
	ID, Parent, Title, Brief, Role, Kind string
	Depth                                int
	Deps, ReviewBy, Outputs              []string
	ReviewOf                             string
	// CreatedTurn is the creator's turn number when it created this task.
	CreatedTurn int

	Status, Agent, Summary, Verdict string
	Artifacts, Feedback             []string
	WaitOn, Reviews                 []string
	Attempt, Turns, Nudges          int
	Resumed                         bool // the current/last turn resumed delegated work
	Inbox                           []Msg
	Pending                         *PendingApproval
	USD                             float64
	// Unowned are the paths the task's last turn changed outside the ones it owns. The
	// workspace discarded them, so its parent must know they are missing.
	Unowned []string

	closing *Close // set by complete_task / submit_review during the running turn
}

// State is the swarm as rebuilt from its log. It changes only through apply.
type State struct {
	Swarm, Goal string
	Limits      Limits
	Tasks       map[string]*Task
	Order       []string
	Gate        string
	GateReason  string
	GateKind    string // budget gate: which limit closed it (LimitCost or LimitWall)
	Seed        *Seed
	// BranchFixed is the delivery branch the human fixed; BranchProposed the coordinator's.
	BranchFixed, BranchProposed string
	Delivered, DeliveryError    string
	StartedAt                   time.Time
	PlanApproved                bool
	Finished                    bool
	USD                         float64
	InTokens                    int64
	OutTokens                   int64
	Seq                         int64
	LastTS                      time.Time
	// Active is the wall-clock time during which at least one turn was running. Time
	// spent waiting for the human (a closed gate, or a task parked on a risky action) or
	// with the process down does not count against limits.wall.
	Active       time.Duration
	runningTurns int
	nextTask     int
	instances    map[string]int
}

func newState() *State {
	return &State{Tasks: map[string]*Task{}, instances: map[string]int{}}
}

// Root returns the root task, or nil before the swarm started.
func (s *State) Root() *Task { return s.Tasks["t0"] }

func (s *State) allTerminal(ids []string) bool {
	for _, id := range ids {
		if t := s.Tasks[id]; t != nil && !Terminal(t.Status) {
			return false
		}
	}
	return true
}

// apply folds one event into the state. It must stay deterministic and free of side
// effects: replay calls it for every line of the log.
func (s *State) apply(e Event) {
	s.Seq = e.Seq
	if s.runningTurns > 0 && e.Type != evSwarmRecovered && e.TS.After(s.LastTS) {
		s.Active += e.TS.Sub(s.LastTS)
	}
	s.LastTS = e.TS
	switch e.Type {
	case EvTurnStarted:
		s.runningTurns++
	case EvTurnEnded:
		s.runningTurns = max(s.runningTurns-1, 0)
	case evSwarmRecovered:
		s.runningTurns = 0 // whatever was running died with the process
	}
	d := e.Data
	t := s.Tasks[e.Task]
	switch e.Type {
	case EvSwarmStarted:
		s.Swarm, s.Goal, s.StartedAt = e.Swarm, d.Goal, e.TS
		s.Seed, s.BranchFixed = d.Seed, d.Branch
		if d.Limits != nil {
			s.Limits = *d.Limits
		}
	case EvTaskCreated:
		nt := &Task{ID: e.Task, Parent: d.Parent, Title: d.Title, Brief: d.Brief, Role: d.Role, Kind: d.Kind,
			Depth: d.Depth, Deps: d.Deps, ReviewBy: d.ReviewBy, Outputs: d.Outputs, ReviewOf: d.ReviewOf,
			CreatedTurn: d.Turn, Status: StPending}
		s.Tasks[nt.ID] = nt
		s.Order = append(s.Order, nt.ID)
		if n, err := strconv.Atoi(strings.TrimPrefix(nt.ID, "t")); err == nil && n >= s.nextTask {
			s.nextTask = n + 1
		}
	case EvSwarmPaused:
		s.Gate, s.GateReason, s.GateKind = d.Gate, d.Reason, d.Kind
	case EvSwarmResumed:
		if s.Gate == GatePlan && d.Verdict == "approved" {
			s.PlanApproved = true
		}
		s.Gate, s.GateReason, s.GateKind = "", "", ""
	case EvBudgetExtended:
		s.Limits.MaxUSD += d.AddUSD
		s.Limits.MaxTasks += d.AddTasks
		if w, err := time.ParseDuration(d.AddWall); err == nil {
			s.Limits.Wall += w
		}
	case EvSwarmFinished:
		s.Finished = true
	case EvBranchProposed:
		s.BranchProposed = d.Branch
	case EvDelivered:
		s.Delivered, s.DeliveryError = d.Branch, ""
	case EvDeliveryFailed:
		s.DeliveryError = d.Error
	}
	if t == nil {
		return
	}
	switch e.Type {
	case EvAgentSpawned:
		t.Agent = e.Agent
		s.instances[t.Role]++
	case EvTurnStarted:
		t.Status, t.Turns, t.Resumed, t.Inbox, t.closing, t.Unowned = StRunning, d.Turn, d.Resumed, nil, nil, nil
	case EvTurnEnded, EvTurnUsage:
		if d.Usage != nil {
			t.USD += d.Usage.CostUSD
			s.USD += d.Usage.CostUSD
			s.InTokens += d.Usage.InputTokens
			s.OutTokens += d.Usage.OutputTokens
		}
	case evTurnInterrupted:
		t.Turns--
		t.Status = StPending
		if t.Resumed {
			t.Status = StWaiting
		}
	case EvTaskWaiting:
		t.Status, t.WaitOn = StWaiting, d.On
	case EvPlanRejected:
		t.Feedback = append(t.Feedback, "PLAN REJECTED BY THE HUMAN: "+d.Reason+" — the tasks you proposed were canceled. Propose a corrected plan.")
	case EvTaskInReview:
		t.Status, t.Summary, t.Artifacts, t.Reviews = StReview, d.Summary, d.Artifacts, d.Reviews
	case EvReviewVerdict:
		t.Status, t.Verdict, t.Summary = StDone, d.Verdict, d.Summary
	case EvTaskRework:
		t.Attempt++
		t.Feedback = append(t.Feedback, d.Objections...)
		t.Status, t.Reviews = StPending, nil
	case EvTaskNudged:
		t.Nudges++
		t.Feedback = append(t.Feedback, d.Feedback)
		t.Status = StPending
	case EvTaskCompleted:
		t.Status, t.Pending = StDone, nil
		if d.Summary != "" {
			t.Summary = d.Summary
		}
		if d.Artifacts != nil {
			t.Artifacts = d.Artifacts
		}
	case EvTaskFailed:
		t.Status, t.Summary, t.Pending = StFailed, d.Reason, nil
	case EvTaskCanceled:
		t.Status, t.Summary, t.Pending = StCanceled, d.Reason, nil
	case EvMessageSent, EvNoteInjected:
		t.Inbox = append(t.Inbox, Msg{From: d.From, Body: d.Body, At: e.TS})
	case EvApprovalRequired:
		t.Status = StApproval
		t.Pending = &PendingApproval{Intent: *d.Intent, Rest: d.Rest, Close: d.Close}
	case EvApprovalGranted, EvApprovalDenied:
		t.Status = StRunning // settling: the kernel emits the outcome next
	case EvWorkspaceUnowned:
		t.Unowned = d.Outputs
	case EvActionDenied, EvActionFailed:
		t.Feedback = append(t.Feedback, d.Feedback)
	}
}

// evTurnInterrupted is written during recovery for a turn that was running when the
// process died: the turn is given back (it does not count) and runs again.
const evTurnInterrupted = "turn.interrupted"

// evSwarmRecovered marks a restart from the log. The downtime before it is not counted
// as active time.
const evSwarmRecovered = "swarm.recovered"

// TaskView is a read-only copy of a task for callers outside the kernel.
type TaskView struct {
	ID, Parent, Title, Brief, Role, Kind, Status, Agent, Summary, Verdict, ReviewOf string
	Depth, Turns, Attempt                                                           int
	Deps, Outputs, Artifacts, ReviewBy, WaitOn, Feedback, Unowned                   []string
	USD                                                                             float64
	PendingKind, PendingBody                                                        string
}

// Snapshot is a read-only copy of the swarm for the CLI and the UI.
type Snapshot struct {
	Swarm, Goal, Gate, GateReason, GateKind string
	Seed                                    *Seed
	// Branch is the delivery branch: the human's (BranchFixed) or the coordinator's proposal.
	Branch                   string
	BranchFixed              bool
	Delivered, DeliveryError string
	Finished, PlanApproved   bool
	Limits                   Limits
	USD                      float64
	InTokens, OutTokens      int64
	Running                  int
	Seq                      int64
	// StartedAt and LastAt are the times of the first and the latest event; ActiveS is the
	// active time in seconds (see State.Active).
	StartedAt, LastAt time.Time
	ActiveS           float64
	Tasks             []TaskView
}

func (s *State) snapshot() Snapshot {
	snap := Snapshot{Swarm: s.Swarm, Goal: s.Goal, Gate: s.Gate, GateReason: s.GateReason, GateKind: s.GateKind,
		Finished: s.Finished, PlanApproved: s.PlanApproved, Limits: s.Limits, USD: s.USD, InTokens: s.InTokens,
		OutTokens: s.OutTokens, Seq: s.Seq, StartedAt: s.StartedAt, LastAt: s.LastTS, ActiveS: s.Active.Seconds(),
		Seed: s.Seed, Branch: s.BranchProposed, Delivered: s.Delivered, DeliveryError: s.DeliveryError}
	if s.BranchFixed != "" {
		snap.Branch, snap.BranchFixed = s.BranchFixed, true
	}
	for _, id := range s.Order {
		t := s.Tasks[id]
		v := TaskView{ID: t.ID, Parent: t.Parent, Title: t.Title, Brief: t.Brief, Role: t.Role, Kind: t.Kind,
			Status: t.Status, Agent: t.Agent, Summary: t.Summary, Verdict: t.Verdict, ReviewOf: t.ReviewOf,
			Depth: t.Depth, Turns: t.Turns, Attempt: t.Attempt, Deps: t.Deps, Outputs: t.Outputs, Artifacts: t.Artifacts,
			ReviewBy: t.ReviewBy, WaitOn: t.WaitOn, Feedback: t.Feedback, Unowned: t.Unowned, USD: t.USD}
		if t.Pending != nil {
			v.PendingKind = t.Pending.Intent.Kind
			v.PendingBody = fmt.Sprint(t.Pending.Intent.Payload["body"])
		}
		if t.Status == StRunning {
			snap.Running++
		}
		snap.Tasks = append(snap.Tasks, v)
	}
	return snap
}
