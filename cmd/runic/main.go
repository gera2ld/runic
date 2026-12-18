package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"runic/internal/config"
	"runic/internal/db"
	"runic/internal/executor"
	"runic/internal/server"
)

var version = "dev"

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version", "--version", "-v":
			fmt.Printf("runic %s\n", version)
			return
		case "serve":
			cmdServe(os.Args[2:])
			return
		}
	}

	printUsage()
}

func resolveConfigPath(args []string) (string, bool, error) {
	path := os.Getenv("RUNIC_CONFIG")
	explicit := path != ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--config", "-c":
			if i+1 >= len(args) {
				return "", false, fmt.Errorf("flag %s requires a value", args[i])
			}
			path = args[i+1]
			explicit = true
			i++
		default:
			return "", false, fmt.Errorf("unknown argument: %s", args[i])
		}
	}
	if path == "" {
		path = "config.yml"
	}
	return path, explicit, nil
}

func cmdServe(args []string) {
	configPath, explicit, err := resolveConfigPath(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[error] %v\n", err)
		printUsage()
		os.Exit(1)
	}
	if explicit {
		if _, err := os.Stat(configPath); err != nil {
			fmt.Fprintf(os.Stderr, "[error] config file not found: %s\n", configPath)
			os.Exit(1)
		}
	}

	cfg, err := config.Load(configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[error] invalid config: %v\n", err)
		os.Exit(1)
	}

	database, err := db.Open(cfg.DBPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[error] failed to open database: %v\n", err)
		os.Exit(1)
	}
	defer database.Close()

	if n, err := database.MarkStaleRunning(); err != nil {
		fmt.Fprintf(os.Stderr, "[error] failed to clean up stale runs: %v\n", err)
	} else if n > 0 {
		fmt.Printf("[runic] marked %d run(s) left over from a previous process as INTERRUPTED\n", n)
	}

	// Register before starting anything, so an early SIGTERM still drains.
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	runner := executor.NewRunner(cfg, database)
	sched := executor.NewScheduler(runner, database, cfg.LogDir)
	sched.Start()

	srv := server.New(cfg, runner, database, sched)
	fmt.Printf("[server] listening on %s:%s\n", cfg.Host, cfg.Port)
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintf(os.Stderr, "[server] fatal: %v\n", err)
			os.Exit(1)
		}
	}()

	sig := <-sigCh
	shutdown(sig, sigCh, cfg.ShutdownTimeout, runner, sched, srv)
}

// shutdown stops new runs, waits for in-flight ones (up to timeoutSec, 0 =
// no limit, or until a second signal), interrupts what is left, then stops
// the HTTP server. The UI stays up while draining.
func shutdown(sig os.Signal, sigCh <-chan os.Signal, timeoutSec int, runner *executor.Runner, sched *executor.Scheduler, srv *http.Server) {
	fmt.Printf("[runic] received %v, waiting for running actions to finish (send again to interrupt them)\n", sig)
	runner.Close()
	sched.Stop()

	idle := make(chan struct{})
	go func() {
		runner.WaitIdle()
		close(idle)
	}()

	var deadline <-chan time.Time
	if timeoutSec > 0 {
		deadline = time.After(time.Duration(timeoutSec) * time.Second)
	}
	select {
	case <-idle:
		fmt.Println("[runic] all actions finished")
	case <-deadline:
		fmt.Printf("[runic] shutdown timeout (%ds) reached, interrupting running actions\n", timeoutSec)
	case s := <-sigCh:
		fmt.Printf("[runic] received %v again, interrupting running actions\n", s)
	}

	select {
	case <-idle:
	default:
		runner.Abort()
		select {
		case <-idle:
		case <-time.After(15 * time.Second):
			fmt.Fprintln(os.Stderr, "[runic] some actions did not stop in time")
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	srv.Shutdown(ctx)
}

func printUsage() {
	fmt.Printf(`runic %s

Usage:
  runic serve [--config <path>]   Start the server (default config: config.yml)
  runic version                   Show version information
`, version)
}
