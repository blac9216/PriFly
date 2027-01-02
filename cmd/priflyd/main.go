//go:build linux

// Command priflyd is the PriFly controller process: "priflyd <settings-file>". It reports build/schema identity at startup, runs
// internal/app's program, and performs a bounded shutdown on SIGINT/SIGTERM.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/blac9216/PriFly/internal/app"
	"github.com/blac9216/PriFly/internal/buildinfo"
	"github.com/blac9216/PriFly/internal/controller"
)

func main() {
	p, err := program(os.Args[1:], os.Stderr)
	if err == nil {
		err = p.Start()
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "priflyd can't start: %v\n", err)
		os.Exit(2)
	}
	os.Exit(mainImpl(os.Stderr, p.Stop))
}

// mainImpl registers SIGINT/SIGTERM before printing the startup line (tests
// rely on that order), then maps the bounded shutdown result to an exit code.
func mainImpl(stderr io.Writer, hook func(context.Context) error) int {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	fmt.Fprintf(stderr, "priflyd starting: %s\n", buildinfo.Current().String())

	if err := controller.Run(ctx, controller.DefaultShutdownBound, hook); err != nil {
		fmt.Fprintf(stderr, "priflyd shutdown error: %v\n", err)
		return 1
	}
	fmt.Fprintln(stderr, "priflyd stopped cleanly")
	return 0
}

func program(args []string, stderr io.Writer) (*app.Program, error) {
	if len(args) != 1 {
		return nil, errors.New("want one argument, the settings file")
	}
	s, err := app.Read(args[0])
	return &app.Program{Settings: s, Every: 10 * time.Minute, Log: func(s string) { fmt.Fprintf(stderr, "priflyd: %q\n", s) }}, err
}
