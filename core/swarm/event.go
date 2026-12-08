// Package swarm is the kernel that runs a goal-driven swarm of role agents.
//
// The unit of work is the Task, not the agent: a task has a role, a brief, the paths it
// owns, dependencies, an optional review panel, a parent and a depth. An agent instance
// (engineer-7) is spawned for one task and lives across that task's turns. Every turn is
// one ephemeral provider invocation and ends in exactly one of: the task was closed, the
// task delegated (it waits for all its children and is resumed with their results), or
// neither (nudged once, then failed).
//
// The append-only event log is the source of truth. State changes only by applying an
// event (State.apply), so replaying the log rebuilds the swarm after a crash, and every
// view a UI needs is a projection of the same log.
package swarm

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/salgozino/ai-solo-startup-framework/core/port"
)

// Event types. The set is the swarm's public vocabulary: the CLI and the dashboard read it.
const (
	EvSwarmStarted     = "swarm.started"
	EvSwarmFinished    = "swarm.finished"
	EvSwarmPaused      = "swarm.paused"  // a gate closed: plan, budget, or operator
	EvSwarmResumed     = "swarm.resumed" // the gate opened
	EvBudgetExtended   = "budget.extended"
	EvBudgetDenied     = "budget.denied"
	EvPlanProposed     = "plan.proposed"
	EvPlanRejected     = "plan.rejected"
	EvPlanOverlap      = "plan.overlap_rejected"
	EvTaskCreated      = "task.created"
	EvAgentSpawned     = "agent.spawned"
	EvTurnStarted      = "turn.started"
	EvTurnEnded        = "turn.ended"
	EvTurnUsage        = "turn.usage" // usage reported while the turn runs; logged at once so a crash cannot lose it
	EvTaskWaiting      = "task.waiting"
	EvTaskInReview     = "task.in_review"
	EvTaskRework       = "task.rework"
	EvTaskNudged       = "task.nudged"
	EvTaskCompleted    = "task.completed"
	EvTaskFailed       = "task.failed"
	EvTaskCanceled     = "task.canceled"
	EvReviewVerdict    = "review.verdict"
	EvMessageSent      = "message.sent"
	EvNoteInjected     = "note.injected"
	EvApprovalRequired = "approval.required"
	EvApprovalGranted  = "approval.granted"
	EvApprovalDenied   = "approval.denied"
	EvActionExecuted   = "action.executed"
	EvActionDenied     = "action.denied"
	EvActionFailed     = "action.failed"
	EvToolDenied       = "tool.denied"
	EvNotifySent       = "notify.sent"   // the framework messaged the owner (data.kind says about what)
	EvNotifyFailed     = "notify.failed" // it tried and the gateway refused
	EvWorkspaceError   = "workspace.error"
	EvWorkspaceUnowned = "workspace.unowned"         // a turn changed paths its task does not own; they were discarded
	EvBranchProposed   = "branch.proposed"           // the coordinator named the delivery branch
	EvDelivered        = "workspace.delivered"       // the result reached the source repository as a branch
	EvDeliveryFailed   = "workspace.delivery_failed" // it could not
)

// Gates that stop the scheduler from starting turns. Running turns always finish.
const (
	GatePlan     = "plan"     // the root's first plan awaits human approval
	GateBudget   = "budget"   // a hard budget was reached
	GateOperator = "operator" // the operator paused the swarm
)

// Event is one line of the swarm log.
type Event struct {
	Seq   int64     `json:"seq"`
	TS    time.Time `json:"ts"`
	Swarm string    `json:"swarm"`
	Type  string    `json:"type"`
	Task  string    `json:"task,omitempty"`
	Agent string    `json:"agent,omitempty"`
	Data  Data      `json:"data"`
}

