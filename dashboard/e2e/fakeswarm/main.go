// Command fakeswarm is the backend of the dashboard's browser tests: the real dashboard
// server over real swarm kernels (core/swarm) whose agents are scripted instead of calling
// a model. Each reset builds four runs in a fresh directory:
//
//	finished     ran to the end
//	live         plan approval on; parked at the plan gate
//	budget       a cost limit already reached; paused on the budget gate
//	interrupted  its process died during a turn (no control file)
//
// The live run's engineer holds its turn until POST /release, so a test can watch it run.
//
//	-addr   the dashboard (token "e2e-token")
//	-admin  POST /reset, POST /release, GET /state for the tests
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/salgozino/ai-solo-startup-framework/config"
	"github.com/salgozino/ai-solo-startup-framework/core/policy"
	"github.com/salgozino/ai-solo-startup-framework/core/port"
	"github.com/salgozino/ai-solo-startup-framework/core/port/fake"
	"github.com/salgozino/ai-solo-startup-framework/core/swarm"
	"github.com/salgozino/ai-solo-startup-framework/dashboard"
	"github.com/salgozino/ai-solo-startup-framework/transport/swarmapi"
)

const token = "e2e-token"

func main() {
	addr := flag.String("addr", "127.0.0.1:18090", "dashboard address")
	admin := flag.String("admin", "127.0.0.1:18091", "test admin address")
	flag.Parse()

	w := &world{}
	if err := w.reset(); err != nil {
		log.Fatal(err)
	}
	srv := &dashboard.Server{Reg: &dashboard.Registry{}, Token: token, Poll: 100 * time.Millisecond}
	w.srv = srv
	srv.Reg.Roots = []string{w.root}

	go func() {
		mux := http.NewServeMux()
		mux.HandleFunc("POST /reset", func(rw http.ResponseWriter, _ *http.Request) {
			if err := w.reset(); err != nil {
				http.Error(rw, err.Error(), 500)
				return
			}
			srv.Reg.Roots = []string{w.root}
			fmt.Fprintln(rw, "ok")
		})
		mux.HandleFunc("POST /release", func(rw http.ResponseWriter, _ *http.Request) {
			w.release()
			fmt.Fprintln(rw, "ok")
		})
		mux.HandleFunc("GET /state", func(rw http.ResponseWriter, _ *http.Request) {
			w.mu.Lock()
			defer w.mu.Unlock()
			out := map[string]any{"root": w.root, "telegram": w.gw.CallCount()}
			keys := map[string]string{}
			for name, dir := range w.dirs {
				keys[name], _ = swarmapi.RunKey(dir)
			}
			out["keys"] = keys
			json.NewEncoder(rw).Encode(out)
		})
		log.Fatal(http.ListenAndServe(*admin, mux))
	}()
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("dashboard: http://%s/?token=%s", *addr, token)
	log.Fatal(srv.Serve(context.Background(), ln))
}

type world struct {
	mu      sync.Mutex
	srv     *dashboard.Server
	root    string
	dirs    map[string]string
	stops   []func()
	gate    chan struct{}
	gw      *fake.Gateway
	tempDir string
}

func (w *world) release() {
	w.mu.Lock()
	defer w.mu.Unlock()
	select {
	case <-w.gate:
	default:
		close(w.gate)
	}
}

func (w *world) reset() error {
	w.mu.Lock()
	for _, stop := range w.stops {
		stop()
	}
	if w.tempDir != "" {
		os.RemoveAll(w.tempDir)
	}
	tmp, err := os.MkdirTemp("", "fakeswarm-")
	if err != nil {
		w.mu.Unlock()
		return err
	}
	w.tempDir, w.root = tmp, filepath.Join(tmp, "runs")
	w.dirs, w.stops, w.gate, w.gw = map[string]string{}, nil, make(chan struct{}), &fake.Gateway{}
	os.Setenv("XDG_RUNTIME_DIR", filepath.Join(tmp, "xdg"))
	w.mu.Unlock()

	lim := swarm.Limits{Concurrency: 2, MaxTasks: 12, MaxDepth: 2, MaxTurnsPerTask: 6, MaxUSD: 2, Reserve: 0.1, Wall: 30 * time.Minute}

	// finished: no plan gate, the coordinator does not ask to notify
	if _, err := w.start("finished", "Write a haiku about git worktrees", lim, false, false, true); err != nil {
		return err
	}
	// interrupted: its coordinator never answers; the process "dies" mid-turn
	if err := w.interrupted(lim); err != nil {
		return err
	}
	// budget: $0.01 a turn against a $0.01 limit with no reserve
	bl := lim
	bl.MaxUSD, bl.Reserve = 0.01, 0
	if _, err := w.start("budget", "Summarize the budget rules", bl, false, false, false); err != nil {
		return err
	}
	// live: plan approval, the engineer holds its turn until released
	_, err = w.start("live", "Build a tiny app with docs\nKeep it small.", lim, true, true, false)
	return err
}

