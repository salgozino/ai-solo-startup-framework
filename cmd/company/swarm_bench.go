package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/salgozino/ai-solo-startup-framework/config"
	"github.com/salgozino/ai-solo-startup-framework/core/port"
	"github.com/salgozino/ai-solo-startup-framework/core/swarm"
)

// The role bench measures a library role on cases whose right answer is known, against other
// versions of it. A run is one review turn built exactly as a swarm builds it (the kernel's
// review prompt, the role's system prompt with its skills, the provider adapter and sandbox
// of its tier), on a fresh copy of the case's files. The one change: the bench has no
// framework MCP server, so the reviewer ends its reply with a VERDICT line instead of
// calling submit_review. Design record: odd/tasks/role-bench.md.

// benchCase is <cases>/<name>/case.yaml; the deliverable under review is <cases>/<name>/files.
type benchCase struct {
	Name  string `yaml:"-"`
	Files string `yaml:"-"`
	Goal  string `yaml:"goal"`
	Task  struct {
		Title     string   `yaml:"title"`
		Brief     string   `yaml:"brief"`
		Owns      []string `yaml:"owns"`
		Summary   string   `yaml:"summary"`
		Artifacts []string `yaml:"artifacts"`
		Discarded []string `yaml:"discarded"`
		Feedback  []string `yaml:"feedback"` // a rework: the objections of the earlier round
	} `yaml:"task"`
	Siblings []struct {
		Title string   `yaml:"title"`
		Owns  []string `yaml:"owns"`
	} `yaml:"siblings"`
	Expect struct {
		Verdict string `yaml:"verdict"`
		// Mention lists groups of words; the reply must contain at least one word of every
		// group (case-insensitive). A finding counts only if the reviewer names it.
		Mention [][]string `yaml:"mention"`
	} `yaml:"expect"`
}

func loadBenchCases(dir string) ([]benchCase, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("bench: %w", err)
	}
	var cases []benchCase
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		path := filepath.Join(dir, e.Name(), "case.yaml")
		raw, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, fmt.Errorf("bench: %w", err)
		}
		c := benchCase{Name: e.Name(), Files: filepath.Join(dir, e.Name(), "files")}
		dec := yaml.NewDecoder(bytes.NewReader(raw))
		dec.KnownFields(true)
		if err := dec.Decode(&c); err != nil {
			return nil, fmt.Errorf("bench: %s: %w", path, err)
		}
		fail := func(msg string) error { return fmt.Errorf("bench: %s: %s", path, msg) }
		switch {
		case strings.TrimSpace(c.Goal) == "":
			return nil, fail("goal is required")
		case strings.TrimSpace(c.Task.Brief) == "":
			return nil, fail("task.brief is required (the review judges against it)")
		case len(c.Task.Owns) == 0:
			return nil, fail("task.owns is required")
		case c.Expect.Verdict != swarm.VerdictApprove && c.Expect.Verdict != swarm.VerdictChanges:
			return nil, fail(fmt.Sprintf("expect.verdict must be %q or %q", swarm.VerdictApprove, swarm.VerdictChanges))
		}
		if st, err := os.Stat(c.Files); err != nil || !st.IsDir() {
			return nil, fail("needs a files/ directory with the deliverable under review")
		}
		if c.Task.Title == "" {
			c.Task.Title = c.Name
		}
		if len(c.Task.Artifacts) == 0 {
			c.Task.Artifacts = c.Task.Owns
		}
		cases = append(cases, c)
	}
	if len(cases) == 0 {
		return nil, fmt.Errorf("bench: %s has no cases (<name>/case.yaml with <name>/files/)", dir)
	}
	return cases, nil
}

