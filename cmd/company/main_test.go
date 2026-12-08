package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestMain keeps the swarm tests from writing their "last run" pointer into the source
// tree: it once ended up committed.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "swarm-home-")
	if err != nil {
		panic(err)
	}
	swarmHome = dir
	// and their control files out of the real $XDG_RUNTIME_DIR
	os.Setenv("XDG_RUNTIME_DIR", filepath.Join(dir, "xdg"))
	// and the owner's real Engram out of every run they start
	engramPath = func() (string, error) { return "", os.ErrNotExist }
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
