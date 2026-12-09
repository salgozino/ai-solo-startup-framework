package gitworkspace

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/salgozino/ai-solo-startup-framework/core/swarm"
)

// gitIn runs git in dir with the same fixed settings as the workspace's own commands.
func gitIn(dir string, args ...string) (string, error) {
	return (&Workspace{}).git(dir, args...)
}

// InspectSource resolves a source repository for seeding: its top level, the commit ref
// points to (HEAD when empty) and whether it has uncommitted changes. It changes nothing.
func InspectSource(source, ref string) (swarm.Seed, error) {
	if _, err := exec.LookPath("git"); err != nil {
		return swarm.Seed{}, errors.New("--repo needs git, which is not installed")
	}
	abs, err := filepath.Abs(source)
	if err != nil {
		return swarm.Seed{}, err
	}
	top, err := gitIn(abs, "rev-parse", "--show-toplevel")
	if err != nil {
		return swarm.Seed{}, fmt.Errorf("--repo %s is not inside a git repository", source)
	}
	top = strings.TrimSpace(top)
	if ref == "" {
		ref = "HEAD"
	}
	commit, err := gitIn(top, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil {
		return swarm.Seed{}, fmt.Errorf("--ref %q is not a commit in %s", ref, top)
	}
	status, err := gitIn(top, "status", "--porcelain")
	if err != nil {
		return swarm.Seed{}, err
	}
	return swarm.Seed{Repo: top, Ref: ref, Commit: strings.TrimSpace(commit), Dirty: strings.TrimSpace(status) != ""}, nil
}

// ResolveBase makes seed a review of a change: base is resolved in the source repository to
// its merge base with the seeded commit, the commit `git diff base...ref` compares against.
// It fails when base is not a commit, shares no history with the seeded commit, or leaves
// nothing to review.
func ResolveBase(seed swarm.Seed, base string) (swarm.Seed, error) {
	if _, err := gitIn(seed.Repo, "rev-parse", "--verify", "--quiet", base+"^{commit}"); err != nil {
		return seed, fmt.Errorf("--base %q is not a commit in %s", base, seed.Repo)
	}
	mb, err := gitIn(seed.Repo, "merge-base", base, seed.Commit)
	if err != nil {
		return seed, fmt.Errorf("--base %q has no common history with %s", base, seed.Ref)
	}
	mb = strings.TrimSpace(mb)
	if mb == seed.Commit {
		return seed, fmt.Errorf("--base %q: no changes to review, %s is already in it", base, seed.Ref)
	}
	seed.Base, seed.BaseCommit = base, mb
	return seed, nil
}

// Seeded opens the workspace at root. On first use the repository is a local clone of
// seed.Repo, on branch main at seed.Commit, with no remote (no agent can push into the
// source) and the build-leftover ignores in .git/info/exclude rather than in a commit, so
// main carries only the agents' work. An existing workspace is reopened as it is.
func Seeded(root string, seed swarm.Seed) (*Workspace, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	w := &Workspace{root: root}
	repo := w.repo()
	if _, err := os.Stat(filepath.Join(repo, ".git")); err == nil {
		return w, nil
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, fmt.Errorf("gitworkspace: %w", err)
	}
	if _, err := w.git(root, "clone", "-q", "--local", "--no-checkout", seed.Repo, repo); err != nil {
		os.RemoveAll(repo)
		return nil, err
	}
	steps := [][]string{
		{"checkout", "-q", "-B", "main", seed.Commit},
		{"remote", "remove", "origin"},
	}
	for _, s := range steps {
		if _, err := w.git(repo, s...); err != nil {
			os.RemoveAll(repo)
			return nil, err
		}
	}
	// the source's other branches came along as remote-tracking refs: drop them with the remote
	exclude := filepath.Join(repo, ".git", "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(exclude), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(exclude, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if _, err := f.WriteString("\n" + defaultIgnore); err != nil {
		return nil, err
	}
	return w, nil
}

// Files lists the files tracked on main, at most limit of them, and how many there are.
func (w *Workspace) Files(limit int) ([]string, int, error) {
	out, err := w.git(w.repo(), "ls-files")
	if err != nil {
		return nil, 0, err
	}
	all := strings.Split(strings.TrimSpace(out), "\n")
	if len(all) == 1 && all[0] == "" {
		return nil, 0, nil
	}
	if len(all) > limit {
		return all[:limit], len(all), nil
	}
	return all, len(all), nil
}

// Changed lists the files changed from base to commit as "<status> <path>" (git's
// name-status letters), at most limit of them, and how many there are.
func (w *Workspace) Changed(base, commit string, limit int) ([]string, int, error) {
	out, err := w.git(w.repo(), "diff", "--name-status", "--no-renames", base, commit)
	if err != nil {
		return nil, 0, err
	}
	var all []string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if status, path, ok := strings.Cut(line, "\t"); ok {
			all = append(all, status+" "+path)
		}
	}
	if len(all) > limit {
		return all[:limit], len(all), nil
	}
	return all, len(all), nil
}

// Deliver copies main into the source repository as a new local branch named branch, or
// branch-2, branch-3... when that name is taken, and returns the name used. It fetches into
// a new ref only: the source's checked-out branch, its working tree and its remotes are
// never touched, and nothing is pushed.
func (w *Workspace) Deliver(source, branch string) (string, error) {
	if !swarm.ValidBranch(branch) {
		return "", fmt.Errorf("branch %q: use %s", branch, swarm.BranchRule)
	}
	name := branch
	for n := 2; ; n++ {
		if _, err := gitIn(source, "rev-parse", "--verify", "--quiet", "refs/heads/"+name); err != nil {
			break // free
		}
		if n > 99 {
			return "", fmt.Errorf("gitworkspace: branches %s through %s-99 all exist", branch, branch)
		}
		name = branch + "-" + strconv.Itoa(n)
	}
	if _, err := gitIn(source, "fetch", "-q", "--no-tags", w.repo(), "main:refs/heads/"+name); err != nil {
		return "", err
	}
	return name, nil
}
