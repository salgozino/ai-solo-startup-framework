package config

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// SwarmConfig is swarm.yaml: the global configuration of a swarm. The agents themselves
// are not here: they live in the library directory, one Markdown file per role, and the
// goal is passed at run time.
type SwarmConfig struct {
	Tenant string
	// Library is the absolute path of the role library directory.
	Library string
	// Skills is the absolute path of the skills directory (<name>/SKILL.md each) that roles
	// reference by name, or "" when swarm.yaml has no skills:.
	Skills string
	// RootRole is the library role that coordinates the swarm.
	RootRole string
	// Tiers maps a role's tier to the provider and model that run it.
	Tiers  map[string]SwarmTier
	Limits SwarmLimits
	// PlanApproval makes the swarm wait for the human after the coordinator's first plan.
	PlanApproval bool
	// Workspace is "git" (a worktree per task) or "shared" (one directory for all).
	Workspace string
	// Engram gives every pi agent the swarm's shared memory.
	Engram bool
	// MemorySummary saves a summary of the run into the owner's own Engram when the swarm
	// ends (when the engram CLI is installed). On unless `memory: {summary: off}`.
	MemorySummary bool
	// Notify lists the moments the framework itself messages the owner through the
	// gateway. These are not agent actions: no model decides them and the risk policy
	// does not apply.
	Notify     []string
	Gateways   GatewayConfig
	RiskPolicy map[string]Policy
	// Sandbox confines every agent turn to its own folder (on unless `sandbox: off`).
	Sandbox SwarmSandbox
}

// SwarmSandbox is swarm.yaml's sandbox: `off`, or a mapping (which means on) with extra
// absolute paths every turn may read or write and environment variable names to pass.
type SwarmSandbox struct {
	Enabled          bool
	Read, Write, Env []string
}

// Moments the framework can notify the owner about (notify.on in swarm.yaml).
const (
	NotifyPlan       = "plan"        // the coordinator's plan awaits approval
	NotifyApproval   = "approval"    // a risky action awaits a verdict
	NotifyBudget     = "budget"      // the swarm paused on its cost or wall-clock limit
	NotifyDone       = "done"        // the swarm finished successfully
	NotifyFailed     = "failed"      // the swarm ended failed
	NotifyTaskFailed = "task_failed" // one task failed (the swarm goes on)
)

// NotifyKinds is every value notify.on accepts, in the order they are documented.
var NotifyKinds = []string{NotifyPlan, NotifyApproval, NotifyBudget, NotifyDone, NotifyFailed, NotifyTaskFailed}

// SwarmTier is the provider and model behind a role tier.
type SwarmTier struct {
	Provider   string   `yaml:"provider"`
	Model      string   `yaml:"model"`
	Extensions []string `yaml:"extensions"` // pi only; abs paths or builtin:<name> after load
}

// SwarmLimits are the hard budgets of a swarm.
type SwarmLimits struct {
	Concurrency     int
	MaxTasks        int
	MaxDepth        int
	MaxTurnsPerTask int
	MaxUSD          float64
	Reserve         float64
	Wall            time.Duration
	TurnTimeout     time.Duration
}

// Swarm defaults, used for every limit swarm.yaml leaves out.
const (
	DefaultSwarmRootRole = "coordinator"
	WorkspaceGit         = "git"
	WorkspaceShared      = "shared"
)

func defaultSwarmLimits() SwarmLimits {
	return SwarmLimits{Concurrency: 4, MaxTasks: 40, MaxDepth: 3, MaxTurnsPerTask: 6,
		MaxUSD: 5, Reserve: 0.1, Wall: 2 * time.Hour, TurnTimeout: 15 * time.Minute}
}

