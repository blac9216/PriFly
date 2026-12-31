//go:build linux

// Command prifly-launcher is the only program of the stack that reaches the container engine. "serve" is the service.
// "attach" runs in an attempt's pane, as HerdR's user, and shows the attempt's output there.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"net"
	"os"
	"strconv"
	"syscall"
	"time"

	"github.com/blac9216/PriFly/internal/buildinfo"
	"github.com/blac9216/PriFly/internal/launcher"
	"github.com/blac9216/PriFly/internal/workspaces"
)

const pause = 2 * time.Second // between two tries to reach the launcher

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "prifly-launcher: %v\r\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("use serve or attach")
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	socket := flags.String("socket", "", "the launcher's socket")
	user := func(to *uint32, name, use string) {
		flags.Func(name, use, func(text string) error {
			n, err := strconv.ParseUint(text, 10, 32) // a larger number would become another user
			*to = uint32(n)
			return err
		})
	}
	switch args[0] {
	case "attach":
		var owner uint32
		user(&owner, "launcher", "the user that runs the launcher")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 2 || owner == 0 {
			return errors.New("name the launcher's user, the attempt and its container's ID")
		}
		launcher.Quiet(int(os.Stdin.Fd()))
		return launcher.Launcher{Socket: *socket, User: owner}.Show(context.Background(), os.Stdout, flags.Arg(0), flags.Arg(1), pause)
	case "serve":
		engine := flags.String("engine", "", "the engine's socket")
		permits := flags.String("permits", "", "the folder of the permits")
		var seen launcher.Sockets
		flags.StringVar(&seen.Engine, "host-engine", "", "the engine's socket, as the engine sees it")
		flags.StringVar(&seen.HerdR, "host-herdr", "", "HerdR's socket, as the engine sees it")
		flags.StringVar(&seen.Launcher, "host-socket", "", "the launcher's socket, as the engine sees it")
		var folders workspaces.Folders
		flags.StringVar(&folders.Root, "folders", "", "PriFly's folder, with what attempts get, as the engine sees it")
		flags.StringVar(&folders.Host, "host", "", "where the host's own / is mounted")
		var users launcher.Users
		user(&users.Controller, "controller", "the controller's user")
		user(&users.HerdR, "herdr", "HerdR's user")
		user(&users.Pilot, "pilot", "Pilot's user, or nothing")
		user(&users.First, "first", "the first user for attempts")
		user(&users.Last, "last", "the last user for attempts")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		} else if flags.NArg() > 0 {
			return fmt.Errorf("%q is not a setting", flags.Arg(0))
		}
		folders.Trusted = []int{int(users.Controller)} // it makes the folders
		client, err := launcher.New(*engine, seen)
		if err != nil {
			return err
		}
		s := &launcher.Service{Engine: client, Permits: launcher.Permits(*permits), Users: users, Folders: &workspaces.Handover{Folders: folders, Keeper: int(users.Controller)}}
		groups, err := os.Getgroups()
		if err != nil {
			return err
		}
		if err := s.Check(uint32(os.Getuid()), append(groups, os.Getgid())...); err != nil {
			return err
		}
		if _, err := os.ReadDir(*permits); err != nil {
			return fmt.Errorf("the permits can't be read: %w", err)
		}
		if err := os.Remove(*socket); err != nil && !errors.Is(err, fs.ErrNotExist) { // of a launcher that was killed
			return err
		}
		syscall.Umask(0o111) // everybody may connect: the service checks who does
		listener, err := net.Listen("unix", *socket)
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "prifly-launcher serves: %s\n", buildinfo.Current().String())
		return s.Serve(listener)
	}
	return fmt.Errorf("there is no mode %q", args[0])
}
