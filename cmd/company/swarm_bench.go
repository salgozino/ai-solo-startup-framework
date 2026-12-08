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
	"os/exec"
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
	// Deps are finished tasks this one depends on (work cases): their files are in files/.
	Deps []struct {
		Title     string   `yaml:"title"`
		Role      string   `yaml:"role"`
		Summary   string   `yaml:"summary"`
		Artifacts []string `yaml:"artifacts"`
	} `yaml:"deps"`
	Hidden string `yaml:"-"` // <name>/hidden, given to the checks only, after the turn
	Expect struct {
		// Checks grade a work case: shell commands run in the workspace after the turn
		// (cwd = workspace, $HIDDEN = the case's hidden/ files). All must exit 0.
		Checks  []benchCheckSpec `yaml:"checks"`
		Verdict string           `yaml:"verdict"`
		// Mention lists groups of words; the reply must contain at least one word of every
		// group (case-insensitive). A finding counts only if the reviewer names it.
		Mention [][]string `yaml:"mention"`
	} `yaml:"expect"`
}

// benchCheckSpec is one check of a work case.
type benchCheckSpec struct {
	Name    string        `yaml:"name"`
	Run     string        `yaml:"run"`
	Timeout time.Duration `yaml:"timeout"` // default 2m
}

func (c benchCase) isWork() bool { return len(c.Expect.Checks) > 0 }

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
		case c.Expect.Verdict == "" && len(c.Expect.Checks) == 0:
			return nil, fail("needs expect.verdict (a reviewer case) or expect.checks (a work case)")
		case c.Expect.Verdict != "" && len(c.Expect.Checks) > 0:
			return nil, fail("expect.verdict and expect.checks: a case is for a reviewer or for a worker, not both")
		case c.Expect.Verdict != "" && c.Expect.Verdict != swarm.VerdictApprove && c.Expect.Verdict != swarm.VerdictChanges:
			return nil, fail(fmt.Sprintf("expect.verdict must be %q or %q", swarm.VerdictApprove, swarm.VerdictChanges))
		}
		for i, ch := range c.Expect.Checks {
			if strings.TrimSpace(ch.Name) == "" || strings.TrimSpace(ch.Run) == "" {
				return nil, fail(fmt.Sprintf("expect.checks[%d]: name and run are required", i))
			}
		}
		if st, err := os.Stat(filepath.Join(dir, e.Name(), "hidden")); err == nil && st.IsDir() {
			c.Hidden = filepath.Join(dir, e.Name(), "hidden")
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

// benchWorkPrompt is the work turn the kernel would build for case c, with the complete_task
// rule replaced by a closing summary.
func benchWorkPrompt(role string, c benchCase) (string, error) {
	v := swarm.TurnView{Agent: role + "-1", Role: role, Swarm: "bench", TaskID: fmt.Sprintf("t%d", len(c.Deps)+1), Goal: c.Goal,
		Delegated: true, Title: c.Task.Title, Brief: c.Task.Brief, Outputs: c.Task.Owns, Feedback: c.Task.Feedback, Mode: swarm.TurnWork}
	for i, d := range c.Deps {
		r := d.Role
		if r == "" {
			r = "engineer"
		}
		v.DepResults = append(v.DepResults, swarm.TaskLine(fmt.Sprintf("t%d", i+1), "done", r, r+"-1", d.Title, d.Summary, d.Artifacts, nil))
	}
	p := swarm.WorkPrompt(v)
	done := fmt.Sprintf("- Do the work yourself, then call %s exactly once with a short summary and the artifact paths. A turn that ends without it is discarded.\n", swarm.ToolCompleteTask)
	if !strings.Contains(p, done) {
		return "", errors.New("bench: the kernel's work prompt no longer has the complete_task rule the bench replaces; update benchWorkPrompt")
	}
	return strings.Replace(p, done, fmt.Sprintf("- Do the work yourself, then end your reply with a short summary and the artifact paths. %s is not available in this bench.\n", swarm.ToolCompleteTask), 1), nil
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
	regrade                        string   // a previous bench's --out: grade its runs again, run no turns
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

type benchCheckResult struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Output string `json:"output,omitempty"` // the end of its output, when it failed
}

type benchResult struct {
	Variant    string             `json:"variant"`
	Case       string             `json:"case"`
	Rep        int                `json:"rep"`
	Verdict    string             `json:"verdict"`
	OK         bool               `json:"ok"`
	Missing    []string           `json:"missing,omitempty"`
	Checks     []benchCheckResult `json:"checks,omitempty"`
	Unowned    []string           `json:"unowned,omitempty"` // changed outside the owned paths: discarded before the checks
	SkillReads int                `json:"skill_reads"`
	ToolCalls  int                `json:"tool_calls"`
	CostUSD    float64            `json:"cost_usd"`
	Err        string             `json:"error,omitempty"`
	Dir        string             `json:"dir"`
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
	if base.CanDelegate {
		return fmt.Errorf("bench: %s delegates; only reviewer and worker roles can be benched", o.role)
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
	for _, c := range cases {
		switch {
		case base.Reviewer && c.isWork():
			return fmt.Errorf("bench: %s is a reviewer, so its cases need expect.verdict; case %s has expect.checks", o.role, c.Name)
		case !base.Reviewer && !c.isWork():
			return fmt.Errorf("bench: %s is a worker, so its cases need expect.checks; case %s has expect.verdict", o.role, c.Name)
		}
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
	if o.regrade != "" {
		o.out = o.regrade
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
		if o.regrade != "" {
			// grading only: no provider, no model probe
		} else if o.providerFor != nil {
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

	if o.regrade != "" {
		return regradeBench(o, sbx, variants, cases, stdout)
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

	if err := writeBenchResults(o.out, results); err != nil {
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
	if c.isWork() {
		input, err = benchWorkPrompt(v.role.Name, c)
	}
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
	taskID := fmt.Sprintf("b%d", n)
	out, err := benchTurn(ctx, cfg, sbx, v, taskID, work, input)
	mu.Lock()
	defer mu.Unlock()
	res.CostUSD = out.Usage.CostUSD
	if werr := os.WriteFile(filepath.Join(dir, "reply.md"), []byte(out.Output), 0o600); werr != nil && err == nil {
		err = werr
	}
	if err != nil {
		return fail(err)
	}
	if !c.isWork() {
		res.Verdict, res.OK, res.Missing = gradeReview(out.Output, c)
		return res
	}
	res.Verdict = ""
	// As in a swarm, changes outside the owned paths are discarded before anyone sees them.
	if res.Unowned, err = discardUnowned(work, c.Files, c.Task.Owns); err != nil {
		return fail(err)
	}
	hidden := filepath.Join(work, ".bench-hidden")
	if c.Hidden != "" {
		if err := os.CopyFS(hidden, os.DirFS(c.Hidden)); err != nil {
			return fail(err)
		}
	}
	res.OK = true
	for i, spec := range c.Expect.Checks {
		cr := benchCheck(sbx, v, fmt.Sprintf("%s-check%d", taskID, i), work, hidden, spec)
		res.OK = res.OK && cr.OK
		res.Checks = append(res.Checks, cr)
	}
	return res
}

// regradeBench grades the runs saved in o.out again with the current cases.
func regradeBench(o benchOptions, sbx *turnSandboxer, variants []*benchVariant, cases []benchCase, stdout io.Writer) error {
	raw, err := os.ReadFile(filepath.Join(o.out, "results.jsonl"))
	if err != nil {
		return fmt.Errorf("bench: --regrade: %w", err)
	}
	byName := map[string]benchCase{}
	for _, c := range cases {
		byName[c.Name] = c
	}
	byVariant := map[string]*benchVariant{}
	for _, v := range variants {
		byVariant[v.name] = v
	}
	var results []benchResult
	dec := json.NewDecoder(bytes.NewReader(raw))
	for i := 0; dec.More(); i++ {
		var r benchResult
		if err := dec.Decode(&r); err != nil {
			return fmt.Errorf("bench: --regrade: results.jsonl: %w", err)
		}
		c, okC := byName[r.Case]
		v, okV := byVariant[r.Variant]
		if !okC || !okV || r.Err != "" {
			results = append(results, r) // a case or variant no longer benched, or a failed run: kept as it was
			continue
		}
		if !c.isWork() {
			reply, err := os.ReadFile(filepath.Join(r.Dir, "reply.md"))
			if err != nil {
				return err
			}
			r.Verdict, r.OK, r.Missing = gradeReview(string(reply), c)
			results = append(results, r)
			continue
		}
		work := filepath.Join(r.Dir, "work")
		hidden := filepath.Join(work, ".bench-hidden")
		if err := os.RemoveAll(hidden); err != nil {
			return err
		}
		if c.Hidden != "" {
			if err := os.CopyFS(hidden, os.DirFS(c.Hidden)); err != nil {
				return err
			}
		}
		r.OK, r.Checks = true, nil
		for j, spec := range c.Expect.Checks {
			cr := benchCheck(sbx, v, fmt.Sprintf("r%d-check%d", i, j), work, hidden, spec)
			r.OK = r.OK && cr.OK
			r.Checks = append(r.Checks, cr)
		}
		results = append(results, r)
	}
	if err := writeBenchResults(o.out, results); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "regrade of %s: %d runs graded again with the current cases, no turns run\n", o.out, len(results))
	writeBenchSummary(stdout, variants, cases, results)
	return nil
}

func writeBenchResults(out string, results []benchResult) error {
	f, err := os.Create(filepath.Join(out, "results.jsonl"))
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
	return f.Close()
}

// benchTurn runs one turn of the variant in its sandbox, if any.
func benchTurn(ctx context.Context, cfg *config.SwarmConfig, sbx *turnSandboxer, v *benchVariant, taskID, work, input string) (port.ProviderResult, error) {
	ctx, cancel := context.WithTimeout(ctx, cfg.Limits.TurnTimeout)
	defer cancel()
	if sbx != nil {
		var leave func()
		var err error
		if ctx, leave, err = sbx.enter(ctx, swarm.TurnSpec{TaskID: taskID, Role: "bench-" + v.name, Dir: work}); err != nil {
			return port.ProviderResult{}, err
		}
		defer leave()
	}
	return v.run.RunTask(ctx, taskID, input)
}

// benchCheck runs one check in the workspace, confined like the turn it grades: it runs
// code the agent wrote.
func benchCheck(sbx *turnSandboxer, v *benchVariant, id, work, hidden string, spec benchCheckSpec) benchCheckResult {
	timeout := spec.Timeout
	if timeout <= 0 {
		timeout = 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	res := benchCheckResult{Name: spec.Name}
	if sbx != nil {
		var leave func()
		var err error
		if ctx, leave, err = sbx.enter(ctx, swarm.TurnSpec{TaskID: id, Role: "bench-" + v.name, Dir: work}); err != nil {
			res.Output = err.Error()
			return res
		}
		defer leave()
	}
	// the sandbox passes only allowlisted variables, so HIDDEN travels in the script
	script := "HIDDEN=" + shellQuote(hidden) + "; export HIDDEN\n" + spec.Run
	cmd := exec.CommandContext(ctx, "sh", "-c", script)
	cmd.Dir = work
	if err := port.Confine(ctx, cmd); err != nil {
		res.Output = err.Error()
		return res
	}
	out, err := cmd.CombinedOutput()
	res.OK = err == nil
	if !res.OK {
		if len(out) > 2000 {
			out = out[len(out)-2000:]
		}
		res.Output = strings.TrimSpace(string(out))
		if ctx.Err() != nil {
			res.Output += "\n(timed out after " + timeout.String() + ")"
		}
	}
	return res
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// benchScratch are directories tools create while running code; they are not part of a
// deliverable.
var benchScratch = map[string]bool{"__pycache__": true, ".pytest_cache": true, "node_modules": true, ".bench-hidden": true}

// discardUnowned restores every path outside owns to its state in orig (changed and deleted
// files come back, new files go) and returns those paths, sorted.
func discardUnowned(work, orig string, owns []string) ([]string, error) {
	owned := func(rel string) bool {
		for _, o := range owns {
			o = strings.TrimSuffix(filepath.ToSlash(filepath.Clean(o)), "/")
			if rel == o || strings.HasPrefix(rel, o+"/") {
				return true
			}
		}
		return false
	}
	files := func(root string) (map[string]bool, error) {
		m := map[string]bool{}
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if benchScratch[d.Name()] {
					return filepath.SkipDir
				}
				return nil
			}
			rel, _ := filepath.Rel(root, p)
			m[filepath.ToSlash(rel)] = true
			return nil
		})
		return m, err
	}
	now, err := files(work)
	if err != nil {
		return nil, err
	}
	before, err := files(orig)
	if err != nil {
		return nil, err
	}
	var discarded []string
	for rel := range now {
		if owned(rel) {
			continue
		}
		if !before[rel] {
			if err := os.Remove(filepath.Join(work, rel)); err != nil {
				return nil, err
			}
			discarded = append(discarded, rel)
			continue
		}
		a, _ := os.ReadFile(filepath.Join(work, rel))
		b, err := os.ReadFile(filepath.Join(orig, rel))
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(a, b) {
			if err := os.WriteFile(filepath.Join(work, rel), b, 0o644); err != nil {
				return nil, err
			}
			discarded = append(discarded, rel)
		}
	}
	for rel := range before {
		if owned(rel) || now[rel] {
			continue
		}
		b, err := os.ReadFile(filepath.Join(orig, rel))
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(work, rel)), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(work, rel), b, 0o644); err != nil {
			return nil, err
		}
		discarded = append(discarded, rel)
	}
	sort.Strings(discarded)
	return discarded, nil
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
	legend := "verdicts (ok = approve, cr = changes_requested; ! wrong verdict, ? right verdict but a finding not named, E error)"
	if len(cases) > 0 && cases[0].isWork() {
		legend = "runs (ok = every check passed, x:<checks> = the checks that failed, +u = changed files it does not own, discarded; E error)"
	}
	fmt.Fprintf(w, "\n%-*s  %-*s  %-7s  %s\n", vwidth, "variant", cwidth, "case", "correct", legend)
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
				case c.isWork():
					m = "ok"
					if !r.OK {
						var failed []string
						for _, ch := range r.Checks {
							if !ch.OK {
								failed = append(failed, ch.Name)
							}
						}
						m = "x:" + strings.Join(failed, ",")
					}
					if len(r.Unowned) > 0 {
						m += "+u"
					}
				case r.OK:
				case r.Verdict != c.Expect.Verdict:
					m += "!"
				default:
					m += "?"
				}
				if r.OK {
					ok++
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
