//go:build linux

// Command prifly-herdr runs PriFly's private HerdR server, as its own user. It starts one server, always fresh, and
// ends when that server ends: whoever supervises it starts it again.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/blac9216/PriFly/internal/herdr"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stderr))
}

func run(ctx context.Context, args []string, log *os.File) int {
	if len(args) != 2 {
		fmt.Fprintln(log, "usage: prifly-herdr HERDR-PROGRAM PRIVATE-DIRECTORY")
		return 2
	}
	server, err := herdr.Launch(ctx, args[0], args[1], log)
	if err != nil {
		fmt.Fprintf(log, "prifly-herdr: not started: %v\n", err)
		return 1
	}
	fmt.Fprintf(log, "prifly-herdr: ready: HerdR %s, process %d\n", herdr.Version, server.Process.PID)
	select {
	case <-server.Died():
		fmt.Fprintf(log, "prifly-herdr: the server died: %s\n", server.Stop())
		return 1
	case <-ctx.Done():
		fmt.Fprintf(log, "prifly-herdr: stopped: %s\n", server.Stop())
		return 0
	}
}
