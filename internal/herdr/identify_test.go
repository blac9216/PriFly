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
		{"the pane does not run the program", func(p *Program) { p.Process.Start = "boot 10" }}, // its ID was used again
		{"the pane does not run the program", func(p *Program) { p.Process.Start = "later 9" }}, // after a reboot
		{"the pane does not run the program", func(p *Program) { p.Argv = []string{"/bin/x"} }}, // it became another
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

// A caller that cancels is answered at once, and hears "refused" only if the call was never sent.
func TestCancel(t *testing.T) {
	methods := []string{"ping", "workspace.create", "layout.apply"}
	for i, at := range methods {
		for _, waiting := range []bool{true, false} { // cancel while the call waits, or just as its reply arrives
			ctx, cancel := context.WithCancel(t.Context())
			var began time.Time
			fault := func(conn net.Conn) {
				if !waiting {
					io.WriteString(conn, good[at]+"\n")
				}
				began = time.Now()
				cancel()
				io.Copy(io.Discard, conn) // until the client closes it
			}
			sent := serve(at, fault, func(c *Client) {
				_, err := c.Start(ctx, Allowed{Path: "/bin/x"}, []string{"/bin/x"}, "one")
				e, _ := err.(*Error)
				late := time.Since(began) > time.Second
				atOnce := e != nil && e.Call == at && e.Outcome == Unknown && e.ShellMayRemain == (i > 0)
				next := !waiting && (i == 2 || e != nil && e.Call == methods[i+1] && e.Outcome == Refused && e.ShellMayRemain == (i == 1))
				if late || !atOnce && !next {
					t.Errorf("%s, waiting %t: %v after %v", at, waiting, err, time.Since(began))
				}
			})
			if strings.Count(sent, "\n") != i+1 {
				t.Errorf("%s, waiting %t: sent %s", at, waiting, sent)
			}
		}
	}
}