// benchPrompt is the review turn the kernel would build for case c, with the submit_review
// rule replaced by the bench's VERDICT line.
func benchPrompt(role string, c benchCase) (string, error) {
	v := swarm.ReviewView{Agent: role + "-1", Role: role, Swarm: "bench", TaskID: fmt.Sprintf("t%d", len(c.Siblings)+2), Goal: c.Goal,
		Under: swarm.ReviewedTask{ID: "t1", Agent: "engineer-1", Title: c.Task.Title, Brief: c.Task.Brief, Summary: c.Task.Summary,
			Outputs: c.Task.Owns, Artifacts: c.Task.Artifacts, Unowned: c.Task.Discarded, Feedback: c.Task.Feedback}}
	for i, s := range c.Siblings {
		v.Siblings = append(v.Siblings, swarm.ReviewSibling{ID: fmt.Sprintf("t%d", i+2), Who: fmt.Sprintf("engineer-%d", i+2), Title: s.Title, Outputs: s.Owns})
	}
	p := swarm.ReviewPrompt(v)
	submit := fmt.Sprintf("- Review ONLY from your angle, then call %s exactly once with verdict %q or %q and concrete comments.\n",
		swarm.ToolSubmitReview, swarm.VerdictApprove, swarm.VerdictChanges)
	if !strings.Contains(p, submit) {
		return "", errors.New("bench: the kernel's review prompt no longer has the submit_review rule the bench replaces; update benchPrompt")
	}
	return strings.Replace(p, submit, fmt.Sprintf("- Review ONLY from your angle. %s is not available in this bench: end your reply with the exact comments you would submit, then a last line `VERDICT: %s` or `VERDICT: %s`.\n",
		swarm.ToolSubmitReview, swarm.VerdictApprove, swarm.VerdictChanges), 1), nil
}

// gradeReview reads the verdict from the last VERDICT line of the reply and checks it, and
// every mention group, against the case. missing lists the groups the reply does not name.
func gradeReview(reply string, c benchCase) (verdict string, ok bool, missing []string) {
	verdict = "none"
	lines := strings.Split(reply, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		_, after, found := strings.Cut(lines[i], "VERDICT:")
		if !found {
			continue
		}
		switch {
		case strings.Contains(after, swarm.VerdictChanges):
			verdict = swarm.VerdictChanges
		case strings.Contains(after, swarm.VerdictApprove):
			verdict = swarm.VerdictApprove
		default:
			verdict = "?"
		}
		break
	}
	low := strings.ToLower(reply)
	for _, group := range c.Expect.Mention {
		hit := false
		for _, w := range group {
			if strings.Contains(low, strings.ToLower(w)) {
				hit = true
				break
			}
		}
		if !hit {
			missing = append(missing, strings.Join(group, "|"))
		}
	}
	return verdict, verdict == c.Expect.Verdict && len(missing) == 0, missing
}

// benchRunner is the part of a provider the bench drives.
type benchRunner interface {
	RunTask(ctx context.Context, taskID, input string) (port.ProviderResult, error)
}

type benchOptions struct {
	config, role, cases, out, tier string
	variants                       []string // name=FILE: other versions of the role
	reps, parallel                 int
	// providerFor, when non-nil, replaces the real provider CLIs (tests).
	providerFor func(variant string, role *swarm.Role, tier config.SwarmTier, promptPath string) benchRunner
}

type benchVariant struct {
	name   string
	role   *swarm.Role
	tier   config.SwarmTier
	prompt string // the system prompt file
	run    benchRunner
}

type benchResult struct {
	Variant    string   `json:"variant"`
	Case       string   `json:"case"`
	Rep        int      `json:"rep"`
	Verdict    string   `json:"verdict"`
	OK         bool     `json:"ok"`
	Missing    []string `json:"missing,omitempty"`
	SkillReads int      `json:"skill_reads"`
	ToolCalls  int      `json:"tool_calls"`
	CostUSD    float64  `json:"cost_usd"`
	Err        string   `json:"error,omitempty"`
	Dir        string   `json:"dir"`
}