// LoadSwarm reads and validates swarm.yaml. Unknown keys are rejected and secrets must be
// env-var references, exactly like company.yaml.
func LoadSwarm(path string) (*SwarmConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("config: read %q: %w", path, err)
	}
	var raw struct {
		Tenant   string               `yaml:"tenant"`
		Library  string               `yaml:"library"`
		Skills   string               `yaml:"skills"`
		RootRole string               `yaml:"root_role"`
		Tiers    map[string]SwarmTier `yaml:"tiers"`
		Limits   struct {
			Concurrency     *int     `yaml:"concurrency"`
			MaxTasks        *int     `yaml:"max_tasks"`
			MaxDepth        *int     `yaml:"max_depth"`
			MaxTurnsPerTask *int     `yaml:"max_turns_per_task"`
			MaxUSD          *float64 `yaml:"max_usd"`
			Reserve         *float64 `yaml:"reserve"`
			Wall            string   `yaml:"wall"`
			TurnTimeout     string   `yaml:"turn_timeout"`
		} `yaml:"limits"`
		PlanApproval *bool  `yaml:"plan_approval"`
		Workspace    string `yaml:"workspace"`
		Memory       struct {
			Engram  bool   `yaml:"engram"`
			Summary string `yaml:"summary"`
		} `yaml:"memory"`
		Notify struct {
			On []string `yaml:"on"`
		} `yaml:"notify"`
		Gateways   GatewayConfig     `yaml:"gateways"`
		RiskPolicy map[string]Policy `yaml:"risk_policy"`
		Sandbox    yaml.Node         `yaml:"sandbox"`
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&raw); err != nil {
		return nil, fmt.Errorf("config: decode %q: %w", path, err)
	}
	fail := func(format string, a ...any) (*SwarmConfig, error) {
		return nil, fmt.Errorf("config: %q: %s", path, fmt.Sprintf(format, a...))
	}
	basedir := filepath.Dir(path)
	cfg := &SwarmConfig{Tenant: raw.Tenant, RootRole: raw.RootRole, Tiers: raw.Tiers, Limits: defaultSwarmLimits(),
		PlanApproval: true, Workspace: raw.Workspace, Engram: raw.Memory.Engram, Gateways: raw.Gateways, RiskPolicy: raw.RiskPolicy}
	if cfg.Tenant == "" {
		return fail("tenant must not be empty")
	}
	if raw.Library == "" {
		return fail("library is required: the directory holding one <role>.md per agent role")
	}
	lib := raw.Library
	if !filepath.IsAbs(lib) {
		lib = filepath.Join(basedir, lib)
	}
	if cfg.Library, err = filepath.Abs(lib); err != nil {
		return fail("library: %v", err)
	}
	if st, err := os.Stat(cfg.Library); err != nil || !st.IsDir() {
		return fail("library: %s is not a directory", cfg.Library)
	}
	if raw.Skills != "" {
		skills := raw.Skills
		if !filepath.IsAbs(skills) {
			skills = filepath.Join(basedir, skills)
		}
		if cfg.Skills, err = filepath.Abs(skills); err != nil {
			return fail("skills: %v", err)
		}
		if st, err := os.Stat(cfg.Skills); err != nil || !st.IsDir() {
			return fail("skills: %s is not a directory", cfg.Skills)
		}
	}
	if cfg.RootRole == "" {
		cfg.RootRole = DefaultSwarmRootRole
	}
	if len(cfg.Tiers) == 0 {
		return fail("tiers is required: at least one tier with a provider and a model")
	}
	for name, tier := range cfg.Tiers {
		if tier.Provider == "" {
			tier.Provider = DefaultProvider
		}
		switch tier.Provider {
		case "pi", "claude-code", "opencode":
		default:
			return fail("tiers.%s: unknown provider %q (pi, claude-code, opencode)", name, tier.Provider)
		}
		var rawExt any
		if tier.Extensions != nil {
			items := make([]any, len(tier.Extensions))
			for i, e := range tier.Extensions {
				items[i] = e
			}
			rawExt = items
		}
		ext, err := resolveExtensions(rawExt, tier.Provider, basedir)
		if err != nil {
			return fail("tiers.%s: %v", name, err)
		}
		tier.Extensions = ext
		cfg.Tiers[name] = tier
	}

	l := &cfg.Limits
	for _, f := range []struct {
		name string
		src  *int
		dst  *int
		min  int
	}{
		{"concurrency", raw.Limits.Concurrency, &l.Concurrency, 1},
		{"max_tasks", raw.Limits.MaxTasks, &l.MaxTasks, 1},
		{"max_depth", raw.Limits.MaxDepth, &l.MaxDepth, 0},
		{"max_turns_per_task", raw.Limits.MaxTurnsPerTask, &l.MaxTurnsPerTask, 1},
	} {
		if f.src == nil {
			continue
		}
		if *f.src < f.min {
			return fail("limits.%s must be at least %d", f.name, f.min)
		}
		*f.dst = *f.src
	}
	if v := raw.Limits.MaxUSD; v != nil {
		if *v < 0 {
			return fail("limits.max_usd must not be negative (0 means no cost ceiling)")
		}
		l.MaxUSD = *v
	}
	if v := raw.Limits.Reserve; v != nil {
		if *v < 0 || *v >= 1 {
			return fail("limits.reserve must be a fraction in [0, 1)")
		}
		l.Reserve = *v
	}
	for _, f := range []struct {
		name string
		src  string
		dst  *time.Duration
	}{{"wall", raw.Limits.Wall, &l.Wall}, {"turn_timeout", raw.Limits.TurnTimeout, &l.TurnTimeout}} {
		if f.src == "" {
			continue
		}
		d, err := time.ParseDuration(f.src)
		if err != nil || d < 0 {
			return fail("limits.%s: %q is not a duration such as 90m or 2h", f.name, f.src)
		}
		*f.dst = d
	}

	if raw.PlanApproval != nil {
		cfg.PlanApproval = *raw.PlanApproval
	}
	switch strings.ToLower(raw.Memory.Summary) {
	case "", "on", "true":
		cfg.MemorySummary = true
	case "off", "false":
	default:
		return fail("memory.summary must be on or off, got %q", raw.Memory.Summary)
	}
	sb, err := parseSandbox(&raw.Sandbox, basedir)
	if err != nil {
		return fail("%v", err)
	}
	cfg.Sandbox = sb
	switch cfg.Workspace {
	case "":
		cfg.Workspace = WorkspaceGit
	case WorkspaceGit, WorkspaceShared:
	default:
		return fail("workspace must be %q or %q", WorkspaceGit, WorkspaceShared)
	}
	if tg := cfg.Gateways.Telegram; tg != nil {
		if err := requireEnvRef("gateways.telegram.token_env", tg.TokenEnv); err != nil {
			return fail("%v", err)
		}
		if tg.RecipientEnv != "" {
			if err := requireEnvRef("gateways.telegram.recipient_env", tg.RecipientEnv); err != nil {
				return fail("%v", err)
			}
		}
	}
	seenNotify := map[string]bool{}
	for _, kind := range raw.Notify.On {
		known := false
		for _, k := range NotifyKinds {
			known = known || k == kind
		}
		switch {
		case !known:
			return fail("notify.on: unknown value %q (one of: %s)", kind, strings.Join(NotifyKinds, ", "))
		case seenNotify[kind]:
			return fail("notify.on: %q is listed twice", kind)
		}
		seenNotify[kind] = true
		cfg.Notify = append(cfg.Notify, kind)
	}
	if len(cfg.Notify) > 0 && cfg.Gateways.Telegram == nil {
		return fail("notify.on is set but no gateway is configured to send through (gateways.telegram)")
	}
	for kind, p := range cfg.RiskPolicy {
		if p.Risk != "risky" && p.Risk != "safe" {
			return fail("risk_policy.%s.risk must be \"risky\" or \"safe\", got %q", kind, p.Risk)
		}
	}
	return cfg, nil
}

