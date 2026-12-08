//go:build !unix

package claudecode

import "os/exec"

func configureProcessTree(*exec.Cmd) (stop func()) { return func() {} }