func runBench(o benchOptions, stdout io.Writer) error {
	cfg, err := config.LoadSwarm(o.config)
	if err != nil {
		return err
	}
	lib, err := swarm.LoadLibrary(cfg.Library)
	if err != nil {
		return err
	}
	if err := swarm.ResolveSkills(lib, cfg.Skills); err != nil {
		return err
	}
	base, ok := lib[o.role]
	if !ok {
		return fmt.Errorf("bench: role %q is not in the library %s", o.role, cfg.Library)
	}
	if !base.Reviewer {
		return fmt.Errorf("bench: %s is not a reviewer; only reviewer roles can be benched for now", o.role)
	}
	if o.tier != "" {
		if _, ok := cfg.Tiers[o.tier]; !ok {
			return fmt.Errorf("bench: tier %q is not declared in %s", o.tier, o.config)
		}
	}
	cases, err := loadBenchCases(o.cases)
	if err != nil {
		return err
	}
	roles := []struct {
		name string
		role *swarm.Role
	}{{"library", base}}
	for _, v := range o.variants {
		name, file, found := strings.Cut(v, "=")
		switch {
		case !found || name == "" || file == "":
			return fmt.Errorf("bench: --variant %q: use name=FILE", v)
		case name == "library":
			return errors.New(`bench: --variant: "library" is the library's own role; pick another name`)
		}
		r, err := swarm.LoadRole(file)
		if err != nil {
			return err
		}
		if err := swarm.ResolveSkills(map[string]*swarm.Role{name: r}, cfg.Skills); err != nil {
			return err
		}
		roles = append(roles, struct {
			name string
			role *swarm.Role
		}{name, r})
	}
	if o.reps < 1 {
		o.reps = 1
	}
	if o.parallel < 1 {
		o.parallel = cfg.Limits.Concurrency
	}
	if o.out, err = filepath.Abs(o.out); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(o.out, "prompts"), 0o700); err != nil {
		return err
	}

	var variants []*benchVariant
	sandboxLib := map[string]*swarm.Role{}
	for _, r := range roles {
		tierName := r.role.Tier
		if o.tier != "" {
			tierName = o.tier
		}
		tier, ok := cfg.Tiers[tierName]
		if !ok {
			return fmt.Errorf("bench: variant %s uses tier %q, which %s does not declare", r.name, tierName, o.config)
		}
		if len(r.role.MCPServers) > 0 {
			return fmt.Errorf("bench: variant %s declares mcp_servers, which the bench does not run yet", r.name)
		}
		v := &benchVariant{name: r.name, role: r.role, tier: tier, prompt: filepath.Join(o.out, "prompts", r.name+".md")}
		if err := os.WriteFile(v.prompt, []byte(r.role.SystemPrompt()), 0o600); err != nil {
			return err
		}
		if o.providerFor != nil {
			v.run = o.providerFor(r.name, r.role, tier, v.prompt)
		} else {
			prov := newRoleProvider(tier, r.role, v.prompt, nil)
			if prober, ok := prov.(modelProber); ok {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				perr := prober.ProbeModel(ctx)
				cancel()
				if perr != nil {
					return fmt.Errorf("bench: variant %s: model probe failed: %w", r.name, perr)
				}
			}
			v.run = prov
		}
		// one sandbox entry per variant: two versions of a role may declare different skills
		sr := *r.role
		sr.Name = "bench-" + r.name
		sr.Tier = tierName
		sandboxLib[sr.Name] = &sr
		variants = append(variants, v)
	}
	var sbx *turnSandboxer
	if cfg.Sandbox.Enabled && o.providerFor == nil {
		bcfg := *cfg
		bcfg.Workspace, bcfg.Engram = config.WorkspaceShared, false
		logf, err := os.OpenFile(filepath.Join(o.out, "framework.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return err
		}
		defer logf.Close()
		if sbx, err = buildSandbox(&bcfg, sandboxLib, o.out, logf); err != nil {
			return err
		}
	}

	type job struct {
		v   *benchVariant
		c   benchCase
		rep int
	}
	var jobs []job
	for _, v := range variants {
		for _, c := range cases {
			for rep := 1; rep <= o.reps; rep++ {
				jobs = append(jobs, job{v, c, rep})
			}
		}
	}
	fmt.Fprintf(stdout, "bench %s: %d variants x %d cases x %d reps = %d runs, results in %s\n", o.role, len(variants), len(cases), o.reps, len(jobs), o.out)
	results := make([]benchResult, len(jobs))
	sem := make(chan struct{}, o.parallel)
	var wg sync.WaitGroup
	for i, j := range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[i] = benchRun(o, cfg, sbx, j.v, j.c, j.rep, i)
		}()
	}
	wg.Wait()

	f, err := os.Create(filepath.Join(o.out, "results.jsonl"))
	if err != nil {
		return err
	}
	enc := json.NewEncoder(f)
	for _, r := range results {
		if err := enc.Encode(r); err != nil {
			f.Close()
			return err
		}
	}
	if err := f.Close(); err != nil {
		return err
	}
	writeBenchSummary(stdout, variants, cases, results)
	return nil
}

