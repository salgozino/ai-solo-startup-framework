package main

import (
	"os"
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
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
