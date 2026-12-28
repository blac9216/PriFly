//go:build linux && herdr

package herdr

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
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
	if len(os.Args) > 2 && os.Args[1] == "wait" { // until the file is there, and then do what is asked
		switch os.Args[3] {
		case "ignore HUP":
			signal.Ignore(syscall.SIGHUP)
		case "say":
			fmt.Print("done \x1b[31mred\x1b[0m\a\n")
		case "flood":
			for {
				fmt.Println(strings.Repeat("done ", 30))
			}
		}
		for {
			if _, err := os.Stat(os.Args[2]); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if os.Args[3] == "become another" {
			syscall.Exec(os.Args[0], []string{os.Args[0], "hold"}, os.Environ())
		}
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
	// The same through a Service, as the controller starts a pane.
	socket := filepath.Join(must(os.MkdirTemp("", "h")), "s")
	defer os.RemoveAll(filepath.Dir(socket))
	go (&Service{real, me, []string{self, "hold"}}).Serve(must(net.Listen("unix", socket)))
	pane, err := Remote{socket, me}.Start(t.Context(), "a1", id)
	if _, runs, _ := inspect(pane.Process.PID); err != nil || pane.State != StateRunning || !slices.Equal(runs, []string{self, "hold", "a1", id}) {
		t.Errorf("through a service: %+v, %v, which is %q", pane, err, runs)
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

// ownServer gives a test its own HerdR to stop. Each call of server starts it, on the same files.
func ownServer(t *testing.T) (c *Client, server func() *exec.Cmd) {
	home := must(os.MkdirTemp("", "h"))
	t.Cleanup(func() { os.RemoveAll(home) })
	must(0, os.MkdirAll(home+"/.config/herdr", 0o700))
	must(0, os.WriteFile(home+"/.config/herdr/config.toml", []byte("onboarding = false\n[update]\nversion_check = false\nmanifest_check = false\n"), 0o600))
	return New(home+"/s", uint32(os.Getuid())), func() *exec.Cmd {
		os.Remove(home + "/s")
		cmd := exec.Command(os.Getenv("PRIFLY_TEST_HERDR"), "server")
		cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "SHELL=/bin/bash", "HERDR_SOCKET_PATH=" + home + "/s"}
		must(0, cmd.Start())
		t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
		eventually(t, "a server", func() (any, bool) { // HerdR makes its socket private only after it is there
			_, e := c.call(t.Context(), "ping", object{}, nil, func() bool { return true })
			return e, e == nil
		})
		return cmd
	}
}

func eventually(t *testing.T, what string, look func() (last any, ok bool)) {
	t.Helper()
	var last any
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		var ok bool
		if last, ok = look(); ok {
			return
		}
	}
	t.Fatalf("not in 10 seconds: %s; the last result: %+v", what, last)
}

// run starts this binary, which does as it is told, and takes the first reading. The returned func lets it go on.
func run(t *testing.T, c *Client, what string) (Started, Program, func()) {
	file := filepath.Join(t.TempDir(), "go")
	anything := func(string) bool { return true }
	self := must(os.Executable())
	started := must(c.Start(t.Context(), Allowed{self, []func(string) bool{anything, anything, anything}}, []string{self, "wait", file, what}, "same label"))
	p, o, ok := firstReading(t, c, started)
	if !ok {
		t.Fatalf("first reading: %+v", o)
	}
	t.Cleanup(func() {
		if now, _, _ := inspect(p.Process.PID); now == p.Process {
			syscall.Kill(p.Process.PID, syscall.SIGKILL)
		}
	})
	return started, p, func() { must(0, os.WriteFile(file, nil, 0o600)) }
}

func TestRealWatch(t *testing.T) {
	c, server := ownServer(t)
	server()
	expect := func(p Program, state State, runs, closePane bool) {
		t.Helper()
		var o Watched
		eventually(t, string(state), func() (any, bool) { o = c.Observe(t.Context(), p); return o, o.State == state })
		if o.StillRuns != runs || o.ClosePane != closePane {
			t.Errorf("%+v", o)
		}
	}
	_, other, _ := run(t, c, "hold")
	_, p, finish := run(t, c, "hold")
	var states []State
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	c.Watch(ctx, p, 10*time.Millisecond, func(o Watched) {
		if o.State != StateUnknown { // it is unknown between its exit and its collection
			states = append(states, o.State)
		}
		finish()
	})
	if states = slices.Compact(states); !slices.Equal(states, []State{StateRunning, StateEnded}) {
		t.Errorf("watched %v", states)
	}
	_, p, finish = run(t, c, "become another")
	finish()
	expect(p, StateLost, true, true)
	_, p, _ = run(t, c, "ignore HUP")
	if _, e := c.call(t.Context(), "pane.close", object{"pane_id": p.PaneID}, nil, func() bool { return true }); e != nil {
		t.Fatal(e)
	}
	eventually(t, "lost or ended", func() (any, bool) {
		o := c.Observe(t.Context(), p)
		return o, o.State == StateLost || o.State == StateEnded
	})
	_, p, _ = run(t, c, "say")
	eventually(t, "the text", func() (any, bool) {
		text, cut, err := c.ReadPane(t.Context(), p)
		return fmt.Sprintf("%q, %t, %v", text, cut, err), text == "done red\n" && !cut
	})
	expect(p, StateRunning, true, false)
	_, p, _ = run(t, c, "flood")
	eventually(t, "a full reading", func() (any, bool) {
		text, cut, err := c.ReadPane(t.Context(), p)
		return fmt.Sprintf("%d bytes, %t, %v", len(text), cut, err), len(text) == textLimit && cut
	})
	expect(p, StateRunning, true, false)
	expect(other, StateRunning, true, false) // it has the same label as all of them
}

func rawScreen(t *testing.T, c *Client, pane string) string {
	var got struct{ Read struct{ Text string } }
	if _, e := c.call(t.Context(), "pane.read", object{"pane_id": pane, "source": "recent"}, &got, func() bool { return true }); e != nil {
		t.Fatal(e)
	}
	return got.Read.Text
}

func TestRealRestart(t *testing.T) {
	for _, killed := range []bool{false, true} {
		c, server := ownServer(t)
		first := server()
		started, p, _ := run(t, c, "ignore HUP")
		if killed {
			first.Process.Kill()
		} else if _, e := c.call(t.Context(), "server.stop", object{}, nil, func() bool { return true }); e != nil {
			t.Fatal(e)
		}
		first.Wait()
		if o := c.Observe(t.Context(), p); o.State != StateUnknown {
			t.Errorf("no server: %+v", o)
		}
		server()
		var screen string // of the pane that has the old ID, read as it is
		if !killed {
			eventually(t, "a whole prompt", func() (any, bool) {
				before := screen
				screen = rawScreen(t, c, p.PaneID)
				return screen, screen != "" && screen == before
			})
			if now, _, err := c.look(t.Context(), p.PaneID); err != nil || now.Argv[0] != "/bin/bash" {
				t.Errorf("not a fresh shell in a pane with the same ID: %+v, %v", now, err)
			}
			var old struct{ Workspace struct{ Label string } }
			_, e := c.call(t.Context(), "workspace.get", object{"workspace_id": started.WorkspaceID}, &old, func() bool { return true })
			if e != nil || old.Workspace.Label != "same label" {
				t.Errorf("not the same label: %+v, %v", old, e)
			}
		}
		if o := c.Observe(t.Context(), p); o.State != StateLost || o.ClosePane == killed || killed && !o.StillRuns {
			t.Errorf("killed %t: %+v", killed, o)
		}
		if _, o, ok := c.Recognize(t.Context(), started); ok || o.State != StateLost {
			t.Errorf("a first reading only now: %+v", o)
		}
		if text, _, err := c.ReadPane(t.Context(), p); err == nil || text != "" {
			t.Errorf("read a lost pane: %q", text)
		}
		if !killed && rawScreen(t, c, p.PaneID) != screen {
			t.Errorf("the new shell showed %q, and now %q", screen, rawScreen(t, c, p.PaneID))
		}
	}
}
