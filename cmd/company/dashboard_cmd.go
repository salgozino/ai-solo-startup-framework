package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/salgozino/ai-solo-startup-framework/dashboard"
)

const dashboardUsage = `usage: company dashboard [flags]

Serves the swarm dashboard: every run under --runs (and every live run anywhere), live or
finished, with the approvals inbox and the operator controls.

  --addr 127.0.0.1:7777   where to listen (loopback only unless --allow-remote)
  --runs DIR              a directory of runs; repeatable (default ./.swarm/runs)
  --open                  open the dashboard in the browser
  --allow-remote          accept a non-loopback --addr (anyone who gets the URL can steer your swarms)
`

// stringList is a repeatable string flag.
type stringList []string

func (l *stringList) String() string     { return strings.Join(*l, ",") }
func (l *stringList) Set(v string) error { *l = append(*l, v); return nil }

// openBrowser is a variable so tests do not open one.
var openBrowser = func(url string) error {
	name := "xdg-open"
	if runtime.GOOS == "darwin" {
		name = "open"
	}
	return exec.Command(name, url).Start()
}

func runDashboardCmd(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("dashboard", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, dashboardUsage) }
	addr := fs.String("addr", "127.0.0.1:7777", "listen address")
	var roots stringList
	fs.Var(&roots, "runs", "runs directory (repeatable)")
	open := fs.Bool("open", false, "open the browser")
	remote := fs.Bool("allow-remote", false, "accept a non-loopback address")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		fs.Usage()
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	host, _, err := net.SplitHostPort(*addr)
	if err != nil {
		return fmt.Errorf("--addr %q: %w", *addr, err)
	}
	if ip := net.ParseIP(host); !*remote && host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return fmt.Errorf("--addr %s is not a loopback address; pass --allow-remote to listen there anyway", *addr)
	}
	if len(roots) == 0 {
		roots = stringList{filepath.Join(swarmHome, "runs")}
	}
	for i, r := range roots {
		if roots[i], err = filepath.Abs(r); err != nil {
			return err
		}
	}
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return err
	}
	srv := &dashboard.Server{Reg: &dashboard.Registry{Roots: roots}, Token: hex.EncodeToString(b), AnyHost: *remote}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		if errors.Is(err, syscall.EADDRINUSE) {
			return fmt.Errorf("%s is taken: is a dashboard already running? (%w)", *addr, err)
		}
		return err
	}
	bound := ln.Addr().String()
	if host == "localhost" {
		bound = "localhost:" + portOf(bound)
	}
	remove, err := dashboard.Announce(bound)
	if err != nil {
		fmt.Fprintf(stderr, "dashboard: could not record itself for `swarm run` links: %v\n", err)
	}
	defer remove()
	url := "http://" + bound + "/?token=" + srv.Token
	fmt.Fprintf(stdout, "dashboard: %s\nruns from: %s (and every live run)\n", url, strings.Join(roots, ", "))
	if *remote {
		fmt.Fprintln(stdout, "warning: listening beyond loopback; anyone with this URL can approve plans and steer your swarms")
	}
	if *open {
		if err := openBrowser(url); err != nil {
			fmt.Fprintf(stderr, "dashboard: could not open a browser: %v\n", err)
		}
	}
	return srv.Serve(ctx, ln)
}

func portOf(hostport string) string {
	_, p, _ := net.SplitHostPort(hostport)
	return p
}
