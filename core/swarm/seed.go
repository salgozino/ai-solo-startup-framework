package swarm

import (
	"fmt"
	"regexp"
	"strings"
)

// Seed is where a swarm's workspace started: a copy of an existing repository at a commit.
// A swarm without one starts in an empty repository.
type Seed struct {
	Repo   string `json:"repo"`   // absolute top level of the source repository
	Ref    string `json:"ref"`    // what the human asked for (HEAD, a branch, a tag, a sha)
	Commit string `json:"commit"` // what Ref resolved to
	// Dirty reports that the source had uncommitted changes, which the swarm does not see.
	Dirty bool `json:"dirty,omitempty"`
	// Base, when set, makes the run a review of a change: what the human asked to compare
	// against, and BaseCommit, the merge base of Base and Commit (an ancestor of Commit).
	Base       string `json:"base,omitempty"`
	BaseCommit string `json:"base_commit,omitempty"`
}

var branchRe = regexp.MustCompile(`^(feat|fix)/[a-z0-9][a-z0-9-]{1,48}$`)

// ValidBranch reports whether name may be a delivery branch: feat/<slug> or fix/<slug>,
// the slug made of lowercase letters, digits and hyphens.
func ValidBranch(name string) bool { return branchRe.MatchString(name) }

// BranchRule is ValidBranch in words, for error messages and prompts.
const BranchRule = "feat/<slug> for a new feature or fix/<slug> for a fix; the slug is 2-49 lowercase letters, digits and hyphens, starting with a letter or digit"

// takeBranch records the root's proposed delivery branch and returns a note for the tool
// result. A proposal from another task, without a seed, or while the human fixed the
// branch, is ignored; so is an invalid name (the plan itself still goes ahead). Callers
// hold k.mu, after the plan's tasks were created.
func (k *Kernel) takeBranch(t *Task, branch string) string {
	branch = strings.TrimSpace(branch)
	switch {
	case branch == "" || t.Parent != "" || k.st.Seed == nil:
		return ""
	case k.st.BranchFixed != "":
		return fmt.Sprintf(" Branch %q ignored: the delivery branch is fixed by the human (%s).", branch, k.st.BranchFixed)
	case !ValidBranch(branch):
		return fmt.Sprintf(" Branch %q ignored: use %s.", branch, BranchRule)
	}
	k.emit(EvBranchProposed, t, Data{Branch: branch})
	return fmt.Sprintf(" The result will be delivered on branch %s.", branch)
}

// seedRules are the prompt lines of a seeded swarm: for every work turn (and the change
// under review when the seed has a base), for every planning turn the changed files, and for the
// root's planning turn the tree and the branch to name.
func (k *Kernel) seedRules(b *strings.Builder, t *Task, planning bool) {
	s := k.st.Seed
	if s == nil {
		return
	}
	short := s.Commit
	if len(short) > 12 {
		short = short[:12]
	}
	fmt.Fprintf(b, "- The workspace is a copy of the repository %s at %s (commit %s). Work only inside your workspace: never read or change the original repository or anything else outside it.\n", s.Repo, s.Ref, short)
	if s.BaseCommit != "" {
		fmt.Fprintf(b, "- The subject is a change: the changes on %s since it diverged from %s. See it with `git diff %s %s` and `git log %s..%s` (full shas: your workspace's HEAD moves as tasks commit). Judge that change, not the whole repository, unless your brief says otherwise.\n",
			s.Ref, s.Base, s.BaseCommit, s.Commit, s.BaseCommit, s.Commit)
	}
	if planning && len(k.cfg.SeedChanged) > 0 {
		defer func() {
			fmt.Fprintf(b, "\n## Files changed since %s (%d", s.Base, k.cfg.SeedChangedCount)
			if k.cfg.SeedChangedCount > len(k.cfg.SeedChanged) {
				fmt.Fprintf(b, ", the first %d shown", len(k.cfg.SeedChanged))
			}
			b.WriteString(")\n" + strings.Join(k.cfg.SeedChanged, "\n") + "\n")
		}()
	}
	if !planning || t.Parent != "" {
		return
	}
	if s.BaseCommit != "" {
		b.WriteString("- The workspace already holds that repository's code: read the changed files before planning.\n")
	} else {
		b.WriteString("- The workspace already holds that repository's code: read the relevant files before planning, and plan changes to the existing code, not a rewrite from scratch.\n")
	}
	if k.st.BranchFixed != "" {
		fmt.Fprintf(b, "- The result is delivered on branch %s, fixed by the human: do not set create_tasks' branch.\n", k.st.BranchFixed)
	} else {
		fmt.Fprintf(b, "- Name the git branch the result is delivered on with create_tasks' branch field: %s.\n", BranchRule)
	}
	if len(k.cfg.SeedFiles) > 0 {
		fmt.Fprintf(b, "\n## Files in the repository (%d", k.cfg.SeedFileCount)
		if k.cfg.SeedFileCount > len(k.cfg.SeedFiles) {
			fmt.Fprintf(b, ", the first %d shown", len(k.cfg.SeedFiles))
		}
		b.WriteString(")\n" + strings.Join(k.cfg.SeedFiles, "\n") + "\n")
	}
}
