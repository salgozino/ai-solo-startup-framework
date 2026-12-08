package swarm

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
)

// Swarm tool names: the vocabulary an agent has for talking to the kernel.
const (
	ToolListLibrary  = "list_library"
	ToolCreateTasks  = "create_tasks"
	ToolCompleteTask = "complete_task"
	ToolSubmitReview = "submit_review"
	ToolPostMessage  = "post_message"
	ToolReadBoard    = "read_board"
	ToolReadTask     = "read_task"
)

// Review verdicts.
const (
	VerdictApprove = "approve"
	VerdictChanges = "changes_requested"
)

// ToolsFor returns the swarm tools a role is ever offered. The kernel still checks every
// call against the calling task (see allowed).
func ToolsFor(r *Role) []string {
	tools := []string{ToolReadBoard, ToolReadTask, ToolPostMessage}
	switch {
	case r.Reviewer:
		return append(tools, ToolSubmitReview)
	case r.CanDelegate:
		tools = append(tools, ToolListLibrary, ToolCreateTasks)
	}
	return append(tools, ToolCompleteTask)
}

// NewTask is one task of a create_tasks call.
type NewTask struct {
	Key      string   `json:"key" jsonschema:"short local key; deps of sibling tasks refer to it"`
	Title    string   `json:"title"`
	Role     string   `json:"role" jsonschema:"a role name from list_library"`
	Brief    string   `json:"brief" jsonschema:"the objective, the exact output files, and the boundaries (what not to do)"`
	Outputs  []string `json:"outputs" jsonschema:"workspace-relative files or directories this task exclusively owns; two tasks never own overlapping paths"`
	Deps     []string `json:"deps,omitempty" jsonschema:"keys of tasks in this same call that must finish first"`
	ReviewBy []string `json:"review_by,omitempty" jsonschema:"reviewer roles that must approve the deliverable"`
}

// CreateTasksIn is the input of create_tasks.
type CreateTasksIn struct {
	Tasks []NewTask `json:"tasks"`
	// Branch is read from the root task only, in a swarm seeded from a repository.
	Branch string `json:"branch,omitempty" jsonschema:"only the coordinator, when the workspace is a copy of a repository: the git branch the result is delivered on, feat/<slug> for a new feature or fix/<slug> for a fix (slug: lowercase letters, digits, hyphens)"`
}

// CompleteTaskIn is the input of complete_task.
type CompleteTaskIn struct {
	Summary   string   `json:"summary" jsonschema:"2-4 sentences: what was done and what the reader must know"`
	Artifacts []string `json:"artifacts,omitempty" jsonschema:"workspace-relative paths of the files you produced"`
}

// SubmitReviewIn is the input of submit_review.
type SubmitReviewIn struct {
	Verdict  string `json:"verdict" jsonschema:"approve or changes_requested"`
	Comments string `json:"comments" jsonschema:"concrete findings; for changes_requested name the file and what must change"`
}

// PostMessageIn is the input of post_message.
type PostMessageIn struct {
	To   string `json:"to" jsonschema:"a task id, or 'parent', or 'coordinator'"`
	Body string `json:"body"`
}

// ReadTaskIn is the input of read_task.
type ReadTaskIn struct {
	ID string `json:"id"`
}

// caller resolves the running task behind a tool call and checks the tool is offered to
// it. Callers hold k.mu.
func (k *Kernel) caller(taskID, tool string) (*Task, error) {
	t := k.st.Tasks[taskID]
	if t == nil || t.Status != StRunning {
		return nil, errors.New("this call is not bound to a running turn")
	}
	for _, offered := range ToolsFor(k.role(t)) {
		if offered == tool {
			if tool == ToolCreateTasks && t.Depth >= k.st.Limits.MaxDepth {
				break
			}
			return t, nil
		}
	}
	k.emit(EvToolDenied, t, Data{Tool: tool})
	if tool == ToolCreateTasks {
		return nil, fmt.Errorf("%s rejected: the swarm's delegation depth limit (%d) is reached at your level. Do the work yourself and call complete_task", tool, k.st.Limits.MaxDepth)
	}
	return nil, fmt.Errorf("%s is not available to role %s", tool, t.Role)
}

