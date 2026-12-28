//go:build linux

package herdr

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestDiffers(t *testing.T) {
	program := Program{"w2:p2", "term_1", Process{1, "boot 5"}, Process{7, "boot 9"}, []string{"/bin/x", "a"}}
	for _, c := range []struct {
		want   string
		change func(*Program)
	}{
		{"", func(p *Program) { p.PaneID = "w9:p9" }},
		{"another server answers", func(p *Program) { p.Server.PID = 2 }},
		{"another server answers", func(p *Program) { p.Server.Start = "boot 6" }},
		{"the pane has another terminal", func(p *Program) { p.TerminalID = "term_2" }},
		{"the pane does not run the program", func(p *Program) { p.Process.PID = 8 }},
		{"the pane does not run the program", func(p *Program) { p.Process.Start = "boot 10" }},      // its ID was used again
		{"the pane does not run the program", func(p *Program) { p.Process.Start = "later 9" }},      // after a reboot
		{"the pane does not run the program", func(p *Program) { p.Argv = []string{"/bin/x", "b"} }}, // it became another
	} {
		now := program
		c.change(&now)
		if got := program.differs(now); got != c.want {
			t.Errorf("%+v: got %q, want %q", now, got, c.want)
		}
	}
}

func TestInspect(t *testing.T) {
	odd := t.TempDir() + "/a) 1 (b"     // a name that looks like the end of the field it is in
	must(0, os.Symlink("/bin/sh", odd)) // not cat: Ubuntu 26.04's refuses to run under another name
	child := exec.Command(odd, "-c", "read line", "")
	must(child.StdinPipe()) // it waits for input
	var said strings.Builder
	child.Stderr = &said
	must(0, child.Start())
	first, argv, err := inspect(child.Process.Pid)
	for deadline := time.Now().Add(5 * time.Second); err != nil && time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		first, argv, err = inspect(child.Process.Pid) // the kernel may still be loading it
	}
	if err != nil {
		child.Process.Kill()
		child.Wait()
		t.Fatalf("not read in 5 seconds: %v; the program: %v, %q", err, child.ProcessState, said.String())
	}
	boot := strings.TrimSpace(string(must(os.ReadFile("/proc/sys/kernel/random/boot_id"))))
	self, _, _ := inspect(os.Getpid())
	since := must(strconv.Atoi(strings.TrimPrefix(self.Start, boot+" ")))
	later := must(strconv.Atoi(strings.TrimPrefix(first.Start, boot+" "))) - since
	if first.PID != child.Process.Pid || since == 0 || !strings.HasPrefix(first.Start, boot) || later < 0 || later > 60000 || !slices.Equal(argv, child.Args) {
		t.Errorf("%v, %q, %v", first, argv, err)
	}
	child.Process.Kill()
	for deadline := time.Now().Add(5 * time.Second); err == nil && time.Now().Before(deadline); {
		_, _, err = inspect(child.Process.Pid)
	}
	if err == nil {
		t.Error("a process that nobody has collected is not reported")
	}
	child.Wait()
	if p, _, err := inspect(child.Process.Pid); err != nil || p != (Process{}) {
		t.Errorf("a process that is gone: %v, %v", p, err)
	}
}

// A caller that cancels is answered at once. "Refused" means that the call was never sent, so what the server
// received must agree with the answer, wherever the cancel landed.
func TestCancel(t *testing.T) {
	allowed := Allowed{"/bin/x", []func(string) bool{func(string) bool { return true }}}
	before, cancel := context.WithCancel(t.Context())
	cancel()
	if sent := serve("", nil, func(c *Client) {
		_, err := c.Start(before, allowed, []string{"/bin/x", "a <b>"}, "one")
		if e, _ := err.(*Error); e == nil || e.Call != "ping" || e.Outcome != Refused {
			t.Errorf("cancelled before the start: %v", err)
		}
	}); sent != "" {
		t.Errorf("cancelled before the start: sent %s", sent)
	}
	methods := []string{"ping", "workspace.create", "layout.apply"}
	for first, at := range methods {
		for _, pause := range []time.Duration{-1, 0, 5 * time.Millisecond} { // from the reply to the cancel; -1 is no reply
			ctx, cancel := context.WithCancel(t.Context())
			fault := func(conn net.Conn) {
				if pause >= 0 {
					io.WriteString(conn, good[at]+"\n")
					time.Sleep(pause)
				}
				cancel()
				io.Copy(io.Discard, conn) // until the client closes it
			}
			var e *Error
			sent := serve(at, fault, func(c *Client) {
				c.limit = 20 * time.Second
				began := time.Now()
				started, err := c.Start(ctx, allowed, []string{"/bin/x", "a <b>"}, "one")
				e, _ = err.(*Error)
				if took := time.Since(began); took > 10*time.Second || (err == nil) != (started.PaneID == "w2:p2") {
					t.Errorf("%s, pause %v: %+v, %v after %v", at, pause, started, err, took)
				}
			})
			received := strings.Count(sent, "\n")
			if e == nil {
				if pause < 0 || received != 3 {
					t.Errorf("%s, pause %v: started after %s", at, pause, sent)
				}
				continue
			}
			stopped := slices.Index(methods, e.Call)
			ok := e.Outcome == Unknown && (received == stopped+1 || received == stopped) || e.Outcome == Refused && received == stopped
			if pause < 0 {
				ok = e.Outcome == Unknown && stopped == first && received == first+1
			}
			if !ok || stopped < first || e.ShellMayRemain != (stopped == 2 || stopped == 1 && e.Outcome == Unknown) {
				t.Errorf("%s, pause %v: %v after %s", at, pause, e, sent)
			}
		}
	}
}

