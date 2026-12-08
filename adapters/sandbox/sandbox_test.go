package sandbox

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// working returns a Bwrap whose real home and fake home are test directories, or skips
// when bubblewrap cannot run here.
func working(t *testing.T) (*Bwrap, string) {
	t.Helper()
	bin, err := Find()
	if err != nil {
		if os.Getenv("ASF_REQUIRE_BWRAP") == "1" {
			t.Fatal("bubblewrap is not installed and ASF_REQUIRE_BWRAP=1") // CI must exercise the sandbox
		}
		t.Skip("bubblewrap is not installed")
	}
	root := testRoot(t)
	b := &Bwrap{Bin: bin, Home: filepath.Join(root, "home"), FakeHome: filepath.Join(root, "run", "sandbox", "home")}
	for _, d := range []string{b.Home, b.FakeHome} {
		os.MkdirAll(d, 0o700)
	}
	if err := b.Probe(); err != nil {
		t.Fatalf("bubblewrap is installed but does not work: %v", err) // never skip silently
	}
	return b, root
}

// testRoot is a scratch directory outside /tmp: inside the sandbox /tmp is the task's own,
// so test paths under the host's /tmp would be hidden for the wrong reason. Real run
// directories live under the user's home, like this one.
func testRoot(t *testing.T) string {
	t.Helper()
	wd, _ := os.Getwd()
	root, err := os.MkdirTemp(wd, ".sbtest-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	return root
}

// sh runs a shell script inside the turn's sandbox and returns its combined output.
func sh(t *testing.T, s *turn, script string, env ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Dir = s.t.Work
	cmd.Env = append(os.Environ(), env...)
	if err := s.Wrap(cmd); err != nil {
		t.Fatal(err)
	}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestSandbox_ATurnSeesOnlyItsFolder(t *testing.T) {
	b, root := working(t)
	run := filepath.Join(root, "run")
	work := filepath.Join(run, "workspace", "wt", "t1")
	tmp := filepath.Join(run, "sandbox", "tmp", "t1")
	for _, d := range []string{work, tmp} {
		os.MkdirAll(d, 0o700)
	}
	os.WriteFile(filepath.Join(run, "events.jsonl"), []byte("the log\n"), 0o600)
	os.WriteFile(filepath.Join(b.Home, "secret"), []byte("ssh key\n"), 0o600)
	outside := filepath.Join(root, "other-project")
	os.MkdirAll(outside, 0o700)
	os.WriteFile(filepath.Join(outside, "other-repo.txt"), []byte("x"), 0o600)
	s := b.For(Turn{Work: work, Tmp: tmp}).(*turn)

	checks := map[string]string{
		"write in the worktree":              `echo ok > out.txt && cat out.txt`,
		"write in /tmp":                      `echo t > /tmp/scratch && cat /tmp/scratch`,
		"write in HOME (the fake one)":       `echo h > "$HOME/cache" && cat "$HOME/cache"`,
		"the run's event log is hidden":      `cat ` + filepath.Join(run, "events.jsonl") + ` 2>&1; echo rc=$?`,
		"the real home's files are hidden":   `cat "$HOME/secret" 2>&1; echo rc=$?`,
		"other directories do not exist":     `ls ` + outside + ` 2>&1; echo rc=$?`,
		"system tools work":                  `git --version >/dev/null && echo git-ok`,
		"no other process is visible":        `kill -0 ` + strconv.Itoa(os.Getpid()) + ` 2>&1; echo rc=$?`,
		"tokens in the environment are gone": `echo "tok=[$SECRET_TOKEN] home=$HOME tmp=$TMPDIR"`,
	}
	want := map[string]string{
		"write in the worktree":              "ok",
		"write in /tmp":                      "t",
		"write in HOME (the fake one)":       "h",
		"the run's event log is hidden":      "rc=1",
		"the real home's files are hidden":   "rc=1",
		"other directories do not exist":     "rc=2",
		"system tools work":                  "git-ok",
		"no other process is visible":        "rc=1",
		"tokens in the environment are gone": "tok=[] home=" + b.Home + " tmp=/tmp",
	}
	for name, script := range checks {
		out, _ := sh(t, s, script, "SECRET_TOKEN=leak-me")
		if !strings.Contains(out, want[name]) {
			t.Errorf("%s: got %q, want it to contain %q", name, out, want[name])
		}
	}
	// what the turn wrote landed where it should, outside too
	if b, _ := os.ReadFile(filepath.Join(work, "out.txt")); string(b) != "ok\n" {
		t.Errorf("worktree write not on the host: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(tmp, "scratch")); string(b) != "t\n" {
		t.Errorf("/tmp write not in the task's tmp dir: %q", b)
	}
	if _, err := os.Stat(filepath.Join(b.Home, "cache")); err == nil {
		t.Errorf("a write to HOME reached the real home")
	}
	if b, _ := os.ReadFile(filepath.Join(b.FakeHome, "cache")); string(b) != "h\n" {
		t.Errorf("HOME write not in the fake home: %q", b)
	}
}

func TestSandbox_ReadOnlyWorkAndExtraMounts(t *testing.T) {
	b, root := working(t)
	work := filepath.Join(root, "run", "workspace", "repo")
	tmp := filepath.Join(root, "run", "sandbox", "tmp", "t0")
	ro := filepath.Join(root, "prompts")
	rw := filepath.Join(root, "run", "engram")
	for _, d := range []string{work, tmp, ro, rw} {
		os.MkdirAll(d, 0o700)
	}
	os.WriteFile(filepath.Join(work, "app.py"), []byte("code\n"), 0o644)
	os.WriteFile(filepath.Join(ro, "role.md"), []byte("prompt\n"), 0o644)
	s := b.For(Turn{Work: work, WorkReadOnly: true, Tmp: tmp, ReadOnly: []string{filepath.Join(ro, "role.md")}, ReadWrite: []string{rw},
		Env: []string{"ALLOWED_VAR"}, Set: []string{"PI_CODING_AGENT_DIR=" + rw}}).(*turn)
	out, _ := sh(t, s, `cat app.py; echo x > app.py 2>&1; echo rc=$?; cat `+filepath.Join(ro, "role.md")+`; echo y > `+filepath.Join(ro, "new")+` 2>&1; echo rc2=$?; echo m > `+rw+`/mem && echo mem-ok; echo "a=$ALLOWED_VAR p=$PI_CODING_AGENT_DIR"`,
		"ALLOWED_VAR=yes")
	for _, want := range []string{"code", "rc=2", "prompt", "mem-ok", "a=yes p=" + rw} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	// a file written beside a read-only mount lands in the fake home, never in the real dir
	if _, err := os.Stat(filepath.Join(ro, "new")); err == nil {
		t.Errorf("a write beside a read-only mount reached the host directory")
	}
	if b, _ := os.ReadFile(filepath.Join(work, "app.py")); string(b) != "code\n" {
		t.Errorf("the read-only work dir changed: %q", b)
	}
}

func TestArgs_Shape(t *testing.T) {
	b := &Bwrap{Bin: "/usr/bin/bwrap", Home: "/home/u", FakeHome: "/home/u/run/sandbox/home", NewSession: true,
		ReadOnly: []string{"/opt/tool"}, ReadWrite: []string{"/home/u/run/engram"}}
	s := b.For(Turn{Work: "/home/u/run/wt/t1", Tmp: "/home/u/run/sandbox/tmp/t1"}).(*turn)
	args := s.args("/usr/bin/true", []string{"x"}, "/home/u/run/wt/t1")
	joined := strings.Join(args, " ")
	for _, want := range []string{"--die-with-parent", "--unshare-pid", "--new-session", "--ro-bind /usr /usr", "--ro-bind /etc /etc",
		"--dev /dev", "--proc /proc", "--bind /home/u/run/sandbox/home /home/u", "--ro-bind-try /opt/tool /opt/tool",
		"--bind /home/u/run/wt/t1 /home/u/run/wt/t1", "--bind /home/u/run/sandbox/tmp/t1 /tmp",
		"--bind-try /home/u/run/engram /home/u/run/engram", "--chdir /home/u/run/wt/t1", "-- /usr/bin/true x"} {
		if !strings.Contains(joined, want) {
			t.Errorf("args lack %q:\n%s", want, joined)
		}
	}
	// the fake home is mounted before anything under the home directory
	if i, j := slices.Index(args, "/home/u/run/sandbox/home"), slices.Index(args, "/home/u/run/wt/t1"); i < 0 || j < i {
		t.Errorf("mount order: fake home at %d, worktree at %d", i, j)
	}
	b.NewSession = false
	if strings.Contains(strings.Join(b.For(Turn{Work: "/w", Tmp: "/t"}).(*turn).args("/bin/true", nil, "/w"), " "), "--new-session") {
		t.Errorf("--new-session without NewSession")
	}
}

func TestConfine_ThroughThePortContext(t *testing.T) {
	b, root := working(t)
	work, tmp := filepath.Join(root, "w"), filepath.Join(root, "t")
	os.MkdirAll(work, 0o700)
	os.MkdirAll(tmp, 0o700)
	s := b.For(Turn{Work: work, Tmp: tmp})
	if s.TempDir() != tmp {
		t.Errorf("TempDir = %q", s.TempDir())
	}
	_ = context.Background()
}
