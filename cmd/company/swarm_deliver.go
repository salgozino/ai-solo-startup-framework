package main

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/salgozino/ai-solo-startup-framework/adapters/gitworkspace"
	"github.com/salgozino/ai-solo-startup-framework/core/swarm"
	"github.com/salgozino/ai-solo-startup-framework/transport/swarmapi"
)

func shortSHA(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

var notSlug = regexp.MustCompile(`[^a-z0-9-]+`)

// deliveryBranch is the branch a seeded run is delivered on: the one the human fixed or
// the coordinator proposed, else feat/swarm-<run directory name>.
func deliveryBranch(snap swarm.Snapshot, runDir string) string {
	if swarm.ValidBranch(snap.Branch) {
		return snap.Branch
	}
	slug := strings.Trim(notSlug.ReplaceAllString(strings.ToLower(filepath.Base(runDir)), "-"), "-")
	if len(slug) > 40 {
		slug = strings.Trim(slug[:40], "-")
	}
	if name := "feat/swarm-" + slug; swarm.ValidBranch(name) {
		return name
	}
	return "feat/swarm-run"
}

// deliverByHand delivers a seeded run that is not running (a failed run, or again under
// another name) and records it in the run's log.
func deliverByHand(dir, branch string, stdout io.Writer) error {
	var rf runFile
	if err := readJSON(filepath.Join(dir, "run.json"), &rf); err != nil {
		return fmt.Errorf("%s is not a swarm run directory: %w", dir, err)
	}
	if rf.Seed == nil {
		return errors.New("this run was not started from a repository (--repo): there is nothing to deliver it to")
	}
	if cf, err := swarmapi.ReadControl(dir); err == nil {
		if _, err := (&swarmapi.Client{Base: "http://" + cf.Addr, Token: cf.Token}).Status(); err == nil {
			return errors.New("this swarm is still running: it is delivered when it ends done")
		}
	}
	if branch != "" && !swarm.ValidBranch(branch) {
		return fmt.Errorf("--branch %q: use %s", branch, swarm.BranchRule)
	}
	logPath := filepath.Join(dir, "events.jsonl")
	evs, err := swarm.NewLogTailer(logPath).Next()
	if err != nil {
		return err
	}
	p := swarm.NewProjection()
	for _, e := range evs {
		p.Apply(e)
	}
	snap := p.Snapshot()
	if branch == "" {
		branch = deliveryBranch(snap, dir)
	}
	ws, err := gitworkspace.Seeded(filepath.Join(dir, "workspace"), *rf.Seed)
	if err != nil {
		return err
	}
	name, derr := ws.Deliver(rf.Seed.Repo, branch)
	data := swarm.Data{Branch: name}
	typ := swarm.EvDelivered
	if derr != nil {
		typ, data = swarm.EvDeliveryFailed, swarm.Data{Error: derr.Error()}
	}
	if err := swarm.AppendEvent(logPath, snap.Swarm, typ, data); err != nil {
		return err
	}
	if derr != nil {
		return derr
	}
	fmt.Fprintf(stdout, "delivered: branch %s in %s (local only, not pushed)\n", name, rf.Seed.Repo)
	return nil
}