// script plays every role: the coordinator plans an engineer and a reviewed writer, then
// (notify) asks to message the owner and closes; the engineer holds until released (hold).
type script struct {
	plans  int
	dir    string // the run directory: each turn writes its transcript there
	k      func() *swarm.Kernel
	hold   bool
	notify bool
	gate   chan struct{}
}

func (s *script) RunTurn(ctx context.Context, spec swarm.TurnSpec) (port.ProviderResult, error) {
	res := port.ProviderResult{Usage: port.Usage{CostUSD: 0.01, InputTokens: 1000, OutputTokens: 200}}
	k := s.k()
	time.Sleep(150 * time.Millisecond) // long enough to be seen running
	s.transcript(spec)
	switch spec.Role {
	case "coordinator":
		// plan once, and once more after each rejection (its feedback stays in the prompt)
		if s.plans <= strings.Count(spec.Prompt, "PLAN REJECTED BY THE HUMAN") {
			s.plans++
			_, err := k.CreateTasks(spec.TaskID, swarm.CreateTasksIn{Branch: "feat/tiny-app", Tasks: []swarm.NewTask{
				{Key: "code", Title: "Write the code", Role: "engineer", Brief: "Write app.txt with the app.", Outputs: []string{"app.txt"}},
				{Key: "docs", Title: "Write the docs", Role: "writer", Brief: "Write README.md for the app.", Outputs: []string{"README.md"},
					Deps: []string{"code"}, ReviewBy: []string{"reviewer-qa"}},
			}})
			return res, err
		}
		if s.notify {
			res.ActionIntents = []port.ActionIntent{{Kind: "telegram_send", Payload: map[string]any{"body": "the app is ready"}}}
		}
		_, err := k.CompleteTask(spec.TaskID, swarm.CompleteTaskIn{Summary: "App and docs delivered.", Artifacts: []string{"app.txt", "README.md"}})
		return res, err
	case "engineer":
		if s.hold {
			select {
			case <-s.gate:
			case <-ctx.Done():
				return res, ctx.Err()
			}
		}
	case "reviewer-qa":
		_, err := k.SubmitReview(spec.TaskID, swarm.SubmitReviewIn{Verdict: swarm.VerdictApprove, Comments: "Reads well."})
		return res, err
	case "stuck":
		<-ctx.Done()
		return res, ctx.Err()
	}
	_, err := k.CompleteTask(spec.TaskID, swarm.CompleteTaskIn{Summary: spec.Role + " finished its part."})
	return res, err
}

