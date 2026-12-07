package gitworkspace

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/salgozino/ai-solo-startup-framework/core/swarm"
)

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return "<missing>"
	}
	return string(b)
}

func newWS(t *testing.T) *Workspace {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	w, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func prepare(t *testing.T, w *Workspace, tv swarm.TaskView) string {
	t.Helper()
	dir, err := w.Prepare(tv)
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

var root = swarm.TaskView{ID: "t0", Kind: swarm.KindWork}

func work(id, parent string) swarm.TaskView {
	return swarm.TaskView{ID: id, Parent: parent, Kind: swarm.KindWork, Title: "task " + id}
}

func TestTasksWorkInIsolationAndFinishedWorkReachesTheParent(t *testing.T) {
	w := newWS(t)
	rootDir := prepare(t, w, root)
	a, b := work("t1", "t0"), work("t2", "t0")
	aDir, bDir := prepare(t, w, a), prepare(t, w, b)
	if aDir == bDir || aDir == rootDir {
		t.Fatalf("tasks share a directory: %s %s %s", rootDir, aDir, bDir)
	}
	write(t, aDir, "src/a.txt", "from a")
	write(t, bDir, "src/b.txt", "from b")
	if got := read(t, bDir, "src/a.txt"); got != "<missing>" {
		t.Errorf("b sees a's unfinished work")
	}
	for _, tv := range []swarm.TaskView{a, b} {
		if _, err := w.Checkpoint(tv); err != nil {
			t.Fatal(err)
		}
		if err := w.Integrate(tv); err != nil {
			t.Fatal(err)
		}
	}
	if read(t, rootDir, "src/a.txt") != "from a" || read(t, rootDir, "src/b.txt") != "from b" {
		t.Errorf("the parent workspace lacks the merged work")
	}
	// a task that starts later sees what was merged before it started
	if c := prepare(t, w, work("t3", "t0")); read(t, c, "src/a.txt") != "from a" {
		t.Errorf("a later task does not see earlier merged work")
	}
	// Prepare is idempotent: a second turn keeps the same directory and its files
	write(t, aDir, "notes.txt", "wip")
	if again := prepare(t, w, a); again != aDir || read(t, again, "notes.txt") != "wip" {
		t.Errorf("second Prepare changed the task's workspace")
	}
}

func TestNestedTasksMergeIntoTheirLeadThenTheLeadIntoTheRoot(t *testing.T) {
	w := newWS(t)
	rootDir := prepare(t, w, root)
	lead := work("t1", "t0")
	leadDir := prepare(t, w, lead)
	write(t, leadDir, "ARCHITECTURE.md", "the plan")
	if _, err := w.Checkpoint(lead); err != nil {
		t.Fatal(err)
	}
	child := work("t2", "t1")
	childDir := prepare(t, w, child)
	if read(t, childDir, "ARCHITECTURE.md") != "the plan" {
		t.Fatalf("the child does not start from its lead's work")
	}
	write(t, childDir, "impl.go", "package x")
	if err := w.Integrate(child); err != nil {
		t.Fatal(err)
	}
	if read(t, leadDir, "impl.go") != "package x" || read(t, rootDir, "impl.go") != "<missing>" {
		t.Fatalf("child work must be in the lead and not yet in the root")
	}
	if err := w.Integrate(lead); err != nil {
		t.Fatal(err)
	}
	if read(t, rootDir, "impl.go") != "package x" || read(t, rootDir, "ARCHITECTURE.md") != "the plan" {
		t.Errorf("the root lacks the lead's integrated work")
	}
}

func TestConflictFailsIntegrationAndLeavesTheParentClean(t *testing.T) {
	w := newWS(t)
	rootDir := prepare(t, w, root)
	a, b := work("t1", "t0"), work("t2", "t0")
	aDir, bDir := prepare(t, w, a), prepare(t, w, b)
	write(t, aDir, "README.md", "version a\n")
	write(t, bDir, "README.md", "version b\n")
	if err := w.Integrate(a); err != nil {
		t.Fatal(err)
	}
	err := w.Integrate(b)
	if err == nil || !strings.Contains(err.Error(), "merge conflict") || !strings.Contains(err.Error(), "README.md") {
		t.Fatalf("err = %v, want a merge conflict naming README.md", err)
	}
	if got := read(t, rootDir, "README.md"); got != "version a\n" {
		t.Errorf("parent README = %q, want a's version untouched (no conflict markers)", got)
	}
	out, _ := exec.Command("git", "-C", rootDir, "status", "--porcelain").Output()
	if strings.TrimSpace(string(out)) != "" {
		t.Errorf("the parent workspace is dirty after the aborted merge: %s", out)
	}
}

func TestReviewRunsInTheReviewedWorkspaceAndItsChangesAreDiscarded(t *testing.T) {
	w := newWS(t)
	prepare(t, w, root)
	a := work("t1", "t0")
	aDir := prepare(t, w, a)
	write(t, aDir, "report.md", "the deliverable")
	if _, err := w.Checkpoint(a); err != nil {
		t.Fatal(err)
	}
	rv := swarm.TaskView{ID: "t2", Parent: "t0", Kind: swarm.KindReview, ReviewOf: "t1"}
	if dir := prepare(t, w, rv); dir != aDir {
		t.Fatalf("review dir = %s, want the reviewed task's %s", dir, aDir)
	}
	write(t, aDir, "report.md", "tampered by the reviewer")
	write(t, aDir, "scratch.txt", "reviewer notes")
	if _, err := w.Checkpoint(rv); err != nil {
		t.Fatal(err)
	}
	if read(t, aDir, "report.md") != "the deliverable" || read(t, aDir, "scratch.txt") != "<missing>" {
		t.Errorf("the reviewer's changes survived")
	}
	if err := w.Integrate(rv); err != nil {
		t.Errorf("integrating a review must be a no-op, got %v", err)
	}
}

func TestReopeningAnExistingWorkspaceKeepsItsHistory(t *testing.T) {
	w := newWS(t)
	a := work("t1", "t0")
	write(t, prepare(t, w, a), "a.txt", "x")
	if err := w.Integrate(a); err != nil {
		t.Fatal(err)
	}
	w2, err := New(w.root)
	if err != nil {
		t.Fatal(err)
	}
	if read(t, w2.Dir(), "a.txt") != "x" {
		t.Errorf("reopened workspace lost merged work")
	}
}

func owning(id, parent string, outputs ...string) swarm.TaskView {
	tv := work(id, parent)
	tv.Outputs = outputs
	return tv
}

func TestOnlyOwnedPathsAreKeptAndTheRestIsReportedAndReverted(t *testing.T) {
	w := newWS(t)
	rootDir := prepare(t, w, root)
	a := owning("t1", "t0", "src/a.py", "docs")
	aDir := prepare(t, w, a)
	write(t, aDir, "src/a.py", "mine")
	write(t, aDir, "docs/guide/intro.md", "mine too (inside an owned directory)")
	write(t, aDir, "src/b.py", "someone else's file")
	write(t, aDir, "NOTES.md", "scratch")
	unowned, err := w.Checkpoint(a)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(unowned, ","); got != "NOTES.md,src/b.py" {
		t.Errorf("unowned = %q, want NOTES.md,src/b.py", got)
	}
	if read(t, aDir, "src/b.py") != "<missing>" || read(t, aDir, "NOTES.md") != "<missing>" {
		t.Errorf("unowned files were left in the task's workspace")
	}
	if err := w.Integrate(a); err != nil {
		t.Fatal(err)
	}
	if read(t, rootDir, "src/a.py") != "mine" || read(t, rootDir, "docs/guide/intro.md") == "<missing>" || read(t, rootDir, "src/b.py") != "<missing>" {
		t.Errorf("the parent got the wrong set of files")
	}
	// an owned path the task never created is not an error
	b := owning("t2", "t0", "never/created.txt", "real.txt")
	bDir := prepare(t, w, b)
	write(t, bDir, "real.txt", "x")
	if unowned, err := w.Checkpoint(b); err != nil || len(unowned) != 0 {
		t.Errorf("checkpoint with a missing owned path: %v, %v", unowned, err)
	}
}

func TestSiblingsThatOnlyRanTheTestsDoNotConflictOnCaches(t *testing.T) {
	w := newWS(t)
	rootDir := prepare(t, w, root)
	a, b := owning("t1", "t0", "pkg/a.py"), owning("t2", "t0", "pkg/b.py")
	for i, tv := range []swarm.TaskView{a, b} {
		dir := prepare(t, w, tv)
		write(t, dir, tv.Outputs[0], "code")
		// both produce the same cache file with different bytes, as a test run does
		write(t, dir, "pkg/__pycache__/__init__.cpython-312.pyc", strings.Repeat("x", i+1))
	}
	for _, tv := range []swarm.TaskView{a, b} {
		if err := w.Integrate(tv); err != nil {
			t.Fatalf("%s: %v", tv.ID, err)
		}
	}
	if read(t, rootDir, "pkg/a.py") != "code" || read(t, rootDir, "pkg/b.py") != "code" {
		t.Errorf("sibling work missing from the parent")
	}
	if read(t, rootDir, "pkg/__pycache__/__init__.cpython-312.pyc") != "<missing>" {
		t.Errorf("a cache file was integrated")
	}
}

// Found by a real run: a lead that wrote nothing has no tracked files of its own, and
// cleaning its tree before a merge must not fail on that.
func TestIntegratingIntoAParentWithAnEmptyTree(t *testing.T) {
	w := newWS(t)
	prepare(t, w, root)
	if _, err := w.git(w.repo(), "rm", "-q", ".gitignore"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.git(w.repo(), "commit", "-q", "-m", "empty tree"); err != nil {
		t.Fatal(err)
	}
	lead := owning("t1", "t0", "research")
	leadDir := prepare(t, w, lead)
	child := owning("t2", "t1", "research/a.md")
	write(t, prepare(t, w, child), "research/a.md", "finding")
	if err := w.Integrate(child); err != nil {
		t.Fatalf("integrating into a lead with an empty tree: %v", err)
	}
	if err := w.Integrate(lead); err != nil {
		t.Fatal(err)
	}
	if read(t, leadDir, "research/a.md") != "finding" || read(t, w.Dir(), "research/a.md") != "finding" {
		t.Errorf("the finding did not reach the lead and the root")
	}
}
