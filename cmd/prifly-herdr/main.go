//go:build linux

// Command prifly-herdr runs PriFly's private HerdR server, as its own user, and lets the controller use it through a
// socket. It starts one server, always fresh, and ends when that server ends: whoever supervises it starts it again.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/signal"
	"strconv"
	"syscall"

	"github.com/blac9216/PriFly/internal/herdr"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stderr))
}

func run(ctx context.Context, args []string, log *os.File) int {
	flags := flag.NewFlagSet("prifly-herdr", flag.ContinueOnError)
	flags.SetOutput(log)
	program := flags.String("herdr", "", "the pinned HerdR program")
	private := flags.String("private", "", "HerdR's private directory")
	socket := flags.String("socket", "", "the socket for the controller")
	var controller, launcherUser uint32
	user := func(to *uint32, name, use string) {
		flags.Func(name, use, func(text string) error {
			n, err := strconv.ParseUint(text, 10, 32) // a larger number would become another user
			*to = uint32(n)
			return err
		})
	}
	user(&controller, "controller", "the controller's user")
	user(&launcherUser, "launcher", "the user that runs the launcher")
	attach := flags.String("launcher-program", "", "the program that a pane runs")
	launcherSocket := flags.String("launcher-socket", "", "the launcher's socket")
	if err := flags.Parse(args); err != nil || flags.NArg() > 0 {
		fmt.Fprintf(log, "prifly-herdr: it takes only its settings: %v %q\n", err, flags.Args())
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintf(log, "prifly-herdr: not started: %v\n", err)
		return 1
	}
	if own := uint32(os.Getuid()); controller == 0 || controller == own || launcherUser == 0 || launcherUser == own || launcherUser == controller {
		return fail(fmt.Errorf("the controller (%d), the launcher (%d) and prifly-herdr (%d) need users of their own", controller, launcherUser, own))
	}
	server, err := herdr.Launch(ctx, *program, *private, log)
	if err != nil {
		return fail(err)
	}
	listener, err := listen(*socket)
	if err != nil {
		server.Stop()
		return fail(err)
	}
	service := herdr.Service{Client: server.Client, Controller: controller,
		Attach: []string{*attach, "attach", "-socket=" + *launcherSocket, fmt.Sprintf("-launcher=%d", launcherUser)}}
	served := make(chan error, 1)
	go func() { served <- service.Serve(listener) }()
	fmt.Fprintf(log, "prifly-herdr: ready: HerdR %s, process %d\n", herdr.Version, server.Process.PID)
	select {
	case <-server.Died():
		fmt.Fprintf(log, "prifly-herdr: the server died: %s\n", server.Stop())
	case err := <-served:
		fmt.Fprintf(log, "prifly-herdr: the controller can't connect any more: %v; %s\n", err, server.Stop())
	case <-ctx.Done():
		fmt.Fprintf(log, "prifly-herdr: stopped: %s\n", server.Stop())
		return 0
	}
	return 1
}

// listen takes the place of a socket that a killed prifly-herdr left. Launch has made sure that no other one runs.
func listen(socket string) (net.Listener, error) {
	if err := os.Remove(socket); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return nil, err
	}
	return listener, os.Chmod(socket, 0o666) // the service checks who connects
}
