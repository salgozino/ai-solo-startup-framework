package swarm

import (
	"strings"
	"testing"

	"github.com/salgozino/ai-solo-startup-framework/core/port"
)

func TestValidBranch(t *testing.T) {
	for name, want := range map[string]bool{
		"feat/add-login": true, "fix/null-crash": true, "feat/a1": true,
		"feature/x": false, "feat/": false, "feat/A": false, "feat/-x": false, "chore/x": false,
		"feat/x": false, "fix/has space": false, "feat/a/b": false, "feat/" + strings.Repeat("a", 50): false,
	} {
		if ValidBranch(name) != want {
			t.Errorf("ValidBranch(%q) = %v", name, !want)
		}
	}
}

var seed = &Seed{Repo: "/src/app", Ref: "HEAD", Commit: "0123456789abcdef0123456789abcdef01234567"}

// planner plans one engineer task, naming branch, then closes.
func branchPlanner(branch string, note *string) agentFn {
	return func(k *Kernel, s TurnSpec) (port.ProviderResult, error) {
		if s.Role == "coordinator" && !strings.Contains(s.Prompt, "have finished") {
			msg, err := k.CreateTasks(s.TaskID, CreateTasksIn{Branch: branch, Tasks: []NewTask{nt("code", "engineer", "app.py")}})
			if note != nil {
				*note = msg
			}
			return port.ProviderResult{}, err
		}
		return done(k, s)
	}
}

func TestSeed_TheCoordinatorSeesTheRepoAndNamesTheBranch(t *testing.T) {
	var note string
	k, r, log := newTestKernel(t, branchPlanner("feat/add-login", &note), func(c *Config) {
		c.Seed = seed
		c.SeedFiles, c.SeedFileCount = []string{"app.py", "README.md"}, 2
	})
	snap := run(t, k)
	if snap.Seed == nil || snap.Seed.Commit != seed.Commit || snap.Branch != "feat/add-login" || snap.BranchFixed {
		t.Fatalf("snapshot seed %+v branch %q fixed %v", snap.Seed, snap.Branch, snap.BranchFixed)
	}
	if count(log, EvBranchProposed) != 1 || !strings.Contains(note, "feat/add-login") {
		t.Errorf("proposal: events %d, tool note %q", count(log, EvBranchProposed), note)
	}
	plan := r.prompts("t0")[0]
	for _, want := range []string{"copy of the repository /src/app at HEAD (commit 0123456789ab)", "app.py\n", "README.md\n",
		"plan changes to the existing code", "branch", "feat/<slug>", "never read or change the original repository"} {
		if !strings.Contains(plan, want) {
			t.Errorf("planning prompt lacks %q:\n%s", want, plan)
		}
	}
	work := r.prompts("t1")[0]
	if !strings.Contains(work, "never read or change the original repository") || strings.Contains(work, "README.md\n") {
		t.Errorf("worker prompt: the rule must be there, the file list must not:\n%s", work)
	}
}

func TestSeed_AFixedBranchWinsAndABadProposalIsIgnored(t *testing.T) {
	var note string
	k, r, log := newTestKernel(t, branchPlanner("feat/mine", &note), func(c *Config) { c.Seed, c.Branch = seed, "fix/human-choice" })
	snap := run(t, k)
	if snap.Branch != "fix/human-choice" || !snap.BranchFixed || count(log, EvBranchProposed) != 0 || !strings.Contains(note, "fixed by the human") {
		t.Errorf("fixed branch: %q fixed=%v proposals=%d note=%q", snap.Branch, snap.BranchFixed, count(log, EvBranchProposed), note)
	}
	if p := r.prompts("t0")[0]; !strings.Contains(p, "fix/human-choice") {
		t.Errorf("the prompt must name the fixed branch:\n%s", p)
	}

	k, _, log = newTestKernel(t, branchPlanner("Feature/Bad Name", &note), func(c *Config) { c.Seed = seed })
	snap = run(t, k)
	if snap.Branch != "" || count(log, EvBranchProposed) != 0 || !strings.Contains(note, "ignored") {
		t.Errorf("bad proposal: %q, proposals %d, note %q", snap.Branch, count(log, EvBranchProposed), note)
	}
}

