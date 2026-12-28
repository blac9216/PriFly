//go:build linux && herdr

package herdr

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// realService answers this user, on c. Its panes run this binary, which floods its pane.
func realService(t *testing.T, c *Client) Remote {
	r := Remote{filepath.Join(filepath.Dir(c.socket), "own"), me}
	listener := must(net.Listen("unix", r.Socket))
	t.Cleanup(func() { listener.Close() })
	go (&Service{c, me, []string{must(os.Executable()), "wait", "/no/such/file", "flood"}}).Serve(listener)
	return r
}

func TestRealService(t *testing.T) {
	c, server := ownServer(t)
	first := server()
	r := realService(t, c)
	pane := must(r.Start(t.Context(), "a1", id))
	argv := []string{must(os.Executable()), "wait", "/no/such/file", "flood", "a1", id}
	if _, runs, _ := inspect(pane.Process.PID); pane.State != StateRunning || !slices.Equal(runs, argv) {
		t.Fatalf("%+v runs %q", pane, runs)
	}
	// Another program, in a workspace that has the attempt's name.
	self, anything := argv[0], func(string) bool { return true }
	other := must(c.Start(t.Context(), Allowed{self, []func(string) bool{anything}}, []string{self, "hold"}, "a1"))
	eventually(t, "both panes, each as what it runs", func() (any, bool) {
		got, err := r.List(t.Context())
		one := slices.IndexFunc(got, func(p Pane) bool { return p.PaneID == pane.PaneID })
		two := slices.IndexFunc(got, func(p Pane) bool { return p.PaneID == other.PaneID })
		return fmt.Sprintf("%+v, %v", got, err), len(got) == 2 && one >= 0 && two >= 0 &&
			reflect.DeepEqual(got[one].Program, pane.Program) && got[one].Attempt == "a1" && got[one].ID == id &&
			got[two].Attempt == "" && got[two].State == StateLost && got[two].Argv[1] == "hold"
	})
	eventually(t, "a full reading", func() (any, bool) {
		now, text, cut, err := r.Look(t.Context(), pane.Program)
		return fmt.Sprintf("%+v, %d bytes, %t, %v", now, len(text), cut, err), now.State == StateRunning && len(text) == textLimit && cut
	})
	_, replaced, finish := run(t, c, "become another")
	finish()
	eventually(t, "another program in the same process", func() (any, bool) {
		now, text, _, err := r.Look(t.Context(), replaced)
		return now, err == nil && now.State == StateLost && now.ClosePane && text == ""
	})
	must(0, r.Close(t.Context(), replaced))
	eventually(t, "that pane closed, and no other", func() (any, bool) {
		got, err := r.List(t.Context())
		return got, err == nil && len(got) == 2 && !slices.ContainsFunc(got, func(p Pane) bool { return p.PaneID == replaced.PaneID })
	})
	must(0, r.Close(t.Context(), pane.Program))
	eventually(t, "the pane closed, and only that one", func() (any, bool) {
		got, err := r.List(t.Context())
		now, text, _, _ := r.Look(t.Context(), pane.Program)
		return fmt.Sprintf("%+v, %v, %+v", got, err, now), len(got) == 1 && got[0].PaneID == other.PaneID && now.State == StateEnded && text == ""
	})

	// After a restart, the old pane's ID names a fresh shell.
	pane = must(r.Start(t.Context(), "a2", id))
	if _, e := c.call(t.Context(), "server.stop", object{}, nil, func() bool { return true }); e != nil {
		t.Fatal(e)
	}
	first.Wait()
	server()
	var before []Pane
	eventually(t, "two fresh shells", func() (any, bool) {
		before = must(r.List(t.Context()))
		return before, len(before) == 2 && !slices.ContainsFunc(before, func(p Pane) bool { return p.State != StateLost || p.Argv[0] != "/bin/bash" })
	})
	if now, text, _, err := r.Look(t.Context(), pane.Program); err != nil || now.State != StateLost || !now.ClosePane || text != "" {
		t.Errorf("after a restart: %+v, %q, %v", now, text, err)
	}
	if err := r.Close(t.Context(), pane.Program); !is(err, Refused, "another server answers") {
		t.Errorf("closed after a restart: %v", err)
	}
	if after := must(r.List(t.Context())); !reflect.DeepEqual(after, before) {
		t.Errorf("the new server had %+v, and now %+v", before, after)
	}
}

// These tests use the stack that test-real.sh started from the Compose file. They run in a container that has only the
// folder of prifly-herdr's socket, as the user that the script names.
var stack = Remote{"/run/prifly-herdr/s", 10001}

// attaches waits until the pane, which still runs the attach mode for attempt a1, shows text.
func attaches(t *testing.T, pane Pane, text string) {
	container := os.Getenv("PRIFLY_TEST_CONTAINER") // attempt a1's. No permit allows its start.
	want := []string{"/usr/local/bin/prifly-launcher", "attach", "-socket=/run/launcher/s", "-launcher=10002", "a1", container}
	if pane.State != StateRunning || !slices.Equal(pane.Argv, want) || pane.Attempt != "a1" || pane.ID != container {
		t.Fatalf("%+v", pane)
	}
	eventually(t, text, func() (any, bool) {
		now, got, _, err := stack.Look(t.Context(), pane.Program)
		return fmt.Sprintf("%+v, %q, %v", now, got, err), now.State == StateRunning && strings.Contains(strings.ReplaceAll(string(got), "\n", ""), text)
	})
}

// The launcher runs, or is away: then the pane stays for TestStackBack.
func TestStackPane(t *testing.T) {
	attaches(t, must(stack.Start(t.Context(), "a1", os.Getenv("PRIFLY_TEST_CONTAINER"))), "no permit allows this attempt")
}
func TestStackAway(t *testing.T) {
	attaches(t, must(stack.Start(t.Context(), "a1", os.Getenv("PRIFLY_TEST_CONTAINER"))), "no connection to the launcher")
}

// TestStackBack finds the one pane that is there, sees the launcher's answer in it, and closes it.
func TestStackBack(t *testing.T) {
	got := must(stack.List(t.Context()))
	if len(got) != 1 {
		t.Fatalf("listed %+v", got)
	}
	attaches(t, got[0], "no permit allows this attempt")
	must(0, stack.Close(t.Context(), got[0].Program))
	eventually(t, "no pane", func() (any, bool) {
		got, err := stack.List(t.Context())
		return fmt.Sprint(got, err), err == nil && len(got) == 0
	})
}

func TestStackRefuses(t *testing.T) {
	why := "user " + strconv.Itoa(os.Getuid()) + " may ask nothing here"
	for name, err := range asks(t, stack) {
		if !is(err, Refused, why) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, err := range asks(t, Remote{stack.Socket, 10003}) {
		if !is(err, Refused, "user 10001 runs") {
			t.Errorf("not the user that was expected, %s: %v", name, err)
		}
	}
}