// seen holds HerdR 0.9.5's replies about a pane, without the members the client does not read.
var seen = map[string]string{
	"pane.get":          `{"id":"pane.get","result":{"pane":{"pane_id":"w2:p2","terminal_id":"term_1"}}}`,
	"pane.process_info": `{"id":"pane.process_info","result":{"process_info":{"pane_id":"w2:p2","shell_pid":7}}}`,
	"pane.list":         `{"id":"pane.list","result":{"panes":[{"pane_id":"w2:p2","label":"a1"}]}}`,
	"pane.read":         `{"id":"pane.read","result":{"read":{"pane_id":"w2:p2","text":"done\u001b[0m\u0007\u202e é\n","truncated":false}}}`,
}

// oneLook holds the bytes of all that a look sends.
const oneLook = `{"id":"pane.get","method":"pane.get","params":{"pane_id":"w2:p2"}}` + "\n" +
	`{"id":"pane.process_info","method":"pane.process_info","params":{"pane_id":"w2:p2"}}` + "\n"

var begun = Started{"w2", "w2:p2", []string{"/bin/x", "a"}, Process{1, "boot 5"}}

// shows stands in for /proc: the server that started the program is process 1, and the program is process 7.
func shows(pid int) (Process, []string, error) {
	if pid == os.Getpid() || pid == begun.Server.PID {
		return begun.Server, nil, nil
	}
	return Process{pid, "boot 9"}, begun.Argv, nil
}

func TestRecognize(t *testing.T) {
	type proc = func(int) (Process, []string, error)
	after := func(calls int, then proc) proc { // each look inspects the server twice, and then the program
		return func(pid int) (Process, []string, error) {
			if calls--; calls < 0 && then != nil {
				return then(pid)
			}
			return shows(pid)
		}
	}
	newer := func(pid int) (Process, []string, error) {
		p, argv, _ := shows(pid)
		return Process{p.PID, "boot 99"}, argv, nil
	}
	shell := func(pid int) (Process, []string, error) { p, _, _ := shows(pid); return p, []string{"/bin/bash"}, nil }
	none := func(int) (Process, []string, error) { return Process{}, nil, errors.New("no argument list") }
	looks := 0
	otherTerminal := func(conn net.Conn) {
		looks++
		say(strings.Replace(seen["pane.get"], "term_1", fmt.Sprint("term_", looks), 1) + "\n")(conn)
	}
	noPane := func(at string) func(net.Conn) {
		return say(`{"id":"` + at + `","error":{"code":"pane_not_found"}}` + "\n")
	}
	seenOnce := false
	thenNoPane := func(conn net.Conn) {
		if seenOnce {
			noPane("pane.get")(conn)
		}
		seenOnce = true
		say(seen["pane.get"] + "\n")(conn)
	}
	for _, c := range []struct {
		name, at string
		fault    func(net.Conn)
		inspect  proc
		state    State
		reason   string
		close    bool
	}{
		{"the program", "", nil, shows, "", "", false},
		{"a restarted server", "", nil, newer, StateLost, "another server answers", true},
		{"a fresh shell", "", nil, shell, StateLost, "does not run the program", true},
		{"no pane", "pane.get", noPane("pane.get"), shows, StateLost, "the pane is gone", false},
		{"no pane any more", "pane.process_info", noPane("pane.process_info"), shows, StateUnknown, "pane_not_found", false},
		{"no argument list yet", "", nil, after(2, none), StateUnknown, "no argument list", false},
		{"no argument list any more", "", nil, after(5, none), StateUnknown, "no argument list", false},
		{"restarted during a look", "", nil, after(1, newer), StateUnknown, "another server", false},
		{"restarted between looks", "", nil, after(3, newer), StateUnknown, "another server", false},
		{"restarted during the second look", "", nil, after(4, newer), StateUnknown, "does not run", false},
		{"another process at the second look", "", nil, after(5, newer), StateUnknown, "does not run", false},
		{"no pane at the second look", "pane.get", thenNoPane, shows, StateUnknown, "pane_not_found", false},
		{"another terminal at the second look", "pane.get", otherTerminal, shows, StateUnknown, "another terminal", false},
	} {
		sent := serve(c.at, c.fault, func(client *Client) {
			client.inspect = c.inspect
			p, o, ok := client.Recognize(t.Context(), begun)
			if ok != (c.state == "") || o.State != c.state || !strings.Contains(o.Reason, c.reason) || o.ClosePane != c.close {
				t.Errorf("%s: %+v, %t", c.name, o, ok)
			}
			want := Program{}
			if ok {
				want = Program{"w2:p2", "term_1", begun.Server, Process{7, "boot 9"}, begun.Argv}
			}
			if !reflect.DeepEqual(p, want) {
				t.Errorf("%s: recorded %+v", c.name, p)
			}
		})
		if !strings.HasPrefix(oneLook+oneLook, sent) || c.name == "the program" && sent != oneLook+oneLook {
			t.Errorf("%s: sent %s", c.name, sent)
		}
	}
}

