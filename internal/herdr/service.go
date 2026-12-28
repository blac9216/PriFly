//go:build linux

package herdr

import (
	"context"
	"fmt"
	"net"
	"regexp"
	"slices"
	"time"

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
	return launcher.Serve(listener, func(conn net.Conn) { launcher.Send(conn, callLimit, s.answer(conn)) })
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
	if _, err := launcher.Receive(conn, callLimit, &r, s.Controller); err != nil {
		return refuse("%w", err)
	}
	if r.Do != "start" {
		return refuse("there is no request %q", r.Do)
	}
	ctx, cancel := context.WithTimeout(context.Background(), answerLimit) // a controller that goes away changes nothing
	defer cancel()
	return s.start(ctx, r.Attempt, r.ID)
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
