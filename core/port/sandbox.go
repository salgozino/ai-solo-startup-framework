package port

import (
	"context"
	"os/exec"
)

// Sandbox confines one provider CLI process (a turn). The composition root builds one per
// turn; adapters only call Confine and TempDir.
type Sandbox interface {
	// Wrap rewrites cmd, whose Path, Args, Dir and Env (nil = inherit) are already set, so
	// that it runs inside the sandbox.
	Wrap(cmd *exec.Cmd) error
	// TempDir is where an adapter writes the files the CLI must read (an extension, an MCP
	// config). It is visible inside the sandbox at the same path.
	TempDir() string
}

type sandboxKey struct{}

// WithSandbox returns a context that asks RunTask to run its CLI inside s.
func WithSandbox(ctx context.Context, s Sandbox) context.Context {
	return context.WithValue(ctx, sandboxKey{}, s)
}

// Confine wraps cmd in the context's sandbox, if any. Call it right before cmd.Start.
func Confine(ctx context.Context, cmd *exec.Cmd) error {
	if s, ok := ctx.Value(sandboxKey{}).(Sandbox); ok && s != nil {
		return s.Wrap(cmd)
	}
	return nil
}

// TempDir is the directory for the files an adapter hands its CLI: the sandbox's when there
// is one, otherwise "" (os.CreateTemp's default).
func TempDir(ctx context.Context) string {
	if s, ok := ctx.Value(sandboxKey{}).(Sandbox); ok && s != nil {
		return s.TempDir()
	}
	return ""
}
