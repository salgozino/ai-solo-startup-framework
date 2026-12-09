package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/salgozino/ai-solo-startup-framework/adapters/claudecode"
	"github.com/salgozino/ai-solo-startup-framework/adapters/gitworkspace"
	"github.com/salgozino/ai-solo-startup-framework/adapters/opencode"
	"github.com/salgozino/ai-solo-startup-framework/adapters/pi"
	"github.com/salgozino/ai-solo-startup-framework/config"
	"github.com/salgozino/ai-solo-startup-framework/core/policy"
	"github.com/salgozino/ai-solo-startup-framework/core/port"
	"github.com/salgozino/ai-solo-startup-framework/core/redact"
	"github.com/salgozino/ai-solo-startup-framework/core/swarm"
	"github.com/salgozino/ai-solo-startup-framework/gateways/telegram"
	transmcp "github.com/salgozino/ai-solo-startup-framework/transport/mcp"
)

// swarmOptions are the seams tests use; the zero value wires the real thing.
type swarmOptions struct {
	// providerFor, when non-nil, replaces the real provider CLIs. It receives the kernel
	// lazily (through the getter) because the kernel is built after the providers.
	providerFor     func(role *swarm.Role, kernel func() *swarm.Kernel) port.Provider
	gatewayOverride port.Gateway
	onEvent         func(swarm.Event)
	// seed, when set, starts the workspace as a clone of an existing repository; branch is
	// the delivery branch the human fixed ("" lets the coordinator name it).
	seed   *swarm.Seed
	branch string
}

// seedFileCap is how many of the seeded repository's files the coordinator is shown.
const seedFileCap = 300

// swarmRuntime is one wired swarm.
type swarmRuntime struct {
	kernel *swarm.Kernel
	mcp    *transmcp.Server
	log    *swarm.FileLog
	fwLog  *os.File
	// resultDir is where the swarm's finished work ends up.
	resultDir string
	// gateway is what the framework's own notifications go through (nil: none configured).
	gateway port.Gateway
	// ws is the git workspace (nil with workspace: shared); it delivers a seeded run.
	ws *gitworkspace.Workspace
}

func (rt *swarmRuntime) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = rt.mcp.Shutdown(ctx)
	_ = rt.log.Close()
	_ = rt.fwLog.Close()
}

// boardRef lets the MCP server be built before the kernel it serves.
type boardRef struct {
	mu sync.RWMutex
	k  *swarm.Kernel
}

func (b *boardRef) get() *swarm.Kernel {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.k
}

func (b *boardRef) ListLibrary(id string) (string, error) { return b.get().ListLibrary(id) }
func (b *boardRef) CreateTasks(id string, in swarm.CreateTasksIn) (string, error) {
	return b.get().CreateTasks(id, in)
}
func (b *boardRef) CompleteTask(id string, in swarm.CompleteTaskIn) (string, error) {
	return b.get().CompleteTask(id, in)
}
func (b *boardRef) SubmitReview(id string, in swarm.SubmitReviewIn) (string, error) {
	return b.get().SubmitReview(id, in)
}
func (b *boardRef) PostMessage(id string, in swarm.PostMessageIn) (string, error) {
	return b.get().PostMessage(id, in)
}
func (b *boardRef) ReadBoard(id string) (string, error) { return b.get().ReadBoard(id) }
func (b *boardRef) ReadTask(id string, in swarm.ReadTaskIn) (string, error) {
	return b.get().ReadTask(id, in)
}

// roleRunner runs a turn with the provider wired for the task's role. It records the pid
// of every provider process in <run>/pids while the turn runs, so that a later start of
// the same run can stop the processes a crash left behind (reapOrphans).
type roleRunner struct {
	providers map[string]port.Provider
	pidDir    string
	runDir    string           // "" records no transcripts
	redactor  *redact.Redactor // masks secrets in transcripts
	sandbox   *turnSandboxer   // nil: turns run unconfined (sandbox: off, or in-process test providers)
}

