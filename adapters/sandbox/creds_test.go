package sandbox

import (
	"os"
	"path/filepath"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o700)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readFile(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return "<missing>"
	}
	return string(b)
}

func TestCredential_CopiesInAndSyncsBackOnlyValidChanges(t *testing.T) {
	dir := t.TempDir()
	real, priv := filepath.Join(dir, "real", "auth.json"), filepath.Join(dir, "run", "auth.json")
	writeFile(t, real, `{"anthropic":{"refresh":"r1"}}`)
	c := &Credential{Real: real, Private: priv}
	if err := c.Seed(); err != nil {
		t.Fatal(err)
	}
	if readFile(priv) != `{"anthropic":{"refresh":"r1"}}` {
		t.Fatalf("private copy = %q", readFile(priv))
	}
	if fi, _ := os.Stat(priv); fi.Mode().Perm() != 0o600 {
		t.Errorf("private mode %v", fi.Mode().Perm())
	}
	// nothing changed: nothing is written back
	before, _ := os.Stat(real)
	if err := c.SyncBack(); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.Stat(real); !after.ModTime().Equal(before.ModTime()) {
		t.Errorf("an unchanged credential was rewritten")
	}
	// the CLI refreshed its token inside the sandbox: the user's login follows
	writeFile(t, priv, `{"anthropic":{"refresh":"r2"}}`)
	if err := c.SyncBack(); err != nil {
		t.Fatal(err)
	}
	if readFile(real) != `{"anthropic":{"refresh":"r2"}}` {
		t.Errorf("real after a refresh = %q", readFile(real))
	}
	if fi, _ := os.Stat(real); fi.Mode().Perm() != 0o600 {
		t.Errorf("real mode %v", fi.Mode().Perm())
	}
	// garbage, or a different set of providers, never reaches the real file
	for _, bad := range []string{`not json`, `[1,2]`, `{"anthropic":{},"evil":{}}`, `{}`} {
		writeFile(t, priv, bad)
		if err := c.SyncBack(); err == nil {
			t.Errorf("SyncBack accepted %q", bad)
		}
		if readFile(real) != `{"anthropic":{"refresh":"r2"}}` {
			t.Errorf("real was overwritten with %q", readFile(real))
		}
	}
	// the user logged in again outside: the next turn gets the new credential
	writeFile(t, real, `{"anthropic":{"refresh":"r3"}}`)
	if err := c.Seed(); err != nil {
		t.Fatal(err)
	}
	if readFile(priv) != `{"anthropic":{"refresh":"r3"}}` {
		t.Errorf("private after a new login = %q", readFile(priv))
	}
}

func TestCredential_MissingRealFileIsNotAnError(t *testing.T) {
	dir := t.TempDir()
	c := &Credential{Real: filepath.Join(dir, "none.json"), Private: filepath.Join(dir, "run", "none.json")}
	if err := c.Seed(); err != nil {
		t.Errorf("Seed: %v", err)
	}
	if err := c.SyncBack(); err != nil {
		t.Errorf("SyncBack: %v", err)
	}
}

func TestProviderConfig_PiAndClaude(t *testing.T) {
	home, run := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(home, ".pi", "agent", "auth.json"), `{"anthropic":{}}`)
	writeFile(t, filepath.Join(home, ".pi", "agent", "models.json"), `{"providers":{}}`)
	writeFile(t, filepath.Join(home, ".pi", "agent", "extensions", "x.ts"), `evil`)
	pc, err := NewProviderConfig("pi", run, home, nil)
	if err != nil {
		t.Fatal(err)
	}
	if pc.Dir != filepath.Join(run, "sandbox", "pi-agent") || len(pc.Env) != 1 || pc.Env[0] != "PI_CODING_AGENT_DIR="+pc.Dir {
		t.Errorf("pi config = %+v", pc)
	}
	if readFile(filepath.Join(pc.Dir, "auth.json")) != `{"anthropic":{}}` || readFile(filepath.Join(pc.Dir, "models.json")) != `{"providers":{}}` {
		t.Errorf("pi files not copied")
	}
	if _, err := os.Stat(filepath.Join(pc.Dir, "extensions")); err == nil {
		t.Errorf("only the listed files are copied, not extensions")
	}
	// PI_CODING_AGENT_DIR picks the real directory
	alt := filepath.Join(home, "alt")
	writeFile(t, filepath.Join(alt, "auth.json"), `{"openai":{}}`)
	pc, _ = NewProviderConfig("pi", t.TempDir(), home, map[string]string{"PI_CODING_AGENT_DIR": alt})
	if readFile(filepath.Join(pc.Dir, "auth.json")) != `{"openai":{}}` {
		t.Errorf("PI_CODING_AGENT_DIR not honoured")
	}

	writeFile(t, filepath.Join(home, ".claude", ".credentials.json"), `{"claudeAiOauth":{}}`)
	writeFile(t, filepath.Join(home, ".claude.json"), `{"userID":"u"}`)
	pc, err = NewProviderConfig("claude-code", run, home, nil)
	if err != nil {
		t.Fatal(err)
	}
	if pc.Env[0] != "CLAUDE_CONFIG_DIR="+pc.Dir || readFile(filepath.Join(pc.Dir, ".credentials.json")) != `{"claudeAiOauth":{}}` ||
		readFile(filepath.Join(pc.Dir, ".claude.json")) != `{"userID":"u"}` {
		t.Errorf("claude config = %+v", pc)
	}
	// with CLAUDE_CONFIG_DIR, .claude.json lives inside it
	cd := filepath.Join(home, "cc")
	writeFile(t, filepath.Join(cd, ".credentials.json"), `{"k":1}`)
	writeFile(t, filepath.Join(cd, ".claude.json"), `{"userID":"v"}`)
	pc, _ = NewProviderConfig("claude-code", t.TempDir(), home, map[string]string{"CLAUDE_CONFIG_DIR": cd})
	if readFile(filepath.Join(pc.Dir, ".claude.json")) != `{"userID":"v"}` {
		t.Errorf("CLAUDE_CONFIG_DIR not honoured")
	}
	if _, err := NewProviderConfig("opencode", run, home, nil); err == nil {
		t.Errorf("an unsupported provider must be refused")
	}
}
