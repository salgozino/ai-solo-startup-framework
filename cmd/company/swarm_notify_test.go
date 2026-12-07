package main

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/salgozino/ai-solo-startup-framework/config"
	"github.com/salgozino/ai-solo-startup-framework/core/port"
	"github.com/salgozino/ai-solo-startup-framework/core/port/fake"
	"github.com/salgozino/ai-solo-startup-framework/core/swarm"
)

func bodies(gw *fake.Gateway) []string {
	var out []string
	for i := 0; i < gw.CallCount(); i++ {
		out = append(out, gw.Calls[i].Body)
	}
	return out
}

// feed sends the events of a small swarm's life through a notifier and returns what went out.
func feed(t *testing.T, kinds []string, events ...swarm.Event) (*fake.Gateway, []string) {
	t.Helper()
	gw := &fake.Gateway{}
	n := newNotifier(gw, kinds, "swarm-x", "/runs/x", "/runs/x/workspace/repo")
	var recorded []string
	n.record = func(kind string, err error) { recorded = append(recorded, kind) }
	for _, e := range events {
		n.Observe(e)
	}
	n.Close(5 * time.Second)
	return gw, recorded
}

var life = []swarm.Event{
	{Type: swarm.EvTaskCreated, Task: "t1", Data: swarm.Data{Title: "Write the code", Role: "engineer"}},
	{Type: swarm.EvTaskCreated, Task: "t2", Data: swarm.Data{Title: "Write the docs", Role: "writer"}},
	{Type: swarm.EvPlanProposed, Task: "t0", Data: swarm.Data{Tasks: []string{"t1", "t2"}}},
	{Type: swarm.EvSwarmPaused, Data: swarm.Data{Gate: swarm.GatePlan, Reason: "the coordinator's plan awaits your approval"}},
	{Type: swarm.EvSwarmPaused, Data: swarm.Data{Gate: swarm.GateOperator, Reason: "lunch"}},
	{Type: swarm.EvTaskFailed, Task: "t1", Agent: "engineer-1", Data: swarm.Data{Reason: "provider: boom"}},
	{Type: swarm.EvSwarmPaused, Data: swarm.Data{Gate: swarm.GateBudget, Kind: swarm.LimitWall, Reason: "wall-clock limit for new work reached (30s)"}},
	{Type: swarm.EvSwarmPaused, Data: swarm.Data{Gate: swarm.GateBudget, Kind: swarm.LimitCost, Reason: "cost limit reached ($5.00 of $5.00)"}},
	{Type: swarm.EvApprovalRequired, Task: "t0", Agent: "coordinator-1", Data: swarm.Data{Intent: &swarm.Intent{Kind: "telegram_send", Payload: map[string]any{"body": "it is ready"}}}},
	{Type: swarm.EvTaskFailed, Task: "t0", Data: swarm.Data{Reason: "killed by the operator"}},
	{Type: swarm.EvSwarmFinished, Task: "t0", Data: swarm.Data{Status: swarm.StFailed, Summary: "killed by the operator", SwarmUSD: 1.5, WallS: 125}},
}

func TestNotifier_EveryKindHasItsMessageWithTheCommandToRun(t *testing.T) {
	gw, recorded := feed(t, config.NotifyKinds, life...)
	got := bodies(gw)
	want := []string{
		"swarm-x: a plan of 2 tasks awaits your approval\n- t1 engineer: Write the code\n- t2 writer: Write the docs\n\nApprove: company swarm approve --run /runs/x\nReject: company swarm reject \"<reason>\" --run /runs/x",
		"swarm-x: task t1 (engineer-1) failed — Write the code\nprovider: boom",
		"swarm-x paused: wall-clock limit for new work reached (30s)\n\nContinue: company swarm budget --wall 30m --run /runs/x\nClose with what exists: company swarm wrapup --run /runs/x",
		"swarm-x paused: cost limit reached ($5.00 of $5.00)\n\nContinue: company swarm budget --usd N --run /runs/x\nClose with what exists: company swarm wrapup --run /runs/x",
		"swarm-x: t0 (coordinator-1) wants to run telegram_send and needs your verdict\n\nit is ready\n\ncompany swarm verdict t0 approve|reject --run /runs/x",
		"swarm-x finished: failed — $1.50 in 2m5s\n\nkilled by the operator\n\nResult: /runs/x/workspace/repo",
	}
	if len(got) != len(want) {
		t.Fatalf("sent %d messages, want %d:\n%s", len(got), len(want), strings.Join(got, "\n---\n"))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("message %d:\n%s\nwant:\n%s", i, got[i], want[i])
		}
	}
	if strings.Join(recorded, ",") != "plan,task_failed,budget,budget,approval,failed" {
		t.Errorf("recorded = %v", recorded)
	}
}

func TestNotifier_OnlyTheKindsAskedForAreSent(t *testing.T) {
	gw, _ := feed(t, []string{config.NotifyDone, config.NotifyApproval}, life...)
	// the swarm above failed: "done" must not fire for it, and nothing else was asked for
	if got := bodies(gw); len(got) != 1 || !strings.Contains(got[0], "needs your verdict") {
		t.Fatalf("sent: %q", got)
	}
	gw, _ = feed(t, []string{config.NotifyDone},
		swarm.Event{Type: swarm.EvSwarmFinished, Task: "t0", Data: swarm.Data{Status: swarm.StDone, Summary: "all good", SwarmUSD: 0.3, WallS: 61}})
	if got := bodies(gw); len(got) != 1 || !strings.HasPrefix(got[0], "swarm-x finished: done — $0.30 in 1m1s\n\nall good") {
		t.Fatalf("sent: %q", got)
	}
	if gw, _ = feed(t, nil, life...); gw.CallCount() != 0 {
		t.Errorf("with nothing asked for, %d messages went out", gw.CallCount())
	}
}