func (r *roleRunner) RunTurn(ctx context.Context, spec swarm.TurnSpec) (port.ProviderResult, error) {
	p, ok := r.providers[spec.Role]
	if !ok {
		return port.ProviderResult{}, fmt.Errorf("no provider wired for role %q", spec.Role)
	}
	if r.sandbox != nil {
		var leave func()
		var err error
		if ctx, leave, err = r.sandbox.enter(ctx, spec); err != nil {
			return port.ProviderResult{}, err
		}
		defer leave()
	}
	pidFile := filepath.Join(r.pidDir, spec.TaskID)
	ctx = port.WithProcessObserver(ctx, func(pid int) {
		_ = os.WriteFile(pidFile, []byte(strconv.Itoa(pid)+"\n"), 0o600)
	})
	defer os.Remove(pidFile)
	if r.runDir != "" {
		var done func()
		ctx, done = recordTranscript(ctx, transcriptPath(r.runDir, spec.TaskID, spec.Turn), r.redactor)
		defer done()
	}
	return p.RunTask(port.WithWorkDir(ctx, spec.Dir), spec.TaskID, spec.Prompt)
}

// reapOrphans stops the provider processes a crashed run left behind. A kernel that dies
// hard cannot kill its children, and an agent CLI that keeps running would go on spending
// and writing into the very worktree its task is about to be rerun in. (Measured: after a
// SIGKILL of the kernel a claude process lived on for between 13 and 38 seconds.)
//
// A recorded pid is only trusted if that process still works inside this run directory:
// pids are recycled, and killing a stranger is worse than leaving an orphan. The check
// needs /proc, so elsewhere nothing is killed. It returns the pids it stopped.
func reapOrphans(runDir string) []int {
	pidDir := filepath.Join(runDir, "pids")
	entries, err := os.ReadDir(pidDir)
	if err != nil {
		return nil
	}
	root, err := filepath.EvalSymlinks(runDir)
	if err != nil {
		return nil
	}
	var reaped []int
	for _, e := range entries {
		path := filepath.Join(pidDir, e.Name())
		raw, _ := os.ReadFile(path)
		_ = os.Remove(path)
		pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
		if err != nil || pid <= 1 {
			continue
		}
		cwd, err := os.Readlink(fmt.Sprintf("/proc/%d/cwd", pid))
		if err != nil || !(cwd == root || strings.HasPrefix(cwd, root+string(filepath.Separator))) {
			continue // gone, or not ours
		}
		killTree(pid)
		reaped = append(reaped, pid)
	}
	return reaped
}

// sharedWorkspace is workspace: shared — every task works in the same directory.
type sharedWorkspace struct{ dir string }

func (w sharedWorkspace) Prepare(swarm.TaskView) (string, error)      { return w.dir, nil }
func (w sharedWorkspace) Checkpoint(swarm.TaskView) ([]string, error) { return nil, nil }
func (w sharedWorkspace) Integrate(swarm.TaskView) error              { return nil }

const engramRule = "The memory tools (mem_save, mem_search) are the swarm's shared memory: search it before assuming, and save decisions and non-obvious findings other agents will need."

