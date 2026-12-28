//go:build linux

package launcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"syscall"
	"time"
	"unicode/utf8"
)

// request is the one thing that is asked on a connection.
type request struct {
	Do          string // "create", "list", "permit" or "attach"
	Spec        *Spec  `json:",omitempty"`
	Attempt, ID string
}

func (r request) failed(outcome Outcome, err error) *Error {
	return &Error{Call: r.Do, Outcome: outcome, ID: r.ID, Err: err}
}

// reply answers it. One that neither is Done nor has Failed says nothing.
type reply struct {
	Done       bool        `json:",omitempty"`
	Containers []Container `json:",omitempty"`
	Failed     *Error      `json:",omitempty"`
	Why        string      `json:",omitempty"` // Failed.Err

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

// PeerUser says which user runs the other side of a connection.
func PeerUser(conn net.Conn) (user uint32, err error) {
	raw, err := conn.(*net.UnixConn).SyscallConn()
	if err != nil {
		return 0, err
	}
	failed := raw.Control(func(fd uintptr) {
		var peer *syscall.Ucred
		if peer, err = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED); err == nil {
			user = peer.Uid
		}
	})
	return user, errors.Join(err, failed)
}

// Launcher is the launcher as the other programs reach it: on this socket, and only if this user runs it.
// Every error of its calls is an *Error. After an unknown outcome, List tells what is there. Never repeat a change.
type Launcher struct {
	Socket string
	User   uint32
}

var remoteLimit = 3 * callLimit // more than a create takes, which is two calls of the engine

// dial connects and sends the request. Once ctx ends, nothing waits on the connection any more.
func (l Launcher) dial(ctx context.Context, r request) (net.Conn, error) {
	if r.Spec != nil && !utf8.ValidString(fmt.Sprint(*r.Spec)) || !utf8.ValidString(r.Attempt) { // JSON would change it
		return nil, r.failed(Refused, errors.New("a value is not valid UTF-8"))
	}
	conn, err := new(net.Dialer).DialContext(ctx, "unix", l.Socket)
	if err != nil {
		return nil, r.failed(Refused, err)
	}
	if user, err := PeerUser(conn); err != nil || user != l.User {
		conn.Close()
		return nil, r.failed(Refused, fmt.Errorf("%w: user %d runs %s, not %d (%v)", errStranger, user, l.Socket, l.User, err))
	}
	context.AfterFunc(ctx, func() { conn.SetDeadline(time.Unix(1, 0)) })
	json.NewEncoder(conn).Encode(r) // if it fails, there may still be a refusal to read
	return conn, nil
}

var errStranger = errors.New("not the launcher")

func (l Launcher) call(ctx context.Context, r request) ([]Container, error) {
	ctx, cancel := context.WithTimeout(ctx, remoteLimit)
	defer cancel()
	conn, err := l.dial(ctx, r)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	var got reply
	if err := json.NewDecoder(conn).Decode(&got); err != nil {
		return nil, r.failed(Unknown, fmt.Errorf("no whole reply: %w", err))
	}
	if e := got.failed(r); e != nil {
		return nil, e
	}
	if !got.Done {
		return nil, r.failed(Unknown, errors.New("the reply does not say what was done"))
	}
	return got.Containers, nil
}

// Create asks for a container, as Client.Create does. The launcher refuses some users and places for mounts.
func (l Launcher) Create(ctx context.Context, spec Spec) (Container, error) {
	ask := request{Do: "create", Spec: &spec}
	made, err := l.call(ctx, ask)
	if err == nil && len(made) != 1 {
		err = ask.failed(Unknown, errors.New("the reply names no container"))
	}
	if err != nil {
		return Container{}, err
	}
	return made[0], nil
}

// List is Client.List.
func (l Launcher) List(ctx context.Context) ([]Container, error) {
	return l.call(ctx, request{Do: "list"})
}

// Permit allows one start of this container, for this attempt. The start comes when the attempt's pane attaches.
func (l Launcher) Permit(ctx context.Context, attempt, id string) error {
	_, err := l.call(ctx, request{Do: "permit", Attempt: attempt, ID: id})
	return err
}
