package swarm

import (
	"fmt"
	"strings"
)

// prompt builds the input of one turn. Callers hold k.mu.
func (k *Kernel) prompt(t *Task, resume bool) string {
	if t.Kind == KindReview {
		return ReviewPrompt(k.reviewView(t))
	}
	return WorkPrompt(k.turnView(t, resume))
}

// Turn modes of a work task.
const (
	TurnWork  = "work"  // a worker, or a delegator at the last level: does the work itself
	TurnPlan  = "plan"  // a delegator's first turn: creates the tasks of this phase
	TurnJudge = "judge" // a delegator resumed with its tasks' results
)

// TurnView is everything a work turn's prompt shows.
type TurnView struct {
	Agent, Role, Swarm, TaskID, Goal string
	// Delegated is true for every task but the root: it has a brief and owns paths.
	Delegated       bool
	Title, Brief    string
	Outputs         []string
	DepResults      []string // one line block per dependency (taskLine)
	Resume          bool
	Earlier, Latest []string // a resumed delegator's tasks (taskLine)
	Feedback        []string
	Inbox           []Msg
	Mode            string
	Turns, MaxTurns int
	Tasks, MaxTasks int
	LastLevel       bool   // a planner whose tasks are the swarm's last level
	SeedRules       string // the seeded-repository rules, already rendered
	ExtraRules      []string
	AllowedActions  []string
}

// turnView builds the view of work task t from the kernel state. Callers hold k.mu.
func (k *Kernel) turnView(t *Task, resume bool) TurnView {
	role := k.role(t)
	lim := k.st.Limits
	v := TurnView{Agent: t.Agent, Role: t.Role, Swarm: k.st.Swarm, TaskID: t.ID, Goal: k.st.Goal,
		Delegated: t.Parent != "", Title: t.Title, Brief: t.Brief, Outputs: t.Outputs, Resume: resume,
		Feedback: t.Feedback, Inbox: t.Inbox, Turns: t.Turns, MaxTurns: k.maxTurns(t), Tasks: len(k.st.Tasks),
		MaxTasks: lim.MaxTasks, LastLevel: lim.MaxDepth-t.Depth <= 1, ExtraRules: k.cfg.ExtraRules,
		AllowedActions: role.AllowedActions}
	for _, dep := range t.Deps {
		v.DepResults = append(v.DepResults, taskLine(k.st.Tasks[dep]))
	}
	if resume {
		// Every task it ever created, not only the last batch: a lead that sees only the
		// newest results forgets what is already done and staffs it again (seen in a
		// real run).
		latest := map[string]bool{}
		for _, c := range t.WaitOn {
			latest[c] = true
		}
		for _, id := range k.st.Order {
			c := k.st.Tasks[id]
			if c.Parent != t.ID || c.Kind != KindWork {
				continue
			}
			if latest[id] {
				v.Latest = append(v.Latest, taskLine(c))
			} else {
				v.Earlier = append(v.Earlier, taskLine(c))
			}
		}
	}
	delegates := role.CanDelegate && t.Depth < lim.MaxDepth
	switch {
	case delegates && resume:
		v.Mode = TurnJudge
	case delegates:
		v.Mode = TurnPlan
	default:
		v.Mode = TurnWork
	}
	var seed strings.Builder
	k.seedRules(&seed, t, delegates && !resume)
	v.SeedRules = seed.String()
	return v
}

