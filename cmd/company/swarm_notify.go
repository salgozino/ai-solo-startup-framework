package main

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/salgozino/ai-solo-startup-framework/config"
	"github.com/salgozino/ai-solo-startup-framework/core/port"
	"github.com/salgozino/ai-solo-startup-framework/core/swarm"
)

// notifier sends the owner the notifications swarm.yaml asks for (notify.on). It is the
// framework speaking, not an agent: whether a message goes out is decided here from the
// event log, never by a model, and the text is built by code. The risk policy does not
// apply, because nothing is being asked of the owner's permission: these messages are how
// the owner learns that a decision is waiting.
//
// Observe is called with the kernel lock held, so it only queues; one worker sends in order.
type notifier struct {
	gw      port.Gateway
	on      map[string]bool
	swarmID string
	runDir  string
	result  string
	// record logs the outcome of a send; onError also tells the terminal.
	record  func(kind string, err error)
	onError func(kind string, err error)

	// backoff is the wait before the second attempt; the third waits twice as long.
	backoff time.Duration

	mu    sync.Mutex
	title map[string]string
	role  map[string]string
	queue chan notification
	done  chan struct{}
}

type notification struct{ kind, text string }

// maxNotification keeps a message under Telegram's 4096-character limit.
const maxNotification = 3500

func newNotifier(gw port.Gateway, kinds []string, swarmID, runDir, resultDir string) *notifier {
	n := &notifier{gw: gw, on: map[string]bool{}, swarmID: swarmID, runDir: runDir, result: resultDir,
		title: map[string]string{}, role: map[string]string{}, queue: make(chan notification, 256), done: make(chan struct{}),
		backoff: 2 * time.Second}
	for _, k := range kinds {
		n.on[k] = true
	}
	go n.work()
	return n
}

func (n *notifier) work() {
	defer close(n.done)
	for msg := range n.queue {
		// A notification the owner asked for must not be lost to one dropped connection
		// (a real run lost one to "connection reset by peer"): try three times.
		var err error
		for attempt := 0; attempt < 3; attempt++ {
			if attempt > 0 {
				time.Sleep(n.backoff * time.Duration(attempt))
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			err = n.gw.Send(ctx, port.OutboundMessage{Channel: "telegram", Body: msg.text})
			cancel()
			if err == nil {
				break
			}
		}
		if n.record != nil {
			n.record(msg.kind, err)
		}
		if err != nil && n.onError != nil {
			n.onError(msg.kind, err)
		}
	}
}

// Close sends what is queued and stops. It waits at most timeout.
func (n *notifier) Close(timeout time.Duration) {
	close(n.queue)
	select {
	case <-n.done:
	case <-time.After(timeout):
	}
}

// remember keeps what later messages need from an event, without sending anything. It is
// also how a resumed run learns the task titles of the events it will not see again.
func (n *notifier) remember(e swarm.Event) {
	if e.Type == swarm.EvTaskCreated {
		n.title[e.Task], n.role[e.Task] = e.Data.Title, e.Data.Role
	}
}

// Observe queues the notification an event calls for, if the owner asked for that kind.
func (n *notifier) Observe(e swarm.Event) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.remember(e)
	kind, text := n.render(e)
	if kind == "" || !n.on[kind] {
		return
	}
	if len(text) > maxNotification {
		text = text[:maxNotification] + "…"
	}
	select {
	case n.queue <- notification{kind, text}:
	default: // a full queue means the gateway is stuck; never block the swarm on it
	}
}

// render turns an event into (kind, text), or ("", "") when it is not something to notify.
func (n *notifier) render(e swarm.Event) (string, string) {
	d := e.Data
	run := " --run " + n.runDir
	who := e.Task
	if e.Agent != "" {
		who += " (" + e.Agent + ")"
	}
	switch e.Type {
	case swarm.EvPlanProposed:
		var b strings.Builder
		fmt.Fprintf(&b, "%s: a plan of %d tasks awaits your approval\n", n.swarmID, len(d.Tasks))
		for _, id := range d.Tasks {
			fmt.Fprintf(&b, "- %s %s: %s\n", id, n.role[id], n.title[id])
		}
		fmt.Fprintf(&b, "\nApprove: company swarm approve%s\nReject: company swarm reject \"<reason>\"%s", run, run)
		return config.NotifyPlan, b.String()
	case swarm.EvApprovalRequired:
		body, _ := d.Intent.Payload["body"].(string)
		return config.NotifyApproval, fmt.Sprintf("%s: %s wants to run %s and needs your verdict\n\n%s\n\ncompany swarm verdict %s approve|reject%s",
			n.swarmID, who, d.Intent.Kind, body, e.Task, run)
	case swarm.EvSwarmPaused:
		if d.Gate != swarm.GateBudget {
			return "", ""
		}
		more := "--usd N"
		if d.Kind == swarm.LimitWall {
			more = "--wall 30m"
		}
		return config.NotifyBudget, fmt.Sprintf("%s paused: %s\n\nContinue: company swarm budget %s%s\nClose with what exists: company swarm wrapup%s",
			n.swarmID, d.Reason, more, run, run)
	case swarm.EvTaskFailed:
		if e.Task == "t0" {
			return "", "" // the root failing is the swarm failing: reported once, below
		}
		return config.NotifyTaskFailed, fmt.Sprintf("%s: task %s failed — %s\n%s", n.swarmID, who, n.title[e.Task], d.Reason)
	case swarm.EvSwarmFinished:
		kind := config.NotifyDone
		if d.Status != swarm.StDone {
			kind = config.NotifyFailed
		}
		return kind, fmt.Sprintf("%s finished: %s — $%.2f in %s\n\n%s\n\nResult: %s",
			n.swarmID, d.Status, d.SwarmUSD, (time.Duration(d.WallS) * time.Second).String(), d.Summary, n.result)
	}
	return "", ""
}
