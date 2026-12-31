//go:build linux

package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/blac9216/PriFly/internal/launcher"
	"github.com/blac9216/PriFly/internal/owner"
	"github.com/blac9216/PriFly/internal/pilot"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// terminal makes a new terminal this program's own, and returns the side of the person before it.
func terminal(t *testing.T) *os.File {
	person, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	must(t, err)
	must(t, unix.IoctlSetPointerInt(int(person.Fd()), unix.TIOCSPTLCK, 0))
	n, err := unix.IoctlGetInt(int(person.Fd()), unix.TIOCGPTN)
	must(t, err)
	in, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|unix.O_NOCTTY, 0)
	must(t, err)
	must(t, unix.IoctlSetWinsize(int(in.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 40, Col: 120}))
	stdin, stdout := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = in, in
	t.Cleanup(func() { os.Stdin, os.Stdout = stdin, stdout; person.Close(); in.Close() })
	return person
}

func TestTheOwnerTalksAndLeaves(t *testing.T) {
	for _, leave := range []string{"\x1d", "\x1b[93;5u", "\x1b[27;5;93~", ""} { // the last time, Pilot ends by itself
		person, socket := terminal(t), t.TempDir()+"/owner"
		before, _ := unix.IoctlGetTermios(int(os.Stdin.Fd()), unix.TCGETS)
		l, err := net.Listen("unix", socket)
		must(t, err)
		defer l.Close()
		done := make(chan error, 1)
		go func() { done <- run([]string{"open", "-new", socket, "ini_1"}) }()
		conn, err := l.Accept()
		must(t, err)
		conn.SetDeadline(time.Now().Add(10 * time.Second))
		from, to := json.NewDecoder(conn), json.NewEncoder(conn)
		var asked owner.Request
		must(t, from.Decode(&asked))
		if asked.Operation != "pilot" || asked.Initiative != "ini_1" || !asked.Fresh {
			t.Errorf("asked %+v", asked)
		}
		must(t, to.Encode(owner.Reply{Disposition: owner.Open}))
		must(t, to.Encode(map[string][]byte{"output": []byte("hello")}))
		next := func() (got launcher.Typed) { must(t, from.Decode(&got)); return got }
		first, second := next(), next()
		must(t, unix.IoctlSetWinsize(int(person.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 50, Col: 90}))
		must(t, unix.Kill(os.Getpid(), unix.SIGWINCH)) // this test isn't the terminal's own session
		if sizes := fmt.Sprint(first, second, next()); sizes != "{[] 39 120} {[] 40 120} {[] 50 90}" {
			t.Errorf("sizes %s", sizes)
		}
		io.WriteString(person, "stop \x03\r") // Ctrl-C and Return are Pilot's, as typed
		if got := string(next().Keys); got != "stop \x03\r" {
			t.Errorf("typed %q", got)
		}
		const draws = "\x1b[?25l"
		seen, want := make(chan string, 1), "hello"+after+"$"
		time.AfterFunc(300*time.Millisecond, func() { got, _ := bufio.NewReader(person).ReadString('$'); seen <- got })
		if leave == "" {
			want = "hellobye" + after + "$"
			must(t, to.Encode(map[string]any{"output": []byte("bye"), "done": true}))
			must(t, <-done)
		} else {
			go func() { // Pilot goes on drawing, more than the terminal takes before the person looks
				for to.Encode(map[string][]byte{"output": []byte(draws)}) == nil {
				}
			}()
			time.Sleep(100 * time.Millisecond)
			if io.WriteString(person, "x"+leave); <-done != errLeft {
				t.Errorf("%q didn't leave", leave)
			} else if n, err := conn.Read(make([]byte, 9)); n > 0 || errors.Is(err, os.ErrDeadlineExceeded) {
				t.Errorf("%q was sent on: %v", leave, err)
			}
		}
		time.Sleep(50 * time.Millisecond) // for what would still be written
		io.WriteString(os.Stdout, "$")
		if got := <-seen; !strings.HasSuffix(got, after+"$") || strings.ReplaceAll(got, draws, "") != want || strings.Contains(got, draws) != (leave != "") {
			t.Errorf("the person sees %.30q to %q", got, got[max(0, len(got)-120):])
		}
		if now, _ := unix.IoctlGetTermios(int(os.Stdin.Fd()), unix.TCGETS); *now != *before {
			t.Error("the terminal is left as Pilot needs it")
		}
	}
}

func TestWhatPriflydRefusesIsSaid(t *testing.T) {
	socket := t.TempDir() + "/owner"
	l, err := net.Listen("unix", socket)
	must(t, err)
	defer l.Close()
	go launcher.Serve(l, func(c net.Conn) { json.NewEncoder(c).Encode(owner.Reply{Refused: "no", Next: "wait"}) })
	if err := run([]string{"open", socket + "-none", "ini_1"}); err == nil || !strings.Contains(err.Error(), "needs a terminal") {
		t.Error(err) // it is said before anything is asked
	}
	terminal(t)
	if err := run([]string{"open", socket, "ini_1"}); err == nil || err.Error() != "no. wait" {
		t.Error(err)
	}
	for _, args := range [][]string{nil, {"open"}, {"inside"}, {"open", socket}, {"close", socket, "ini_1"}, {"open", "-x", socket, "ini_1"}} {
		if run(args) == nil {
			t.Error(args)
		}
	}
}

// Inside, the AI tool's requests reach the door, its sign-in is in its own home alone, and a Ctrl-C ends nothing.
func TestInsideLeadsToTheDoor(t *testing.T) {
	terminal(t)
	given := t.TempDir()
	t.Setenv("HOME", filepath.Join(given, "home"))
	l, err := net.Listen("unix", given+"/model")
	must(t, err)
	defer l.Close()
	go launcher.Serve(l, func(c net.Conn) { io.Copy(c, c) })
	at := strings.TrimPrefix(pilot.Address, "127.0.0.1:")
	b, _ := json.Marshal(pilot.Start{Argv: []string{"bash", "-c", `test -t 0 && test -t 1 && test "$(stat -c %a $HOME/.x/auth)" = 600 && test "$(cat $HOME/.x/auth)" = signed && exec 3<>/dev/tcp/127.0.0.1/` + at + ` && echo "$ASK" >&3 && read -r got <&3 && test "$got" = asked && kill -INT $PPID && sleep 0.1 && echo done > $HOME/did`},
		Env: []string{"ASK=asked"}, Files: map[string]string{".x/auth": "signed"}})
	must(t, os.WriteFile(given+"/start.json", b, 0o600))
	must(t, run([]string{"inside", given}))
	if did, _ := os.ReadFile(given + "/home/did"); string(did) != "done\n" {
		t.Errorf("%q", did)
	}
}