// parseSandbox reads `sandbox:`: absent or `on` = on with no extras, `off` = off, or a
// mapping {read, write, env} = on with those extras. Relative paths are relative to
// swarm.yaml; `~/` is the home directory.
func parseSandbox(n *yaml.Node, basedir string) (SwarmSandbox, error) {
	sb := SwarmSandbox{Enabled: true}
	switch n.Kind {
	case 0:
		return sb, nil
	case yaml.ScalarNode:
		switch strings.ToLower(n.Value) {
		case "on", "true":
			return sb, nil
		case "off", "false":
			return SwarmSandbox{}, nil
		}
		return sb, fmt.Errorf("sandbox must be on, off, or a mapping {read, write, env}; got %q", n.Value)
	case yaml.MappingNode:
		var m struct {
			Read  []string `yaml:"read"`
			Write []string `yaml:"write"`
			Env   []string `yaml:"env"`
		}
		var buf bytes.Buffer
		enc := yaml.NewEncoder(&buf)
		if err := enc.Encode(n); err != nil {
			return sb, err
		}
		dec := yaml.NewDecoder(&buf)
		dec.KnownFields(true)
		if err := dec.Decode(&m); err != nil {
			return sb, fmt.Errorf("sandbox: %w", err)
		}
		home, _ := os.UserHomeDir()
		abs := func(list []string, what string) ([]string, error) {
			var out []string
			for _, p := range list {
				switch {
				case p == "~" || strings.HasPrefix(p, "~/"):
					p = filepath.Join(home, strings.TrimPrefix(p, "~"))
				case !filepath.IsAbs(p):
					p = filepath.Join(basedir, p)
				}
				p = filepath.Clean(p)
				if p == "/" || p == home {
					return nil, fmt.Errorf("sandbox.%s: %q would expose everything; name the directories the agents need", what, p)
				}
				out = append(out, p)
			}
			return out, nil
		}
		var err error
		if sb.Read, err = abs(m.Read, "read"); err != nil {
			return sb, err
		}
		if sb.Write, err = abs(m.Write, "write"); err != nil {
			return sb, err
		}
		for _, e := range m.Env {
			if e == "" || strings.ContainsAny(e, "= ") {
				return sb, fmt.Errorf("sandbox.env: %q is not a variable name", e)
			}
		}
		sb.Env = m.Env
		return sb, nil
	}
	return sb, fmt.Errorf("sandbox must be on, off, or a mapping {read, write, env}")
}
