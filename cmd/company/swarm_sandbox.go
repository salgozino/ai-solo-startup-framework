package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/salgozino/ai-solo-startup-framework/adapters/sandbox"
	"github.com/salgozino/ai-solo-startup-framework/config"
	"github.com/salgozino/ai-solo-startup-framework/core/port"
	"github.com/salgozino/ai-solo-startup-framework/core/swarm"
)

// turnSandboxer confines every provider turn of a run to its own folder (see
// adapters/sandbox and odd/tasks/swarm-sandbox.md).
type turnSandboxer struct {
	b      *sandbox.Bwrap
	runDir string
	roles  map[string]*roleSandbox
	log    io.Writer // credential sync problems go to framework.log
}

type roleSandbox struct {
	readOnly bool     // delegators and reviewers do not write
	extraRO  []string // the role's MCP server commands, pi extensions, skills
	env      []string // the role's env: frontmatter
	pc       *sandbox.ProviderConfig
}

// buildSandbox prepares the run's sandbox and proves it works (fail closed): a missing or
// broken bubblewrap stops the swarm before any agent runs.
func buildSandbox(cfg *config.SwarmConfig, lib map[string]*swarm.Role, runDir string, log io.Writer) (*turnSandboxer, error) {
	bin, err := sandbox.Find()
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("sandbox: %w", err)
	}
	fakeHome := filepath.Join(runDir, "sandbox", "home")
	if err := os.MkdirAll(fakeHome, 0o700); err != nil {
		return nil, err
	}
	ro := append([]string{filepath.Join(runDir, "prompts")}, cfg.Sandbox.Read...)
	if cfg.Workspace == config.WorkspaceGit {
		// a task's worktree points into the repository's .git: git status/log/diff need it
		ro = append(ro, filepath.Join(runDir, "workspace", "repo", ".git"))
	}
	rw := append([]string{}, cfg.Sandbox.Write...)
	if cfg.Engram {
		rw = append(rw, filepath.Join(runDir, "engram"))
	}
	b := &sandbox.Bwrap{Bin: bin, Home: home, FakeHome: fakeHome, NewSession: sandbox.NewSessionNeeded(),
		ReadOnly: ro, ReadWrite: rw, Env: cfg.Sandbox.Env}
	if err := b.Probe(); err != nil {
		return nil, err
	}
	env := map[string]string{"PI_CODING_AGENT_DIR": os.Getenv("PI_CODING_AGENT_DIR"), "CLAUDE_CONFIG_DIR": os.Getenv("CLAUDE_CONFIG_DIR")}
	configs := map[string]*sandbox.ProviderConfig{}
	s := &turnSandboxer{b: b, runDir: runDir, roles: map[string]*roleSandbox{}, log: log}
	for _, role := range lib {
		tier := cfg.Tiers[role.Tier]
		provider := tier.Provider
		if provider == "" {
			provider = "pi"
		}
		pc := configs[provider]
		if pc == nil {
			if pc, err = sandbox.NewProviderConfig(provider, runDir, home, env); err != nil {
				return nil, fmt.Errorf("sandbox: role %s: %w; or set `sandbox: off` in swarm.yaml", role.Name, err)
			}
			configs[provider] = pc
		}
		rs := &roleSandbox{readOnly: role.CanDelegate || role.Reviewer, env: role.Env, pc: pc}
		for _, srv := range role.MCPServers {
			if p := resolveBinary(srv.Command); p != "" {
				rs.extraRO = append(rs.extraRO, p)
			}
		}
		for _, sk := range role.Skills {
			rs.extraRO = append(rs.extraRO, sk.Dir) // only the role that declares it sees it
		}
		for _, ext := range tier.Extensions {
			if !strings.HasPrefix(ext, "builtin:") {
				rs.extraRO = append(rs.extraRO, ext)
			}
		}
		if cfg.Engram && provider == "pi" {
			if p := resolveBinary("engram"); p != "" {
				rs.extraRO = append(rs.extraRO, p)
			}
		}
		s.roles[role.Name] = rs
	}
	return s, nil
}

// resolveBinary is the absolute path of a command outside the system directories, or "".
func resolveBinary(cmd string) string {
	p, err := exec.LookPath(cmd)
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(p); err == nil {
		p = real
	}
	for _, sys := range []string{"/usr/", "/bin/", "/sbin/", "/lib"} {
		if strings.HasPrefix(p, sys) {
			return ""
		}
	}
	return p
}

// enter returns ctx with the turn's sandbox, and the function to call when the turn ends.
func (s *turnSandboxer) enter(ctx context.Context, spec swarm.TurnSpec) (context.Context, func(), error) {
	rs := s.roles[spec.Role]
	if rs == nil {
		return ctx, func() {}, fmt.Errorf("sandbox: no sandbox for role %q", spec.Role)
	}
	tmp := filepath.Join(s.runDir, "sandbox", "tmp", spec.TaskID)
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return ctx, func() {}, err
	}
	for _, c := range rs.pc.Creds {
		if err := c.Seed(); err != nil {
			fmt.Fprintf(s.log, "sandbox: %s: copy the credential in: %v\n", spec.TaskID, err)
		}
	}
	work := spec.Dir
	if work == "" {
		work = filepath.Join(s.runDir, "workspace")
	}
	t := sandbox.Turn{Work: work, WorkReadOnly: rs.readOnly, Tmp: tmp, ReadOnly: rs.extraRO,
		ReadWrite: []string{rs.pc.Dir}, Env: rs.env, Set: rs.pc.Env}
	done := func() {
		for _, c := range rs.pc.Creds {
			if err := c.SyncBack(); err != nil {
				fmt.Fprintf(s.log, "sandbox: %s: copy the credential back: %v\n", spec.TaskID, err)
			}
		}
	}
	return port.WithSandbox(ctx, s.b.For(t)), done, nil
}