// buildSwarm wires a swarm in runDir. With an empty event log it starts goal; with an
// existing one it recovers the swarm from the log (goal is then ignored).
func buildSwarm(cfg *config.SwarmConfig, runDir, swarmID, goal string, planApproval bool, opts swarmOptions) (rt *swarmRuntime, err error) {
	lib, err := swarm.LoadLibrary(cfg.Library)
	if err != nil {
		return nil, err
	}
	if err := swarm.ResolveSkills(lib, cfg.Skills); err != nil {
		return nil, err
	}
	if _, ok := lib[cfg.RootRole]; !ok {
		return nil, fmt.Errorf("swarm: root_role %q has no %s.md in the library %s", cfg.RootRole, cfg.RootRole, cfg.Library)
	}

	// Risk policy: the YAML declares each action's risk; the library declares who may ask
	// for it. An action a role names but the policy does not declare fails here, closed.
	policies := map[string]config.Policy{}
	for kind, p := range cfg.RiskPolicy {
		policies[kind] = config.Policy{Risk: p.Risk, AllowedRoles: append([]string(nil), p.AllowedRoles...)}
	}
	for _, role := range sortedLibrary(lib) {
		tier, ok := cfg.Tiers[role.Tier]
		if !ok {
			return nil, fmt.Errorf("swarm: role %q uses tier %q, which swarm.yaml does not declare", role.Name, role.Tier)
		}
		if len(role.MCPServers) > 0 && tier.Provider != config.DefaultProvider {
			return nil, fmt.Errorf("swarm: role %q declares mcp_servers, which only the pi provider supports (its tier %q uses %s)", role.Name, role.Tier, tier.Provider)
		}
		for _, kind := range role.AllowedActions {
			p, ok := policies[kind]
			if !ok {
				return nil, fmt.Errorf("swarm: role %q lists allowed action %q, which risk_policy does not declare", role.Name, kind)
			}
			p.AllowedRoles = append(p.AllowedRoles, role.Name)
			policies[kind] = p
		}
	}

	for _, sub := range []string{"prompts", "workspace", "engram", "pids"} {
		if err := os.MkdirAll(filepath.Join(runDir, sub), 0o700); err != nil {
			return nil, fmt.Errorf("swarm: run dir: %w", err)
		}
	}
	fwLog, err := os.OpenFile(filepath.Join(runDir, "framework.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("swarm: run dir: %w", err)
	}
	defer func() {
		if err != nil {
			fwLog.Close()
		}
	}()
	// The sandbox is proven before anything else runs (fail closed). In-process test
	// providers start no CLI, so there is nothing to confine.
	var sbx *turnSandboxer
	if cfg.Sandbox.Enabled && opts.providerFor == nil {
		if sbx, err = buildSandbox(cfg, lib, runDir, fwLog); err != nil {
			return nil, err
		}
	}

	var gw port.Gateway
	// Secrets the transcripts must never show, read before the gateway takes its
	// credentials out of the environment.
	redactor := redact.New(redact.FromEnv(os.Environ())...)
	if opts.gatewayOverride != nil {
		gw = opts.gatewayOverride
	} else if tg := cfg.Gateways.Telegram; tg != nil {
		recipientEnv := tg.RecipientEnv
		if recipientEnv == "" {
			recipientEnv = "TELEGRAM_OWNER_ID"
		}
		if gw, err = telegram.New(tg.TokenEnv, recipientEnv); err != nil {
			return nil, fmt.Errorf("swarm: telegram gateway: %w", err)
		}
		// The gateway holds the credentials now. Drop them from the environment so the
		// agent CLIs, which inherit it and can run shell commands, never see them.
		os.Unsetenv(tg.TokenEnv)
		os.Unsetenv(recipientEnv)
	}

	if len(cfg.Notify) > 0 && gw == nil {
		return nil, fmt.Errorf("swarm: notify.on is set but there is no gateway to send through")
	}

	board := &boardRef{}
	mcpSrv := transmcp.New(cfg.Tenant, policies, transmcp.NewRegistry(),
		transmcp.WithSwarm(board), transmcp.WithLogger(slog.New(slog.NewJSONHandler(fwLog, nil))))
	if err := mcpSrv.Start("127.0.0.1:0"); err != nil {
		return nil, fmt.Errorf("swarm: mcp server: %w", err)
	}
	defer func() {
		if err != nil {
			_ = mcpSrv.Shutdown(context.Background())
		}
	}()

	providers := map[string]port.Provider{}
	probed := map[string]bool{}
	for _, role := range sortedLibrary(lib) {
		if opts.providerFor != nil {
			providers[role.Name] = opts.providerFor(role, board.get)
			continue
		}
		// Providers get the prompt body and its skills by reference: the frontmatter is
		// configuration, not prompt.
		promptPath := filepath.Join(runDir, "prompts", role.Name+".md")
		if err := os.WriteFile(promptPath, []byte(role.SystemPrompt()), 0o600); err != nil {
			return nil, fmt.Errorf("swarm: prompt file: %w", err)
		}
		tier := cfg.Tiers[role.Tier]
		servers := map[string]pi.MCPServer{}
		for name, s := range role.MCPServers {
			servers[name] = pi.MCPServer{Command: s.Command, Args: s.Args}
		}
		if cfg.Engram && tier.Provider == "pi" {
			// env(1) scopes the data directory to this server process: the swarm's
			// memory never mixes with the user's own Engram store.
			servers["memory"] = pi.MCPServer{Command: "env", Args: []string{
				"ENGRAM_DATA_DIR=" + filepath.Join(runDir, "engram"), "ENGRAM_NO_UPDATE_CHECK=1",
				"engram", "mcp", "--tools=mem_save,mem_search", "--project", swarmID}}
		}
		prov := newRoleProvider(tier, role, promptPath, &roleMCP{srv: mcpSrv, tenant: cfg.Tenant, piServers: servers})
		// One model probe per tier, not per role: 50 roles on two tiers cost two probes.
		if prober, ok := prov.(modelProber); ok && !probed[role.Tier] {
			probed[role.Tier] = true
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			perr := prober.ProbeModel(ctx)
			cancel()
			if perr != nil {
				return nil, fmt.Errorf("swarm: tier %q model probe failed: %w", role.Tier, perr)
			}
		}
		if prober, ok := prov.(mcpProber); ok {
			if perr := prober.ProbeMCP(context.Background()); perr != nil {
				return nil, fmt.Errorf("swarm: role %q mcp probe failed: %w", role.Name, perr)
			}
		}
		providers[role.Name] = prov
	}

	var ws swarm.Workspace
	var gws *gitworkspace.Workspace
	var seedFiles, changed []string
	var seedCount, changedCount int
	resultDir := filepath.Join(runDir, "workspace")
	if opts.seed != nil && cfg.Workspace != config.WorkspaceGit {
		return nil, fmt.Errorf("swarm: --repo needs workspace: %s (this swarm.yaml uses %s)", config.WorkspaceGit, cfg.Workspace)
	}
	if cfg.Workspace == config.WorkspaceGit {
		var g *gitworkspace.Workspace
		var gerr error
		if opts.seed != nil {
			g, gerr = gitworkspace.Seeded(resultDir, *opts.seed)
		} else {
			g, gerr = gitworkspace.New(resultDir)
		}
		if gerr != nil {
			return nil, gerr
		}
		if opts.seed != nil {
			if seedFiles, seedCount, gerr = g.Files(seedFileCap); gerr != nil {
				return nil, gerr
			}
			if opts.seed.BaseCommit != "" {
				if changed, changedCount, gerr = g.Changed(opts.seed.BaseCommit, opts.seed.Commit, seedFileCap); gerr != nil {
					return nil, gerr
				}
			}
		}
		ws, gws, resultDir = g, g, g.Dir()
	} else {
		ws = sharedWorkspace{dir: resultDir}
	}

	evLog, err := swarm.OpenFileLog(filepath.Join(runDir, "events.jsonl"))
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			evLog.Close()
		}
	}()
	l := cfg.Limits
	kcfg := swarm.Config{
		Swarm: swarmID, Goal: goal, Library: lib, RootRole: cfg.RootRole, RequirePlanApproval: planApproval,
		Limits: swarm.Limits{Concurrency: l.Concurrency, MaxTasks: l.MaxTasks, MaxDepth: l.MaxDepth,
			MaxTurnsPerTask: l.MaxTurnsPerTask, MaxUSD: l.MaxUSD, Reserve: l.Reserve, Wall: l.Wall, TurnTimeout: l.TurnTimeout},
		Log: evLog, Runner: &roleRunner{providers: providers, pidDir: filepath.Join(runDir, "pids"), runDir: runDir, redactor: redactor, sandbox: sbx}, Workspace: ws,
		Policy: policy.NewEngine(), Policies: policies, Gateway: gw, OnEvent: opts.onEvent,
		Seed: opts.seed, Branch: opts.branch, SeedFiles: seedFiles, SeedFileCount: seedCount,
		SeedChanged: changed, SeedChangedCount: changedCount,
	}
	if cfg.Engram && opts.providerFor == nil {
		kcfg.ExtraRules = []string{engramRule}
	}
	k, err := swarm.New(kcfg)
	if err != nil {
		return nil, err
	}
	board.mu.Lock()
	board.k = k
	board.mu.Unlock()
	return &swarmRuntime{kernel: k, mcp: mcpSrv, log: evLog, fwLog: fwLog, resultDir: resultDir, gateway: gw, ws: gws}, nil
}

