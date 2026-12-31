//go:build linux

// Command prifly-pilot is the owner's way to Pilot. "open" runs in the owner's terminal, and connects it to Pilot through
// priflyd. "inside" is the first program of Pilot's container: it leads the AI tool's requests to priflyd's door.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/blac9216/PriFly/internal/launcher"
	"github.com/blac9216/PriFly/internal/owner"
	"github.com/blac9216/PriFly/internal/pilot"
)

var errLeft = errors.New("you left Pilot. It is still there: the same command brings you back")

func main() {
	if err := run(os.Args[1:]); err == errLeft {
		fmt.Println(err)
	} else if err != nil {
		fmt.Fprintf(os.Stderr, "prifly-pilot: %v\r\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 2 && args[0] == "inside" {
		return inside(args[1])
	}
	flags := flag.NewFlagSet("open", flag.ContinueOnError)
	fresh := flags.Bool("new", false, "end the Pilot that is there, and start one that knows nothing of its conversation")
	if len(args) == 0 || args[0] != "open" || flags.Parse(args[1:]) != nil || flags.NArg() != 2 {
		return errors.New("use open [-new] <the owner's socket> <initiative>. Ctrl-] leaves Pilot, which stays there")
	}
	return open(flags.Arg(0), flags.Arg(1), *fresh)
}

// leaves are Ctrl-], as a terminal sends it, and as it does once an AI tool asked for keys in one of two longer forms.
var leaves = []string{"\x1d", "\x1b[93;5u", "\x1b[27;5;93~"}

// after undoes what an AI tool that goes on has asked of the terminal: another screen, the mouse, marks around what is
// pasted, news of the window, longer keys, a hidden cursor and colours. Where nothing was asked, it does nothing.
const after = "\x1b[?1047l\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l\x1b[?2004l\x1b[?1004l\x1b[<u\x1b[>4m\x1b[?25h\x1b[0m\r\n"

// open connects this terminal to Pilot until that ends or the owner leaves.
func open(socket, initiative string, fresh bool) error {
	in := int(os.Stdin.Fd())
	before, err := unix.IoctlGetTermios(in, unix.TCGETS)
	if err != nil {
		return errors.New("Pilot needs a terminal") // before -new ends the one that is there
	}
	conn, err := net.Dial("unix", socket)
	if err != nil {
		return err
	}
	defer conn.Close()
	json.NewEncoder(conn).Encode(owner.Request{Operation: "pilot", Initiative: initiative, Fresh: fresh})
	var said owner.Reply
	replies := json.NewDecoder(conn)
	if err := replies.Decode(&said); err != nil {
		return fmt.Errorf("no answer from priflyd: %w", err)
	} else if said.Disposition != owner.Open {
		return errors.New(strings.TrimSpace(said.Error + said.Refused + ". " + said.Next))
	}
	raw := *before
	raw.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP | unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON
	raw.Oflag &^= unix.OPOST // the container's own terminal has done that already
	raw.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
	unix.IoctlSetTermios(in, unix.TCSETS, &raw)
	defer func() {
		fmt.Print(after)
		unix.IoctlSetTermios(in, unix.TCSETS, before)
	}()
	left := make(chan struct{})
	ended := make(chan error, 1)
	go func() {
		ended <- launcher.Shown(io.MultiReader(replies.Buffered(), conn), os.Stdout, func() { go typing(conn, in, left) })
	}()
	select {
	case err := <-ended:
		return err
	case <-left:
		conn.Close()
		<-ended // else what Pilot goes on drawing can still reach the terminal after the reset
		return errLeft
	}
}

// typing sends the keys and each new size, until the owner leaves.
func typing(conn net.Conn, in int, left chan<- struct{}) {
	var one sync.Mutex
	send := func(t launcher.Typed) {
		one.Lock()
		defer one.Unlock()
		json.NewEncoder(conn).Encode(t) // if it fails, the talk has ended, and open sees that
	}
	resized := make(chan os.Signal, 1)
	signal.Notify(resized, unix.SIGWINCH)
	size := func(less uint16) {
		if s, err := unix.IoctlGetWinsize(in, unix.TIOCGWINSZ); err == nil && s.Row > less {
			send(launcher.Typed{Rows: s.Row - less, Columns: s.Col})
		}
	}
	size(1) // an AI tool that was there already draws its whole screen only for another size
	time.Sleep(200 * time.Millisecond)
	size(0)
	go func() {
		for range resized {
			size(0)
		}
	}()
	for b := make([]byte, 4096); ; {
		n, err := os.Stdin.Read(b)
		typed := string(b[:n])
		if err != nil || slices.ContainsFunc(leaves, func(l string) bool { return strings.Contains(typed, l) }) {
			close(left) // or the terminal is gone
			return
		}
		send(launcher.Typed{Keys: b[:n]})
	}
}

// inside starts the AI tool that start.json names, and stays its way out until it ends.
func inside(given string) error {
	b, err := os.ReadFile(filepath.Join(given, "start.json"))
	var s pilot.Start
	if err := errors.Join(err, json.Unmarshal(b, &s)); err != nil {
		return err
	}
	l, err := net.Listen("tcp", pilot.Address)
	if err != nil {
		return err
	}
	defer l.Close()
	go launcher.Serve(l, func(from net.Conn) {
		if to, err := net.Dial("unix", filepath.Join(given, "model")); err == nil {
			launcher.Join(from, to)
		}
	})
	for name, text := range s.Files {
		at := filepath.Join(os.Getenv("HOME"), name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(at), 0o700), os.WriteFile(at, []byte(text), 0o600)); err != nil {
			return err
		}
	}
	signal.Notify(make(chan os.Signal, 1), syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTSTP) // what is typed is the AI tool's
	c := exec.Command(s.Argv[0], s.Argv[1:]...)
	c.Stdin, c.Stdout, c.Stderr, c.Env = os.Stdin, os.Stdout, os.Stderr, append(os.Environ(), s.Env...)
	return c.Run()
}
