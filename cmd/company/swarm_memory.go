package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/salgozino/ai-solo-startup-framework/core/swarm"
)

// engramPath finds the engram CLI. A variable so tests never write into the owner's store.
var engramPath = func() (string, error) { return exec.LookPath("engram") }

// memoryProject is the Engram project a run's summary goes to: the seeded repository's
// name, else the git repository the command runs from, else "swarm".
func memoryProject(rf runFile) string {
	if rf.Seed != nil && rf.Seed.Repo != "" {
		return strings.ToLower(filepath.Base(rf.Seed.Repo))
	}
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err == nil {
		if top := strings.TrimSpace(string(out)); top != "" {
			return strings.ToLower(filepath.Base(top))
		}
	}
	return "swarm"
}

// memorySummary is the title and content of a finished run's summary.
func memorySummary(dir string, snap swarm.Snapshot, resultDir, delivered string, rf runFile) (string, string) {
	root := snap.Tasks[0]
	done, failed := 0, 0
	for _, t := range snap.Tasks {
		switch t.Status {
		case swarm.StDone:
			done++
		case swarm.StFailed:
			failed++
		}
	}
	name := filepath.Base(dir)
	title := fmt.Sprintf("Swarm run %s ended %s: %s", name, root.Status, short(snap.Goal, 70))
	var b strings.Builder
	fmt.Fprintf(&b, "## Goal\n%s\n\n## Outcome\nStatus: %s. Tasks: %d done, %d failed, %d in total. Cost: $%.2f. Active time: %s.\n",
		strings.TrimSpace(snap.Goal), root.Status, done, failed, len(snap.Tasks), snap.USD, (time.Duration(snap.ActiveS) * time.Second).String())
	fmt.Fprintf(&b, "\n## Coordinator's summary\n%s\n", strings.TrimSpace(root.Summary))
	if failed > 0 {
		b.WriteString("\n## Failed tasks\n")
		for _, t := range snap.Tasks {
			if t.Status == swarm.StFailed {
				fmt.Fprintf(&b, "- %s %s: %s\n", t.ID, short(t.Title, 80), short(t.Summary, 200))
			}
		}
	}
	b.WriteString("\n## Where\n")
	if rf.Seed != nil {
		fmt.Fprintf(&b, "Started from %s at %s (%s).\n", rf.Seed.Repo, rf.Seed.Ref, shortSHA(rf.Seed.Commit))
		if delivered != "" {
			fmt.Fprintf(&b, "Result delivered as local branch %s in %s (not pushed).\n", delivered, rf.Seed.Repo)
		} else {
			fmt.Fprintf(&b, "Not delivered to the repository; deliver by hand with `company swarm deliver --run %s`.\n", dir)
		}
	}
	fmt.Fprintf(&b, "Result: %s\nRun directory: %s (events.jsonl, turns/ transcripts)\n", resultDir, dir)
	return title, b.String()
}

// saveMemorySummary writes the run's summary into the owner's own Engram (never the run's
// store) and reports the outcome; it never fails the run.
func saveMemorySummary(out io.Writer, project, topic, title, content string) {
	bin, err := engramPath()
	if err != nil {
		return // not installed: nothing to do, by design
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "save", title, content, "--type", "session_summary", "--project", project, "--topic", topic)
	env := []string{"ENGRAM_NO_UPDATE_CHECK=1"}
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "ENGRAM_DATA_DIR=") && !strings.HasPrefix(kv, "ENGRAM_PROJECT=") {
			env = append(env, kv)
		}
	}
	cmd.Env = env
	if b, err := cmd.CombinedOutput(); err != nil {
		fmt.Fprintf(out, "memory: could not save the summary to Engram project %s: %v: %s\n", project, err, short(string(b), 200))
		return
	}
	fmt.Fprintf(out, "memory: summary saved to Engram project %s\n", project)
}
