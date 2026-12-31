//go:build linux

package herdr

import (
	"context"
	"errors"
	"fmt"
	"net"
	"regexp"
	"slices"
	"time"

	"github.com/blac9216/PriFly/internal/buildinfo"
	"github.com/blac9216/PriFly/internal/launcher"
)

// Service answers the controller, and nobody else.
type Service struct {
	Client     *Client
	Controller uint32   // the only user that may ask
	Attach     []string // the launcher's attach mode, without the attempt and the container ID that follow
}

// Serve answers until the listener fails. Each connection carries one request.
func (s *Service) Serve(listener net.Listener) error {
	return launcher.Serve(listener, func(conn net.Conn) { launcher.Send(conn, step, s.answer(conn)) })
}

func failure(err error) reply {
	e, ok := err.(*Error)
	if !ok {
		e = &Error{Outcome: Unknown, Err: err}
	}
	return reply{Failed: e, Why: fmt.Sprint(e.Err)}
}

func (s *Service) answer(conn net.Conn) reply {
	var r request
	refuse := func(format string, a ...any) reply {
		return failure(&Error{Call: r.Do, Outcome: Refused, Err: fmt.Errorf(format, a...)})
	}
	if _, err := launcher.Receive(conn, step, &r, s.Controller); err != nil {
		return refuse("%w", err)
	}
	if about := r.Do == "look" || r.Do == "close"; about != (r.Program != nil) || r.Do != "start" && r.Attempt+r.ID != "" {
		return refuse("not what %q takes", r.Do)
	}
	if r.Do == "look" && r.Program.Process == (Process{}) { // no process would then be taken for this one
		return refuse("the program was not recognized, so there is nothing to compare its pane with")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*step) // a controller that goes away changes nothing
	defer cancel()
	switch r.Do {
	case "start":
		return s.start(ctx, r.Attempt, r.ID)
	case "look":
		text, cut, err := s.Client.ReadPane(ctx, *r.Program)
		now := s.Client.Observe(ctx, *r.Program)
		if err != nil && now.State == StateRunning {
			return failure(err)
		}
		return reply{Done: true, Panes: []Pane{{Program: *r.Program, Watched: now}}, Text: text, Cut: cut}
	case "list":
		return s.list(ctx)
	case "about":
		return reply{Done: true, Build: buildinfo.Current().Exact()}
	case "close":
		if e := s.Client.closePane(ctx, *r.Program); e != nil {
			return failure(e)
		}
		return reply{Done: true}
	}
	return refuse("there is no request %q", r.Do)
}

var exactID = regexp.MustCompile(`^[0-9a-f]{64}$`)

// attach is the only command that a pane gets.
func (s *Service) attach() Allowed {
	a := Allowed{Path: s.Attach[0]}
	for _, fixed := range s.Attach[1:] {
		a.Args = append(a.Args, func(arg string) bool { return arg == fixed })
	}
	// An attempt that starts with "-" would be one more setting of the launcher's.
	return Allowed{a.Path, append(a.Args, func(attempt string) bool { return attempt != "" && attempt[0] != '-' }, exactID.MatchString)}
}

func (s *Service) start(ctx context.Context, attempt, id string) reply {
	started, err := s.Client.Start(ctx, s.attach(), append(slices.Clone(s.Attach), attempt, id), attempt)
	if err != nil {
		return failure(err)
	}
	for {
		p, o, ok := s.Client.Recognize(ctx, started)
		if ok {
			o = Observation{State: StateRunning, Reason: "it was started and recognized"}
		} else if o.State == StateUnknown && ctx.Err() == nil { // Linux may not show the argument list yet
			time.Sleep(10 * time.Millisecond)
			continue
		} else {
			p = Program{PaneID: started.PaneID, Server: started.Server, Argv: started.Argv}
		}
		return reply{Done: true, Panes: []Pane{{p, attempt, id, Watched{o, ok}}}}
	}
}

func (s *Service) list(ctx context.Context) reply {
	var got struct {
		Panes *[]struct {
			ID string `json:"pane_id"`
		}
	}
	server, e := s.Client.call(ctx, "pane.list", object{}, &got, func() bool { return got.Panes != nil })
	if e != nil {
		return failure(e)
	}
	r := reply{Done: true}
	bound := *s.Client
	bound.only = &server // a look asks twice, and a next server gives the same pane IDs again
	for _, at := range *got.Panes {
		p, gone, err := bound.look(ctx, at.ID)
		pane := Pane{Program: p}
		switch n := len(p.Argv); {
		case gone:
			continue
		case err != nil:
			pane = Pane{Program: Program{PaneID: at.ID, Server: server}, Watched: Watched{Observation{StateUnknown, err.Error(), false}, false}}
		case s.attach().check(p.Argv) == nil:
			pane.Attempt, pane.ID = p.Argv[n-2], p.Argv[n-1]
			pane.Watched = Watched{Observation{StateRunning, "it runs the attach mode", false}, true}
		default:
			pane.Watched = Watched{Observation{StateLost, "it does not run the attach mode", true}, false}
		}
		r.Panes = append(r.Panes, pane)
	}
	return r
}

// closePane closes p's pane if p's server still has p's terminal in it. A server gives a pane ID only once, but the
// next server gives it again, so another server is sent nothing.
func (c *Client) closePane(ctx context.Context, p Program) *Error {
	bound := *c
	bound.only = &p.Server
	terminal, _, e := bound.terminal(ctx, p.PaneID)
	if e == nil && terminal != p.TerminalID {
		e = &Error{Call: "pane.close", Err: errors.New("the pane has another terminal")}
	}
	if e != nil {
		e.Outcome = Refused // whatever is known about the question, nothing was closed
		return e
	}
	var closed struct{ Type string }
	_, e = bound.call(ctx, "pane.close", object{"pane_id": p.PaneID}, &closed, func() bool { return closed.Type == "ok" })
	return e
}
