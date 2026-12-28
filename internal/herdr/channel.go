//go:build linux

package herdr

import (
	"context"
	"errors"
	"unicode/utf8"

	"github.com/blac9216/PriFly/internal/launcher"
)

// request is what the controller may ask prifly-herdr, over a connection like the launcher's. There is nothing else.
type request struct {
	Do      string
	Attempt string `json:",omitempty"`
	ID      string `json:",omitempty"` // the attempt's container
}

type reply struct {
	Done   bool
	Panes  []Pane `json:",omitempty"`
	Failed *Error `json:",omitempty"`
	Why    string `json:",omitempty"` // Failed.Err
}

// Pane is what is known about one pane, and exactly which one: its server, terminal and program.
type Pane struct {
	Program            // without a terminal and a process if it was not recognized after its start
	Attempt, ID string // what the program was told to show
	Watched
}

// Remote is prifly-herdr as the controller reaches it: on this socket, and only if this user runs it.
// Every error of its calls is an *Error. After an unknown outcome, never repeat a start.
type Remote struct {
	Socket string
	User   uint32
}

// step is the time to send a request or take a reply. The service may work for 4 of them, which is more than the calls
// of a start take, and the controller waits for 5, so that it hears how that ended.
var step = callLimit

func (r Remote) call(ctx context.Context, ask request) (got reply, err error) {
	fail := func(o Outcome, err error) (reply, error) {
		return reply{}, &Error{Call: ask.Do, Outcome: o, ShellMayRemain: o == Unknown, Err: err}
	}
	if !utf8.ValidString(ask.Attempt) { // JSON would change it
		return fail(Refused, errors.New("the attempt is not valid UTF-8"))
	}
	if sent, err := launcher.Ask(ctx, 5*step, r.Socket, r.User, ask, &got); err != nil && !sent {
		return fail(Refused, err)
	} else if err != nil {
		return fail(Unknown, err)
	}
	if e := got.Failed; e != nil && (e.Outcome == Refused || e.Outcome == Unknown) {
		e.Err = errors.New(got.Why)
		return reply{}, e
	}
	if !got.Done || len(got.Panes) != 1 {
		return fail(Unknown, errors.New("the reply does not say what was done"))
	}
	return got, nil
}

// Start opens a pane that shows this attempt's container. If the State is not running, the pane was started, but its
// program was not recognized.
func (r Remote) Start(ctx context.Context, attempt, id string) (Pane, error) {
	got, err := r.call(ctx, request{Do: "start", Attempt: attempt, ID: id})
	if err != nil {
		return Pane{}, err
	}
	return got.Panes[0], nil
}
