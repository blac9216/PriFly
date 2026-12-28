//go:build linux

package herdr

import (
	"context"
	"io"
	"net"
	"os"
	"os/exec"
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
	odd := t.TempDir() + "/a) 1 (b" // a name that looks like the end of the field it is in
	must(0, os.Symlink("/bin/cat", odd))
	child := exec.Command(odd, "-", "")
	must(child.StdinPipe()) // it waits for input
	must(0, child.Start())
	first, argv, err := inspect(child.Process.Pid)
	for err != nil { // the kernel is still loading it
		first, argv, err = inspect(child.Process.Pid)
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
