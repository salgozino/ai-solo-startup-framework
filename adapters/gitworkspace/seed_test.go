package gitworkspace

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := gitIn(dir, args...)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

// sourceRepo is an existing project: two commits on "dev" (checked out), a tag, a remote.
func sourceRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	src := t.TempDir()
	run(t, src, "init", "-q", "-b", "dev")
	write(t, src, "app.py", "print('v1')\n")
	write(t, src, ".gitignore", "*.log\n")
	run(t, src, "add", ".")
	run(t, src, "commit", "-q", "-m", "v1")
	run(t, src, "tag", "v1")
	write(t, src, "app.py", "print('v2')\n")
	run(t, src, "commit", "-q", "-am", "v2")
	run(t, src, "remote", "add", "origin", "https://example.invalid/never.git")
	return src
}

func TestInspectSource_ResolvesTopLevelRefAndDirtiness(t *testing.T) {
	src := sourceRepo(t)
	os.MkdirAll(filepath.Join(src, "sub"), 0o755)
	s, err := InspectSource(filepath.Join(src, "sub"), "")
	if err != nil {
		t.Fatal(err)
	}
	top, _ := filepath.EvalSymlinks(src)
	if got, _ := filepath.EvalSymlinks(s.Repo); got != top || s.Ref != "HEAD" || s.Commit != run(t, src, "rev-parse", "HEAD") || s.Dirty {
		t.Errorf("seed = %+v", s)
	}
	if s, _ := InspectSource(src, "v1"); s.Commit != run(t, src, "rev-parse", "v1^{commit}") {
		t.Errorf("tag v1 resolved to %s", s.Commit)
	}
	write(t, src, "wip.txt", "half done\n")
	if s, _ := InspectSource(src, ""); !s.Dirty {
		t.Errorf("an untracked file must count as work in progress")
	}
	if _, err := InspectSource(src, "nope"); err == nil || !strings.Contains(err.Error(), "--ref") {
		t.Errorf("unknown ref: %v", err)
	}
	if _, err := InspectSource(t.TempDir(), ""); err == nil || !strings.Contains(err.Error(), "not inside a git repository") {
		t.Errorf("not a repo: %v", err)
	}
}

func TestSeeded_ClonesTheCommitWithoutRemoteOrAnIgnoreCommit(t *testing.T) {
	src := sourceRepo(t)
	write(t, src, "wip.txt", "uncommitted\n")
	seed, err := InspectSource(src, "v1")
	if err != nil {
		t.Fatal(err)
	}
	w, err := Seeded(t.TempDir(), seed)
	if err != nil {
		t.Fatal(err)
	}
	repo := w.Dir()
	if got := read(t, repo, "app.py"); got != "print('v1')\n" {
		t.Errorf("app.py = %q, want the v1 content", got)
	}
	if read(t, repo, "wip.txt") != "<missing>" {
		t.Errorf("uncommitted work of the source reached the workspace")
	}
	if b := run(t, repo, "rev-parse", "--abbrev-ref", "HEAD"); b != "main" {
		t.Errorf("branch = %s", b)
	}
	if head := run(t, repo, "rev-parse", "HEAD"); head != seed.Commit {
		t.Errorf("main at %s, want the seeded commit %s", head, seed.Commit)
	}
	if r := run(t, repo, "remote"); r != "" {
		t.Errorf("remotes left in the clone: %q", r)
	}
	if refs := run(t, repo, "for-each-ref", "refs/remotes"); refs != "" {
		t.Errorf("remote-tracking refs left: %q", refs)
	}
	if read(t, repo, ".gitignore") != "*.log\n" {
		t.Errorf("the project's .gitignore was changed")
	}
	if ex := read(t, repo, ".git/info/exclude"); !strings.Contains(ex, "__pycache__/") {
		t.Errorf("exclude = %q", ex)
	}
	files, n, err := w.Files(1)
	if err != nil || n != 2 || len(files) != 1 {
		t.Errorf("Files(1) = %v, %d, %v", files, n, err)
	}

	// tasks work on top of the seeded code; leftovers stay ignored
	dir := prepare(t, w, owning("t1", "t0", "app.py"))
	write(t, dir, "app.py", "print('v1 + feature')\n")
	write(t, dir, "__pycache__/app.cpython.pyc", "x")
	if unowned, err := w.Checkpoint(owning("t1", "t0", "app.py")); err != nil || len(unowned) != 0 {
		t.Fatalf("checkpoint: %v %v", unowned, err)
	}
	if err := w.Integrate(owning("t1", "t0", "app.py")); err != nil {
		t.Fatal(err)
	}
	if read(t, repo, "app.py") != "print('v1 + feature')\n" {
		t.Errorf("the task's change did not reach main")
	}

	// reopening (a resume) does not seed again
	again, err := Seeded(filepath.Dir(repo), seed)
	if err != nil || read(t, again.Dir(), "app.py") != "print('v1 + feature')\n" {
		t.Errorf("reopen: %v", err)
	}
}

