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
	var states []State
	serve("", nil, func(c *Client) {
		c.inspect = shows
		var times []time.Time
		c.Watch(t.Context(), program, 50*time.Millisecond, func(o Watched) {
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
		if c.Watch(t.Context(), p, 0, func(Watched) { reports++ }); reports != 1 {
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
	for at, reply := range seen {
		for _, f := range append(badReplies(at, reply, Unknown), fault{at, "cancelled", nil, Unknown}, fault{at, "cancelled in Watch", nil, Unknown}) {
			t.Run(at+" "+f.name, func(t *testing.T) {
				t.Parallel()
				ctx, cancel := context.WithCancel(t.Context())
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