// ListLibrary lists the roles a delegating task can staff with.
func (k *Kernel) ListLibrary(taskID string) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if _, err := k.caller(taskID, ToolListLibrary); err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("Roles for tasks (role):\n")
	for _, r := range sortedRoles(k.cfg.Library) {
		if !r.Reviewer && r.Name != k.cfg.RootRole {
			fmt.Fprintf(&b, "- %s (can_delegate=%v): %s\n", r.Name, r.CanDelegate, r.Description)
		}
	}
	b.WriteString("Roles for review panels (review_by):\n")
	for _, r := range sortedRoles(k.cfg.Library) {
		if r.Reviewer {
			fmt.Fprintf(&b, "- %s: %s\n", r.Name, r.Description)
		}
	}
	return b.String(), nil
}

// CreateTasks creates the tasks of the caller's next phase. They start once the caller's
// turn ends; the caller is resumed when all of them are terminal.
func (k *Kernel) CreateTasks(taskID string, in CreateTasksIn) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	t, err := k.caller(taskID, ToolCreateTasks)
	if err != nil {
		return "", err
	}
	reject := func(format string, a ...any) (string, error) {
		return "", fmt.Errorf(ToolCreateTasks+" rejected: "+format, a...)
	}
	switch {
	case t.closing != nil:
		return reject("you already closed this task this turn")
	case t.Turns >= k.maxTurns(t):
		return reject("this task used its %d turns. Call complete_task now with what you have", k.maxTurns(t))
	case len(in.Tasks) == 0:
		return reject("no tasks")
	}
	need := len(in.Tasks)
	for _, n := range in.Tasks {
		need += len(n.ReviewBy)
	}
	if have := len(k.st.Tasks); have+need > k.st.Limits.MaxTasks {
		k.emit(EvBudgetDenied, t, Data{Reason: fmt.Sprintf("max_tasks=%d, have %d, asked %d", k.st.Limits.MaxTasks, have, need)})
		return reject("the swarm may hold %d tasks, %d exist, and you asked for %d (review panels included). Ask for fewer", k.st.Limits.MaxTasks, have, need)
	}
	keys := map[string]bool{}
	for _, n := range in.Tasks {
		r, ok := k.cfg.Library[n.Role]
		switch {
		case !ok || n.Role == k.cfg.RootRole:
			return reject("unknown role %q; call list_library", n.Role)
		case r.Reviewer:
			return reject("%q is a review-panel role; name it in review_by of the task to review", n.Role)
		case r.CanDelegate && t.Depth+1 >= k.st.Limits.MaxDepth:
			return reject("%q is a delegating role, and the tasks you create are the swarm's last level (depth limit %d): nobody could do its work. Staff the work directly with worker roles", n.Role, k.st.Limits.MaxDepth)
		case n.Key == "" || keys[n.Key]:
			return reject("every task needs a unique key (got %q)", n.Key)
		case strings.TrimSpace(n.Title) == "" || strings.TrimSpace(n.Brief) == "":
			return reject("task %q needs a title and a brief", n.Key)
		case len(n.Outputs) == 0:
			return reject("task %q declares no outputs; every task owns at least one file or directory", n.Key)
		}
		keys[n.Key] = true
		for _, rv := range n.ReviewBy {
			if rr, ok := k.cfg.Library[rv]; !ok || !rr.Reviewer {
				return reject("review_by %q of task %q is not a reviewer role; call list_library", rv, n.Key)
			}
		}
	}
	const never = "Two tasks never own the same path: if you hand a workstream to a lead, do not also create tasks for that same work yourself"
	for i, n := range in.Tasks {
		for _, dep := range n.Deps {
			if !keys[dep] || dep == n.Key {
				return reject("task %q depends on unknown key %q (deps name keys of this same call)", n.Key, dep)
			}
		}
		for _, o := range n.Outputs {
			if !validOutput(o) {
				return reject("output %q of task %q must be a relative path inside the workspace", o, n.Key)
			}
			if owner := k.ownerOf(o, t); owner != "" {
				k.emit(EvPlanOverlap, t, Data{Outputs: []string{o}, Reason: owner})
				return reject("output %q of task %q overlaps with %s. %s", o, n.Key, owner, never)
			}
			for _, m := range in.Tasks[i+1:] {
				for _, mo := range m.Outputs {
					if overlaps(o, mo) {
						k.emit(EvPlanOverlap, t, Data{Outputs: []string{o, mo}, Reason: "tasks " + n.Key + " and " + m.Key})
						return reject("tasks %q and %q both own %q / %q. %s", n.Key, m.Key, o, mo, never)
					}
				}
			}
		}
	}
	if cyc := depCycle(in.Tasks); cyc != "" {
		return reject("dependency cycle through %q", cyc)
	}
	ids := map[string]string{}
	for i, n := range in.Tasks {
		ids[n.Key] = fmt.Sprintf("t%d", k.st.nextTask+i)
	}
	var out []string
	for _, n := range in.Tasks {
		d := Data{Title: n.Title, Role: n.Role, Brief: n.Brief, Kind: KindWork, Parent: t.ID, Depth: t.Depth + 1,
			Outputs: n.Outputs, ReviewBy: n.ReviewBy, Turn: t.Turns, From: t.Agent}
		for _, dep := range n.Deps {
			d.Deps = append(d.Deps, ids[dep])
		}
		k.emit(EvTaskCreated, &Task{ID: ids[n.Key]}, d)
		out = append(out, n.Key+"="+ids[n.Key])
	}
	return "Created: " + strings.Join(out, ", ") + "." + k.takeBranch(t, in.Branch) + " End your turn now; you are resumed with their results.", nil
}