func TestDeliver_NewLocalBranchWithHistoryNeverTouchingTheCheckout(t *testing.T) {
	src := sourceRepo(t)
	write(t, src, "wip.txt", "the human's work in progress\n")
	before := run(t, src, "rev-parse", "dev")
	seed, _ := InspectSource(src, "")
	w, err := Seeded(t.TempDir(), seed)
	if err != nil {
		t.Fatal(err)
	}
	dir := prepare(t, w, owning("t1", "t0", "feature.py"))
	write(t, dir, "feature.py", "print('new')\n")
	w.Checkpoint(owning("t1", "t0", "feature.py"))
	if err := w.Integrate(owning("t1", "t0", "feature.py")); err != nil {
		t.Fatal(err)
	}

	if _, err := w.Deliver(src, "feature/x"); err == nil {
		t.Errorf("an invalid branch name must be refused")
	}
	name, err := w.Deliver(src, "feat/add-feature")
	if err != nil || name != "feat/add-feature" {
		t.Fatalf("deliver: %q %v", name, err)
	}
	if got := run(t, src, "show", name+":feature.py"); got != "print('new')" {
		t.Errorf("feature.py on the branch = %q", got)
	}
	if base := run(t, src, "merge-base", name, "dev"); base != seed.Commit {
		t.Errorf("the branch does not start at the seeded commit")
	}
	if n := run(t, src, "rev-list", "--count", seed.Commit+".."+name); n == "0" {
		t.Errorf("no history delivered")
	}
	// the human's checkout, working tree and remotes are as they were
	if run(t, src, "rev-parse", "--abbrev-ref", "HEAD") != "dev" || run(t, src, "rev-parse", "dev") != before {
		t.Errorf("the checked-out branch moved")
	}
	if read(t, src, "wip.txt") != "the human's work in progress\n" || read(t, src, "feature.py") != "<missing>" {
		t.Errorf("the source's working tree changed")
	}
	if r := run(t, src, "remote", "get-url", "origin"); r != "https://example.invalid/never.git" {
		t.Errorf("remote changed: %s", r)
	}
	// taken names get a suffix, never overwritten
	if name, err := w.Deliver(src, "feat/add-feature"); err != nil || name != "feat/add-feature-2" {
		t.Errorf("second delivery: %q %v", name, err)
	}
	if name, _ := w.Deliver(src, "feat/add-feature"); name != "feat/add-feature-3" {
		t.Errorf("third delivery: %q", name)
	}
}

// featureBranch adds a branch "feature/x" off v1 to sourceRepo, with one changed and one new file,
// so that dev (v2) and feature/x diverge at v1.
func featureBranch(t *testing.T, src string) {
	t.Helper()
	run(t, src, "checkout", "-q", "-b", "feature/x", "v1")
	write(t, src, "app.py", "print('v1 + x')\n")
	write(t, src, "x.py", "x = 1\n")
	run(t, src, "add", ".")
	run(t, src, "commit", "-q", "-m", "x")
	run(t, src, "checkout", "-q", "dev")
}

func TestResolveBase_IsTheMergeBaseWithTheSeededCommit(t *testing.T) {
	src := sourceRepo(t)
	featureBranch(t, src)
	seed, err := InspectSource(src, "feature/x")
	if err != nil {
		t.Fatal(err)
	}
	got, err := ResolveBase(seed, "dev")
	if err != nil {
		t.Fatal(err)
	}
	if got.Base != "dev" || got.BaseCommit != run(t, src, "rev-parse", "v1^{commit}") || got.Commit != seed.Commit {
		t.Errorf("seed = %+v, want base dev at the v1 commit", got)
	}
	for base, want := range map[string]string{"nope": "is not a commit", "feature/x": "no changes"} {
		if _, err := ResolveBase(seed, base); err == nil || !strings.Contains(err.Error(), "--base") || !strings.Contains(err.Error(), want) {
			t.Errorf("base %q: err = %v, want %q", base, err, want)
		}
	}
	run(t, src, "checkout", "-q", "--orphan", "other")
	run(t, src, "commit", "-q", "--allow-empty", "-m", "unrelated")
	run(t, src, "checkout", "-q", "dev")
	if _, err := ResolveBase(seed, "other"); err == nil || !strings.Contains(err.Error(), "no common history") {
		t.Errorf("unrelated base: %v", err)
	}
}

func TestChanged_ListsTheFilesOfTheDiffInTheClone(t *testing.T) {
	src := sourceRepo(t)
	featureBranch(t, src)
	seed, _ := InspectSource(src, "feature/x")
	seed, err := ResolveBase(seed, "dev")
	if err != nil {
		t.Fatal(err)
	}
	w, err := Seeded(t.TempDir(), seed)
	if err != nil {
		t.Fatal(err)
	}
	files, n, err := w.Changed(seed.BaseCommit, seed.Commit, 10)
	if err != nil || n != 2 || strings.Join(files, "|") != "M app.py|A x.py" {
		t.Errorf("Changed = %q, %d, %v", files, n, err)
	}
	if files, n, _ := w.Changed(seed.BaseCommit, seed.Commit, 1); n != 2 || len(files) != 1 {
		t.Errorf("Changed capped = %q, %d", files, n)
	}
}
