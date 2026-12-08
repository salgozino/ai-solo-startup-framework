package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeSwarm(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "swarm.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const minimalSwarm = "tenant: acme\nlibrary: agents\ntiers:\n  cheap:\n    model: anthropic/claude-haiku-4-5\n"

func TestLoadSwarm_MinimalFileGetsDefaults(t *testing.T) {
	path := writeSwarm(t, minimalSwarm)
	cfg, err := LoadSwarm(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Library != filepath.Join(filepath.Dir(path), "agents") || cfg.RootRole != "coordinator" ||
		cfg.Workspace != WorkspaceGit || !cfg.PlanApproval || cfg.Engram {
		t.Errorf("defaults: %+v", cfg)
	}
	if cfg.Tiers["cheap"].Provider != "pi" {
		t.Errorf("tier provider = %q, want the default pi", cfg.Tiers["cheap"].Provider)
	}
	want := SwarmLimits{Concurrency: 4, MaxTasks: 40, MaxDepth: 3, MaxTurnsPerTask: 6, MaxUSD: 5, Reserve: 0.1,
		Wall: 2 * time.Hour, TurnTimeout: 15 * time.Minute}
	if cfg.Limits != want {
		t.Errorf("limits = %+v\nwant     %+v", cfg.Limits, want)
	}
}

func TestLoadSwarm_ExplicitValues(t *testing.T) {
	cfg, err := LoadSwarm(writeSwarm(t, minimalSwarm+`  strong:
    provider: claude-code
    model: sonnet
root_role: ceo
plan_approval: false
workspace: shared
memory:
  engram: true
limits:
  concurrency: 8
  max_depth: 0
  max_usd: 0
  reserve: 0.25
  wall: 90m
  turn_timeout: 5m
gateways:
  telegram:
    token_env: TELEGRAM_BOT_TOKEN
risk_policy:
  telegram_send:
    risk: risky
`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RootRole != "ceo" || cfg.PlanApproval || cfg.Workspace != WorkspaceShared || !cfg.Engram ||
		cfg.Tiers["strong"].Provider != "claude-code" || cfg.RiskPolicy["telegram_send"].Risk != "risky" {
		t.Errorf("cfg = %+v", cfg)
	}
	l := cfg.Limits
	if l.Concurrency != 8 || l.MaxDepth != 0 || l.MaxUSD != 0 || l.Reserve != 0.25 || l.Wall != 90*time.Minute ||
		l.TurnTimeout != 5*time.Minute || l.MaxTasks != 40 {
		t.Errorf("limits = %+v", l)
	}
}

func TestLoadSwarm_Rejections(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"unknown key":      {minimalSwarm + "agents: []\n", "field agents not found"},
		"no tenant":        {"library: agents\ntiers:\n  c:\n    model: m\n", "tenant must not be empty"},
		"no library":       {"tenant: a\ntiers:\n  c:\n    model: m\n", "library is required"},
		"library missing":  {"tenant: a\nlibrary: nope\ntiers:\n  c:\n    model: m\n", "is not a directory"},
		"no tiers":         {"tenant: a\nlibrary: agents\n", "tiers is required"},
		"unknown provider": {"tenant: a\nlibrary: agents\ntiers:\n  c:\n    provider: gpt\n", "unknown provider"},
		"ext on claude":    {"tenant: a\nlibrary: agents\ntiers:\n  c:\n    provider: claude-code\n    extensions: [builtin:mcp]\n", "only supported for provider"},
		"zero concurrency": {minimalSwarm + "limits:\n  concurrency: 0\n", "limits.concurrency must be at least 1"},
		"reserve of one":   {minimalSwarm + "limits:\n  reserve: 1\n", "limits.reserve"},
		"negative cost":    {minimalSwarm + "limits:\n  max_usd: -1\n", "limits.max_usd"},
		"bad duration":     {minimalSwarm + "limits:\n  wall: soon\n", "is not a duration"},
		"bad workspace":    {minimalSwarm + "workspace: docker\n", "workspace must be"},
		"inline secret":    {minimalSwarm + "gateways:\n  telegram:\n    token_env: 123:abc-def\n", "inline secret"},
		"risk typo":        {minimalSwarm + "risk_policy:\n  telegram_send:\n    risk: riksy\n", "must be \"risky\" or \"safe\""},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := LoadSwarm(writeSwarm(t, tc.body)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestLoadSwarm_Notify(t *testing.T) {
	gw := "gateways:\n  telegram:\n    token_env: TELEGRAM_BOT_TOKEN\n"
	cfg, err := LoadSwarm(writeSwarm(t, minimalSwarm+gw+"notify:\n  on: [plan, approval, budget, done, failed, task_failed]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(cfg.Notify, ","); got != "plan,approval,budget,done,failed,task_failed" {
		t.Errorf("notify = %s", got)
	}
	if cfg, err := LoadSwarm(writeSwarm(t, minimalSwarm)); err != nil || cfg.Notify != nil {
		t.Errorf("no notify section: %v, %v; want none and no error", cfg.Notify, err)
	}
	for name, tc := range map[string]struct{ body, want string }{
		"unknown value": {gw + "notify:\n  on: [finished]\n", `unknown value "finished"`},
		"duplicate":     {gw + "notify:\n  on: [done, done]\n", "listed twice"},
		"no gateway":    {"notify:\n  on: [done]\n", "no gateway is configured"},
		"unknown key":   {gw + "notify:\n  when: [done]\n", "field when not found"},
	} {
		if _, err := LoadSwarm(writeSwarm(t, minimalSwarm+tc.body)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want it to contain %q", name, err, tc.want)
		}
	}
}

func TestLoadSwarm_Sandbox(t *testing.T) {
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "agents"), 0o755)
	load := func(extra string) (*SwarmConfig, error) {
		p := filepath.Join(dir, "swarm.yaml")
		os.WriteFile(p, []byte("tenant: acme\nlibrary: agents\ntiers:\n  cheap:\n    model: m\n"+extra), 0o600)
		return LoadSwarm(p)
	}
	cfg, err := load("")
	if err != nil || !cfg.Sandbox.Enabled {
		t.Fatalf("default: %+v %v", cfg.Sandbox, err)
	}
	if cfg, _ := load("sandbox: off\n"); cfg.Sandbox.Enabled {
		t.Errorf("sandbox: off left it on")
	}
	home, _ := os.UserHomeDir()
	cfg, err = load("sandbox:\n  read: [~/datasets, tools]\n  write: [/srv/out]\n  env: [OPENAI_API_KEY]\n")
	if err != nil || !cfg.Sandbox.Enabled || cfg.Sandbox.Read[0] != filepath.Join(home, "datasets") || cfg.Sandbox.Read[1] != filepath.Join(dir, "tools") ||
		cfg.Sandbox.Write[0] != "/srv/out" || cfg.Sandbox.Env[0] != "OPENAI_API_KEY" {
		t.Errorf("mapping: %+v %v", cfg.Sandbox, err)
	}
	for _, bad := range []string{"sandbox: maybe\n", "sandbox:\n  read: [/]\n", "sandbox:\n  write: [\"~\"]\n", "sandbox:\n  env: [\"A=B\"]\n", "sandbox:\n  mounts: [x]\n"} {
		if _, err := load(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestLoadSwarm_MemorySummary(t *testing.T) {
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "agents"), 0o755)
	load := func(extra string) (*SwarmConfig, error) {
		p := filepath.Join(dir, "swarm.yaml")
		os.WriteFile(p, []byte("tenant: acme\nlibrary: agents\ntiers:\n  cheap:\n    model: m\n"+extra), 0o600)
		return LoadSwarm(p)
	}
	if cfg, err := load(""); err != nil || !cfg.MemorySummary {
		t.Errorf("default: %v %v", cfg.MemorySummary, err)
	}
	if cfg, _ := load("memory:\n  engram: true\n  summary: off\n"); cfg.MemorySummary || !cfg.Engram {
		t.Errorf("summary: off -> %v (engram %v)", cfg.MemorySummary, cfg.Engram)
	}
	if _, err := load("memory:\n  summary: maybe\n"); err == nil {
		t.Errorf("memory.summary: maybe accepted")
	}
}

func TestLoadSwarm_SkillsDir(t *testing.T) {
	path := writeSwarm(t, minimalSwarm)
	cfg, err := LoadSwarm(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Skills != "" {
		t.Errorf("skills is optional, got %q", cfg.Skills)
	}
	path = writeSwarm(t, minimalSwarm+"skills: skills\n")
	if err := os.MkdirAll(filepath.Join(filepath.Dir(path), "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	if cfg, err = LoadSwarm(path); err != nil {
		t.Fatal(err)
	}
	if cfg.Skills != filepath.Join(filepath.Dir(path), "skills") {
		t.Errorf("skills = %q, want it resolved against swarm.yaml", cfg.Skills)
	}
	path = writeSwarm(t, minimalSwarm+"skills: nope\n")
	if _, err := LoadSwarm(path); err == nil || !strings.Contains(err.Error(), "skills: ") || !strings.Contains(err.Error(), "is not a directory") {
		t.Errorf("a missing skills dir: err = %v", err)
	}
}