// WorkPrompt is the input of a work turn: the task, what it depends on, and the rules of
// its mode.
func WorkPrompt(v TurnView) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You are agent %s (role %s) in swarm %s. Your task id is %s.\n", v.Agent, v.Role, v.Swarm, v.TaskID)
	fmt.Fprintf(&b, "\n## Swarm goal\n%s\n", v.Goal)
	if v.Delegated {
		fmt.Fprintf(&b, "\n## Your task: %s\n%s\n\nPaths you own (write nowhere else): %s\n", v.Title, v.Brief, strings.Join(v.Outputs, ", "))
	}
	if len(v.DepResults) > 0 {
		b.WriteString("\n## Results of the tasks yours depends on (their files are in your directory)\n")
		for _, line := range v.DepResults {
			b.WriteString(line + "\n")
		}
	}
	if v.Resume {
		if len(v.Earlier) > 0 {
			b.WriteString("\n## Tasks you delegated in earlier turns (already settled; do not redo what is done)\n" + strings.Join(v.Earlier, "\n") + "\n")
		}
		b.WriteString("\n## The tasks you delegated last have finished (their files are in your directory)\n" + strings.Join(v.Latest, "\n") + "\n")
	}
	if len(v.Feedback) > 0 {
		b.WriteString("\n## Feedback you must address\n- " + strings.Join(v.Feedback, "\n- ") + "\n")
	}
	writeMsgs(&b, v.Inbox)
	b.WriteString("\n## Rules\n")
	if v.Delegated {
		b.WriteString("- Only the paths you own are kept. Anything you create or change elsewhere is discarded when your turn ends; if you need a file you do not own, say so in your summary.\n")
	}
	b.WriteString("- The current directory is your workspace. Results travel as files: put the substance in files and pass their paths; keep summaries to 2-4 sentences.\n")
	switch v.Mode {
	case TurnJudge:
		fmt.Fprintf(&b, "- Judge the results above. Either call %s for follow-up work that is really needed, or call %s with the final summary and artifact paths. Not both in one turn.\n", ToolCreateTasks, ToolCompleteTask)
		fmt.Fprintf(&b, "- You have used %d of your %d turns, and the swarm holds %d of %d tasks.\n", v.Turns, v.MaxTurns, v.Tasks, v.MaxTasks)
	case TurnPlan:
		fmt.Fprintf(&b, "- You delegate. Call %s to see the roles, then call %s ONCE with every task of this phase: deps for ordering, outputs for the paths each task exclusively owns, review_by for a review panel on key deliverables. Your turn then ends and you are resumed with the results.\n", ToolListLibrary, ToolCreateTasks)
		b.WriteString("- Either hand a whole workstream to a lead or staff it directly yourself, never both: a lead creates its own workers.\n")
		b.WriteString("- Each brief states the objective, the exact output files, and the boundaries. Scale the plan to the goal: a small goal needs few tasks.\n")
		fmt.Fprintf(&b, "- The swarm holds %d of %d tasks.\n", v.Tasks, v.MaxTasks)
		if v.LastLevel {
			b.WriteString("- The tasks you create are the swarm's last level: staff them with worker roles only, not with leads.\n")
		}
	default:
		fmt.Fprintf(&b, "- Do the work yourself, then call %s exactly once with a short summary and the artifact paths. A turn that ends without it is discarded.\n", ToolCompleteTask)
	}
	b.WriteString(v.SeedRules)
	for _, rule := range v.ExtraRules {
		b.WriteString("- " + rule + "\n")
	}
	if len(v.AllowedActions) > 0 {
		fmt.Fprintf(&b, "- Actions you may request: %s. They are checked by the risk policy and may need the human's approval; a request is not a result.\n", strings.Join(v.AllowedActions, ", "))
	}
	return b.String()
}

func writeInbox(b *strings.Builder, t *Task) { writeMsgs(b, t.Inbox) }

func writeMsgs(b *strings.Builder, inbox []Msg) {
	if len(inbox) == 0 {
		return
	}
	b.WriteString("\n## Messages for you\n")
	for _, m := range inbox {
		fmt.Fprintf(b, "- from %s: %s\n", m.From, m.Body)
	}
}

// ReviewView is everything a review turn's prompt shows: the reviewer, the deliverable under
// review with the brief it is judged against, and the sibling tasks that own the rest of the goal.
type ReviewView struct {
	Agent, Role, Swarm, TaskID string // the reviewer's turn
	Goal                       string
	Under                      ReviewedTask
	Siblings                   []ReviewSibling
	Inbox                      []Msg
}

// ReviewedTask is the deliverable under review.
type ReviewedTask struct {
	ID, Agent, Title, Brief, Summary string
	Outputs, Artifacts               []string
	Unowned                          []string // changed outside Outputs and discarded
	Feedback                         []string // the objections of an earlier review round
}

