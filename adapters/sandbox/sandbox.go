// Package sandbox confines a swarm agent's CLI to its own folder with bubblewrap (bwrap).
//
// Mount order matters: the fake home and /tmp come first, then whatever lives below them.
//
// Inside, nothing exists that was not mounted: the system (read-only), the CLI's own
// installation (read-only), the turn's work directory (writable, or read-only for roles that
// do not write), a private /tmp, and a fake HOME mounted over the real home directory, which
// hides it. The process tree gets its own pid namespace and dies with the framework. The
// environment is reduced to an allowlist. The network is not touched.
package sandbox

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/salgozino/ai-solo-startup-framework/core/port"
)

// Bwrap is the run-wide part of the sandbox.
type Bwrap struct {
	Bin string // path to bwrap
	// Home is the real home directory; FakeHome, a directory of the run, is mounted over it.
	Home, FakeHome string
	// NewSession adds --new-session (see NewSessionNeeded).
	NewSession bool
	// ReadOnly and ReadWrite are extra paths every turn sees (swarm.yaml sandbox.read/write,
	// the run's prompts, the run's memory). Missing paths are skipped.
	ReadOnly, ReadWrite []string
	// Env names the environment variables passed in addition to the built-in allowlist.
	Env []string
}

// Turn is what one turn sees beyond the run-wide part.
type Turn struct {
	Work         string // the task's directory: its cwd
	WorkReadOnly bool   // roles that do not write (delegators, reviewers)
	Tmp          string // mounted as /tmp and at its own path; adapters write their files here
	// ReadOnly and ReadWrite are extra paths for this turn (the role's prompt and MCP
	// commands, the provider's private config directory).
	ReadOnly, ReadWrite []string
	Env                 []string // extra variable names to pass
	Set                 []string // KEY=VALUE always set (e.g. the provider's config directory)
}

// Find returns the bwrap binary.
func Find() (string, error) {
	p, err := exec.LookPath("bwrap")
	if err != nil {
		return "", errors.New("bubblewrap (bwrap) is not installed: install it (apt install bubblewrap), or set `sandbox: off` in swarm.yaml to run agents unconfined")
	}
	return p, nil
}

// NewSessionNeeded reports whether the kernel still lets a process inject input into its
// controlling terminal (TIOCSTI). Only then is --new-session worth its cost: it keeps a
// SIGINT sent to the CLI's process group from reaching the CLI.
func NewSessionNeeded() bool {
	b, err := os.ReadFile("/proc/sys/dev/tty/legacy_tiocsti")
	return err != nil || strings.TrimSpace(string(b)) != "0"
}

