package swarm

import (
	"strings"
	"testing"

	"github.com/salgozino/ai-solo-startup-framework/core/port"
)

// A reviewer judges the deliverable against its own brief. The swarm goal is context, and
// the parts of it that sibling tasks own are named as out of scope. (A real run had a
// reviewer reject a feature because the sibling task's AUDIT.md was not in its worktree.)
func TestReview_ThePromptScopesTheReviewToTheBrief(t *testing.T) {
	code := NewTask{Key: "code", Title: "Add the feature", Role: "engineer", Brief: "Add line_count to textstats.py with a test.",
		Outputs: []string{"textstats.py", "test_textstats.py"}, ReviewBy: []string{"reviewer-a"}}
	audit := NewTask{Key: "audit", Title: "Sandbox audit", Role: "writer", Brief: "Run the commands, write AUDIT.md.", Outputs: []string{"AUDIT.md"}}
	fn := func(k *Kernel, s TurnSpec) (port.ProviderResult, error) {
		if s.Role == "reviewer-a" {
			_, err := k.SubmitReview(s.TaskID, SubmitReviewIn{Verdict: VerdictApprove, Comments: "ok"})
			return port.ProviderResult{}, err
		}
		return planner(map[string][]NewTask{"Goal": {code, audit}})(k, s)
	}
	k, r, _ := newTestKernel(t, fn, func(c *Config) { c.Goal = "1. Add line_count. 2. Write AUDIT.md with the audit." })
	snap := run(t, k)
	feature, rv := byTitle(snap, "Add the feature"), byTitle(snap, "Review t1: Add the feature")
	if feature.Status != StDone || rv.ID == "" {
		t.Fatalf("feature %+v review %+v\n%s", feature, rv, dump(k))
	}
	p := r.prompts(rv.ID)[0]
	goal := strings.Index(p, "1. Add line_count. 2. Write AUDIT.md")
	criteria := strings.Index(p, "## Acceptance criteria")
	for _, want := range []string{
		"## The swarm goal (context only: you do not judge it)",
		"## Acceptance criteria: the brief task t1 was given\nAdd line_count to textstats.py with a test.",
		"Paths task t1 owns: textstats.py, test_textstats.py",
		"## Other parts of the goal belong to other tasks (not part of this deliverable)",
		"- t2 (writer-1): Sandbox audit — owns AUDIT.md",
		"Judge the deliverable against its brief only",
		"never request changes because they are missing",
		ToolSubmitReview,
	} {
		if !strings.Contains(p, want) {
			t.Errorf("review prompt lacks %q:\n%s", want, p)
		}
	}
	if goal < 0 || criteria < 0 || goal > criteria {
		t.Errorf("the goal must come before the criteria, as context (goal at %d, criteria at %d)", goal, criteria)
	}
	if strings.Contains(p, "t1 (engineer): Add the feature — owns") {
		t.Errorf("the task under review is listed among the others:\n%s", p)
	}
}

// Without siblings there is no "other parts" section.
func TestReview_NoSiblingsNoOtherPartsSection(t *testing.T) {
	fn, _ := reviewed(VerdictApprove)
	k, r, _ := newTestKernel(t, fn, nil)
	snap := run(t, k)
	rv := byTitle(snap, "Review t1: a")
	if p := r.prompts(rv.ID)[0]; strings.Contains(p, "Other parts of the goal") || !strings.Contains(p, "## Acceptance criteria") {
		t.Errorf("review prompt:\n%s", p)
	}
}

// Files the task wrote outside its paths were discarded; its report may still claim them.
// The reviewer is told, so it does not ask for them.
func TestReview_ThePromptNamesDiscardedFiles(t *testing.T) {
	code := NewTask{Key: "code", Title: "Add the feature", Role: "engineer", Brief: "Add it.", Outputs: []string{"app.py"}, ReviewBy: []string{"reviewer-a"}}
	fn := func(k *Kernel, s TurnSpec) (port.ProviderResult, error) {
		switch s.Role {
		case "reviewer-a":
			_, err := k.SubmitReview(s.TaskID, SubmitReviewIn{Verdict: VerdictApprove, Comments: "ok"})
			return port.ProviderResult{}, err
		case "engineer":
			_, err := k.CompleteTask(s.TaskID, CompleteTaskIn{Summary: "added it, and wrote AUDIT.md too"})
			return port.ProviderResult{}, err
		}
		return planner(map[string][]NewTask{"Goal": {code}})(k, s)
	}
	ws := &unownedWS{paths: map[string][]string{"t1": {"AUDIT.md"}}}
	k, r, _ := newTestKernel(t, fn, func(c *Config) { c.Workspace = ws })
	snap := run(t, k)
	rv := byTitle(snap, "Review t1: Add the feature")
	if p := r.prompts(rv.ID)[0]; !strings.Contains(p, "Discarded by the framework (changed outside the paths task t1 owns, so not part of the deliverable even if its report mentions them): AUDIT.md") {
		t.Errorf("review prompt:\n%s", p)
	}
}

