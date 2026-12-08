// Package swarmapi is the control API of a running swarm: a small authenticated HTTP
// surface over the kernel's operator methods. The CLI uses it today; a dashboard can use
// the same endpoints.
//
//	GET  /status            -> swarm.Snapshot
//	GET  /events?after=<n>  -> {"events": [...]} with Seq > n
//	POST /control           -> Request in, Response out
//
// Every request needs "Authorization: Bearer <token>". Bind it to loopback. The address
// and token of a running swarm are in its ControlFile (see controlfile.go).
package swarmapi

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/salgozino/ai-solo-startup-framework/core/swarm"
)

// Controller is the kernel as the operator sees it.
type Controller interface {
	Snapshot() swarm.Snapshot
	Events(after int64) ([]swarm.Event, error)
	ApprovePlan() error
	RejectPlan(reason string) error
	Verdict(ctx context.Context, taskID string, approve bool) error
	ExtendBudget(addUSD float64, addTasks int, addWall time.Duration) error
	WrapUp() error
	Pause(reason string) error
	Resume() error
	Kill(taskID string) error
	Note(taskID, body string) error
	Broadcast(body string) (int, error)
}

// Operations of POST /control.
const (
	OpApprovePlan = "approve_plan"
	OpRejectPlan  = "reject_plan"
	OpVerdict     = "verdict"
	OpBudget      = "extend_budget"
	OpWrapUp      = "wrap_up"
	OpPause       = "pause"
	OpResume      = "resume"
	OpKill        = "kill"
	OpNote        = "note"
	OpBroadcast   = "broadcast"
)

// Request is the body of POST /control. Each op reads the fields it needs.
type Request struct {
	Op       string  `json:"op"`
	Task     string  `json:"task,omitempty"`
	Approve  bool    `json:"approve,omitempty"`
	Text     string  `json:"text,omitempty"` // reject reason, pause reason, note or broadcast body
	AddUSD   float64 `json:"add_usd,omitempty"`
	AddTasks int     `json:"add_tasks,omitempty"`
	AddWall  string  `json:"add_wall,omitempty"` // a Go duration, e.g. "30m"
}

// Response is the body of every /control answer. Error is set on a 4xx.
type Response struct {
	OK      bool   `json:"ok"`
	Error   string `json:"error,omitempty"`
	Reached int    `json:"reached,omitempty"` // broadcast: tasks that received it
}

// Handler serves the control API for c, requiring the bearer token.
func Handler(c Controller, token string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, c.Snapshot())
	})
	mux.HandleFunc("GET /events", func(w http.ResponseWriter, r *http.Request) {
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		events, err := c.Events(after)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, Response{Error: err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"events": events})
	})
	mux.HandleFunc("POST /control", func(w http.ResponseWriter, r *http.Request) {
		var req Request
		dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, Response{Error: "bad request body: " + err.Error()})
			return
		}
		resp, err := dispatch(r.Context(), c, req)
		if err != nil {
			// Every kernel refusal is the caller's to fix (wrong task, wrong state).
			writeJSON(w, http.StatusConflict, Response{Error: err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, resp)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := r.Header.Get("Authorization")
		if subtle.ConstantTimeCompare([]byte(got), []byte("Bearer "+token)) != 1 {
			writeJSON(w, http.StatusUnauthorized, Response{Error: "missing or wrong bearer token"})
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func dispatch(ctx context.Context, c Controller, req Request) (Response, error) {
	ok := Response{OK: true}
	switch req.Op {
	case OpApprovePlan:
		return ok, c.ApprovePlan()
	case OpRejectPlan:
		return ok, c.RejectPlan(req.Text)
	case OpVerdict:
		// The action may call a gateway: do not tie it to the HTTP request's lifetime.
		return ok, c.Verdict(context.WithoutCancel(ctx), req.Task, req.Approve)
	case OpBudget:
		var wall time.Duration
		if req.AddWall != "" {
			var err error
			if wall, err = time.ParseDuration(req.AddWall); err != nil {
				return Response{}, fmt.Errorf("add_wall: %q is not a duration such as 30m", req.AddWall)
			}
		}
		return ok, c.ExtendBudget(req.AddUSD, req.AddTasks, wall)
	case OpWrapUp:
		return ok, c.WrapUp()
	case OpPause:
		return ok, c.Pause(req.Text)
	case OpResume:
		return ok, c.Resume()
	case OpKill:
		return ok, c.Kill(req.Task)
	case OpNote:
		return ok, c.Note(req.Task, req.Text)
	case OpBroadcast:
		n, err := c.Broadcast(req.Text)
		ok.Reached = n
		return ok, err
	}
	return Response{}, fmt.Errorf("unknown op %q", req.Op)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v) //nolint:errcheck // the client went away; nothing to do
}

// Client talks to a running swarm's control API.
type Client struct {
	Base  string // e.g. http://127.0.0.1:41234
	Token string
	HTTP  *http.Client
}

func (c *Client) do(method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.Base+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 60 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("the swarm is not reachable (is it running?): %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var e Response
		json.NewDecoder(resp.Body).Decode(&e) //nolint:errcheck // fall back to the status below
		if e.Error == "" {
			e.Error = resp.Status
		}
		return errors.New(e.Error)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// Status returns the swarm's snapshot.
func (c *Client) Status() (swarm.Snapshot, error) {
	var s swarm.Snapshot
	return s, c.do(http.MethodGet, "/status", nil, &s)
}

// Events returns the events with Seq > after.
func (c *Client) Events(after int64) ([]swarm.Event, error) {
	var out struct {
		Events []swarm.Event `json:"events"`
	}
	return out.Events, c.do(http.MethodGet, "/events?after="+strconv.FormatInt(after, 10), nil, &out)
}

// Control sends one operation.
func (c *Client) Control(req Request) (Response, error) {
	var resp Response
	return resp, c.do(http.MethodPost, "/control", req, &resp)
}
