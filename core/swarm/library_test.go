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
