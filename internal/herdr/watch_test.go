//go:build linux

package herdr

import (
	"context"
	"errors"
	"io"
	"net"
	"slices"
	"strings"
	"testing"
	"time"
)

var program = Program{"w2:p2", "term_1", begun.Server, Process{7, "boot 9"}, begun.Argv}

// after answers as shows does, except that then answers for one process from the given call for it on.
func after(calls, pid int, then func(int) (Process, []string, error)) func(int) (Process, []string, error) {
	return func(asked int) (Process, []string, error) {
		if asked == pid {
			if calls--; calls < 0 {
				return then(asked)
			}
		}
		return shows(asked)
	}
}

func ended(int) (Process, []string, error)      { return Process{}, nil, nil }
func unreadable(int) (Process, []string, error) { return Process{}, nil, errors.New("unreadable") }
func reused(pid int) (Process, []string, error) { return Process{pid, "boot 99"}, begun.Argv, nil }

func TestObserve(t *testing.T) {
	noPane := say(`{"id":"pane.get","error":{"code":"pane_not_found"}}` + "\n")
	older := func(p *Program) { p.Server.Start = "boot 4" }
	other := func(p *Program) { p.TerminalID = "term_0" }
	afterExit := func(then func(int) (Process, []string, error)) func(int) (Process, []string, error) {
		exited := false // once the program's process has been read, it is gone, and then answers for the server
		return func(pid int) (Process, []string, error) {
			if exited = exited || pid == 7; pid == 7 {
				return ended(pid)
			} else if exited {
				return then(pid)
			}
			return shows(pid)
		}
	}
	for _, c := range []struct {
		name    string
		fault   func(net.Conn)
		inspect func(int) (Process, []string, error)
		change  func(*Program)
		state   State
		reason  string
		close   bool
		runs    bool
	}{
		{"running", nil, shows, nil, StateRunning, "recorded ones", false, true},
		{"ended, pane gone", noPane, after(0, 7, ended), nil, StateEnded, "gone", false, false},
		{"ended, ID used again", noPane, after(0, 7, reused), nil, StateEnded, "gone", false, false},
		{"ended, pane still there", nil, after(0, 7, ended), nil, StateEnded, "gone", false, false},
		{"ended just after the look", nil, after(1, 7, ended), nil, StateEnded, "gone", false, false},
		{"pane gone, process runs", noPane, shows, nil, StateLost, "still runs", false, true},
		{"server restarted", nil, shows, older, StateLost, "another server", true, true},
		{"server restarted, process gone", nil, after(0, 7, reused), older, StateLost, "another server", true, false},
		{"server killed, no pane", noPane, shows, older, StateLost, "another server", false, true},
		{"another terminal", nil, shows, other, StateLost, "another terminal", true, true},
		{"another terminal, process gone", nil, after(0, 7, reused), other, StateLost, "another terminal", true, false},
		{"became another program", nil, shows, func(p *Program) { p.Argv = []string{"/bin/x"} }, StateLost, "does not run", true, true},
		{"process unreadable", noPane, after(0, 7, unreadable), nil, StateUnknown, "unreadable", false, false},
		{"server gone after the look", noPane, afterExit(ended), nil, StateUnknown, "both gone", false, false},
		{"server gone after the look, ID used again", noPane, afterExit(reused), nil, StateUnknown, "both gone", false, false},
	} {
		sent := serve("pane.get", c.fault, func(client *Client) {
			client.inspect = c.inspect
			p := program
			if c.change != nil {
				c.change(&p)
			}
			o := client.Observe(t.Context(), p)
			if o.State != c.state || !strings.Contains(o.Reason, c.reason) || o.ClosePane != c.close || o.StillRuns != c.runs {
				t.Errorf("%s: %+v", c.name, o)
			}
		})
		if !strings.HasPrefix(oneLook, sent) {
			t.Errorf("%s: sent %s", c.name, sent)
		}
	}
}

func TestWatch(t *testing.T) {
	limited, stop := context.WithTimeout(t.Context(), 10*time.Second) // a Watch that does not end by itself
	defer stop()
	var states []State
	serve("", nil, func(c *Client) {
		c.inspect = shows
		var times []time.Time
		c.Watch(limited, program, 50*time.Millisecond, func(o Watched) {
			states, times = append(states, o.State), append(times, time.Now())
			c.inspect = after(0, 7, unreadable)
			if len(states) == 2 {
				c.inspect = after(0, 7, ended)
			}
		})
		if !slices.Equal(states, []State{StateRunning, StateUnknown, StateEnded}) || times[2].Sub(times[0]) < 100*time.Millisecond {
			t.Errorf("%v at %v", states, times)
		}
		c.inspect = shows
		p, reports := program, 0
		p.TerminalID = "term_0"
		if c.Watch(limited, p, 0, func(Watched) { reports++ }); reports != 1 {
			t.Errorf("a lost program was reported %d times", reports)
		}
		ctx, cancel := context.WithCancel(t.Context())
		began := time.Now()
		if c.Watch(ctx, program, time.Minute, func(Watched) { cancel() }); time.Since(began) > 30*time.Second {
			t.Error("a cancel waited for the pause to end")
		}
	})
}