func TestSeed_NoSeedNoRepoTalk(t *testing.T) {
	k, r, _ := newTestKernel(t, branchPlanner("", nil), nil)
	snap := run(t, k)
	if snap.Seed != nil || snap.Branch != "" {
		t.Errorf("snapshot %+v", snap)
	}
	if p := r.prompts("t0")[0]; strings.Contains(p, "original repository") || strings.Contains(p, "feat/<slug>") {
		t.Errorf("unseeded prompt talks about a repository:\n%s", p)
	}
}

func TestRecordDelivery_IsInTheLogAndTheSnapshot(t *testing.T) {
	k, _, log := newTestKernel(t, branchPlanner("feat/x1", nil), func(c *Config) { c.Seed = seed })
	run(t, k)
	k.RecordDelivery("feat/x1-2", nil)
	snap := k.Snapshot()
	if snap.Delivered != "feat/x1-2" || count(log, EvDelivered) != 1 {
		t.Errorf("delivered %q events %d", snap.Delivered, count(log, EvDelivered))
	}
	k.RecordDelivery("", errString("boom"))
	if snap := k.Snapshot(); snap.DeliveryError != "boom" || count(log, EvDeliveryFailed) != 1 {
		t.Errorf("failure: %+v", snap.DeliveryError)
	}
	// a replay rebuilds the same view
	p := NewProjection()
	evs, _ := log.Read(0)
	for _, e := range evs {
		p.Apply(e)
	}
	if ps := p.Snapshot(); ps.Seed == nil || ps.Branch != "feat/x1" || ps.Delivered != "feat/x1-2" {
		t.Errorf("projection: seed %+v branch %q delivered %q", ps.Seed, ps.Branch, ps.Delivered)
	}
}

type errString string

func (e errString) Error() string { return string(e) }

func TestSeed_ABaseMakesEveryTurnReviewTheDiffAndPlannersSeeTheChangedFiles(t *testing.T) {
	review := *seed
	review.Ref, review.Base, review.BaseCommit = "feature/x", "dev", "fedcba9876543210fedcba9876543210fedcba98"
	k, r, _ := newTestKernel(t, planner(map[string][]NewTask{
		"Goal": {nt("lead", "lead", "audit")},
		"lead": {nt("audit-1", "engineer", "audit/a1.md")},
	}), func(c *Config) {
		c.Seed = &review
		c.SeedFiles, c.SeedFileCount = []string{"app.py", "x.py", "README.md"}, 3
		c.SeedChanged, c.SeedChangedCount = []string{"M app.py", "A x.py"}, 2
	})
	snap := run(t, k)
	diff := "git diff fedcba9876543210fedcba9876543210fedcba98 0123456789abcdef0123456789abcdef01234567"
	lead, worker := byTitle(snap, "lead").ID, byTitle(snap, "audit-1").ID
	for id, p := range map[string]string{"root": r.prompts("t0")[0], "lead": r.prompts(lead)[0], "worker": r.prompts(worker)[0]} {
		if !strings.Contains(p, diff) || !strings.Contains(p, "changes on feature/x since it diverged from dev") {
			t.Errorf("%s prompt does not name the change under review:\n%s", id, p)
		}
		changed := strings.Contains(p, "## Files changed since dev (2)\nM app.py\nA x.py\n")
		if planner := id != "worker"; changed != planner {
			t.Errorf("%s prompt: changed-file list present = %v, want %v:\n%s", id, changed, planner, p)
		}
		if all := strings.Contains(p, "README.md\n"); all != (id == "root") {
			t.Errorf("%s prompt: full file list present = %v, want only for the root", id, all)
		}
	}
	if judge := r.prompts("t0")[1]; strings.Contains(judge, "## Files changed") || !strings.Contains(judge, diff) {
		t.Errorf("judge turn: the diff rule stays, the list does not:\n%s", judge)
	}
}

func TestSeed_NoBaseNoReviewTalk(t *testing.T) {
	k, r, _ := newTestKernel(t, branchPlanner("", nil), func(c *Config) { c.Seed = seed })
	run(t, k)
	if p := r.prompts("t0")[0]; strings.Contains(p, "git diff") || strings.Contains(p, "Files changed") {
		t.Errorf("a seed without base talks about a diff:\n%s", p)
	}
}
