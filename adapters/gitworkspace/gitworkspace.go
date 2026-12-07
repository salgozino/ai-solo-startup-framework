// Package gitworkspace gives every swarm task its own git worktree and merges finished
// work into the parent task's branch, so agents working in parallel never share a
// directory.
//
// Layout under the root directory:
//
//	repo/        the swarm's repository; branch "main" is the root task's workspace
//	wt/<task>/   one worktree per work task, on branch task/<task>, created from its
//	             parent's branch when the task first runs
//
// A task therefore starts with everything its parent had at that moment, including the
// merged work of the tasks it depends on. A review task runs inside the worktree of the
// task it reviews and whatever it changes there is discarded.
package gitworkspace

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/salgozino/ai-solo-startup-framework/core/swarm"
)

// Workspace implements swarm.Workspace on a git repository.
type Workspace struct {
	mu   sync.Mutex
	root string
}

// New opens the workspace at root, creating the repository on first use.
func New(root string) (*Workspace, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	w := &Workspace{root: root}
	repo := w.repo()
	if _, err := os.Stat(filepath.Join(repo, ".git")); err == nil {
		return w, nil
	}
	if err := os.MkdirAll(repo, 0o755); err != nil {
		return nil, fmt.Errorf("gitworkspace: %w", err)
	}
	if _, err := w.git(repo, "init", "-q", "-b", "main"); err != nil {
		return nil, err
	}
	if _, err := w.git(repo, "commit", "-q", "--allow-empty", "-m", "swarm workspace"); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *Workspace) repo() string { return filepath.Join(w.root, "repo") }

// Dir returns the root task's directory: where the swarm's finished work ends up.
func (w *Workspace) Dir() string { return w.repo() }

func (w *Workspace) dir(taskID, parent string) string {
	if parent == "" {
		return w.repo()
	}
	return filepath.Join(w.root, "wt", taskID)
}

func branch(taskID string, isRoot bool) string {
	if isRoot {
		return "main"
	}
	return "task/" + taskID
}

// git runs one git command in dir with a fixed identity and no signing, hooks or prompts,
// so it behaves the same on every machine.
func (w *Workspace) git(dir string, args ...string) (string, error) {
	full := append([]string{"-C", dir, "-c", "user.name=swarm", "-c", "user.email=swarm@localhost",
		"-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null", "-c", "advice.detachedHead=false"}, args...)
	cmd := exec.Command("git", full...) //nolint:gosec // argv slice, no shell
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("gitworkspace: git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(out.String()))
	}
	return out.String(), nil
}

// Prepare implements swarm.Workspace.
func (w *Workspace) Prepare(t swarm.TaskView) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if t.Kind == swarm.KindReview {
		dir := w.dir(t.ReviewOf, "reviewed")
		if _, err := os.Stat(dir); err != nil {
			return "", fmt.Errorf("gitworkspace: the workspace of reviewed task %s does not exist: %w", t.ReviewOf, err)
		}
		return dir, nil
	}
	dir := w.dir(t.ID, t.Parent)
	if _, err := os.Stat(dir); err == nil {
		return dir, nil
	}
	parentBranch := "main"
	if _, err := os.Stat(w.dir(t.Parent, "x")); err == nil {
		parentBranch = branch(t.Parent, false)
	}
	if _, err := w.git(w.repo(), "worktree", "add", "-q", "-b", branch(t.ID, false), dir, parentBranch); err != nil {
		return "", err
	}
	return dir, nil
}

// Checkpoint implements swarm.Workspace: it commits a work task's changes and throws away
// whatever a review task changed in the directory it was reviewing.
func (w *Workspace) Checkpoint(t swarm.TaskView) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if t.Kind == swarm.KindReview {
		dir := w.dir(t.ReviewOf, "reviewed")
		if _, err := w.git(dir, "checkout", "-q", "--", "."); err != nil {
			return err
		}
		_, err := w.git(dir, "clean", "-fdq")
		return err
	}
	return w.commit(w.dir(t.ID, t.Parent), t.ID+": "+t.Title)
}

func (w *Workspace) commit(dir, message string) error {
	if _, err := os.Stat(dir); err != nil {
		return nil // the task never ran
	}
	status, err := w.git(dir, "status", "--porcelain")
	if err != nil || strings.TrimSpace(status) == "" {
		return err
	}
	if _, err := w.git(dir, "add", "-A"); err != nil {
		return err
	}
	_, err = w.git(dir, "commit", "-q", "-m", message)
	return err
}

// Integrate implements swarm.Workspace: it merges the task's branch into its parent's. A
// conflict aborts the merge, leaves the parent untouched and is returned as the error.
func (w *Workspace) Integrate(t swarm.TaskView) error {
	if t.Kind == swarm.KindReview || t.Parent == "" {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	dir := w.dir(t.ID, t.Parent)
	if _, err := os.Stat(dir); err != nil {
		return nil
	}
	if err := w.commit(dir, t.ID+": "+t.Title); err != nil {
		return err
	}
	parentDir := w.repo()
	if _, err := os.Stat(w.dir(t.Parent, "x")); err == nil {
		parentDir = w.dir(t.Parent, "x")
	}
	// The parent wrote nothing since its last turn, but be safe: a dirty tree would make
	// the merge refuse or, worse, mix its changes into the merge commit.
	if err := w.commit(parentDir, t.Parent+": checkpoint before merging "+t.ID); err != nil {
		return err
	}
	if _, err := w.git(parentDir, "merge", "-q", "--no-ff", "--no-edit", "-m", "merge "+t.ID+": "+t.Title, branch(t.ID, false)); err != nil {
		conflicted, _ := w.git(parentDir, "diff", "--name-only", "--diff-filter=U")
		w.git(parentDir, "merge", "--abort") //nolint:errcheck // best effort; the error below is what matters
		return fmt.Errorf("merge conflict with work already in the parent workspace, in: %s", strings.Join(strings.Fields(conflicted), ", "))
	}
	return nil
}