// ReviewSibling is a work task with the same parent: it owns another part of the goal.
type ReviewSibling struct {
	ID, Who, Title string
	Outputs        []string
}

// reviewView builds the view of review task t from the kernel state. Callers hold k.mu.
func (k *Kernel) reviewView(t *Task) ReviewView {
	o := k.st.Tasks[t.ReviewOf]
	v := ReviewView{Agent: t.Agent, Role: t.Role, Swarm: k.st.Swarm, TaskID: t.ID, Goal: k.st.Goal, Inbox: t.Inbox,
		Under: ReviewedTask{ID: o.ID, Agent: o.Agent, Title: o.Title, Brief: o.Brief, Summary: o.Summary,
			Outputs: o.Outputs, Artifacts: o.Artifacts, Unowned: o.Unowned, Feedback: o.Feedback}}
	for _, id := range k.st.Order {
		s := k.st.Tasks[id]
		if s.ID == o.ID || s.Parent != o.Parent || s.Kind != KindWork {
			continue
		}
		who := s.Agent
		if who == "" {
			who = s.Role
		}
		v.Siblings = append(v.Siblings, ReviewSibling{ID: s.ID, Who: who, Title: s.Title, Outputs: s.Outputs})
	}
	return v
}

// ReviewPrompt is the input of a review turn. The deliverable is judged against the brief
// its task was given; the swarm goal is context, and the parts of it that sibling tasks
// own are named as out of scope. (Reviewers shown the goal first, with nothing else, once
// rejected a feature because a sibling task's file was not in its worktree.)
func ReviewPrompt(v ReviewView) string {
	var b strings.Builder
	o := v.Under
	fmt.Fprintf(&b, "You are agent %s (role %s) in swarm %s. Your task id is %s.\n", v.Agent, v.Role, v.Swarm, v.TaskID)
	fmt.Fprintf(&b, "\n## The swarm goal (context only: you do not judge it)\n%s\n", v.Goal)
	fmt.Fprintf(&b, "\n## Deliverable under review (task %s by %s)\nTitle: %s\n", o.ID, o.Agent, o.Title)
	fmt.Fprintf(&b, "\n## Acceptance criteria: the brief task %s was given\n%s\n\nPaths task %s owns: %s\n", o.ID, o.Brief, o.ID, strings.Join(o.Outputs, ", "))
	fmt.Fprintf(&b, "\nIts report: %s\nArtifacts: %s\n", o.Summary, strings.Join(o.Artifacts, ", "))
	if len(o.Unowned) > 0 {
		fmt.Fprintf(&b, "Discarded by the framework (changed outside the paths task %s owns, so not part of the deliverable even if its report mentions them): %s\n", o.ID, strings.Join(o.Unowned, ", "))
	}
	if len(o.Feedback) > 0 {
		b.WriteString("This is a rework. The earlier objections were:\n- " + strings.Join(o.Feedback, "\n- ") + "\n")
	}
	var others []string
	for _, s := range v.Siblings {
		others = append(others, fmt.Sprintf("- %s (%s): %s — owns %s", s.ID, s.Who, s.Title, strings.Join(s.Outputs, ", ")))
	}
	if len(others) > 0 {
		b.WriteString("\n## Other parts of the goal belong to other tasks (not part of this deliverable)\n" + strings.Join(others, "\n") + "\n")
	}
	writeMsgs(&b, v.Inbox)
	b.WriteString("\n## Rules\n- The current directory holds the deliverable. Read the artifacts; do not modify any file.\n")
	fmt.Fprintf(&b, "- Judge the deliverable against its brief only. Work and files the brief does not assign to task %s, including the other parts of the swarm goal owned by the tasks above, are out of scope: never request changes because they are missing from this directory.\n", o.ID)
	fmt.Fprintf(&b, "- Review ONLY from your angle, then call %s exactly once with verdict %q or %q and concrete comments.\n", ToolSubmitReview, VerdictApprove, VerdictChanges)
	return b.String()
}
