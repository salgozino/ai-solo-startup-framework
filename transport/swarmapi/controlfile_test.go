package swarmapi

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestControlFile_LivesOutsideTheRunDirWithPrivateModes(t *testing.T) {
	rt := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", rt)
	run := filepath.Join(t.TempDir(), "run")
	if err := os.MkdirAll(run, 0o700); err != nil {
		t.Fatal(err)
	}

	cf := ControlFile{Run: run, Addr: "127.0.0.1:1234", Token: "secret-token", PID: 42}
	if err := WriteControl(cf); err != nil {
		t.Fatal(err)
	}
	path, err := ControlPath(run)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(path, filepath.Join(rt, "asf", "runs")+string(os.PathSeparator)) {
		t.Errorf("control file at %s, want it under $XDG_RUNTIME_DIR/asf/runs", path)
	}
	if strings.HasPrefix(path, run) {
		t.Errorf("control file %s is inside the run directory", path)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("control file mode = %v, %v; want 0600", fi.Mode().Perm(), err)
	}
	if fi, err := os.Stat(filepath.Dir(path)); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("control dir mode = %v, %v; want 0700", fi.Mode().Perm(), err)
	}
	// nothing in the run directory carries the token
	filepath.Walk(run, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			if b, _ := os.ReadFile(p); strings.Contains(string(b), "secret-token") {
				t.Errorf("%s holds the token", p)
			}
		}
		return nil
	})

	got, err := ReadControl(run)
	if err != nil || got != cf {
		t.Fatalf("ReadControl = %+v, %v; want %+v", got, err, cf)
	}
	// a relative spelling of the same run resolves to the same file
	wd, _ := os.Getwd()
	t.Chdir(filepath.Dir(run))
	if got, err := ReadControl("run"); err != nil || got != cf {
		t.Errorf("ReadControl(relative) = %+v, %v", got, err)
	}
	t.Chdir(wd)

	list, err := ListControls()
	if err != nil || len(list) != 1 || list[0] != cf {
		t.Errorf("ListControls = %+v, %v", list, err)
	}
	if err := RemoveControl(run); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadControl(run); err == nil {
		t.Errorf("ReadControl after RemoveControl must fail")
	}
}

func TestControlFile_FallsBackToAPrivateTempDirWithoutXDG(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "")
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	dir, err := ControlDir()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(dir, tmp) {
		t.Errorf("fallback dir %s not under TMPDIR %s", dir, tmp)
	}
	fi, err := os.Stat(dir)
	if err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("fallback dir mode = %v, %v", fi.Mode().Perm(), err)
	}
}

func TestControlFile_TightensAnOpenDirAndRefusesASymlink(t *testing.T) {
	rt := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", rt)
	if err := os.MkdirAll(filepath.Join(rt, "asf", "runs"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.Chmod(filepath.Join(rt, "asf", "runs"), 0o755)
	dir, err := ControlDir()
	if err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
		t.Errorf("an existing open dir was not tightened: %v", fi.Mode().Perm())
	}

	rt2 := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", rt2)
	os.MkdirAll(filepath.Join(rt2, "asf"), 0o700)
	if err := os.Symlink(t.TempDir(), filepath.Join(rt2, "asf", "runs")); err != nil {
		t.Fatal(err)
	}
	if _, err := ControlDir(); err == nil {
		t.Errorf("a symlinked control dir must be refused")
	}
}

func TestListControls_SkipsMalformedFiles(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	dir, err := ControlDir()
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "junk.json"), []byte("{not json"), 0o600)
	os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o600)
	if err := WriteControl(ControlFile{Run: "/x/run", Addr: "a", Token: "t", PID: 1}); err != nil {
		t.Fatal(err)
	}
	list, err := ListControls()
	if err != nil || len(list) != 1 || list[0].Run != "/x/run" {
		t.Errorf("ListControls = %+v, %v", list, err)
	}
}
