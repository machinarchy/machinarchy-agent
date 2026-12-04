package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/machinarchy/machinarchy-agent/internal/ephemeral"
)

// runExec is `machinarchy-agent exec`, ephemeral mode (ADR-0006). It reads no
// environment configuration, state file or broker setting.
func runExec(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("machinarchy-agent exec", flag.ContinueOnError)
	flags.SetOutput(stderr)
	stdio := flags.Bool("stdio", false, "read one signed request on stdin and reply on stdout")
	hostID := flags.String("host-id", "", "host ID the request must be addressed to")
	stateRoot := flags.String("state-root", "", "absolute state directory (default ~/.local/state/machinarchy)")
	supervise := flags.String("supervise", "", "internal: supervise the detached run in this directory")
	if err := flags.Parse(args); err != nil {
		return ephemeral.ExitUsage
	}
	if *supervise != "" && !*stdio && flags.NArg() == 0 {
		return ephemeral.Supervise(*supervise)
	}
	if !*stdio || *supervise != "" || flags.NArg() != 0 {
		_, _ = fmt.Fprintln(stderr, "usage: machinarchy-agent exec --stdio --host-id ID [--state-root DIR]")
		return ephemeral.ExitUsage
	}
	// Caught, not ignored, so the programs started here get the defaults. With
	// SIGPIPE caught, writing to a closed session returns an error instead of
	// killing the executor before it has stopped the program.
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, syscall.SIGHUP, syscall.SIGINT, syscall.SIGTERM, syscall.SIGPIPE)
	defer signal.Stop(signals)
	stop := make(chan struct{})
	go func() {
		for received := range signals {
			if received != syscall.SIGPIPE {
				close(stop)
				return
			}
		}
	}()
	return ephemeral.Run(ephemeral.Options{
		HostID: *hostID, StateRoot: *stateRoot, Version: Version, Stdin: stdin, Stdout: stdout, Stop: stop,
	})
}