func depCycle(tasks []NewTask) string {
	deps := map[string][]string{}
	for _, n := range tasks {
		deps[n.Key] = n.Deps
	}
	state := map[string]int{} // 1 = visiting, 2 = done
	var visit func(string) string
	visit = func(key string) string {
		switch state[key] {
		case 1:
			return key
		case 2:
			return ""
		}
		state[key] = 1
		for _, d := range deps[key] {
			if c := visit(d); c != "" {
				return c
			}
		}
		state[key] = 2
		return ""
	}
	for _, n := range tasks {
		if c := visit(n.Key); c != "" {
			return c
		}
	}
	return ""
}

func validOutput(p string) bool {
	c := path.Clean(p)
	return p != "" && !path.IsAbs(p) && c != ".." && !strings.HasPrefix(c, "../")
}

func overlaps(a, b string) bool {
	a, b = path.Clean(a), path.Clean(b)
	return a == b || a == "." || b == "." || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

// ownerOf returns a description of the live task that already owns a path overlapping p,
// ignoring the creator and its ancestors (a child narrows what its parent owns).
//
// A finished task's paths can be owned again only by a follow-up created from above it
// (its parent or another ancestor), so a coordinator can have a delivered file fixed or
// extended while a different workstream still cannot take it. (Found by a real run: a
// coordinator could not create a fix task for a report whose writer had finished.)
// A failed or canceled task delivered nothing and owns nothing.
func (k *Kernel) ownerOf(p string, creator *Task) string {
	ancestors := map[string]bool{}
	for t := creator; t != nil; t = k.st.Tasks[t.Parent] {
		ancestors[t.ID] = true
	}
	for _, id := range k.st.Order {
		t := k.st.Tasks[id]
		if ancestors[id] || t.Status == StFailed || t.Status == StCanceled {
			continue
		}
		if t.Status == StDone {
			above := false
			for a := k.st.Tasks[t.Parent]; a != nil && !above; a = k.st.Tasks[a.Parent] {
				above = a.ID == creator.ID
			}
			if above {
				continue
			}
		}
		for _, o := range t.Outputs {
			if overlaps(p, o) {
				return fmt.Sprintf("task %s (%s: %s), which owns %q", t.ID, t.Role, t.Title, o)
			}
		}
	}
	return ""
}

// CompleteTask closes the caller's task. It takes effect when the turn ends.
func (k *Kernel) CompleteTask(taskID string, in CompleteTaskIn) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	t, err := k.caller(taskID, ToolCompleteTask)
	if err != nil {
		return "", err
	}
	for _, id := range k.st.Order {
		if c := k.st.Tasks[id]; c.Parent == t.ID && c.Kind == KindWork && c.CreatedTurn == t.Turns && c.Status == StPending {
			return "", errors.New(ToolCompleteTask + " rejected: this turn delegated work. The results arrive in your next turn; call complete_task then")
		}
	}
	if strings.TrimSpace(in.Summary) == "" {
		return "", errors.New(ToolCompleteTask + " rejected: summary is required")
	}
	t.closing = &Close{Summary: in.Summary, Artifacts: in.Artifacts}
	return "Recorded. End your turn now.", nil
}

