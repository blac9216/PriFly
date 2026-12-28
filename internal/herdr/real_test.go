//go:build linux && herdr

package herdr

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// These tests need the pinned server, which tests/herdr/test-real.sh starts on $PRIFLY_TEST_HERDR_SOCKET.
var real = New(os.Getenv("PRIFLY_TEST_HERDR_SOCKET"), uint32(os.Getuid()))

// TestMain also makes this binary the program that the tests start.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "hold" {
		time.Sleep(time.Minute)
		return
	}
	os.Exit(m.Run())
}

func TestRealStart(t *testing.T) {
	ask := func(method string, params object, result any) {
		if _, e := real.call(t.Context(), method, params, result, func() bool { return true }); e != nil {
			t.Fatal(e)
		}
	}
	self := must(os.Executable())
	argv := []string{self, "hold", "two words", `'"`, "$(id)", "; exit", "a\nb", "<&>", ""}
	rules := slices.Repeat([]func(string) bool{func(string) bool { return true }}, len(argv)-1)
	var focused []string
	for range 2 { // HerdR focuses the first workspace itself; the second must not take that focus
		started, err := real.Start(t.Context(), Allowed{self, rules}, argv, "same label")
		if err != nil {
			t.Fatal(err)
		}
		if server, argv, _ := inspect(started.Server.PID); server != started.Server || !slices.Equal(argv[1:], []string{"server"}) {
			t.Errorf("started by %+v, which is %q", started.Server, argv)
		}
		found, o, ok := firstReading(t, real, started)
		var process struct {
			Info struct {
				Root int                 `json:"shell_pid"`
				All  []struct{ PID int } `json:"foreground_processes"`
			} `json:"process_info"`
		}
		ask("pane.process_info", object{"pane_id": started.PaneID}, &process)
		pid := process.Info.Root
		if !ok || found.Process.PID != pid || found.TerminalID == "" || found.Server != started.Server {
			t.Errorf("first reading: %+v, %+v", found, o)
		}
		cmdline := must(os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid)))
		if string(cmdline) != strings.Join(argv, "\x00")+"\x00" || len(process.Info.All) != 1 || process.Info.All[0].PID != pid {
			t.Errorf("the pane runs %q, with %v", cmdline, process.Info.All)
		}
		var list struct {
			Workspaces []struct {
				ID      string `json:"workspace_id"`
				Focused bool
				Panes   int `json:"pane_count"`
			}
		}
		ask("workspace.list", object{}, &list)
		for _, w := range list.Workspaces {
			if w.Focused {
				focused = append(focused, w.ID)
			}
			if w.ID == started.WorkspaceID && w.Panes != 1 {
				t.Errorf("workspace %s has %d panes", w.ID, w.Panes)
			}
		}
	}
	if len(focused) != 2 || focused[0] != focused[1] {
		t.Errorf("focused after each start: %v", focused)
	}
	script := t.TempDir() + "/script"
	must(0, os.WriteFile(script, []byte("#!/bin/sh\nread line\n"), 0o700))
	for _, program := range []string{script, "/bin/true"} { // neither can be recorded: a script, and a program that ends
		started := must(real.Start(t.Context(), Allowed{Path: program}, []string{program}, ""))
		if _, o, ok := firstReading(t, real, started); ok || o.State != StateLost {
			t.Errorf("%s: recorded %t, %+v", program, ok, o)
		}
	}
	_, err := real.Start(t.Context(), Allowed{Path: "/no/such/program"}, []string{"/no/such/program"}, "")
	if e, _ := err.(*Error); e == nil || e.Outcome != Refused || !e.ShellMayRemain || e.WorkspaceID == "" {
		t.Errorf("a missing program: %v", err)
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if started, err := real.Start(cancelled, Allowed{self, rules}, argv, ""); err == nil {
		t.Errorf("a cancelled start ran in %v", started)
	}
	if real.limit != 10*time.Second {
		t.Errorf("each call may take %v", real.limit)
	}
}

// firstReading reads again while the result is unknown, because Linux may not show the argument list yet.
// After 10 seconds the test fails.
func firstReading(t *testing.T, c *Client, started Started) (Program, Observation, bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for last := ""; ; {
		p, o, ok := c.Recognize(ctx, started)
		if o.State != StateUnknown {
			return p, o, ok
		}
		if ctx.Err() != nil {
			t.Fatalf("%q is still unknown after 10 seconds: %s; the result before that: %s", started.Argv, o.Reason, last)
		}
		last = o.Reason
	}
}

// TestRealOtherUser runs as root: the socket and its directory belong to user 65534, but root runs the server.
func TestRealOtherUser(t *testing.T) {
	_, err, sent := start("", nil, func(c *Client) {
		c.dirOwner, c.socketOwner, c.serverUser = 65534, 65534, 65534
		must(0, os.Chown(c.socket, 65534, -1))
		must(0, os.Chown(filepath.Dir(c.socket), 65534, -1))
	}, "/bin/x", "a")
	if err == nil || err.Outcome != Refused || !strings.Contains(err.Error(), "not run by user 65534") || sent != "" {
		t.Errorf("%v after %q", err, sent)
	}
}
