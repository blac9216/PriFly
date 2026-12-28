//go:build linux && herdr

package herdr

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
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
