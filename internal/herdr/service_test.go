//go:build linux

package herdr

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/launcher"
)

var (
	me       = uint32(os.Getuid())
	id       = strings.Repeat("0123456789abcdef", 4)
	attach   = []string{"/bin/launcher", "attach", "-launcher=1"}
	attached = append(slices.Clone(attach), "a1", id)
	inPane   = Program{"w2:p2", "term_1", begun.Server, Process{7, "boot 9"}, attached}
	applied  = say(strings.Replace(good["layout.apply"], `["/bin/x","a <b>"]`, string(must(json.Marshal(attached))), 1) + "\n")
)

// runs answers as shows does, except that this runs in the pane.
func runs(argv ...string) func(int) (Process, []string, error) {
	return func(pid int) (Process, []string, error) { p, _, err := shows(pid); return p, argv, err }
}

// remote runs a Service for this user on serve's fake HerdR, and returns what HerdR received.
func remote(controller uint32, at string, fault func(net.Conn), inspect func(int) (Process, []string, error), use func(Remote)) string {
	return serve(at, fault, func(c *Client) {
		c.inspect = inspect
		r := Remote{filepath.Join(filepath.Dir(c.socket), "own"), me}
		listener := must(net.Listen("unix", r.Socket))
		defer listener.Close()
		go (&Service{c, controller, attach}).Serve(listener)
		use(r)
	})
}

func is(err error, o Outcome, why string) bool {
	e, _ := err.(*Error)
	return e != nil && e.Outcome == o && strings.Contains(e.Error(), why)
}

func ask(r Remote, line string) (got reply) {
	conn := must(net.Dial("unix", r.Socket))
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	io.WriteString(conn, line)
	json.NewDecoder(conn).Decode(&got)
	return got
}

func TestServiceChecksUsers(t *testing.T) {
	sent := remote(me+1, "", nil, shows, func(r Remote) {
		if _, err := r.Start(t.Context(), "a1", id); !is(err, Refused, "may ask nothing") {
			t.Errorf("a third user: %v", err)
		}
	})
	if sent != "" {
		t.Errorf("a third user made HerdR receive %s", sent)
	}
	stranger := Remote{filepath.Join(must(os.MkdirTemp("", "h")), "s"), me + 1}
	defer os.RemoveAll(filepath.Dir(stranger.Socket))
	listener := must(net.Listen("unix", stranger.Socket))
	defer listener.Close()
	_, err := stranger.Start(t.Context(), "a1", id)
	if sent := must(io.ReadAll(must(listener.Accept()))); !is(err, Refused, fmt.Sprint("not ", me+1)) || len(sent) > 0 || err.(*Error).ShellMayRemain {
		t.Errorf("another user's server: %v, and it received %q", err, sent)
	}
}

func TestServiceTakesOnlyItsRequests(t *testing.T) {
	start := `{"Do":"start","Attempt":"a1","ID":"` + id + `"`
	sent := remote(me, "", nil, shows, func(r Remote) {
		for _, line := range []string{
			start + `,"Argv":["/bin/sh"]}`, start + `,"Program":{"Argv":["/bin/sh"]}}`, start + `,"Label":"x"}`,
			`{"Do":"start","Attempt":"","ID":"` + id + `"}`, `{"Do":"start","Attempt":"-socket=/x","ID":"` + id + `"}`,
			`{"Do":"start","Attempt":"a1","ID":"0123"}`, `{"Do":"start","Attempt":"a1","ID":"` + id + ` x"}`, `{"Do":"start","Attempt":["a1","x"]}`,
			`{"Do":"type","Attempt":"x"}`, `{"Do":"type"}`, `{"Do":"pane.send_text"}`, `{}`,
		} {
			if got := ask(r, line); got.Done || got.Failed == nil || got.Failed.Outcome != Refused || got.Why == "" {
				t.Errorf("%.90s: %+v", line, got)
			}
		}
	})
	other := append([]string{attach[0], "serve"}, attached[2:]...)
	if err := (&Service{Attach: attach}).attach().check(other); err == nil || sent != "" {
		t.Errorf("another mode: %v; HerdR received %s", err, sent)
	}
}