// roleMCP is the framework's MCP endpoint a role's provider talks to.
type roleMCP struct {
	srv       *transmcp.Server
	tenant    string
	piServers map[string]pi.MCPServer // pi only: the role's own servers and the swarm memory
}

// newRoleProvider builds the provider CLI adapter that runs a role's turns on its tier: the
// built-in tools its kind of role gets, its skill directories, its tier's extensions. With
// m nil the role runs without the framework's MCP tools (the role bench).
func newRoleProvider(tier config.SwarmTier, role *swarm.Role, promptPath string, m *roleMCP) port.Provider {
	kinds := append(swarm.ToolsFor(role), role.AllowedActions...)
	switch tier.Provider {
	case "claude-code":
		o := claudecode.Options{AgentName: role.Name, BuiltinTools: claudeBuiltins(role), AddDirs: skillDirs(role)}
		if m != nil {
			o.MCPRegistry, o.MCPServerAddr, o.Tenant = &claudeRegistryMinter{reg: m.srv.Registry()}, m.srv.Addr(), m.tenant
			o.PolicyActionKinds, o.MCPHealthCheck = kinds, m.srv.Err
		}
		return claudecode.New("claude", o, tier.Model, promptPath)
	case "opencode":
		o := opencode.Options{AgentName: role.Name}
		if m != nil {
			o.MCPRegistry, o.MCPServerAddr, o.Tenant = &opencodeRegistryMinter{reg: m.srv.Registry()}, m.srv.Addr(), m.tenant
			o.PolicyActionKinds, o.MCPHealthCheck = kinds, m.srv.Err
		}
		return opencode.New("opencode", o, tier.Model, "", promptPath)
	}
	o := pi.Options{AgentName: role.Name, BuiltinTools: piBuiltins(role)}
	if m != nil {
		o.MCPRegistry, o.MCPServerAddr, o.Tenant = &piRegistryMinter{reg: m.srv.Registry()}, m.srv.Addr(), m.tenant
		o.PolicyActionKinds, o.MCPHealthCheck, o.MCPServers = kinds, m.srv.Err, m.piServers
	}
	return pi.New("pi", o, tier.Model, promptPath, tier.Extensions)
}

// claudeBuiltins are the claude built-in tools a role is granted: delegators only read,
// reviewers read and run, workers also write.
func claudeBuiltins(role *swarm.Role) []string {
	switch {
	case role.CanDelegate:
		return []string{"Read", "Glob", "Grep"}
	case role.Reviewer:
		return []string{"Read", "Glob", "Grep", "Bash"}
	}
	return []string{"Read", "Glob", "Grep", "Bash", "Write", "Edit"}
}

// piBuiltins mirrors claudeBuiltins for pi's four built-in tools.
func piBuiltins(role *swarm.Role) []string {
	switch {
	case role.CanDelegate:
		return []string{"read"}
	case role.Reviewer:
		return []string{"read", "bash"}
	}
	return nil // all four
}

// skillDirs are the directories of the role's skills, which the agent reads outside its
// working directory.
func skillDirs(role *swarm.Role) []string {
	var dirs []string
	for _, s := range role.Skills {
		dirs = append(dirs, s.Dir)
	}
	return dirs
}

func sortedLibrary(lib map[string]*swarm.Role) []*swarm.Role {
	out := make([]*swarm.Role, 0, len(lib))
	for _, r := range lib {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

var _ io.Closer = (*swarm.FileLog)(nil)
