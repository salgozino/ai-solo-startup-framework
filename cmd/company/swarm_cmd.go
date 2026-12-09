package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/salgozino/ai-solo-startup-framework/adapters/gitworkspace"
	"github.com/salgozino/ai-solo-startup-framework/config"
	"github.com/salgozino/ai-solo-startup-framework/core/swarm"
	"github.com/salgozino/ai-solo-startup-framework/dashboard"
	"github.com/salgozino/ai-solo-startup-framework/transport/swarmapi"
)

const swarmUsage = `usage: company swarm <command> [flags]

Start and recover:
  run <swarm.yaml> --goal "..."   start a swarm (--goal-file FILE, --run DIR, --yes to skip plan approval)
                                  --repo PATH [--ref REF] [--branch feat/x|fix/x]: start from a copy of an
                                  existing repository; a run that ends done is delivered to it as a local branch
                                  --base REF: review the change instead, from REF to --ref (a PR: --base main
                                  --ref feature/x); every agent is told the diff, planners the changed files
  resume                          continue a swarm from its log after a crash or Ctrl-C
  deliver [--branch NAME]         deliver a finished seeded run to its repository by hand (never pushes)

Watch (a swarm must be running):
  status                          the task tree, the gate and the budget
  events [-f]                     the event log (-f follows)

Decide:
  approve                         approve the coordinator's plan
  reject "<reason>"               reject it; the coordinator plans again with your reason
  verdict <task> approve|reject   answer a risky action a task is parked on
  budget [--usd N] [--tasks N] [--wall 30m]   raise limits; resumes a budget pause
  wrapup                          cancel tasks that have not started so the swarm closes with what exists

Steer:
  pause ["<reason>"] | unpause    stop / allow new turns (running turns finish)
  kill <task>                     fail a task and cancel everything below it
  note <task> "<text>"            message a task; it is read at its next turn
  broadcast "<text>"              message every task that can still run

Develop the library:
  bench <swarm.yaml> --role R --cases DIR   measure a reviewer role on cases with known verdicts
                                  [--variant NAME=FILE]... other versions of the role to compare
                                  [--reps 3] [--tier T] [--out DIR] [--parallel N]
                                  [--regrade DIR] grade a previous bench's runs again, no turns

Every command but run and bench takes --run DIR (default: the last run started from this directory).
`

// multiFlag is a repeatable string flag.
type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

// runFile is <run>/run.json: what resume needs to rebuild the swarm.
type runFile struct {
	Config string `json:"config"`
	Swarm  string `json:"swarm"`
	Goal   string `json:"goal"`
	Yes    bool   `json:"yes"`
	// Seed is the repository the workspace was cloned from (nil: an empty repository);
	// Branch the delivery branch fixed with --branch.
	Seed   *swarm.Seed `json:"seed,omitempty"`
	Branch string      `json:"branch,omitempty"`
}

// swarmHome is where runs live by default and where the pointer to the last run is kept,
// relative to the directory the command is run from. A variable so tests can point it at a
// temporary directory instead of writing into the source tree.
var swarmHome = ".swarm"

