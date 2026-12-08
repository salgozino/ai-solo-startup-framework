package swarmapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ControlFile is how other processes (the CLI, the dashboard) reach a running swarm: the
// address of its control API and the bearer token.
//
// It lives outside the run directory, in $XDG_RUNTIME_DIR/asf/runs/<hash of the run path>.json
// (0600, directory 0700). The run directory is where the agents work, so a token there was a
// `cat` away from an agent approving its own plan. The agents still run as the same Linux user
// with a shell, so a file they could find is not truly out of their reach: this keeps the token
// out of the paths they are pointed at, it does not sandbox them.
type ControlFile struct {
	Run   string `json:"run"` // absolute run directory
	Addr  string `json:"addr"`
	Token string `json:"token"`
	PID   int    `json:"pid"`
}

// ControlDir returns the private directory that holds the control files, creating it if
// needed. Without $XDG_RUNTIME_DIR it falls back to <tmp>/asf-<uid>/runs. A symlink or a
// directory owned by someone else is refused; an open mode is tightened to 0700.
func ControlDir() (string, error) {
	base := os.Getenv("XDG_RUNTIME_DIR")
	var dir string
	if base != "" {
		dir = filepath.Join(base, "asf", "runs")
	} else {
		dir = filepath.Join(os.TempDir(), "asf-"+strconv.Itoa(os.Getuid()), "runs")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("swarm control dir: %w", err)
	}
	for _, d := range []string{filepath.Dir(dir), dir} {
		fi, err := os.Lstat(d)
		if err != nil {
			return "", fmt.Errorf("swarm control dir: %w", err)
		}
		if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			return "", fmt.Errorf("swarm control dir: %s is not a plain directory", d)
		}
		if uid, ok := ownerUID(fi); ok && uid != os.Getuid() {
			return "", fmt.Errorf("swarm control dir: %s is owned by another user", d)
		}
		if fi.Mode().Perm() != 0o700 {
			if err := os.Chmod(d, 0o700); err != nil {
				return "", fmt.Errorf("swarm control dir: %w", err)
			}
		}
	}
	return dir, nil
}

// RunKey is the short stable key of a run: the first 16 hex digits of the SHA-256 of its
// absolute directory. It names the run's control file and the run in the dashboard's URLs.
func RunKey(runDir string) (string, error) {
	abs, err := filepath.Abs(runDir)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(abs))
	return hex.EncodeToString(sum[:8]), nil
}

// ControlPath is the control file of the run in runDir.
func ControlPath(runDir string) (string, error) {
	key, err := RunKey(runDir)
	if err != nil {
		return "", err
	}
	dir, err := ControlDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, key+".json"), nil
}

// WriteControl writes cf atomically (0600). cf.Run is made absolute.
func WriteControl(cf ControlFile) error {
	abs, err := filepath.Abs(cf.Run)
	if err != nil {
		return err
	}
	cf.Run = abs
	path, err := ControlPath(abs)
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(cf, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".control-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path) // CreateTemp makes it 0600
}

// ReadControl reads the control file of the run in runDir.
func ReadControl(runDir string) (ControlFile, error) {
	var cf ControlFile
	path, err := ControlPath(runDir)
	if err != nil {
		return cf, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return cf, err
	}
	return cf, json.Unmarshal(b, &cf)
}

// RemoveControl removes the control file of the run in runDir; a missing file is fine.
func RemoveControl(runDir string) error {
	path, err := ControlPath(runDir)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// ListControls returns every readable control file. A file that does not parse is skipped:
// one torn file must not hide the other runs.
func ListControls() ([]ControlFile, error) {
	dir, err := ControlDir()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []ControlFile
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var cf ControlFile
		if json.Unmarshal(b, &cf) != nil || cf.Run == "" {
			continue
		}
		out = append(out, cf)
	}
	return out, nil
}