func TestNotifier_AFailedSendIsReportedAndLongTextIsCut(t *testing.T) {
	gw := &fake.Gateway{ReturnErr: errors.New("telegram: 401 unauthorized")}
	n := newNotifier(gw, []string{config.NotifyDone}, "swarm-x", "/r", "/r/w")
	n.backoff = time.Millisecond
	var failed []string
	n.onError = func(kind string, err error) { failed = append(failed, kind+": "+err.Error()) }
	n.Observe(swarm.Event{Type: swarm.EvSwarmFinished, Data: swarm.Data{Status: swarm.StDone, Summary: strings.Repeat("x", 9000)}})
	n.Close(5 * time.Second)
	if len(failed) != 1 || failed[0] != "done: telegram: 401 unauthorized" {
		t.Errorf("failures = %v", failed)
	}
	if got := len(gw.Calls[0].Body); got > maxNotification+8 {
		t.Errorf("message of %d bytes exceeds the limit", got)
	}
}

// End to end: the framework notifies on the plan, on the risky action and on the end,
// without any agent deciding to; the agent's own telegram_send still goes through the
// risk policy and is a separate message.
func TestSwarmCLI_FrameworkNotificationsAreSentAndLogged(t *testing.T) {
	cfgPath := swarmFixture(t, "notify:\n  on: [plan, approval, done]\ngateways:\n  telegram:\n    token_env: UNUSED_TOKEN\n")
	dir := filepath.Join(t.TempDir(), "run")
	gw := &fake.Gateway{}
	out := &syncBuf{}
	done := make(chan error, 1)
	go func() {
		done <- startSwarm(t.Context(), runFile{Config: cfgPath, Swarm: "swarm-test", Goal: "ship the app"}, dir, out,
			swarmOptions{providerFor: withPlay(teamPlay), gatewayOverride: gw})
	}()
	eventually(t, "the plan notification", func() bool { return gw.CallCount() == 1 })
	if _, err := cli(t, dir, "approve"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the approval notification", func() bool { return gw.CallCount() == 2 })
	if _, err := cli(t, dir, "verdict", "t0", "approve"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("swarm: %v\n%s", err, out.String())
	}
	got := bodies(gw)
	if len(got) != 4 {
		t.Fatalf("messages = %d, want plan, approval, the agent's own send, done:\n%s", len(got), strings.Join(got, "\n---\n"))
	}
	for i, want := range []string{"a plan of 2 tasks awaits your approval", "wants to run telegram_send and needs your verdict", "the app is ready", "swarm-test finished: done"} {
		if !strings.Contains(got[i], want) {
			t.Errorf("message %d = %q, want it to contain %q", i, got[i], want)
		}
	}
	if !strings.Contains(got[0], "company swarm approve --run "+dir) || !strings.Contains(got[3], "app and docs delivered") {
		t.Errorf("the plan message lacks its command or the final one lacks the summary:\n%s\n---\n%s", got[0], got[3])
	}
	if !strings.Contains(out.String(), "notify: you will be messaged on: plan, approval, done") {
		t.Errorf("the terminal does not say what will be notified:\n%s", out.String())
	}
	// all three are in the event log, including the one sent after the swarm finished
	log, err := swarm.OpenFileLog(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	evs, _ := log.Read(0)
	var sent []string
	for _, e := range evs {
		if e.Type == swarm.EvNotifySent {
			sent = append(sent, e.Data.Kind)
		}
	}
	if strings.Join(sent, ",") != "plan,approval,done" {
		t.Errorf("notify.sent events = %v", sent)
	}
}

// flaky fails the first n sends, like a connection that is reset and then works.
type flaky struct {
	fake.Gateway
	failures int
	attempts int
}

func (g *flaky) Send(ctx context.Context, m port.OutboundMessage) error {
	g.attempts++
	if g.attempts <= g.failures {
		return errors.New("read: connection reset by peer")
	}
	return g.Gateway.Send(ctx, m)
}

func TestNotifier_ADroppedConnectionIsRetriedBeforeGivingUp(t *testing.T) {
	finished := swarm.Event{Type: swarm.EvSwarmFinished, Data: swarm.Data{Status: swarm.StDone, Summary: "ok"}}
	for name, tc := range map[string]struct {
		failures, wantAttempts, wantDelivered int
		wantErr                               bool
	}{
		"recovers on the third attempt": {2, 3, 1, false},
		"gives up after three":          {5, 3, 0, true},
	} {
		gw := &flaky{failures: tc.failures}
		n := newNotifier(gw, []string{config.NotifyDone}, "swarm-x", "/r", "/r/w")
		n.backoff = time.Millisecond
		var recorded []error
		n.record = func(_ string, err error) { recorded = append(recorded, err) }
		n.Observe(finished)
		n.Close(5 * time.Second)
		if gw.attempts != tc.wantAttempts || gw.CallCount() != tc.wantDelivered {
			t.Errorf("%s: attempts=%d delivered=%d", name, gw.attempts, gw.CallCount())
		}
		if len(recorded) != 1 || (recorded[0] != nil) != tc.wantErr {
			t.Errorf("%s: recorded = %v", name, recorded)
		}
	}
}