func runSwarmCmd(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(stderr, swarmUsage)
		return errors.New("missing swarm command")
	}
	cmd, args := args[0], args[1:]
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	fs := flag.NewFlagSet("swarm "+cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	runDir := fs.String("run", "", "run directory")
	switch cmd {
	case "bench":
		var variants multiFlag
		fs.Var(&variants, "variant", "NAME=FILE: another version of the role to compare (repeatable)")
		role := fs.String("role", "", "the library role to bench")
		cases := fs.String("cases", "", "the directory of cases (<name>/case.yaml and <name>/files/)")
		reps := fs.Int("reps", 3, "runs per variant and case")
		tier := fs.String("tier", "", "run every variant on this tier instead of the role's own")
		out := fs.String("out", "", "where runs and results.jsonl go (default .swarm/bench/<time>)")
		parallel := fs.Int("parallel", 0, "runs at once (default limits.concurrency)")
		regrade := fs.String("regrade", "", "grade the runs of a previous bench (its --out) again with the current cases; runs no turns")
		pos, err := parseInterleaved(fs, args)
		if err != nil {
			return err
		}
		if len(pos) != 1 || *role == "" || *cases == "" {
			return errors.New("usage: company swarm bench <swarm.yaml> --role R --cases DIR [--variant NAME=FILE]...")
		}
		if *out == "" {
			*out = filepath.Join(swarmHome, "bench", time.Now().Format("20060102-150405"))
		}
		return runBench(benchOptions{config: pos[0], role: *role, cases: *cases, variants: variants, reps: *reps,
			tier: *tier, out: *out, parallel: *parallel, regrade: *regrade}, stdout)
	case "run":
		goal := fs.String("goal", "", "the goal of the swarm")
		goalFile := fs.String("goal-file", "", "read the goal from a file")
		yes := fs.Bool("yes", false, "do not wait for plan approval")
		repo := fs.String("repo", "", "start from a copy of this git repository")
		ref := fs.String("ref", "", "the commit, branch or tag of --repo to start from (default HEAD)")
		branchFlag := fs.String("branch", "", "the branch the result is delivered on (default: the coordinator names it)")
		base := fs.String("base", "", "review the change from this ref to --ref (its merge base with --ref)")
		pos, err := parseInterleaved(fs, args)
		if err != nil {
			return err
		}
		if len(pos) != 1 {
			return errors.New("usage: company swarm run <swarm.yaml> --goal \"...\"")
		}
		if *goalFile != "" {
			b, err := os.ReadFile(*goalFile)
			if err != nil {
				return err
			}
			*goal = string(b)
		}
		if strings.TrimSpace(*goal) == "" {
			return errors.New("a goal is required: --goal \"...\" or --goal-file FILE")
		}
		cfgPath, err := filepath.Abs(pos[0])
		if err != nil {
			return err
		}
		dir := *runDir
		if dir == "" {
			dir = filepath.Join(swarmHome, "runs", time.Now().Format("20060102-150405"))
		}
		if dir, err = filepath.Abs(dir); err != nil {
			return err
		}
		if _, err := os.Stat(filepath.Join(dir, "events.jsonl")); err == nil {
			return fmt.Errorf("%s already holds a swarm; use `company swarm resume --run %s`", dir, dir)
		}
		rf := runFile{Config: cfgPath, Swarm: "swarm-" + filepath.Base(dir), Goal: *goal, Yes: *yes}
		if *repo == "" && (*ref != "" || *branchFlag != "" || *base != "") {
			return errors.New("--ref, --branch and --base need --repo")
		}
		if *branchFlag != "" && !swarm.ValidBranch(*branchFlag) {
			return fmt.Errorf("--branch %q: use %s", *branchFlag, swarm.BranchRule)
		}
		if *repo != "" {
			seed, err := gitworkspace.InspectSource(*repo, *ref)
			if err != nil {
				return err
			}
			if *base != "" {
				if seed, err = gitworkspace.ResolveBase(seed, *base); err != nil {
					return err
				}
			}
			rf.Seed, rf.Branch = &seed, *branchFlag
			fmt.Fprintf(stdout, "seed: %s at %s (%s)\n", seed.Repo, seed.Ref, shortSHA(seed.Commit))
			if seed.BaseCommit != "" {
				fmt.Fprintf(stdout, "seed: reviewing the change since %s (merge base %s)\n", seed.Base, shortSHA(seed.BaseCommit))
			}
			if seed.Dirty {
				fmt.Fprintf(stdout, "seed: warning: %s has uncommitted changes; the swarm starts from the commit only and does not see them\n", seed.Repo)
			}
		}
		return startSwarm(ctx, rf, dir, stdout, swarmOptions{})
	case "resume":
		if _, err := parseInterleaved(fs, args); err != nil {
			return err
		}
		dir, err := resolveRunDir(*runDir)
		if err != nil {
			return err
		}
		var rf runFile
		if err := readJSON(filepath.Join(dir, "run.json"), &rf); err != nil {
			return fmt.Errorf("%s is not a swarm run directory: %w", dir, err)
		}
		return startSwarm(ctx, rf, dir, stdout, swarmOptions{})
	case "deliver":
		branchFlag := fs.String("branch", "", "deliver under this name instead of the run's")
		if _, err := parseInterleaved(fs, args); err != nil {
			return err
		}
		dir, err := resolveRunDir(*runDir)
		if err != nil {
			return err
		}
		return deliverByHand(dir, *branchFlag, stdout)
	case "help", "-h", "--help":
		fmt.Fprint(stdout, swarmUsage)
		return nil
	}

	// Everything else talks to a running swarm.
	follow := fs.Bool("f", false, "follow")
	after := fs.Int64("after", 0, "only events after this sequence number")
	usd := fs.Float64("usd", 0, "dollars to add to the cost limit")
	tasks := fs.Int("tasks", 0, "tasks to add to the task limit")
	wall := fs.String("wall", "", "time to add to the wall-clock limit, e.g. 30m")
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	dir, err := resolveRunDir(*runDir)
	if err != nil {
		return err
	}
	cf, err := swarmapi.ReadControl(dir)
	if err != nil {
		return fmt.Errorf("no swarm is running in %s (start it with `company swarm resume --run %s`)", dir, dir)
	}
	client := &swarmapi.Client{Base: "http://" + cf.Addr, Token: cf.Token}
	control := func(req swarmapi.Request, done string) error {
		resp, err := client.Control(req)
		if err != nil {
			return err
		}
		if req.Op == swarmapi.OpBroadcast {
			done = fmt.Sprintf("delivered to %d tasks; each reads it at its next turn", resp.Reached)
		}
		fmt.Fprintln(stdout, done)
		return nil
	}
	arg := func(i int, what string) (string, error) {
		if len(pos) <= i || strings.TrimSpace(pos[i]) == "" {
			return "", fmt.Errorf("company swarm %s: %s is required", cmd, what)
		}
		return pos[i], nil
	}
	switch cmd {
	case "status":
		snap, err := client.Status()
		if err != nil {
			return err
		}
		printStatus(stdout, snap)
		return nil
	case "events":
		seq := *after
		p := newEventPrinter(stdout)
		for {
			evs, err := client.Events(seq)
			if err != nil {
				if *follow && seq > *after {
					return nil // the swarm ended while we followed it
				}
				return err
			}
			for _, e := range evs {
				p.print(e)
				seq = e.Seq
				if e.Type == swarm.EvSwarmFinished && *follow {
					return nil
				}
			}
			if !*follow {
				return nil
			}
			time.Sleep(500 * time.Millisecond)
		}
	case "approve":
		return control(swarmapi.Request{Op: swarmapi.OpApprovePlan}, "plan approved; the swarm is running")
	case "reject":
		reason, err := arg(0, "a reason (the coordinator's guidance for its next plan)")
		if err != nil {
			return err
		}
		return control(swarmapi.Request{Op: swarmapi.OpRejectPlan, Text: reason}, "plan rejected; the coordinator is planning again")
	case "verdict":
		task, err := arg(0, "a task id")
		if err != nil {
			return err
		}
		v, err := arg(1, "approve or reject")
		if err != nil || (v != "approve" && v != "reject") {
			return errors.New("usage: company swarm verdict <task> approve|reject")
		}
		return control(swarmapi.Request{Op: swarmapi.OpVerdict, Task: task, Approve: v == "approve"}, "verdict recorded: "+v)
	case "budget":
		return control(swarmapi.Request{Op: swarmapi.OpBudget, AddUSD: *usd, AddTasks: *tasks, AddWall: *wall}, "budget extended")
	case "wrapup":
		return control(swarmapi.Request{Op: swarmapi.OpWrapUp}, "tasks that had not started were canceled; the swarm is closing with what exists")
	case "pause":
		reason := "paused by the operator"
		if len(pos) > 0 {
			reason = pos[0]
		}
		return control(swarmapi.Request{Op: swarmapi.OpPause, Text: reason}, "paused: no new turn starts; running turns finish")
	case "unpause":
		return control(swarmapi.Request{Op: swarmapi.OpResume}, "resumed")
	case "kill":
		task, err := arg(0, "a task id")
		if err != nil {
			return err
		}
		return control(swarmapi.Request{Op: swarmapi.OpKill, Task: task}, "killed "+task+" and canceled everything below it")
	case "note":
		task, err := arg(0, "a task id")
		if err != nil {
			return err
		}
		text, err := arg(1, "the note text")
		if err != nil {
			return err
		}
		return control(swarmapi.Request{Op: swarmapi.OpNote, Task: task, Text: text}, "noted; "+task+" reads it at its next turn")
	case "broadcast":
		text, err := arg(0, "the message text")
		if err != nil {
			return err
		}
		return control(swarmapi.Request{Op: swarmapi.OpBroadcast, Text: text}, "")
	}
	fmt.Fprint(stderr, swarmUsage)
	return fmt.Errorf("unknown swarm command %q", cmd)
}