// transcript writes what the real swarm records per turn (cmd/company recordTranscript).
func (s *script) transcript(spec swarm.TurnSpec) {
	if s.dir == "" || spec.Role == "stuck" { // the interrupted run's turn has none
		return
	}
	os.MkdirAll(filepath.Join(s.dir, "turns"), 0o700)
	f, err := os.Create(filepath.Join(s.dir, "turns", fmt.Sprintf("%s-%d.jsonl", spec.TaskID, spec.Turn)))
	if err != nil {
		return
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	enc.SetEscapeHTML(false)
	now := time.Now()
	enc.Encode(port.TranscriptEntry{TS: now, Kind: port.TranscriptToolCall, Tool: "bash", Input: `{"command":"ls"}`})
	enc.Encode(port.TranscriptEntry{TS: now, Kind: port.TranscriptToolResult, Tool: "bash", Output: "README.md\napp.txt\n"})
	enc.Encode(port.TranscriptEntry{TS: now, Kind: port.TranscriptText, Text: spec.Role + " turn " + fmt.Sprint(spec.Turn) + ": token=<REDACTED>"})
}

func library(rootStuck bool) map[string]*swarm.Role {
	lib := map[string]*swarm.Role{
		"coordinator": {Name: "coordinator", CanDelegate: true, AllowedActions: []string{"telegram_send"}},
		"engineer":    {Name: "engineer"},
		"writer":      {Name: "writer"},
		"reviewer-qa": {Name: "reviewer-qa", Reviewer: true},
	}
	if rootStuck {
		lib["stuck"] = &swarm.Role{Name: "stuck", CanDelegate: true}
	}
	return lib
}

// start builds a kernel for run name, serves its control API and runs it until reset.
func (w *world) start(name, goal string, lim swarm.Limits, planApproval, hold, wait bool) (*swarm.Kernel, error) {
	dir := filepath.Join(w.root, name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	l, err := swarm.OpenFileLog(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		return nil, err
	}
	var k *swarm.Kernel
	sc := &script{k: func() *swarm.Kernel { return k }, hold: hold, notify: name == "live", gate: w.gate, dir: dir}
	var seed *swarm.Seed
	if name == "finished" || name == "live" { // started from an existing repository
		seed = &swarm.Seed{Repo: "/home/dev/acme-app", Ref: "main", Commit: "4f2a9c1e8b7d6a5f4e3d2c1b0a9f8e7d6c5b4a39"}
	}
	k, err = swarm.New(swarm.Config{Swarm: "swarm-" + name, Goal: goal, Library: library(false), Limits: lim, Seed: seed,
		RequirePlanApproval: planApproval, Log: l, Runner: sc, Policy: policy.NewEngine(),
		Policies: map[string]config.Policy{"telegram_send": {Risk: "risky", AllowedRoles: []string{"coordinator"}}}, Gateway: w.gw})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var stopAPI func()
	if !wait {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			cancel()
			return nil, err
		}
		cf := swarmapi.ControlFile{Run: dir, Addr: ln.Addr().String(), Token: name + "-control", PID: os.Getpid()}
		api := &http.Server{Handler: swarmapi.Handler(k, cf.Token)}
		go api.Serve(ln) //nolint:errcheck
		if err := swarmapi.WriteControl(cf); err != nil {
			cancel()
			return nil, err
		}
		stopAPI = func() { api.Close(); swarmapi.RemoveControl(dir) }
	}
	go func() {
		defer close(done)
		if snap, err := k.Run(ctx); err == nil && seed != nil && snap.Tasks[0].Status == swarm.StDone {
			k.RecordDelivery(snap.Branch, nil) // as company swarm run does after a done run
		}
		if stopAPI != nil {
			stopAPI() // the run ended: it is no longer live, as with the real CLI
		}
		l.Close()
	}()
	if wait {
		<-done
	}
	w.mu.Lock()
	w.dirs[name] = dir
	w.stops = append(w.stops, func() {
		cancel()
		<-done
		if stopAPI != nil {
			stopAPI()
		}
	})
	w.mu.Unlock()
	return k, nil
}

// interrupted leaves a run whose coordinator was mid-turn when its process died.
func (w *world) interrupted(lim swarm.Limits) error {
	dir := filepath.Join(w.root, "interrupted")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	l, err := swarm.OpenFileLog(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		return err
	}
	defer l.Close()
	var k *swarm.Kernel
	lib := library(true)
	k, err = swarm.New(swarm.Config{Swarm: "swarm-interrupted", Goal: "Research agent swarms", Library: lib, RootRole: "stuck",
		Limits: lim, Log: l, Runner: &script{k: func() *swarm.Kernel { return k }}, Policy: policy.NewEngine()})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for k.Snapshot().Running == 0 {
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
	}()
	k.Run(ctx) //nolint:errcheck
	w.mu.Lock()
	w.dirs["interrupted"] = dir
	w.mu.Unlock()
	return nil
}
