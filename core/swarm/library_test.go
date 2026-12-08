package swarm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeRole(t *testing.T, dir, file, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadLibrary_ReadsFrontmatterAndBody(t *testing.T) {
	dir := t.TempDir()
	writeRole(t, dir, "qa.md", "---\nname: qa\ndescription: Verifies.\ntier: cheap\nallowed_actions: [deploy]\nmax_turns: 3\nmcp_servers:\n  browser:\n    command: npx\n    args: [chrome]\n---\n\nYou are QA.\n")
	writeRole(t, dir, "notes.txt", "ignored")
	lib, err := LoadLibrary(dir)
	if err != nil {
		t.Fatal(err)
	}
	qa := lib["qa"]
	if qa == nil || qa.Tier != "cheap" || qa.Prompt != "You are QA." || qa.MaxTurns != 3 || qa.AllowedActions[0] != "deploy" ||
		qa.MCPServers["browser"].Command != "npx" || !filepath.IsAbs(qa.Path) {
		t.Fatalf("role = %+v", qa)
	}
}

func TestLoadLibrary_Rejections(t *testing.T) {
	for name, tc := range map[string]struct{ content, want string }{
		"no frontmatter":      {"You are QA.\n", "missing frontmatter"},
		"unknown key":         {"---\nname: qa\ndescription: d\ntier: c\nmodel: gpt\n---\nbody\n", "field model not found"},
		"bad name":            {"---\nname: QA Team\ndescription: d\ntier: c\n---\nbody\n", "must match"},
		"no description":      {"---\nname: qa\ntier: c\n---\nbody\n", "description is required"},
		"no tier":             {"---\nname: qa\ndescription: d\n---\nbody\n", "tier is required"},
		"empty body":          {"---\nname: qa\ndescription: d\ntier: c\n---\n\n", "prompt body is empty"},
		"delegating reviewer": {"---\nname: qa\ndescription: d\ntier: c\nreviewer: true\ncan_delegate: true\n---\nbody\n", "reviewer cannot delegate"},
		"mcp without command": {"---\nname: qa\ndescription: d\ntier: c\nmcp_servers:\n  x:\n    args: [a]\n---\nbody\n", "command is required"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeRole(t, dir, "qa.md", tc.content)
			if _, err := LoadLibrary(dir); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
		})
	}
	dir := t.TempDir()
	if _, err := LoadLibrary(dir); err == nil {
		t.Error("an empty library must be rejected")
	}
	writeRole(t, dir, "a.md", "---\nname: qa\ndescription: d\ntier: c\n---\nbody\n")
	writeRole(t, dir, "b.md", "---\nname: qa\ndescription: d\ntier: c\n---\nbody\n")
	if _, err := LoadLibrary(dir); err == nil || !strings.Contains(err.Error(), "declared by both") {
		t.Errorf("duplicate role: err = %v", err)
	}
}

func TestFileLog_RoundTripAndTornLastLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	log, err := OpenFileLog(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := int64(1); i <= 3; i++ {
		if err := log.Append(Event{Seq: i, Type: EvTaskCreated, Task: "t1", Data: Data{Title: "x"}}); err != nil {
			t.Fatal(err)
		}
	}
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"seq":4,"type":"task.cr`) // the process died mid-write
	f.Close()
	evs, err := log.Read(1)
	if err != nil || len(evs) != 2 || evs[0].Seq != 2 || evs[1].Data.Title != "x" {
		t.Fatalf("Read(1) = %+v, %v; want events 2 and 3", evs, err)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Errorf("log mode = %v, want 0600", st.Mode().Perm())
	}
	// reopening after the crash cuts the torn tail, so later appends stay readable
	log.Close()
	if log, err = OpenFileLog(path); err != nil {
		t.Fatal(err)
	}
	log.Append(Event{Seq: 4, Type: EvTaskCompleted, Task: "t1"})
	if evs, err := log.Read(0); err != nil || len(evs) != 4 {
		t.Fatalf("after reopening: %d events, err %v; want 4", len(evs), err)
	}
	// a malformed line in the middle is corruption, not a torn tail
	f, _ = os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString("garbage\n" + `{"seq":6,"type":"x","data":{}}` + "\n")
	f.Close()
	if _, err := log.Read(0); err == nil || !strings.Contains(err.Error(), "malformed line 5") {
		t.Errorf("mid-file corruption: err = %v", err)
	}
}

