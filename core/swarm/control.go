package swarm

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// This file is the operator's side of the kernel: what the CLI and the UI call.

func (k *Kernel) snapshotLocked() Snapshot {
	snap := k.st.snapshot()
	snap.Running = k.running
	return snap
}

// Snapshot returns a read-only copy of the swarm.
func (k *Kernel) Snapshot() Snapshot {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.snapshotLocked()
}

// PeakConcurrency reports the most turns that ever ran at once in this process.
func (k *Kernel) PeakConcurrency() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.peak
}

// Events returns the logged events with Seq > after.
func (k *Kernel) Events(after int64) ([]Event, error) { return k.cfg.Log.Read(after) }

// ApprovePlan opens the plan gate: the coordinator's proposed tasks start.
func (k *Kernel) ApprovePlan() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.st.Gate != GatePlan {
		return errors.New("no plan is awaiting approval")
	}
	k.emit(EvSwarmResumed, nil, Data{Gate: GatePlan, Verdict: "approved"})
	k.kick()
	return nil
}

// RejectPlan cancels the proposed tasks and sends the coordinator back to plan again with
// the human's reason.
func (k *Kernel) RejectPlan(reason string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.st.Gate != GatePlan {
		return errors.New("no plan is awaiting approval")
	}
	if strings.TrimSpace(reason) == "" {
		return errors.New("a reason is required: it is the coordinator's only guidance for the next plan")
	}
	root := k.st.Root()
	for _, id := range root.WaitOn {
		if c := k.st.Tasks[id]; !Terminal(c.Status) {
			k.emit(EvTaskCanceled, c, Data{Reason: "plan rejected by the human"})
		}
	}
	k.emit(EvPlanRejected, root, Data{Reason: reason})
	k.emit(EvSwarmResumed, nil, Data{Gate: GatePlan, Verdict: "rejected"})
	k.kick()
	return nil
}

// Verdict answers a task parked on a risky action.
func (k *Kernel) Verdict(ctx context.Context, taskID string, approve bool) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	t := k.st.Tasks[taskID]
	if t == nil || t.Status != StApproval || t.Pending == nil {
		return fmt.Errorf("task %q is not awaiting approval", taskID)
	}
	p := *t.Pending
	if approve {
		k.emit(EvApprovalGranted, t, Data{Kind: p.Intent.Kind})
		k.execute(ctx, t, p.Intent, k.cfg.Policy.MintApprovalToken())
	} else {
		k.emit(EvApprovalDenied, t, Data{Kind: p.Intent.Kind})
		k.emit(EvActionDenied, t, Data{Kind: p.Intent.Kind, Feedback: fmt.Sprintf("SYSTEM: the human rejected your %s request. It did not happen.", p.Intent.Kind)})
	}
	if t.Status == StRunning {
		k.runIntents(ctx, t, p.Rest, p.Close, "")
	}
	k.kick()
	return nil
}

// ExtendBudget raises the limits and, when the swarm was paused on a budget, resumes it.
func (k *Kernel) ExtendBudget(addUSD float64, addTasks int, addWall time.Duration) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if addUSD < 0 || addTasks < 0 || addWall < 0 || (addUSD == 0 && addTasks == 0 && addWall == 0) {
		return errors.New("extend at least one of cost, tasks or wall clock, by a positive amount")
	}
	d := Data{AddUSD: addUSD, AddTasks: addTasks}
	if addWall > 0 {
		d.AddWall = addWall.String()
	}
	k.emit(EvBudgetExtended, nil, d)
	if k.st.Gate == GateBudget {
		k.emit(EvSwarmResumed, nil, Data{Gate: GateBudget})
	}
	k.kick()
	return nil
}

// WrapUp cancels every task that has not started, so the tasks waiting on them resume and
// close with what exists. It is the other answer to a budget pause: finish instead of pay.
func (k *Kernel) WrapUp() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.st.Gate == GatePlan {
		return errors.New("a plan is awaiting approval: approve or reject it first")
	}
	n := 0
	for _, id := range k.st.Order {
		if t := k.st.Tasks[id]; t.Status == StPending && t.Parent != "" {
			k.emit(EvTaskCanceled, t, Data{Reason: "canceled by the operator to wrap up the swarm"})
			n++
		}
	}
	if k.st.Gate != "" {
		k.emit(EvSwarmResumed, nil, Data{Gate: k.st.Gate, Reason: fmt.Sprintf("wrap-up: %d pending tasks canceled", n)})
	}
	k.kick()
	return nil
}