// A bad reply or a cancelled call spoils a look, but never makes a program ended or lost.
func TestSpoiledWatching(t *testing.T) {
	for _, at := range []string{"pane.get", "pane.process_info"} {
		for _, f := range append(badReplies(at, seen[at], Unknown), fault{at, "cancelled", nil, Unknown}, fault{at, "cancelled in Watch", nil, Unknown}) {
			t.Run(at+" "+f.name, func(t *testing.T) {
				t.Parallel()
				ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
				defer cancel()
				began := time.Now()
				if f.answer == nil {
					f.answer = func(conn net.Conn) { cancel(); io.Copy(io.Discard, conn) }
				}
				serve(at, f.answer, func(c *Client) {
					c.inspect = shows
					if strings.HasPrefix(f.name, "cancelled") {
						c.limit = 20 * time.Second
					}
					if f.name == "cancelled in Watch" {
						c.Watch(ctx, program, 0, func(o Watched) { t.Errorf("reported after the cancel: %+v", o) })
					} else if o := c.Observe(ctx, program); o.State != StateUnknown || !strings.Contains(o.Reason, at) || o.ClosePane || !o.StillRuns {
						t.Errorf("%+v", o)
					}
					if ctx.Err() != nil && time.Since(began) > 10*time.Second {
						t.Errorf("a cancel was answered after %v", time.Since(began))
					}
				})
			})
		}
	}
}

func TestReadPane(t *testing.T) {
	good, tail := seen["pane.read"], "[0m é\n" // tail is what is left after "done"
	says := func(text string) string { return strings.Replace(good, "done", text, 1) }
	fill := func(n int) string { return strings.Repeat("b", textLimit-len(tail)+n) }
	if textLimit != 65536 {
		t.Errorf("the limit is %d", textLimit)
	}
	lost := func(pid int) (Process, []string, error) { return Process{pid, "boot 99"}, nil, nil }
	for _, c := range []struct {
		name, reply, want string
		cut               bool
		err               string
		inspect           func(int) (Process, []string, error)
	}{
		{"text", good, "done" + tail, false, "", shows},
		{"HerdR cut it", strings.Replace(good, "false", "true", 1), "done" + tail, true, "", shows},
		{"empty", `{"id":"pane.read","result":{"read":{"pane_id":"w2:p2","text":"","truncated":false}}}`, "", false, "", shows},
		{"at the limit", says(fill(0)), fill(0) + tail, false, "", shows},
		{"a byte over", says("a" + fill(0)), fill(0) + tail, true, "", shows},
		{"half a character over", says("é" + fill(-1)), fill(-1) + tail, true, "", shows},
		{"inside three bytes", says("€" + fill(-2)), fill(-2) + tail, true, "", shows},
		{"inside four bytes", says("😀" + fill(-3)), fill(-3) + tail, true, "", shows},
		{"an unusual space", says("a\u00a0b\u3000c"), "a\u00a0b\u3000c" + tail, false, "", shows},
		{"ended", good, "", false, "the program is ended", after(0, 7, ended)},
		{"lost", good, "", false, "the program is lost", lost},
		{"unreadable", good, "", false, "the program is unknown", after(0, 7, unreadable)},
		{"other pane", strings.Replace(good, "p2", "p3", 1), "", false, "unusable reply", shows},
		{"no text", strings.Replace(good, "text", "x", 1), "", false, "unusable reply", shows},
		{"not said whether cut", strings.Replace(good, "truncated", "x", 1), "", false, "unusable reply", shows},
	} {
		sent := serve("pane.read", say(c.reply+"\n"), func(client *Client) {
			client.inspect = c.inspect
			text, cut, err := client.ReadPane(t.Context(), program)
			if string(text) != c.want || cut != c.cut || (err != nil) != (c.err != "") || err != nil && (!strings.Contains(err.Error(), c.err) || strings.Contains(err.Error(), "done")) {
				t.Errorf("%s: %d bytes, %t, %v", c.name, len(text), cut, err)
			}
		})
		ask := `{"id":"pane.read","method":"pane.read","params":{"format":"text","lines":1000,"pane_id":"w2:p2","source":"recent"}}` + "\n"
		if !strings.HasPrefix(ask+oneLook, sent) || c.name == "text" && sent != ask+oneLook {
			t.Errorf("%s: sent %s", c.name, sent)
		}
	}
}

// A reading makes three calls: its own, and the two of the look that follows it.
func TestSpoiledPaneReading(t *testing.T) {
	for _, at := range []string{"pane.read", "pane.get", "pane.process_info"} {
		reply := seen[at]
		for _, f := range append(badReplies(at, reply, Unknown), fault{at, "cancelled", nil, Unknown}) {
			t.Run(at+" "+f.name, func(t *testing.T) {
				t.Parallel()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if f.answer == nil {
					f.answer = func(conn net.Conn) { cancel(); io.Copy(io.Discard, conn) }
				}
				if at != "pane.read" {
					f.want = Unknown // HerdR may refuse the look, but the text was read
				}
				serve(at, f.answer, func(c *Client) {
					c.inspect = shows
					if f.name == "cancelled" {
						c.limit = 20 * time.Second
					}
					began := time.Now()
					text, cut, err := c.ReadPane(ctx, program)
					if e, _ := err.(*Error); e == nil || e.Outcome != f.want || !strings.Contains(err.Error(), at) || text != "" || cut {
						t.Errorf("read %q, %t, %v", text, cut, err)
					}
					if took := time.Since(began); ctx.Err() != nil && took > 10*time.Second {
						t.Errorf("a cancel was answered after %v", took)
					}
					if at == "pane.read" {
						if o := c.Observe(t.Context(), program); o.State != StateRunning {
							t.Errorf("after the reading: %+v", o)
						}
					}
				})
			})
		}
	}
}
