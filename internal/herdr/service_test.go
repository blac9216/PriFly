//go:build linux

package herdr

import (
	"context"
	"encoding/json"
	"errors"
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

	"github.com/blac9216/PriFly/internal/buildinfo"
	"github.com/blac9216/PriFly/internal/launcher"
)

func init() { buildinfo.Commit = "c1" }

var (
	me       = uint32(os.Getuid())
	id       = strings.Repeat("0123456789abcdef", 4)
	attach   = []string{"/bin/launcher", "attach", "-launcher=1"}
	attached = append(slices.Clone(attach), "a1", id)
	inPane   = Program{"w2:p2", "term_1", begun.Server, Process{7, "boot 9"}, attached}
	applied  = say(strings.Replace(good["layout.apply"], `["/bin/x","a <b>"]`, string(must(json.Marshal(attached))), 1) + "\n")
	closed   = say(`{"id":"pane.close","result":{"type":"ok"}}` + "\n")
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

func asks(t *testing.T, r Remote) map[string]error {
	_, start := r.Start(t.Context(), "a1", id)
	_, _, _, look := r.Look(t.Context(), inPane)
	_, list := r.List(t.Context())
	return map[string]error{"start": start, "look": look, "list": list, "close": r.Close(t.Context(), inPane)}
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
		for name, err := range asks(t, r) {
			if !is(err, Refused, "may ask nothing") {
				t.Errorf("a third user, %s: %v", name, err)
			}
		}
	})
	if sent != "" {
		t.Errorf("a third user made HerdR receive %s", sent)
	}
	stranger := Remote{filepath.Join(must(os.MkdirTemp("", "h")), "s"), me + 1}
	defer os.RemoveAll(filepath.Dir(stranger.Socket))
	listener := must(net.Listen("unix", stranger.Socket))
	defer listener.Close()
	for name, err := range asks(t, stranger) {
		if sent := must(io.ReadAll(must(listener.Accept()))); !is(err, Refused, fmt.Sprint("not ", me+1)) || len(sent) > 0 || err.(*Error).ShellMayRemain {
			t.Errorf("another user's server, %s: %v, and it received %q", name, err, sent)
		}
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
			`{"Do":"look","Program":{"PaneID":"w2:p2","Server":{"PID":1,"Start":"boot 5"}}}`,
			`{"Do":"look"}`, `{"Do":"close"}`, `{"Do":"close","ID":"x","Program":{}}`, `{"Do":"look","Attempt":"x","Program":{}}`, `{"Do":"list","Program":{}}`, `{"Do":"list","ID":"x"}`,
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
		for name, err := range asks(t, r) {
			if text == `{"Done":true}` && (name == "list" || name == "close") { // all that these need
				if err != nil {
					t.Errorf("%s, %s: %v", name, text, err)
				}
			} else if !is(err, Unknown, "") || err.(*Error).ShellMayRemain != (name == "start") { // only a start opens one
				t.Errorf("%s, %s: %v", name, text, err)
			}
		}
		if len(asked) != 4 {
			t.Errorf("%s: 4 calls made %d requests", text, len(asked))
		}
	}
}

// The service works for 4 steps at most, and the controller waits for its answer. An allowed user that sends nothing
// holds up nobody, and is cut off. So is one that doesn't take its reply, and a service that never answers.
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
		slow := must(net.Dial("unix", r.Socket)) // its reply repeats what it asked, which is more than a socket holds
		defer slow.Close()
		must(fmt.Fprintf(slow, `{"Do":%q}`, strings.Repeat("x", 900000)))
		got, err := r.Start(t.Context(), "a1", id)
		if took := time.Since(began); err != nil || got.State != StateUnknown || got.PaneID != "w2:p2" || took < 4*step {
			t.Errorf("a program that can't be read: %+v, %v after %v", got, err, took)
		}
		silent.SetDeadline(time.Now().Add(5 * time.Second))
		if said, err := io.ReadAll(silent); err != nil || !strings.Contains(string(said), "not a request") {
			t.Errorf("a silent user: %q, %v", said, err)
		}
		slow.SetDeadline(time.Now().Add(5 * time.Second))
		if said, err := io.ReadAll(slow); err != nil || len(said) == 0 || json.Valid(said) {
			t.Errorf("a reply that was not taken in time: %d bytes, %v", len(said), err)
		}
		never := Remote{r.Socket + "2", me}
		if _, err := never.About(t.Context()); err == nil {
			t.Error("a server that isn't there says what it was built from")
		}
		defer must(net.Listen("unix", never.Socket)).Close()
		ctx, cancel := context.WithTimeout(t.Context(), 9*step)
		defer cancel()
		began = time.Now()
		_, err = never.Start(ctx, "a1", id)
		if took := time.Since(began); !is(err, Unknown, "") || took < 5*step || took > 8*step {
			t.Errorf("a service that never answers: %v after %v", err, took)
		}
	})
}