// Pause stops new turns from starting. Running turns finish.
func (k *Kernel) Pause(reason string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.st.Gate != "" {
		return fmt.Errorf("the swarm is already paused (%s)", k.st.Gate)
	}
	k.emit(EvSwarmPaused, nil, Data{Gate: GateOperator, Reason: reason})
	return nil
}

// Resume reopens an operator pause.
func (k *Kernel) Resume() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.st.Gate != GateOperator {
		return fmt.Errorf("the swarm is not paused by the operator (gate: %q)", k.st.Gate)
	}
	k.emit(EvSwarmResumed, nil, Data{Gate: GateOperator})
	k.kick()
	return nil
}

// Kill fails a task and cancels everything below it. A running turn is interrupted.
func (k *Kernel) Kill(taskID string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	t := k.st.Tasks[taskID]
	if t == nil {
		return fmt.Errorf("unknown task %q", taskID)
	}
	if Terminal(t.Status) {
		return fmt.Errorf("task %s is already %s", taskID, t.Status)
	}
	stop := func(x *Task) {
		if cancel := k.cancels[x.ID]; cancel != nil {
			cancel()
		}
	}
	stop(t)
	k.emit(EvTaskFailed, t, Data{Reason: "killed by the operator"})
	for _, id := range k.st.Order {
		c := k.st.Tasks[id]
		if Terminal(c.Status) {
			continue
		}
		below := c.ReviewOf == t.ID
		for a := k.st.Tasks[c.Parent]; a != nil && !below; a = k.st.Tasks[a.Parent] {
			below = a.ID == t.ID
		}
		if below {
			stop(c)
			k.emit(EvTaskCanceled, c, Data{Reason: "task " + t.ID + " was killed by the operator"})
		}
	}
	k.kick()
	return nil
}

// Note puts an operator message in a task's inbox. It is read at the task's next turn: a
// task that is running sees it only if it runs again.
func (k *Kernel) Note(taskID, body string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	t := k.st.Tasks[taskID]
	switch {
	case t == nil:
		return fmt.Errorf("unknown task %q", taskID)
	case Terminal(t.Status):
		return fmt.Errorf("task %s is %s and will not run again", taskID, t.Status)
	case strings.TrimSpace(body) == "":
		return errors.New("the note is empty")
	}
	k.emit(EvNoteInjected, t, Data{From: "operator", To: t.ID, Body: body})
	return nil
}

// Broadcast puts an operator message in the inbox of every task that can still run and
// returns how many received it.
func (k *Kernel) Broadcast(body string) (int, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if strings.TrimSpace(body) == "" {
		return 0, errors.New("the message is empty")
	}
	n := 0
	for _, id := range k.st.Order {
		if t := k.st.Tasks[id]; !Terminal(t.Status) {
			k.emit(EvNoteInjected, t, Data{From: "operator (broadcast)", To: t.ID, Body: body})
			n++
		}
	}
	return n, nil
}

// RecordDelivery logs the delivery of the result to the source repository as branch, or
// its failure.
func (k *Kernel) RecordDelivery(branch string, err error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if err != nil {
		k.emit(EvDeliveryFailed, nil, Data{Error: err.Error()})
		return
	}
	k.emit(EvDelivered, nil, Data{Branch: branch})
}

// RecordNotification logs that the framework notified the owner about kind, or that the
// attempt failed. Notifications are sent by the composition root, outside the kernel; this
// only keeps the log complete.
func (k *Kernel) RecordNotification(kind string, sendErr error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if sendErr != nil {
		k.emit(EvNotifyFailed, nil, Data{Kind: kind, Error: sendErr.Error()})
		return
	}
	k.emit(EvNotifySent, nil, Data{Kind: kind})
}