func TestServiceStart(t *testing.T) {
	looks := 0
	late := func(pid int) (Process, []string, error) { // Linux does not show the argument list at first
		if pid == 7 {
			if looks++; looks == 1 {
				return unreadable(pid)
			}
		}
		return runs(attached...)(pid)
	}
	var got Pane
	var err error
	starts := func(at string, fault func(net.Conn), inspect func(int) (Process, []string, error)) string {
		return remote(me, at, fault, inspect, func(r Remote) { got, err = r.Start(t.Context(), "a1", id) })
	}
	sent := starts("layout.apply", applied, late)
	if err != nil || !reflect.DeepEqual(got.Program, inPane) || got.Attempt != "a1" || got.ID != id || got.State != StateRunning || !got.StillRuns {
		t.Errorf("started %+v, %v", got, err)
	}
	if want := `"command":["/bin/launcher","attach","-launcher=1","a1","` + id + `"]`; !strings.Contains(sent, want) || !strings.Contains(sent, `"label":"a1"`) || strings.Count(sent, "layout.apply") != 2 {
		t.Errorf("HerdR received %s", sent)
	}
	remote(me, "", nil, shows, func(r Remote) {
		if _, err := r.Start(t.Context(), "\xff", id); !is(err, Refused, "UTF-8") {
			t.Errorf("an attempt that JSON would change: %v", err)
		}
	})
	starts("layout.apply", applied, runs("/bin/bash"))
	if err != nil || got.State != StateLost || got.StillRuns || got.PaneID != "w2:p2" || got.Process != (Process{}) || got.Server != begun.Server {
		t.Errorf("not recognized: %+v, %v", got, err)
	}
	if sent := starts("layout.apply", say(""), shows); !is(err, Unknown, "") || !err.(*Error).ShellMayRemain || strings.Count(sent, `"id":"layout.apply"`) != 1 {
		t.Errorf("HerdR's reply was cut: %v after %s", err, sent)
	}
}

// After a reply that is cut or says too little, the outcome is unknown, and nothing was sent again.
func TestServiceReplies(t *testing.T) {
	for _, text := range []string{`{"Done":true,"Panes":[{"PaneID"`, `{"Done":true}`, `{"Panes":[{}]}`, `{"Failed":{"Outcome":"x"}}`} {
		r := Remote{filepath.Join(must(os.MkdirTemp("", "h")), "s"), me}
		defer os.RemoveAll(filepath.Dir(r.Socket))
		listener := must(net.Listen("unix", r.Socket))
		defer listener.Close()
		asked := make(chan bool, 9)
		go launcher.Serve(listener, func(conn net.Conn) {
			conn.Read(make([]byte, 4096))
			asked <- true
			io.WriteString(conn, text)
		})
		if _, err := r.Start(t.Context(), "a1", id); !is(err, Unknown, "") || !err.(*Error).ShellMayRemain || len(asked) != 1 {
			t.Errorf("%s: %v after %d requests", text, err, len(asked))
		}
	}
}

// The service works for 4 steps at most, and the controller waits for its answer. An allowed user that sends nothing
// holds up nobody, and is cut off.
func TestServiceLimits(t *testing.T) {
	remote(me, "", nil, shows, func(r Remote) {
		silent := must(net.Dial("unix", r.Socket))
		if ask(r, "{}").Failed == nil {
			t.Error("a silent user holds up another one")
		}
		silent.(*net.UnixConn).CloseWrite()
		io.ReadAll(silent) // until its connection is over, so that nothing reads step any more
	})
	defer func(was time.Duration) { step = was }(step)
	step = 500 * time.Millisecond
	remote(me, "layout.apply", applied, after(0, 7, unreadable), func(r Remote) {
		silent, began := must(net.Dial("unix", r.Socket)), time.Now()
		defer silent.Close()
		got, err := r.Start(t.Context(), "a1", id)
		if took := time.Since(began); err != nil || got.State != StateUnknown || got.PaneID != "w2:p2" || took < 4*step {
			t.Errorf("a program that can't be read: %+v, %v after %v", got, err, took)
		}
		silent.SetDeadline(time.Now().Add(5 * time.Second))
		if said, err := io.ReadAll(silent); err != nil || !strings.Contains(string(said), "not a request") {
			t.Errorf("a silent user: %q, %v", said, err)
		}
	})
}