// A program whose argument list is not there yet is unknown, and is recorded once the list is there.
func TestRecognizeAgain(t *testing.T) {
	serve("", nil, func(c *Client) {
		listed := false
		c.inspect = func(pid int) (Process, []string, error) {
			if pid == 7 && !listed {
				return Process{}, nil, errors.New("no argument list")
			}
			return shows(pid)
		}
		_, first, ok := c.Recognize(t.Context(), begun)
		listed = true
		p, second, again := c.Recognize(t.Context(), begun)
		if ok || first.State != StateUnknown || first.ClosePane || !again || p.Process.PID != 7 {
			t.Errorf("%+v, then %+v and %+v", first, p, second)
		}
	})
}

// A reading that a bad reply spoils leaves the program unknown and never lost.
func TestSpoiledReadings(t *testing.T) {
	for _, at := range []string{"pane.get", "pane.process_info"} {
		reply := seen[at]
		faults := badReplies(at, reply, Unknown)
		for _, change := range [][2]string{{"w2:p2", "w2:p3"}, {"term_1", ""}, {"7", "0"}} {
			if changed := strings.Replace(reply, change[0], change[1], 1); changed != reply {
				faults = append(faults, fault{at, changed, say(changed + "\n"), Unknown})
			}
		}
		for _, f := range faults {
			t.Run(at+" "+f.name, func(t *testing.T) {
				t.Parallel()
				serve(at, f.answer, func(c *Client) {
					c.inspect = shows
					_, o, ok := c.Recognize(t.Context(), begun)
					if ok || o.State != StateUnknown || !strings.Contains(o.Reason, at) || o.ClosePane {
						t.Errorf("%+v", o)
					}
				})
			})
		}
	}
}

// A caller that cancels while any of a first reading's four calls waits is answered at once, with unknown.
func TestCancelledReading(t *testing.T) {
	for n, at := range []string{"pane.get", "pane.process_info", "pane.get", "pane.process_info"} {
		ctx, cancel := context.WithCancel(t.Context())
		look := 0
		var cancelled time.Time
		sent := serve(at, func(conn net.Conn) {
			if look++; look <= n/2 {
				say(seen[at] + "\n")(conn)
				return
			}
			cancelled = time.Now()
			cancel()
			io.Copy(io.Discard, conn) // until the client closes it
		}, func(c *Client) {
			c.inspect, c.limit = shows, 20*time.Second
			p, o, ok := c.Recognize(ctx, begun)
			took := time.Since(cancelled)
			if ok || !reflect.DeepEqual(p, Program{}) || o.State != StateUnknown || !strings.Contains(o.Reason, at) || o.ClosePane || took > 10*time.Second {
				t.Errorf("cancelled at call %d: %+v, %+v after %v", n+1, p, o, took)
			}
		})
		if strings.Count(sent, "\n") != n+1 {
			t.Errorf("cancelled at call %d: sent %s", n+1, sent)
		}
		cancel()
	}
}