// parseInterleaved parses flags wherever they appear among the positional arguments
// (`swarm note t3 "text" --run DIR` and `swarm note --run DIR t3 "text"` both work).
func parseInterleaved(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return pos, nil
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func writeJSONFile(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o600)
}

// resolveRunDir returns dir, or the last run started from the current directory.
func resolveRunDir(dir string) (string, error) {
	if dir == "" {
		b, err := os.ReadFile(filepath.Join(swarmHome, "latest"))
		if err != nil {
			return "", errors.New("no swarm was started from this directory; pass --run DIR")
		}
		dir = strings.TrimSpace(string(b))
	}
	return filepath.Abs(dir)
}

// startSwarm builds (or recovers) the swarm in dir and runs it in the foreground until it
// finishes or is interrupted. It serves the control API while it runs.
func startSwarm(ctx context.Context, rf runFile, dir string, stdout io.Writer, opts swarmOptions) error {
	if err := loadEnvFiles(rf.Config, stdout); err != nil {
		return err
	}
	cfg, err := config.LoadSwarm(rf.Config)
	if err != nil {
		return err
	}
	if rf.Seed != nil && cfg.Workspace != config.WorkspaceGit {
		return fmt.Errorf("--repo needs workspace: %s (this swarm.yaml uses %s)", config.WorkspaceGit, cfg.Workspace)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := writeJSONFile(filepath.Join(dir, "run.json"), rf); err != nil {
		return err
	}
	if err := os.MkdirAll(swarmHome, 0o700); err == nil {
		_ = os.WriteFile(filepath.Join(swarmHome, "latest"), []byte(dir+"\n"), 0o600)
	}

	printer := newEventPrinter(stdout)
	// On a resume the printer has not seen the earlier events: give it the task titles.
	if _, err := os.Stat(filepath.Join(dir, "events.jsonl")); err != nil {
		// a fresh run: nothing to preload
	} else if old, err := swarm.OpenFileLog(filepath.Join(dir, "events.jsonl")); err == nil {
		if evs, err := old.Read(0); err == nil {
			for _, e := range evs {
				if e.Type == swarm.EvTaskCreated {
					printer.title[e.Task], printer.role[e.Task] = e.Data.Title, e.Data.Role
				}
			}
		}
		old.Close()
	}
	// The framework's own notifications. The notifier needs the gateway and the kernel,
	// which exist only after buildSwarm, so events reach it through this indirection.
	var notify *notifier
	var early []swarm.Event
	show := printer.print
	if opts.onEvent != nil {
		show = opts.onEvent
	}
	opts.onEvent = func(e swarm.Event) {
		show(e)
		if notify != nil {
			notify.Observe(e)
		} else {
			early = append(early, e) // emitted while the kernel was being built
		}
	}
	fmt.Fprintf(stdout, "swarm %s\nrun dir: %s\n", rf.Swarm, dir)
	if cfg.Sandbox.Enabled {
		fmt.Fprintln(stdout, "sandbox: on — each agent turn sees only its own folder (bubblewrap)")
	} else {
		fmt.Fprintln(stdout, "sandbox: OFF (swarm.yaml) — agents run as you, with your files and environment")
	}
	if reaped := reapOrphans(dir); len(reaped) > 0 {
		fmt.Fprintf(stdout, "stopped %d agent process(es) left running by the previous run: %v\n", len(reaped), reaped)
	}
	opts.seed, opts.branch = rf.Seed, rf.Branch
	rt, err := buildSwarm(cfg, dir, rf.Swarm, rf.Goal, cfg.PlanApproval && !rf.Yes, opts)
	if err != nil {
		return err
	}
	defer rt.Close()
	if len(cfg.Notify) > 0 {
		n := newNotifier(rt.gateway, cfg.Notify, rf.Swarm, dir, rt.resultDir)
		n.record = rt.kernel.RecordNotification
		n.onError = func(kind string, err error) {
			fmt.Fprintf(stdout, "notify: could not send the %q notification: %v\n", kind, err)
		}
		// Titles of tasks created before this start (a resume), then whatever the kernel
		// emitted while it was built.
		if evs, err := rt.kernel.Events(0); err == nil {
			for _, e := range evs {
				n.remember(e)
			}
		}
		for _, e := range early {
			n.Observe(e)
		}
		notify = n
		defer n.Close(20 * time.Second) // runs before rt.Close: the log is still open
		fmt.Fprintf(stdout, "notify: you will be messaged on: %s\n", strings.Join(cfg.Notify, ", "))
	}

	tokenBytes := make([]byte, 24)
	if _, err := rand.Read(tokenBytes); err != nil {
		return err
	}
	cf := swarmapi.ControlFile{Run: dir, Token: hex.EncodeToString(tokenBytes), PID: os.Getpid()}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("swarm: control api: %w", err)
	}
	cf.Addr = ln.Addr().String()
	defer serveControl(ln, swarmapi.Handler(rt.kernel, cf.Token))()
	// Older versions kept the control file in the run directory, where the agents work.
	_ = os.Remove(filepath.Join(dir, "control.json"))
	if err := swarmapi.WriteControl(cf); err != nil {
		return fmt.Errorf("swarm: control file: %w", err)
	}
	defer swarmapi.RemoveControl(dir) //nolint:errcheck // best effort on the way out
	if addr, ok := dashboard.Announced(); ok {
		fmt.Fprintf(stdout, "dashboard: %s\n", dashboard.RunURL(addr, dir))
	}

	// A resume of a run that had already ended: the delivery and the summary happened when
	// it ended (a second delivery used to create <branch>-2).
	ended := rt.kernel.Snapshot().Finished
	snap, err := rt.kernel.Run(ctx)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			fmt.Fprintf(stdout, "\ninterrupted. Nothing is lost: continue with `company swarm resume --run %s`\n", dir)
			return errors.New("swarm interrupted")
		}
		return err
	}
	root := snap.Tasks[0]
	fmt.Fprintf(stdout, "\nswarm %s: %s — %d tasks, $%.2f\n%s\nresult: %s\n", rf.Swarm, root.Status, len(snap.Tasks), snap.USD, root.Summary, rt.resultDir)
	delivered := ""
	if ended {
		fmt.Fprintf(stdout, "this swarm had already ended %s: nothing to deliver or summarize again (deliver by hand: `company swarm deliver --run %s`)\n", root.Status, dir)
	}
	if rf.Seed != nil && rt.ws != nil && !ended {
		if root.Status == swarm.StDone {
			name, derr := rt.ws.Deliver(rf.Seed.Repo, deliveryBranch(snap, dir))
			rt.kernel.RecordDelivery(name, derr)
			if derr == nil {
				delivered = name
			}
			if derr != nil {
				fmt.Fprintf(stdout, "delivery failed: %v\nretry with `company swarm deliver --run %s`\n", derr, dir)
			} else {
				fmt.Fprintf(stdout, "delivered: branch %s in %s (local only, not pushed)\n", name, rf.Seed.Repo)
			}
		} else {
			fmt.Fprintf(stdout, "not delivered: the swarm ended %s. To deliver what exists anyway: `company swarm deliver --run %s`\n", root.Status, dir)
		}
	}
	if cfg.MemorySummary && !ended {
		title, content := memorySummary(dir, snap, rt.resultDir, delivered, rf)
		saveMemorySummary(stdout, memoryProject(rf), "swarm/"+filepath.Base(dir), title, content)
	}
	if root.Status != swarm.StDone {
		return fmt.Errorf("the swarm ended %s", root.Status)
	}
	return nil
}