func writeSkill(t *testing.T, root, dir, front string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, dir, "SKILL.md"), []byte("---\n"+front+"---\n\nBody.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadLibrary_ReadsSkillNames(t *testing.T) {
	dir := t.TempDir()
	writeRole(t, dir, "eng.md", "---\nname: eng\ndescription: d\ntier: c\nskills: [go-testing, secure-coding]\n---\nbody\n")
	lib, err := LoadLibrary(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(lib["eng"].SkillNames, ","); got != "go-testing,secure-coding" {
		t.Fatalf("SkillNames = %q", got)
	}
}

func TestLoadLibrary_RejectsBadSkillNames(t *testing.T) {
	for name, tc := range map[string]struct{ list, want string }{
		"bad name":  {"[Go Testing]", `skill "Go Testing" must match`},
		"duplicate": {"[go, go]", `skill "go" is listed twice`},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeRole(t, dir, "eng.md", "---\nname: eng\ndescription: d\ntier: c\nskills: "+tc.list+"\n---\nbody\n")
			if _, err := LoadLibrary(dir); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestResolveSkills_FillsEachRoleFromTheSkillsDir(t *testing.T) {
	root := t.TempDir()
	writeSkill(t, root, "go-testing", "name: go-testing\ndescription: Table tests in Go.\nlicense: MIT\nmetadata:\n  v: \"1\"\n")
	lib := map[string]*Role{
		"eng": {Name: "eng", SkillNames: []string{"go-testing"}},
		"ceo": {Name: "ceo"},
	}
	if err := ResolveSkills(lib, root); err != nil {
		t.Fatal(err)
	}
	s := lib["eng"].Skills
	if len(s) != 1 || s[0].Name != "go-testing" || s[0].Description != "Table tests in Go." ||
		s[0].Path != filepath.Join(root, "go-testing", "SKILL.md") || s[0].Dir != filepath.Join(root, "go-testing") {
		t.Fatalf("skills = %+v", s)
	}
	if len(lib["ceo"].Skills) != 0 {
		t.Fatalf("a role without skills got %+v", lib["ceo"].Skills)
	}
}

func TestResolveSkills_Rejections(t *testing.T) {
	for name, tc := range map[string]struct {
		setup func(root string) string
		want  string
	}{
		"no skills dir":  {func(string) string { return "" }, `role "eng" declares skills but swarm.yaml has no skills:`},
		"missing skill":  {func(r string) string { return r }, `role "eng": skill "go-testing": `},
		"name mismatch":  {func(r string) string { writeSkill(t, r, "go-testing", "name: other\ndescription: d\n"); return r }, `name "other" must equal the directory name "go-testing"`},
		"no description": {func(r string) string { writeSkill(t, r, "go-testing", "name: go-testing\n"); return r }, "description is required"},
		"no frontmatter": {func(r string) string {
			_ = os.MkdirAll(filepath.Join(r, "go-testing"), 0o755)
			_ = os.WriteFile(filepath.Join(r, "go-testing", "SKILL.md"), []byte("just text\n"), 0o600)
			return r
		}, "missing frontmatter"},
	} {
		t.Run(name, func(t *testing.T) {
			root := tc.setup(t.TempDir())
			lib := map[string]*Role{"eng": {Name: "eng", SkillNames: []string{"go-testing"}}}
			if err := ResolveSkills(lib, root); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestSystemPrompt_ListsSkillsByReference(t *testing.T) {
	plain := &Role{Prompt: "You are QA."}
	if got := plain.SystemPrompt(); got != "You are QA.\n" {
		t.Fatalf("a role without skills must keep its prompt as is, got %q", got)
	}
	r := &Role{Prompt: "You are QA.", Skills: []Skill{
		{Name: "go-testing", Description: "Table tests in Go.", Path: "/lib/skills/go-testing/SKILL.md"},
	}}
	got := r.SystemPrompt()
	for _, want := range []string{"You are QA.\n", "## Skills", "- go-testing: Table tests in Go. (/lib/skills/go-testing/SKILL.md)", "relative to"} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Body.") {
		t.Error("the skill body must never be inlined")
	}
}

func TestLoadRole_ReadsOneRoleFile(t *testing.T) {
	dir := t.TempDir()
	writeRole(t, dir, "old.md", "---\nname: qa\ndescription: d\ntier: c\nreviewer: true\n---\nOld QA.\n")
	r, err := LoadRole(filepath.Join(dir, "old.md"))
	if err != nil || r.Name != "qa" || !r.Reviewer || r.Prompt != "Old QA." {
		t.Fatalf("role %+v, err %v", r, err)
	}
	if _, err := LoadRole(filepath.Join(dir, "nope.md")); err == nil {
		t.Error("a missing file must be an error")
	}
}
