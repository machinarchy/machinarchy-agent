// Command machinarchy-agent is the Machinarchy host agent.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/machinarchy/machinarchy-agent/internal/app"
	"github.com/machinarchy/machinarchy-agent/internal/config"
	"github.com/machinarchy/machinarchy-agent/internal/metrics"
	"github.com/machinarchy/machinarchy-agent/internal/rootexec"
	"github.com/machinarchy/machinarchy-agent/internal/state"
	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

// Set by release builds through -ldflags "-X main.Version=...".
var (
	Version   = "dev"
	Commit    = "unknown"
	BuildTime = "unknown"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "exec" {
		os.Exit(runExec(os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "executor" {
		os.Exit(runExecutor(os.Args[2:], os.Stdin, os.Stderr))
	}
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, os.Getenv))
}

func run(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	flags := flag.NewFlagSet("machinarchy-agent", flag.ContinueOnError)
	flags.SetOutput(stderr)
	showVersion := flags.Bool("version", false, "print version and exit")
	checkConfig := flags.Bool("check-config", false, "validate configuration and exit")
	showKey := flags.Bool("public-key", false, "print the agent's public identity key (creating state if needed) and exit")
	healthcheck := flags.Bool("healthcheck", false, "exit 0 if the agent is enrolled and holds an unexpired lease (container HEALTHCHECK)")
	mergeAllow := flags.String("merge-allow-list", "", "print the root executor's allow list in `file` with the lines on standard input added (install.sh)")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *showVersion {
		_, _ = fmt.Fprintf(stdout, "machinarchy-agent %s (commit %s, built %s, protocol v%d)\n", Version, Commit, BuildTime, agentv1.ProtocolVersion)
		return 0
	}
	if *mergeAllow != "" {
		if err := mergeAllowList(*mergeAllow, os.Stdin, stdout); err != nil {
			_, _ = fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}
	if *healthcheck {
		// Only the state file is needed (Q-24): the health check must work
		// where the full configuration and its secrets are not available.
		path, err := config.StateFilePath(getenv)
		if err == nil {
			err = state.Health(path, time.Now())
		}
		if err != nil {
			_, _ = fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}
	cfg, err := config.Load(getenv)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "invalid configuration: %v\n", err)
		return 2
	}
	if *checkConfig {
		_, _ = fmt.Fprintln(stdout, "configuration is valid")
		return 0
	}
	recorder := &metrics.Recorder{}
	logger := slog.New(metrics.Handler(slog.NewJSONHandler(stdout, &slog.HandlerOptions{Level: cfg.LogLevel}), recorder)).
		With("service", "machinarchy-agent", "version", Version)
	slog.SetDefault(logger)

	agent, err := app.New(cfg, Version, logger, recorder)
	if err != nil {
		logger.Error("agent failed to start", "error", err)
		return 1
	}
	if *showKey {
		_, _ = fmt.Fprintln(stdout, agentv1.EncodePublicKey(agent.PublicKey()))
		return 0
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	logger.Info("agent starting", "state_file", cfg.StateFile, "environment", cfg.Environment)
	if err := agent.Run(ctx); err != nil {
		logger.Error("agent stopped with an error", "error", err, "exit_code", exitCode(err))
		return exitCode(err)
	}
	logger.Info("agent stopped")
	return 0
}

// exitNeedsOperator (EX_CONFIG) marks an exit that a restart cannot fix: the
// controller rejected the token or revoked this agent. The systemd unit lists
// it in RestartPreventExitStatus so a revoked agent stays stopped.
const exitNeedsOperator = 78

func exitCode(err error) int {
	if app.NeedsOperator(err) {
		return exitNeedsOperator
	}
	return 1
}

// maxAllowInput bounds the list and the pasted lines that are merged into it.
const maxAllowInput = 64 << 10

// mergeAllowList writes the allow list at path, with the lines of stdin added
// to its marked block, to stdout. It writes no file.
func mergeAllowList(path string, stdin io.Reader, stdout io.Writer) error {
	read := func(reader io.Reader) (string, error) {
		data, err := io.ReadAll(io.LimitReader(reader, maxAllowInput+1))
		if err == nil && len(data) > maxAllowInput {
			err = errors.New("the allow list or the pasted lines are too large")
		}
		return string(data), err
	}
	file, err := os.Open(path) //nolint:gosec // G304: the operator names the file
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	list, err := read(file)
	if err != nil {
		return err
	}
	lines, err := read(stdin)
	if err != nil {
		return err
	}
	merged, err := rootexec.MergeAllowList(list, lines)
	if err != nil {
		return err
	}
	_, err = io.WriteString(stdout, merged)
	return err
}