// serveControl serves the control API on ln and returns the function that stops it. Stop
// is graceful: it refuses new requests but lets the ones already accepted finish (up to
// five seconds). The request that ends a swarm — a verdict, a kill of the root — is still
// being answered when the run tears down; closing the server outright cut it, and the CLI
// then reported "not reachable ... EOF" for a command that had worked.
func serveControl(ln net.Listener, h http.Handler) (stop func()) {
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	go srv.Serve(ln) //nolint:errcheck // ends with the stop function
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			srv.Close()
		}
	}
}

// eventPrinter renders the event log for a terminal, one line per event that matters to
// a human watching. It keeps the little state it needs (task titles) from the events.
type eventPrinter struct {
	mu    sync.Mutex
	out   io.Writer
	title map[string]string
	role  map[string]string
}

func newEventPrinter(out io.Writer) *eventPrinter {
	return &eventPrinter{out: out, title: map[string]string{}, role: map[string]string{}}
}

func short(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

func (p *eventPrinter) print(e swarm.Event) {
	p.mu.Lock()
	defer p.mu.Unlock()
	d := e.Data
	who := e.Task
	if e.Agent != "" {
		who += " " + e.Agent
	}
	line := ""
	switch e.Type {
	case swarm.EvSwarmStarted:
		line = "goal: " + short(d.Goal, 300)
	case swarm.EvTaskCreated:
		p.title[e.Task], p.role[e.Task] = d.Title, d.Role
		if d.Kind == swarm.KindReview || e.Task == "t0" {
			return
		}
		line = fmt.Sprintf("%s planned for %s: %s", e.Task, d.Role, short(d.Title, 80))
		if len(d.Deps) > 0 {
			line += " (after " + strings.Join(d.Deps, ", ") + ")"
		}
		if len(d.ReviewBy) > 0 {
			line += " [panel: " + strings.Join(d.ReviewBy, ", ") + "]"
		}
		line += " — owns " + strings.Join(d.Outputs, ", ")
		if d.Parent != "t0" {
			line += " (under " + d.Parent + ")"
		}
	case swarm.EvPlanProposed:
		line = fmt.Sprintf("PLAN of %d tasks awaits you: `company swarm approve` or `company swarm reject \"<reason>\"`", len(d.Tasks))
	case swarm.EvPlanRejected:
		line = "plan rejected: " + d.Reason
	case swarm.EvPlanOverlap:
		line = who + " plan refused: two tasks would own " + strings.Join(d.Outputs, " / ")
	case swarm.EvSwarmPaused:
		line = fmt.Sprintf("PAUSED (%s): %s", d.Gate, d.Reason)
		if d.Gate == swarm.GateBudget {
			more := "--usd N"
			if d.Kind == swarm.LimitWall {
				more = "--wall 30m"
			}
			line += " — `company swarm budget " + more + "` to continue, or `company swarm wrapup` to close with what exists"
		}
	case swarm.EvSwarmResumed:
		line = "resumed"
	case swarm.EvBudgetExtended:
		line = fmt.Sprintf("budget extended: +$%.2f +%d tasks %s", d.AddUSD, d.AddTasks, d.AddWall)
	case swarm.EvBudgetDenied:
		line = who + " asked for more tasks than the budget allows: " + d.Reason
	case swarm.EvTurnStarted:
		verb := "started"
		if d.Resumed {
			verb = "resumed with its children's results"
		}
		line = fmt.Sprintf("%s %s (turn %d): %s", who, verb, d.Turn, short(p.title[e.Task], 70))
	case swarm.EvTurnEnded:
		if d.Error == "" {
			return
		}
		line = who + " turn error: " + short(d.Error, 200)
	case swarm.EvTaskWaiting:
		line = who + " delegated; waits for " + strings.Join(d.On, ", ")
	case swarm.EvTaskInReview:
		line = who + " in review by " + strings.Join(d.ReviewBy, ", ")
	case swarm.EvReviewVerdict:
		line = fmt.Sprintf("%s reviewed %s: %s — %s", who, d.ReviewOf, d.Verdict, short(d.Summary, 160))
	case swarm.EvTaskRework:
		line = who + " sent back for rework"
	case swarm.EvTaskNudged:
		line = who + " ended its turn without closing the task; nudged"
	case swarm.EvTaskCompleted:
		line = who + " DONE: " + short(d.Summary, 200)
	case swarm.EvTaskFailed:
		line = who + " FAILED: " + short(d.Reason, 240)
	case swarm.EvTaskCanceled:
		line = who + " canceled: " + d.Reason
	case swarm.EvMessageSent:
		line = fmt.Sprintf("message %s -> %s: %s", d.From, d.To, short(d.Body, 200))
	case swarm.EvNoteInjected:
		line = fmt.Sprintf("note %s -> %s: %s", d.From, d.To, short(d.Body, 200))
	case swarm.EvApprovalRequired:
		body, _ := d.Intent.Payload["body"].(string)
		line = fmt.Sprintf("APPROVAL NEEDED: %s wants %s %q — `company swarm verdict %s approve|reject`", who, d.Intent.Kind, short(body, 200), e.Task)
	case swarm.EvApprovalGranted:
		line = who + " " + d.Kind + " approved"
	case swarm.EvApprovalDenied:
		line = who + " " + d.Kind + " rejected"
	case swarm.EvActionExecuted:
		line = who + " " + d.Kind + " executed"
	case swarm.EvActionDenied:
		line = who + " " + d.Kind + " denied by the risk policy or the human"
	case swarm.EvActionFailed:
		line = who + " " + d.Kind + " failed: " + short(d.Error, 160)
	case swarm.EvBranchProposed:
		line = who + " names the delivery branch " + d.Branch
	case swarm.EvDelivered:
		line = "delivered on branch " + d.Branch + " (local only, not pushed)"
	case swarm.EvDeliveryFailed:
		line = "delivery failed: " + short(d.Error, 240)
	case swarm.EvWorkspaceUnowned:
		line = who + " changed paths it does not own; discarded: " + short(strings.Join(d.Outputs, ", "), 200)
	case swarm.EvWorkspaceError:
		line = who + " workspace error: " + short(d.Error, 240)
	case swarm.EvSwarmFinished:
		line = fmt.Sprintf("FINISHED %s: $%.2f in %s", d.Status, d.SwarmUSD, (time.Duration(d.WallS) * time.Second).String())
	default:
		return
	}
	fmt.Fprintf(p.out, "%s %s\n", e.TS.Local().Format("15:04:05"), line)
}

func printStatus(out io.Writer, snap swarm.Snapshot) {
	state := "running"
	switch {
	case snap.Finished:
		state = "finished"
	case snap.Gate != "":
		state = "PAUSED (" + snap.Gate + "): " + snap.GateReason
	}
	fmt.Fprintf(out, "%s — %s\ngoal: %s\n", snap.Swarm, state, short(snap.Goal, 200))
	counts := map[string]int{}
	for _, t := range snap.Tasks {
		counts[t.Status]++
	}
	fmt.Fprintf(out, "tasks: %d of %d (done %d, running %d, pending %d, waiting %d, in review %d, awaiting approval %d, failed %d, canceled %d)\n",
		len(snap.Tasks), snap.Limits.MaxTasks, counts[swarm.StDone], counts[swarm.StRunning], counts[swarm.StPending],
		counts[swarm.StWaiting], counts[swarm.StReview], counts[swarm.StApproval], counts[swarm.StFailed], counts[swarm.StCanceled])
	cost := fmt.Sprintf("$%.2f", snap.USD)
	if snap.Limits.MaxUSD > 0 {
		cost += fmt.Sprintf(" of $%.2f", snap.Limits.MaxUSD)
	}
	fmt.Fprintf(out, "cost: %s — turns running: %d of %d\n\n", cost, snap.Running, snap.Limits.Concurrency)
	children := map[string][]swarm.TaskView{}
	for _, t := range snap.Tasks {
		children[t.Parent] = append(children[t.Parent], t)
	}
	var walk func(parent string, depth int)
	walk = func(parent string, depth int) {
		for _, t := range children[parent] {
			status := t.Status
			if t.Verdict != "" {
				status += ":" + t.Verdict
			}
			agent := t.Agent
			if agent == "" {
				agent = t.Role
			}
			fmt.Fprintf(out, "%s%s [%s] %s — %s", strings.Repeat("  ", depth), t.ID, status, agent, short(t.Title, 70))
			if t.Turns > 0 {
				fmt.Fprintf(out, " (turns %d, $%.2f)", t.Turns, t.USD)
			}
			fmt.Fprintln(out)
			if t.PendingKind != "" {
				fmt.Fprintf(out, "%s  ↳ wants %s: %q\n", strings.Repeat("  ", depth), t.PendingKind, short(t.PendingBody, 160))
			}
			if t.ID != "" {
				walk(t.ID, depth+1)
			}
		}
	}
	walk("", 0)
}
