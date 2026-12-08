// Package main is the composition root for the company agent framework CLI.
// It provides the `materialize` command that reads company.yaml and starts
// one supervised agent goroutine per agent entry, serving the monitoring UI
// on the CEO supervisor's HTTP mux.
package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/salgozino/ai-solo-startup-framework/config"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintf(os.Stderr, "usage: company <command> [args]\n")
		fmt.Fprintf(os.Stderr, "commands:\n  materialize <company.yaml>\n  swarm <command>              run and steer a swarm (company swarm help)\n  dashboard [flags]            the swarm dashboard (company dashboard --help)\n")
		os.Exit(1)
	}

	switch os.Args[1] {
	case "materialize":
		if len(os.Args) < 3 {
			fmt.Fprintf(os.Stderr, "usage: company materialize <company.yaml>\n")
			os.Exit(1)
		}
		if err := runMaterialize(os.Args[2]); err != nil {
			fmt.Fprintf(os.Stderr, "materialize: %v\n", err)
			os.Exit(1)
		}
	case "swarm":
		if err := runSwarmCmd(os.Args[2:], os.Stdout, os.Stderr); err != nil {
			fmt.Fprintf(os.Stderr, "swarm: %v\n", err)
			os.Exit(1)
		}
	case "dashboard":
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		if err := runDashboardCmd(ctx, os.Args[2:], os.Stdout, os.Stderr); err != nil {
			fmt.Fprintf(os.Stderr, "dashboard: %v\n", err)
			stop()
			os.Exit(1)
		}
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n", os.Args[1])
		os.Exit(1)
	}
}

// runMaterialize parses the company.yaml at path, starts one Supervisor goroutine per
// agent with injected Provider and Gateway, and serves the monitoring UI on the CEO's mux.
// It blocks until SIGINT or SIGTERM is received.
// loadEnvFiles loads .env from the current directory and from the directory of the config
// file, in that order. The real environment always wins, and the first file to define a
// variable wins over the second. It reports variable NAMES only, never values.
func loadEnvFiles(configPath string, out io.Writer) error {
	seen := map[string]bool{}
	for _, dir := range []string{".", filepath.Dir(configPath)} {
		path, err := filepath.Abs(filepath.Join(dir, ".env"))
		if err != nil || seen[path] {
			continue
		}
		seen[path] = true
		set, err := config.LoadDotEnv(path)
		if err != nil {
			return err
		}
		if len(set) == 0 {
			continue
		}
		fmt.Fprintf(out, "env: loaded %s from %s\n", strings.Join(set, ", "), path)
		if st, err := os.Stat(path); err == nil && st.Mode().Perm()&0o077 != 0 {
			fmt.Fprintf(out, "env: warning: %s is readable by other users (mode %04o); run `chmod 600` on it\n", path, st.Mode().Perm())
		}
	}
	return nil
}

func runMaterialize(yamlPath string) error {
	if err := loadEnvFiles(yamlPath, os.Stderr); err != nil {
		return err
	}
	cfg, err := config.Load(yamlPath)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	runtimes, err := materializeAgents(cfg, wireOptions{})
	if err != nil {
		return err
	}

	if len(runtimes) == 0 {
		return fmt.Errorf("no agents defined in %s", yamlPath)
	}

	// Wire monitoring UI on the CEO's (first) supervisor mux.
	// The CEO is always first; company.yaml convention puts ceo first.
	ceoBind := os.Getenv("COMPANY_UI_ADDR")
	if ceoBind == "" {
		ceoBind = "127.0.0.1:8080"
	}
	ceoHandler := newCompanyUIHandler(runtimes)

	uiMux := http.NewServeMux()
	ceoHandler.Register(uiMux)

	uiSrv := &http.Server{Addr: ceoBind, Handler: uiMux}
	go func() {
		fmt.Fprintf(os.Stderr, "ui: monitoring server listening on %s\n", ceoBind)
		if err := uiSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			fmt.Fprintf(os.Stderr, "ui: server error: %v\n", err)
		}
	}()

	// Block until signal.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig

	fmt.Fprintf(os.Stderr, "shutting down...\n")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ceoHandler.Shutdown()
	_ = uiSrv.Shutdown(ctx)
	for _, rt := range runtimes {
		_ = rt.srv.Shutdown(ctx)
	}
	// All runtimes share the same MCP server instance; shut it down once.
	if runtimes[0].mcpSrv != nil {
		_ = runtimes[0].mcpSrv.Shutdown(ctx)
	}
	return nil
}