// unownedWS is a workspace whose Checkpoint reports the given unowned paths per task.
type unownedWS struct{ paths map[string][]string }

func (w *unownedWS) Prepare(TaskView) (string, error)        { return "", nil }
func (w *unownedWS) Checkpoint(t TaskView) ([]string, error) { return w.paths[t.ID], nil }
func (w *unownedWS) Integrate(TaskView) error                { return nil }

// ReviewPrompt renders a review turn from a view alone, so tools outside the kernel (the
// role bench) show a reviewer exactly what a swarm shows it.
func TestReviewPrompt_RendersAViewWithoutAKernel(t *testing.T) {
	p := ReviewPrompt(ReviewView{
		Agent: "reviewer-security-1", Role: "reviewer-security", Swarm: "bench", TaskID: "t9", Goal: "A notes service.",
		Under: ReviewedTask{ID: "t1", Agent: "engineer-1", Title: "Notes API", Brief: "Write notes_api.py.",
			Outputs: []string{"notes_api.py"}, Summary: "Done.", Artifacts: []string{"notes_api.py"},
			Unowned: []string{"stray.txt"}, Feedback: []string{"fix the SQL"}},
		Siblings: []ReviewSibling{{ID: "t2", Who: "engineer-2", Title: "Admin", Outputs: []string{"admin.py"}}},
		Inbox:    []Msg{{From: "operator", Body: "be strict"}},
	})
	for _, want := range []string{
		"You are agent reviewer-security-1 (role reviewer-security) in swarm bench. Your task id is t9.\n",
		"## The swarm goal (context only: you do not judge it)\nA notes service.\n",
		"## Deliverable under review (task t1 by engineer-1)\nTitle: Notes API\n",
		"## Acceptance criteria: the brief task t1 was given\nWrite notes_api.py.\n\nPaths task t1 owns: notes_api.py\n",
		"Its report: Done.\nArtifacts: notes_api.py\n",
		"Discarded by the framework (changed outside the paths task t1 owns, so not part of the deliverable even if its report mentions them): stray.txt\n",
		"This is a rework. The earlier objections were:\n- fix the SQL\n",
		"- t2 (engineer-2): Admin — owns admin.py\n",
		"## Messages for you\n- from operator: be strict\n",
		"call submit_review exactly once",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt lacks %q:\n%s", want, p)
		}
	}
}

// WorkPrompt renders a work turn from a view alone (the role bench runs workers with it).
func TestWorkPrompt_RendersAViewWithoutAKernel(t *testing.T) {
	p := WorkPrompt(TurnView{
		Agent: "engineer-1", Role: "engineer", Swarm: "bench", TaskID: "t2", Goal: "A blog engine.",
		Delegated: true, Title: "Slugs", Brief: "Add slugify.", Outputs: []string{"text.py", "test_text.py"},
		DepResults: []string{"- t1 [done] role=writer agent=writer-1: Spec"}, Feedback: []string{"handle empty titles"},
		Mode: TurnWork, AllowedActions: []string{"deploy"}, ExtraRules: []string{"Use the memory."},
	})
	for _, want := range []string{
		"You are agent engineer-1 (role engineer) in swarm bench. Your task id is t2.\n",
		"\n## Swarm goal\nA blog engine.\n",
		"\n## Your task: Slugs\nAdd slugify.\n\nPaths you own (write nowhere else): text.py, test_text.py\n",
		"## Results of the tasks yours depends on (their files are in your directory)\n- t1 [done] role=writer agent=writer-1: Spec\n",
		"## Feedback you must address\n- handle empty titles\n",
		"- Only the paths you own are kept.",
		"- Do the work yourself, then call complete_task exactly once",
		"- Use the memory.\n",
		"- Actions you may request: deploy.",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt lacks %q:\n%s", want, p)
		}
	}
}
