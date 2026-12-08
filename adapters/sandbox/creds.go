package sandbox

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Credential is a provider CLI's credential file, with a private copy inside the run. The
// CLI inside the sandbox reads and rewrites the copy (an OAuth refresh); the user's real
// file is never writable inside. Seed and SyncBack move changes across, from outside.
type Credential struct {
	Real, Private string

	mu   sync.Mutex
	last [32]byte // what both files held after the last move
}

// Seed copies the real file into the private copy when the real one changed since the last
// move (first use, or the user logged in again). A missing real file is not an error.
func (c *Credential) Seed() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	real, err := os.ReadFile(c.Real)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if sha256.Sum256(real) == c.last {
		return nil
	}
	if err := writeAtomic(c.Private, real); err != nil {
		return err
	}
	c.last = sha256.Sum256(real)
	return nil
}

// SyncBack copies the private copy back to the real file when it changed, is a JSON object
// and has the same top-level keys as the real one: a refreshed token follows, garbage or a
// different set of accounts does not.
func (c *Credential) SyncBack() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	priv, err := os.ReadFile(c.Private)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	sum := sha256.Sum256(priv)
	if sum == c.last {
		return nil
	}
	real, err := os.ReadFile(c.Real)
	if err != nil {
		return fmt.Errorf("credential %s: %w", c.Real, err)
	}
	pk, err := topKeys(priv)
	if err != nil {
		return fmt.Errorf("credential %s: the copy in the run is not a JSON object; not copied back", filepath.Base(c.Real))
	}
	rk, err := topKeys(real)
	if err == nil && pk != rk {
		return fmt.Errorf("credential %s: the copy in the run has different accounts (%s vs %s); not copied back", filepath.Base(c.Real), pk, rk)
	}
	if bytes.Equal(priv, real) {
		c.last = sum
		return nil
	}
	unlock := lockBeside(c.Real)
	defer unlock()
	if err := writeAtomic(c.Real, priv); err != nil {
		return err
	}
	c.last = sum
	return nil
}

func topKeys(b []byte) (string, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil || m == nil {
		return "", errors.New("not a JSON object")
	}
	if len(m) == 0 {
		return "", errors.New("empty")
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return strings.Join(keys, ","), nil
}

// lockBeside takes the "<file>.lock" directory lock pi uses for its own files, waiting a
// little for a CLI that holds it; it returns the release function. Best effort.
func lockBeside(path string) func() {
	lock := path + ".lock"
	for i := 0; i < 20; i++ {
		if os.Mkdir(lock, 0o700) == nil {
			return func() { os.Remove(lock) }
		}
		time.Sleep(100 * time.Millisecond)
	}
	return func() {}
}

// writeAtomic writes b to path (0600) through a temp file in the same directory.
func writeAtomic(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// ProviderConfig is a provider CLI's private config directory in a run.
type ProviderConfig struct {
	Dir   string        // mounted writable in the provider's turns
	Env   []string      // points the CLI at Dir
	Creds []*Credential // synced around every turn
}

// NewProviderConfig prepares <run>/sandbox/<name> for provider ("pi" or "claude-code"),
// copying in only what the CLI needs to run: its credential (synced) and a few settings
// files (copied once). env holds PI_CODING_AGENT_DIR / CLAUDE_CONFIG_DIR as the user set them.
func NewProviderConfig(provider, runDir, home string, env map[string]string) (*ProviderConfig, error) {
	var dir, realDir, cred string
	var once [][2]string // real -> private, copied when missing
	switch provider {
	case "pi":
		realDir = env["PI_CODING_AGENT_DIR"]
		if realDir == "" {
			realDir = filepath.Join(home, ".pi", "agent")
		}
		dir = filepath.Join(runDir, "sandbox", "pi-agent")
		cred = "auth.json"
		for _, f := range []string{"models.json", "settings.json"} {
			once = append(once, [2]string{filepath.Join(realDir, f), filepath.Join(dir, f)})
		}
	case "claude-code":
		realDir = env["CLAUDE_CONFIG_DIR"]
		state := filepath.Join(realDir, ".claude.json")
		if realDir == "" {
			realDir = filepath.Join(home, ".claude")
			state = filepath.Join(home, ".claude.json")
		}
		dir = filepath.Join(runDir, "sandbox", "claude")
		cred = ".credentials.json"
		once = append(once, [2]string{state, filepath.Join(dir, ".claude.json")})
	default:
		return nil, fmt.Errorf("the sandbox supports the pi and claude-code providers, not %q", provider)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	for _, f := range once {
		if _, err := os.Stat(f[1]); err == nil {
			continue
		}
		if b, err := os.ReadFile(f[0]); err == nil {
			if err := writeAtomic(f[1], b); err != nil {
				return nil, err
			}
		}
	}
	c := &Credential{Real: filepath.Join(realDir, cred), Private: filepath.Join(dir, cred)}
	if err := c.Seed(); err != nil {
		return nil, err
	}
	name := "PI_CODING_AGENT_DIR"
	if provider == "claude-code" {
		name = "CLAUDE_CONFIG_DIR"
	}
	return &ProviderConfig{Dir: dir, Env: []string{name + "=" + dir}, Creds: []*Credential{c}}, nil
}
