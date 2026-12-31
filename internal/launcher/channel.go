//go:build linux

package launcher

import (
	"context"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"
)

// request is the one thing that is asked on a connection.
type request struct {
	Do          string // "create", "list", "permit", "remove", "give back", "about", "attach", "pilots" or "talk"
	Spec        *Spec  `json:",omitempty"`
	Item, View  string `json:",omitempty"` // see Create
	Attempt, ID string
	User        uint32 `json:",omitempty"` // give back
}

func (r request) failed(outcome Outcome, err error) *Error {
	return &Error{Call: r.Do, Outcome: outcome, ID: r.ID, Err: err}
}

// valid refuses what JSON would change.
func (r request) valid() error {
	if r.Spec != nil && !utf8.ValidString(fmt.Sprint(*r.Spec)) || !utf8.ValidString(r.Item+r.View+r.Attempt) {
		return r.failed(Refused, errors.New("a value is not valid UTF-8"))
	}
	return nil
}

// reply answers it. One that neither is Done nor has Failed says nothing.
type reply struct {
	Done       bool        `json:",omitempty"`
	Containers []Container `json:",omitempty"`
	Failed     *Error      `json:",omitempty"`
	Why        string      `json:",omitempty"` // Failed.Err
	Build      string      `json:",omitempty"` // about

	// An attach has many replies. One that is Done, or Refused, ends it. After an Unknown one, the pane asks again.
	Output []byte `json:",omitempty"` // what the terminal showed, or a note
}

// failed is the error that a reply to this request reports, or nil if it reports none.
func (r reply) failed(to request) *Error {
	e := r.Failed
	if e == nil || e.Outcome != Refused && e.Outcome != Unknown {
		return nil
	}
	if e.Err = errors.New(r.Why); e.Call == "" { // the launcher did not get to know what was asked
		e.Call, e.ID = to.Do, to.ID
	}
	return e
}

// failure reports an error. One that does not say what is known is unknown.
func failure(err error) reply {
	e, ok := err.(*Error)
	if !ok {
		e = &Error{Outcome: Unknown, Err: err}
	}
	return reply{Failed: e, Why: fmt.Sprint(e.Err)}
}

// Launcher is the launcher as the other programs reach it: on this socket, and only if this user runs it.
// Every error of its calls is an *Error. After an unknown outcome, List tells what is there. Never repeat a change.
type Launcher struct {
	Socket string
	User   uint32
}

var (
	remoteLimit = 3 * callLimit    // more than a create takes, which is two calls of the engine
	filesLimit  = 10 * time.Minute // and when every file of a Work Item changes its owner first
)

func (l Launcher) call(ctx context.Context, r request) ([]Container, error) {
	got, err := l.ask(ctx, r)
	return got.Containers, err
}

func (l Launcher) ask(ctx context.Context, r request) (got reply, err error) {
	if err := r.valid(); err != nil {
		return got, err
	}
	limit := remoteLimit
	if r.Item+r.View != "" {
		limit = filesLimit
	}
	if sent, err := Ask(ctx, limit, l.Socket, l.User, r, &got); err != nil && !sent {
		return reply{}, r.failed(Refused, err)
	} else if err != nil {
		return reply{}, r.failed(Unknown, err)
	}
	if e := got.failed(r); e != nil {
		return reply{}, e
	}
	if !got.Done {
		return reply{}, r.failed(Unknown, errors.New("the reply does not say what was done"))
	}
	return got, nil
}

// About is what the launcher was built from, as buildinfo says it. It is empty if that build wasn't given its commit.
func (l Launcher) About(ctx context.Context) (string, error) {
	got, err := l.ask(ctx, request{Do: "about"})
	return got.Build, err
}

// Create asks for a container, as Client.Create does, for a user in the range for attempts. It names no path of the
// host, so spec has no Mounts. The launcher adds the attempt's own folder, and those of the Work Item that item names,
// or of the attempt's view if view names the attempt. Either may be empty. Before it, the launcher gives everything in
// those to the user: until GiveBack, they are this attempt's, whatever Create returns. Pilot's has Pilot's own user, and names neither.
func (l Launcher) Create(ctx context.Context, spec Spec, item, view string) (Container, error) {
	ask := request{Do: "create", Spec: &spec, Item: item, View: view}
	made, err := l.call(ctx, ask)
	if err == nil && len(made) != 1 {
		err = ask.failed(Unknown, errors.New("the reply names no container"))
	}
	if err != nil {
		return Container{}, err
	}
	return made[0], nil
}

// List is Client.List without Pilot's containers: they are no attempt's, and would stop every launch.
func (l Launcher) List(ctx context.Context) ([]Container, error) {
	return l.call(ctx, request{Do: "list"})
}

// Pilots is Client.List for Pilot's containers alone.
func (l Launcher) Pilots(ctx context.Context) ([]Container, error) {
	return l.call(ctx, request{Do: "pilots"})
}

// Permit allows one start of this container, for this attempt. The start comes when the attempt's pane attaches.
func (l Launcher) Permit(ctx context.Context, attempt, id string) error {
	_, err := l.call(ctx, request{Do: "permit", Attempt: attempt, ID: id})
	return err
}

// Remove stops this attempt's container and removes it. It returns without an error only once the engine says that it
// is gone. Until then, everything that the attempt could write stays its own. It may be repeated.
func (l Launcher) Remove(ctx context.Context, attempt, id string) error {
	_, err := l.call(ctx, request{Do: "remove", Attempt: attempt, ID: id})
	return err
}

// GiveBack gives the folders that an attempt got at its Create back to PriFly, once Remove proved that none of its
// programs runs. Without an error, nothing in them belongs to user any more. Until then, they stay the attempt's. It may
// be repeated, until the next attempt gets them.
func (l Launcher) GiveBack(ctx context.Context, attempt, item, view string, user uint32) error {
	_, err := l.call(ctx, request{Do: "give back", Attempt: attempt, Item: item, View: view, User: user})
	return err
}
