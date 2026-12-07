package main

import (
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/machinarchy/machinarchy-agent/internal/rootexec"
)

// runExecutor is `machinarchy-agent executor`, the root executor service
// (ADR-0007), started by systemd with the accepted connection as stdin. It
// takes no path, key or other setting.
func runExecutor(args []string, stdin *os.File, stderr io.Writer) int {
	flags := flag.NewFlagSet("machinarchy-agent executor", flag.ContinueOnError)
	flags.SetOutput(stderr)
	activated := flags.Bool("socket-activated", false, "serve the one connection that systemd passed as stdin")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if !*activated || flags.NArg() != 0 || !rootexec.Supported() || os.Geteuid() != 0 {
		_, _ = fmt.Fprintln(stderr, "usage: machinarchy-agent executor --socket-activated (started by machinarchy-executor@.service, as root, on Linux)")
		return 2
	}
	accepted, err := net.FileConn(stdin)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "stdin is not a connection")
		return 2
	}
	conn, ok := accepted.(*net.UnixConn)
	if !ok {
		_, _ = fmt.Fprintln(stderr, "stdin is not a Unix connection")
		return 2
	}
	defer func() { _ = conn.Close() }()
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
	if err := rootexec.New(Version, stop).Serve(conn); err != nil {
		_, _ = fmt.Fprintf(stderr, "reply not delivered: %v\n", err)
		return 1
	}
	return 0
}
