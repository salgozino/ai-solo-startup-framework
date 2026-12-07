package swarmapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/salgozino/ai-solo-startup-framework/core/swarm"
)

// rec is a Controller that records the last call.
type rec struct {
	call string
	fail error
}

func (r *rec) Snapshot() swarm.Snapshot { return swarm.Snapshot{Swarm: "s1", Gate: swarm.GatePlan} }
func (r *rec) Events(after int64) ([]swarm.Event, error) {
	return []swarm.Event{{Seq: after + 1, Type: swarm.EvTaskCreated, Data: swarm.Data{Title: "x"}}}, nil
}
func (r *rec) ApprovePlan() error        { r.call = "approve"; return r.fail }
func (r *rec) RejectPlan(s string) error { r.call = "reject:" + s; return r.fail }
func (r *rec) Verdict(_ context.Context, id string, ok bool) error {
	r.call = "verdict:" + id
	if ok {
		r.call += ":yes"
	}
	return r.fail
}
func (r *rec) ExtendBudget(usd float64, tasks int, wall time.Duration) error {
	r.call = "budget:" + wall.String()
	if usd == 2.5 && tasks == 3 {
		r.call += ":2.5:3"
	}
	return r.fail
}
func (r *rec) WrapUp() error                 { r.call = "wrapup"; return r.fail }
func (r *rec) Pause(s string) error          { r.call = "pause:" + s; return r.fail }
func (r *rec) Resume() error                 { r.call = "resume"; return r.fail }
func (r *rec) Kill(id string) error          { r.call = "kill:" + id; return r.fail }
func (r *rec) Note(id, body string) error    { r.call = "note:" + id + ":" + body; return r.fail }
func (r *rec) Broadcast(string) (int, error) { r.call = "broadcast"; return 7, r.fail }

func serve(t *testing.T, c Controller) *Client {
	t.Helper()
	srv := httptest.NewServer(Handler(c, "s3cret"))
	t.Cleanup(srv.Close)
	return &Client{Base: srv.URL, Token: "s3cret"}
}

func TestEveryOperationReachesTheController(t *testing.T) {
	for want, req := range map[string]Request{
		"approve":            {Op: OpApprovePlan},
		"reject:too big":     {Op: OpRejectPlan, Text: "too big"},
		"verdict:t3:yes":     {Op: OpVerdict, Task: "t3", Approve: true},
		"verdict:t3":         {Op: OpVerdict, Task: "t3"},
		"budget:30m0s:2.5:3": {Op: OpBudget, AddUSD: 2.5, AddTasks: 3, AddWall: "30m"},
		"wrapup":             {Op: OpWrapUp},
		"pause:lunch":        {Op: OpPause, Text: "lunch"},
		"resume":             {Op: OpResume},
		"kill:t4":            {Op: OpKill, Task: "t4"},
		"note:t4:use sqlite": {Op: OpNote, Task: "t4", Text: "use sqlite"},
	} {
		r := &rec{}
		resp, err := serve(t, r).Control(req)
		if err != nil || !resp.OK || r.call != want {
			t.Errorf("%s: call=%q ok=%v err=%v", want, r.call, resp.OK, err)
		}
	}
	r := &rec{}
	if resp, err := serve(t, r).Control(Request{Op: OpBroadcast, Text: "hi"}); err != nil || resp.Reached != 7 {
		t.Errorf("broadcast: reached=%d err=%v", resp.Reached, err)
	}
}

func TestStatusAndEvents(t *testing.T) {
	c := serve(t, &rec{})
	snap, err := c.Status()
	if err != nil || snap.Swarm != "s1" || snap.Gate != swarm.GatePlan {
		t.Fatalf("status = %+v, %v", snap, err)
	}
	evs, err := c.Events(41)
	if err != nil || len(evs) != 1 || evs[0].Seq != 42 || evs[0].Data.Title != "x" {
		t.Fatalf("events = %+v, %v", evs, err)
	}
}

func TestRefusalsCarryTheKernelsWords(t *testing.T) {
	c := serve(t, &rec{fail: errors.New("no plan is awaiting approval")})
	if _, err := c.Control(Request{Op: OpApprovePlan}); err == nil || err.Error() != "no plan is awaiting approval" {
		t.Errorf("err = %v", err)
	}
	if _, err := c.Control(Request{Op: "format_disk"}); err == nil || !strings.Contains(err.Error(), "unknown op") {
		t.Errorf("unknown op: err = %v", err)
	}
	if _, err := c.Control(Request{Op: OpBudget, AddWall: "soon"}); err == nil || !strings.Contains(err.Error(), "not a duration") {
		t.Errorf("bad duration: err = %v", err)
	}
}

func TestWrongOrMissingTokenIsRefusedBeforeAnyCall(t *testing.T) {
	r := &rec{}
	c := serve(t, r)
	for _, token := range []string{"", "nope"} {
		bad := &Client{Base: c.Base, Token: token}
		if _, err := bad.Control(Request{Op: OpKill, Task: "t1"}); err == nil || !strings.Contains(err.Error(), "bearer token") {
			t.Errorf("token %q: err = %v", token, err)
		}
		if _, err := bad.Status(); err == nil {
			t.Errorf("token %q: status was served", token)
		}
	}
	if r.call != "" {
		t.Errorf("the controller was called without a valid token: %s", r.call)
	}
	resp, _ := http.Post(c.Base+"/control", "application/json", strings.NewReader(`{"op":"kill"}`))
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", resp.StatusCode)
	}
}