// Data is the payload of an event: a flat union, each event type sets the fields it needs.
type Data struct {
	Goal     string   `json:"goal,omitempty"`
	Limits   *Limits  `json:"limits,omitempty"`
	Title    string   `json:"title,omitempty"`
	Role     string   `json:"role,omitempty"`
	Brief    string   `json:"brief,omitempty"`
	Kind     string   `json:"kind,omitempty"`
	Parent   string   `json:"parent,omitempty"`
	ReviewOf string   `json:"review_of,omitempty"`
	Depth    int      `json:"depth,omitempty"`
	Deps     []string `json:"deps,omitempty"`
	ReviewBy []string `json:"review_by,omitempty"`
	Outputs  []string `json:"outputs,omitempty"`
	Turn     int      `json:"turn,omitempty"`
	Resumed  bool     `json:"resumed,omitempty"`
	// Usage is what this event adds to the account. In turn.ended it is only what
	// turn.usage events had not already reported; TurnUsage is the whole turn.
	Usage      *port.Usage `json:"usage,omitempty"`
	TurnUsage  *port.Usage `json:"turn_usage,omitempty"`
	SwarmUSD   float64     `json:"swarm_usd,omitempty"`
	Error      string      `json:"error,omitempty"`
	On         []string    `json:"on,omitempty"`
	Tasks      []string    `json:"tasks,omitempty"`
	Summary    string      `json:"summary,omitempty"`
	Artifacts  []string    `json:"artifacts,omitempty"`
	Reviews    []string    `json:"reviews,omitempty"`
	Verdict    string      `json:"verdict,omitempty"`
	Reviewed   bool        `json:"reviewed,omitempty"`
	Objections []string    `json:"objections,omitempty"`
	Reason     string      `json:"reason,omitempty"`
	Feedback   string      `json:"feedback,omitempty"`
	From       string      `json:"from,omitempty"`
	To         string      `json:"to,omitempty"`
	Body       string      `json:"body,omitempty"`
	Gate       string      `json:"gate,omitempty"`
	Intent     *Intent     `json:"intent,omitempty"`
	Rest       []Intent    `json:"rest,omitempty"`
	Close      *Close      `json:"close,omitempty"`
	AddUSD     float64     `json:"add_usd,omitempty"`
	AddTasks   int         `json:"add_tasks,omitempty"`
	AddWall    string      `json:"add_wall,omitempty"`
	Tool       string      `json:"tool,omitempty"`
	Status     string      `json:"status,omitempty"`
	WallS      float64     `json:"wall_s,omitempty"`
	Seed       *Seed       `json:"seed,omitempty"`   // swarm.started: where the workspace began
	Branch     string      `json:"branch,omitempty"` // swarm.started (fixed by the human), branch.proposed, workspace.delivered
}

// Intent is a policy-classified action a turn asked for (e.g. telegram_send).
type Intent struct {
	Kind    string         `json:"kind"`
	Payload map[string]any `json:"payload,omitempty"`
}

// Close is how a turn closed its task: complete_task (Summary, Artifacts) or
// submit_review (Verdict, Summary as the comments).
type Close struct {
	Summary   string   `json:"summary"`
	Artifacts []string `json:"artifacts,omitempty"`
	Verdict   string   `json:"verdict,omitempty"`
}

// Log is the durable, append-only event log of one swarm.
type Log interface {
	Append(Event) error
	// Read returns every event with Seq > after, in order.
	Read(after int64) ([]Event, error)
}

// MemLog is an in-memory Log for tests.
type MemLog struct {
	mu     sync.Mutex
	events []Event
}

func (l *MemLog) Append(e Event) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, e)
	return nil
}

func (l *MemLog) Read(after int64) ([]Event, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []Event
	for _, e := range l.events {
		if e.Seq > after {
			out = append(out, e)
		}
	}
	return out, nil
}

// FileLog is a JSONL file, one event per line, opened in append mode (0600).
type FileLog struct {
	mu   sync.Mutex
	path string
	f    *os.File
}

// OpenFileLog opens (creating if needed) the JSONL log at path. A torn last line, left by
// a process that died mid-write, is cut off first: appending after it would turn it into
// corruption in the middle of the file.
func OpenFileLog(path string) (*FileLog, error) {
	if raw, err := os.ReadFile(path); err == nil && len(raw) > 0 && raw[len(raw)-1] != '\n' {
		keep := bytes.LastIndexByte(raw, '\n') + 1
		if err := os.Truncate(path, int64(keep)); err != nil {
			return nil, fmt.Errorf("swarm: repair log: %w", err)
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("swarm: open log: %w", err)
	}
	return &FileLog{path: path, f: f}, nil
}

func (l *FileLog) Append(e Event) error {
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	_, err = l.f.Write(append(b, '\n'))
	return err
}

// Read re-reads the file. A torn last line (crash mid-write) is ignored; a malformed line
// anywhere else is an error, because replaying past it would rebuild a different swarm.
func (l *FileLog) Read(after int64) ([]Event, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	f, err := os.Open(l.path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Event
	var badLine int
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for n := 1; sc.Scan(); n++ {
		if badLine != 0 {
			return nil, fmt.Errorf("swarm: log %s: malformed line %d", l.path, badLine)
		}
		if len(sc.Bytes()) == 0 {
			continue
		}
		var e Event
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			badLine = n
			continue
		}
		if e.Seq > after {
			out = append(out, e)
		}
	}
	return out, sc.Err()
}

func (l *FileLog) Close() error { return l.f.Close() }