// SubmitReview records a reviewer's verdict. It takes effect when the turn ends.
func (k *Kernel) SubmitReview(taskID string, in SubmitReviewIn) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	t, err := k.caller(taskID, ToolSubmitReview)
	if err != nil {
		return "", err
	}
	if in.Verdict != VerdictApprove && in.Verdict != VerdictChanges {
		return "", fmt.Errorf("%s rejected: verdict must be %q or %q", ToolSubmitReview, VerdictApprove, VerdictChanges)
	}
	if in.Verdict == VerdictChanges && strings.TrimSpace(in.Comments) == "" {
		return "", errors.New(ToolSubmitReview + " rejected: changes_requested needs comments saying what must change")
	}
	t.closing = &Close{Verdict: in.Verdict, Summary: in.Comments}
	return "Recorded. End your turn now.", nil
}

// PostMessage delivers a message to another task's inbox (read at its next turn) and to
// the swarm log.
func (k *Kernel) PostMessage(taskID string, in PostMessageIn) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	t, err := k.caller(taskID, ToolPostMessage)
	if err != nil {
		return "", err
	}
	to := in.To
	switch to {
	case "parent":
		to = t.Parent
	case "coordinator":
		to = "t0"
	}
	dst := k.st.Tasks[to]
	switch {
	case dst == nil:
		return "", fmt.Errorf("%s rejected: unknown recipient %q (use a task id, 'parent' or 'coordinator')", ToolPostMessage, in.To)
	case strings.TrimSpace(in.Body) == "":
		return "", errors.New(ToolPostMessage + " rejected: body is required")
	case Terminal(dst.Status):
		return "", fmt.Errorf("%s rejected: task %s is %s and will not run again, so nobody would read this. Put it in your summary or send it to 'parent'", ToolPostMessage, dst.ID, dst.Status)
	}
	k.emit(EvMessageSent, dst, Data{From: t.Agent + "/" + t.ID, To: dst.ID, Body: in.Body})
	return "Delivered to " + dst.ID + "; it is read at that task's next turn.", nil
}

func taskLine(t *Task) string {
	return TaskLine(t.ID, string(t.Status), t.Role, t.Agent, t.Title, t.Summary, t.Artifacts, t.Unowned)
}

// TaskLine is how a prompt shows another task and its result.
func TaskLine(id, status, role, agent, title, summary string, artifacts, unowned []string) string {
	s := fmt.Sprintf("- %s [%s] role=%s agent=%s: %s", id, status, role, agent, title)
	if summary != "" {
		s += "\n    result: " + summary
	}
	if len(artifacts) > 0 {
		s += "\n    artifacts: " + strings.Join(artifacts, ", ")
	}
	if len(unowned) > 0 {
		s += "\n    DISCARDED, it changed paths it does not own: " + strings.Join(unowned, ", ")
	}
	return s
}

// ReadBoard returns every task with its status and result summary.
func (k *Kernel) ReadBoard(taskID string) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if _, err := k.caller(taskID, ToolReadBoard); err != nil {
		return "", err
	}
	var b strings.Builder
	for _, id := range k.st.Order {
		b.WriteString(taskLine(k.st.Tasks[id]) + "\n")
	}
	return b.String(), nil
}

// ReadTask returns one task in full.
func (k *Kernel) ReadTask(taskID string, in ReadTaskIn) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if _, err := k.caller(taskID, ToolReadTask); err != nil {
		return "", err
	}
	t := k.st.Tasks[in.ID]
	if t == nil {
		return "", fmt.Errorf("unknown task %q", in.ID)
	}
	b, _ := json.MarshalIndent(map[string]any{"id": t.ID, "title": t.Title, "role": t.Role, "brief": t.Brief,
		"status": t.Status, "summary": t.Summary, "artifacts": t.Artifacts, "outputs": t.Outputs, "deps": t.Deps,
		"parent": t.Parent}, "", " ")
	return string(b), nil
}