// benchRun is one review turn on a fresh copy of the case's files.
func benchRun(o benchOptions, cfg *config.SwarmConfig, sbx *turnSandboxer, v *benchVariant, c benchCase, rep, n int) benchResult {
	dir := filepath.Join(o.out, "runs", v.name, c.Name, fmt.Sprint(rep))
	res := benchResult{Variant: v.name, Case: c.Name, Rep: rep, Verdict: "none", Dir: dir}
	fail := func(err error) benchResult { res.Err = err.Error(); return res }
	work := filepath.Join(dir, "work")
	if err := os.RemoveAll(dir); err != nil {
		return fail(err)
	}
	if err := os.CopyFS(work, os.DirFS(c.Files)); err != nil {
		return fail(err)
	}
	input, err := benchPrompt(v.role.Name, c)
	if err != nil {
		return fail(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "input.md"), []byte(input), 0o600); err != nil {
		return fail(err)
	}
	tr, err := os.Create(filepath.Join(dir, "transcript.jsonl"))
	if err != nil {
		return fail(err)
	}
	defer tr.Close()
	var mu sync.Mutex
	enc := json.NewEncoder(tr)
	ctx := port.WithTranscriptObserver(context.Background(), func(e port.TranscriptEntry) {
		mu.Lock()
		defer mu.Unlock()
		_ = enc.Encode(e)
		if e.Kind != port.TranscriptToolCall {
			return
		}
		res.ToolCalls++
		for _, s := range v.role.Skills {
			if strings.Contains(e.Input, s.Dir) {
				res.SkillReads++
				break
			}
		}
	})
	ctx = port.WithWorkDir(ctx, work)
	ctx, cancel := context.WithTimeout(ctx, cfg.Limits.TurnTimeout)
	defer cancel()
	taskID := fmt.Sprintf("b%d", n)
	if sbx != nil {
		var leave func()
		if ctx, leave, err = sbx.enter(ctx, swarm.TurnSpec{TaskID: taskID, Role: "bench-" + v.name, Dir: work}); err != nil {
			return fail(err)
		}
		defer leave()
	}
	out, err := v.run.RunTask(ctx, taskID, input)
	mu.Lock()
	defer mu.Unlock()
	res.CostUSD = out.Usage.CostUSD
	if werr := os.WriteFile(filepath.Join(dir, "reply.md"), []byte(out.Output), 0o600); werr != nil && err == nil {
		err = werr
	}
	if err != nil {
		return fail(err)
	}
	res.Verdict, res.OK, res.Missing = gradeReview(out.Output, c)
	return res
}

func writeBenchSummary(w io.Writer, variants []*benchVariant, cases []benchCase, results []benchResult) {
	sort.Slice(cases, func(i, j int) bool { return cases[i].Name < cases[j].Name })
	cwidth, vwidth := len("total"), len("variant")
	for _, c := range cases {
		cwidth = max(cwidth, len(c.Name))
	}
	for _, v := range variants {
		vwidth = max(vwidth, len(v.name))
	}
	short := map[string]string{swarm.VerdictApprove: "ok", swarm.VerdictChanges: "cr"}
	fmt.Fprintf(w, "\n%-*s  %-*s  %-7s  %s\n", vwidth, "variant", cwidth, "case", "correct",
		"verdicts (ok = approve, cr = changes_requested; ! wrong verdict, ? right verdict but a finding not named, E error)")
	for _, v := range variants {
		var total, right, reads, runs int
		var cost float64
		for _, c := range cases {
			var marks []string
			n, ok := 0, 0
			for _, r := range results {
				if r.Variant != v.name || r.Case != c.Name {
					continue
				}
				n++
				cost += r.CostUSD
				if r.SkillReads > 0 {
					reads++
				}
				m := short[r.Verdict]
				if m == "" {
					m = r.Verdict
				}
				switch {
				case r.Err != "":
					m = "E"
				case r.OK:
					ok++
				case r.Verdict != c.Expect.Verdict:
					m += "!"
				default:
					m += "?"
				}
				marks = append(marks, m)
			}
			total, right, runs = total+n, right+ok, runs+n
			fmt.Fprintf(w, "%-*s  %-*s  %-7s  %s\n", vwidth, v.name, cwidth, c.Name, fmt.Sprintf("%d/%d", ok, n), strings.Join(marks, " "))
		}
		line := fmt.Sprintf("%-*s  %-*s  %-7s  cost $%.2f", vwidth, v.name, cwidth, "total", fmt.Sprintf("%d/%d", right, total), cost)
		if len(v.role.Skills) > 0 {
			line += fmt.Sprintf(", skill reads %d/%d", reads, runs)
		}
		fmt.Fprintln(w, line)
	}
	for _, r := range results {
		if r.Err != "" {
			fmt.Fprintf(w, "error: %s %s #%d: %s\n", r.Variant, r.Case, r.Rep, r.Err)
		}
	}
}