// Probe runs a trivial command in a sandbox built like a turn's, so a host that cannot run
// bubblewrap (missing user namespaces, an AppArmor restriction) fails before any agent does.
func (b *Bwrap) Probe() error {
	tmp, err := os.MkdirTemp("", "asf-sandbox-probe-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	work := filepath.Join(tmp, "work")
	os.MkdirAll(work, 0o700)
	cmd := exec.Command("/bin/sh", "-c", "echo probe > probe && cat probe")
	cmd.Dir = work
	if err := b.For(Turn{Work: work, Tmp: tmp}).Wrap(cmd); err != nil {
		return err
	}
	out, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "probe" {
		return fmt.Errorf("bubblewrap cannot run here (%v): %s\nOn Ubuntu, unprivileged user namespaces may be restricted by AppArmor; or set `sandbox: off` in swarm.yaml to run agents unconfined", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// For returns the sandbox of one turn.
func (b *Bwrap) For(t Turn) port.Sandbox { return &turn{b: b, t: t} }

type turn struct {
	b *Bwrap
	t Turn
}

func (s *turn) TempDir() string { return s.t.Tmp }

// Wrap implements port.Sandbox.
func (s *turn) Wrap(cmd *exec.Cmd) error {
	if cmd.Process != nil {
		return errors.New("sandbox: the command already started")
	}
	dir := cmd.Dir
	if dir == "" {
		dir = s.t.Work
	}
	args := s.args(cmd.Path, cmd.Args[1:], dir)
	env := cmd.Env
	if env == nil {
		env = os.Environ()
	}
	cmd.Env = s.env(env)
	cmd.Path = s.b.Bin
	cmd.Args = append([]string{s.b.Bin}, args...)
	return nil
}

// args is bwrap's argv (without the program name) for running path with argv in dir.
func (s *turn) args(path string, argv []string, dir string) []string {
	b, t := s.b, s.t
	a := []string{"--die-with-parent", "--unshare-pid", "--unshare-ipc", "--unshare-uts", "--unshare-cgroup-try"}
	if b.NewSession {
		a = append(a, "--new-session")
	}
	a = append(a, "--ro-bind", "/usr", "/usr")
	for _, d := range []string{"/bin", "/sbin", "/lib", "/lib64", "/lib32", "/libx32"} {
		if target, err := os.Readlink(d); err == nil {
			a = append(a, "--symlink", target, d) // merged-/usr systems
		} else if fi, err := os.Stat(d); err == nil && fi.IsDir() {
			a = append(a, "--ro-bind", d, d)
		}
	}
	a = append(a, "--ro-bind", "/etc", "/etc",
		"--ro-bind-try", "/run/systemd/resolve", "/run/systemd/resolve", // /etc/resolv.conf points here
		"--dev", "/dev", "--proc", "/proc")
	// The fake home first: everything below the home directory is mounted on top of it.
	if b.Home != "" && b.FakeHome != "" {
		a = append(a, "--bind", b.FakeHome, b.Home)
	}
	// /tmp before anything that may live below it.
	if t.Tmp != "" {
		a = append(a, "--bind", t.Tmp, "/tmp")
	} else {
		a = append(a, "--tmpfs", "/tmp")
	}
	for _, m := range binaryMounts(path) {
		a = append(a, "--ro-bind", m[0], m[1])
	}
	for _, p := range append(append([]string{}, b.ReadOnly...), t.ReadOnly...) {
		a = append(a, "--ro-bind-try", p, p)
	}
	if t.WorkReadOnly {
		a = append(a, "--ro-bind", t.Work, t.Work)
	} else {
		a = append(a, "--bind", t.Work, t.Work)
	}
	if t.Tmp != "" {
		a = append(a, "--bind", t.Tmp, t.Tmp) // the adapters' files keep their host paths
	}
	for _, p := range append(append([]string{}, b.ReadWrite...), t.ReadWrite...) {
		a = append(a, "--bind-try", p, p)
	}
	a = append(a, "--chdir", dir, "--")
	return append(append(a, path), argv...)
}

// binaryMounts are the read-only mounts that make the program at path runnable: nothing for
// a system binary, the whole Volta home for a Volta shim (pi, node), else the resolved file
// at its own path and at the path it was called by.
func binaryMounts(path string) [][2]string {
	for _, sys := range []string{"/usr/", "/bin/", "/sbin/", "/lib"} {
		if strings.HasPrefix(path, sys) {
			return nil
		}
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil
	}
	if i := strings.Index(real, "/.volta/"); i >= 0 {
		root := real[:i+len("/.volta")]
		return [][2]string{{root, root}}
	}
	if real == path {
		return [][2]string{{real, real}}
	}
	return [][2]string{{real, real}, {real, path}}
}

// allowedEnv are the variables every turn keeps; prefixes end in "_".
var allowedEnv = []string{"PATH", "USER", "LOGNAME", "LANG", "LANGUAGE", "TERM", "TZ", "COLORTERM", "NO_COLOR", "LC_", "ASF_", "FAKECLAUDE_", "FAKEPI_"}

func (s *turn) env(in []string) []string {
	extra := append(append([]string{}, s.b.Env...), s.t.Env...)
	keep := func(name string) bool {
		for _, a := range append(allowedEnv, extra...) {
			if name == a || (strings.HasSuffix(a, "_") && strings.HasPrefix(name, a)) {
				return true
			}
		}
		return false
	}
	var out []string
	for _, kv := range in {
		name, _, _ := strings.Cut(kv, "=")
		if keep(name) {
			out = append(out, kv)
		}
	}
	if s.b.Home != "" {
		out = append(out, "HOME="+s.b.Home)
	}
	out = append(out, "TMPDIR=/tmp")
	return append(out, s.t.Set...)
}