func TestServiceList(t *testing.T) {
	for _, c := range []struct {
		name    string
		inspect func(int) (Process, []string, error)
		want    Pane
	}{
		{"the attempt's", runs(attached...), Pane{inPane, "a1", id, Watched{Observation{StateRunning, "it runs the attach mode", false}, true}}},
		{"another program", runs("/bin/bash"), Pane{Watched: Watched{Observation: Observation{State: StateLost, ClosePane: true}}}},
		{"one more argument", runs(append(slices.Clone(attached), "x")...), Pane{Watched: Watched{Observation: Observation{State: StateLost, ClosePane: true}}}},
		{"with another launcher", runs(attached[0], "attach", "-launcher=2", "a1", id), Pane{Watched: Watched{Observation: Observation{State: StateLost, ClosePane: true}}}},
		{"unreadable", after(0, 7, unreadable), Pane{Watched: Watched{Observation: Observation{State: StateUnknown}}}},
	} {
		remote(me, "", nil, c.inspect, func(r Remote) {
			if build, err := r.About(t.Context()); build != "version=dev commit=c1 schema=v1" {
				t.Errorf("it was built from %q, %v", build, err)
			}
			got, err := r.List(t.Context())
			if err != nil || len(got) != 1 || got[0].PaneID != "w2:p2" || got[0].Server != begun.Server {
				t.Fatalf("%s: %+v, %v", c.name, got, err)
			}
			if o := got[0]; o.Attempt != c.want.Attempt || o.ID != c.want.ID || o.State != c.want.State || o.ClosePane != c.want.ClosePane || c.want.Attempt != "" && !reflect.DeepEqual(o, c.want) {
				t.Errorf("%s: %+v", c.name, o)
			}
		})
	}
	for answers := range 3 { // of the first server. The next one has the attempt's program in the same pane
		asked := 0
		inspect := func(pid int) (Process, []string, error) {
			if pid == os.Getpid() {
				if asked++; asked > answers+1 {
					return Process{pid, "boot 99"}, nil, nil
				}
			}
			return runs(attached...)(pid)
		}
		remote(me, "", nil, inspect, func(r Remote) {
			got, err := r.List(t.Context())
			if want := []State{StateUnknown, StateUnknown, StateRunning}[answers]; err != nil || len(got) != 1 || got[0].State != want || (got[0].Attempt != "") != (want == StateRunning) || got[0].Server != begun.Server {
				t.Errorf("a server replaced after %d answers about the pane: %+v, %v", answers, got, err)
			}
		})
	}
	remote(me, "pane.get", say(`{"id":"pane.get","error":{"code":"pane_not_found"}}`+"\n"), shows, func(r Remote) {
		if got, err := r.List(t.Context()); err != nil || len(got) != 0 {
			t.Errorf("a pane that went away meanwhile: %+v, %v", got, err)
		}
	})
	remote(me, "pane.list", say(`{"id":"pane.list","result":{}}`+"\n"), shows, func(r Remote) {
		if got, err := r.List(t.Context()); !is(err, Unknown, "") || got != nil {
			t.Errorf("a reply without panes: %v, %v", got, err)
		}
	})
}

func TestServiceLook(t *testing.T) {
	look := func(at string, fault func(net.Conn), inspect func(int) (Process, []string, error), want State, wantText Untrusted) (err error) {
		remote(me, at, fault, inspect, func(r Remote) {
			now, text, cut, e := r.Look(t.Context(), inPane)
			if err = e; now.State != want || text != wantText || cut {
				t.Errorf("%s: %+v, %q, %t, %v", want, now, text, cut, err)
			}
		})
		return err
	}
	if err := errors.Join(look("", nil, runs(attached...), StateRunning, "done[0m é\n"), look("", nil, after(0, 7, ended), StateEnded, ""),
		look("", nil, runs("/bin/bash"), StateLost, "")); err != nil {
		t.Error(err)
	}
	if err := look("pane.read", say(""), runs(attached...), "", ""); !is(err, Unknown, "") {
		t.Errorf("not read: %v", err)
	}
}

func TestServiceClose(t *testing.T) {
	// The recorded process runs another program, or is gone while another process has the pane. HerdR 0.9.5 closes a
	// pane when its process ends, so only the fake shows the second.
	for state, was := range map[State]Process{StateLost: inPane.Process, StateEnded: {8, "boot 8"}} {
		p := inPane
		p.Process = was
		sent := remote(me, "pane.close", closed, after(0, 8, ended), func(r Remote) {
			if now, text, _, err := r.Look(t.Context(), p); err != nil || now.State != state || text != "" {
				t.Errorf("another program, %s: %+v, %q, %v", state, now, text, err)
			}
			if err := r.Close(t.Context(), p); err != nil {
				t.Errorf("another program, %s, not closed: %v", state, err)
			}
		})
		if strings.Count(sent, `"id":"pane.close"`) != 1 {
			t.Errorf("another program, %s: %s", state, sent)
		}
	}
	calls := 0
	replaced := func(pid int) (Process, []string, error) { // the server, once it has said which terminal the pane has
		if calls++; calls > 1 {
			return Process{pid, "boot 99"}, nil, nil
		}
		return shows(pid)
	}
	for _, c := range []struct {
		name    string
		answer  func(net.Conn)
		inspect func(int) (Process, []string, error)
		change  func(*Program)
		outcome Outcome
		sent    int // closes
	}{
		{"exactly this", closed, shows, func(*Program) {}, "", 1},
		{"another pane", closed, shows, func(p *Program) { p.PaneID = "w2:p3" }, Refused, 0},
		{"another terminal", closed, shows, func(p *Program) { p.TerminalID = "term_2" }, Refused, 0},
		{"another server", closed, shows, func(p *Program) { p.Server.Start = "boot 4" }, Refused, 0},
		{"no server", closed, shows, func(p *Program) { p.Server = Process{} }, Refused, 0},
		{"replaced just before", closed, replaced, func(*Program) {}, Refused, 0},
		{"cut", say(""), shows, func(*Program) {}, Unknown, 1},
		{"no confirmation", say(`{"id":"pane.close","result":{}}` + "\n"), shows, func(*Program) {}, Unknown, 1},
	} {
		p := inPane
		c.change(&p)
		var err error
		sent := remote(me, "pane.close", c.answer, c.inspect, func(r Remote) { err = r.Close(t.Context(), p) })
		if (err == nil) != (c.outcome == "") || err != nil && !is(err, c.outcome, "") || strings.Count(sent, `"id":"pane.close"`) != c.sent {
			t.Errorf("%s: %v after %s", c.name, err, sent)
		}
	}
}
