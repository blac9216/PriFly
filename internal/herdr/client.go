//go:build linux

// Package herdr talks to the private HerdR server, the terminal manager whose panes Workers run in.
// HerdR takes one JSON request line on each connection, answers with one line, and closes.
package herdr

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

const (
	Version    = "0.9.5" // with Protocol, the only server the client uses (deployment parameter P2)
	Protocol   = 22
	callLimit  = 10 * time.Second
	replyLimit = 1 << 20 // bytes
)

// Outcome says what is known about a call that did not succeed.
type Outcome string

const (
	Refused Outcome = "refused" // it did nothing: it was not sent, HerdR answered with an error, or ping found another server
	Unknown Outcome = "unknown" // no usable reply came in time: it may have worked, or may yet. Never repeat it.
)

// Error is every error this package returns.
type Error struct {
	Call           string // the HerdR method it stopped at, or "allowlist"
	Outcome        Outcome
	WorkspaceID    string // the new workspace, if its reply was usable
	ShellMayRemain bool   // after a start: a workspace, perhaps unnamed, may still hold a shell running as the server's user
	Err            error  `json:"-"`
	code           string // HerdR's own, if it answered with an error
}

func (e *Error) Error() string {
	return fmt.Sprintf("herdr: %s %s (workspace %q, shell may remain: %t): %v", e.Call, e.Outcome, e.WorkspaceID, e.ShellMayRemain, e.Err)
}

// Client uses the server on one socket. It never starts, stops or configures that server: Launch does.
type Client struct {
	socket                            string
	dirOwner, socketOwner, serverUser uint32        // one user, held apart so that each check can be tested alone
	limit                             time.Duration // for each call
	inspect                           func(pid int) (Process, []string, error)
	only                              *Process // the server that may get a request, if one is named
}

// New returns a client for the server that user uid runs on socket. The checks are made at each call.
func New(socket string, uid uint32) *Client {
	return &Client{socket, uid, uid, uid, callLimit, inspect, nil}
}

type object = map[string]any // marshalled with its keys sorted, so a request's bytes are fixed

// call sends one request, once, and says which server took it. A reply that usable refuses is unknown, except to
// ping, which changes nothing.
func (c *Client) call(ctx context.Context, method string, params object, result any, usable func() bool) (Process, *Error) {
	fail := func(o Outcome, err error) (Process, *Error) {
		return Process{}, &Error{Call: method, Outcome: o, Err: err}
	}
	request, _ := json.Marshal(object{"id": method, "method": method, "params": params}) // strings and bools cannot fail
	ctx, cancel := context.WithTimeout(ctx, c.limit)
	defer cancel()
	conn, server, err := c.connect(ctx)
	if err != nil {
		return fail(Refused, err)
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.SetDeadline(time.Unix(1, 0)) })()
	if _, err := conn.Write(append(request, '\n')); err != nil {
		return fail(Unknown, err)
	}
	line, err := bufio.NewReader(io.LimitReader(conn, replyLimit)).ReadBytes('\n')
	if err != nil {
		return fail(Unknown, fmt.Errorf("no whole reply within %v and %d bytes: %w", c.limit, replyLimit, err))
	}
	reply := struct {
		ID     string
		Result any
		Error  *struct{ Code, Message string }
	}{Result: result}
	err = json.Unmarshal(line, &reply)
	switch {
	case err == nil && reply.ID == method && reply.Error != nil && reply.Error.Code != "timeout":
		_, e := fail(Refused, fmt.Errorf("%.50q: %.200q", reply.Error.Code, reply.Error.Message))
		e.code = reply.Error.Code
		return server, e
	case err == nil && reply.ID == method && reply.Error == nil && usable():
		return server, nil
	case method == "ping":
		return fail(Refused, fmt.Errorf("not HerdR %s, protocol %d: %.200q", Version, Protocol, line))
	}
	return fail(Unknown, fmt.Errorf("unusable reply of %d bytes", len(line))) // not quoted: it can repeat the arguments
}

// errMode: the user's own socket, in their private directory, has another mode than 600.
var errMode = errors.New("it has another mode")

// connect refuses a socket or directory that others can use, by its own mode and owner, and a server that
// another user runs. A link fails too: its own type is not a socket's, and its own mode is 777.
func (c *Client) connect(ctx context.Context) (net.Conn, Process, error) {
	path := c.socket
	if filepath.Clean(path) != path { // its directory, as the system finds it, could be one not checked here
		return nil, Process{}, fmt.Errorf("%q is not a clean path", path)
	}
	dir, dirErr := os.Lstat(filepath.Dir(path))
	sock, sockErr := os.Lstat(path)
	if err := errors.Join(dirErr, sockErr); err != nil {
		return nil, Process{}, err
	}
	if dir.Mode().Perm()&0o077 != 0 || dir.Sys().(*syscall.Stat_t).Uid != c.dirOwner {
		return nil, Process{}, fmt.Errorf("%s is not a private directory of user %d", filepath.Dir(path), c.dirOwner)
	}
	if sock.Mode().Type() != fs.ModeSocket || sock.Sys().(*syscall.Stat_t).Uid != c.socketOwner {
		return nil, Process{}, fmt.Errorf("%s is not a private socket of user %d", path, c.socketOwner)
	} else if sock.Mode() != fs.ModeSocket|0o600 {
		return nil, Process{}, fmt.Errorf("%s is not a private socket of user %d: %w", path, c.socketOwner, errMode)
	}
	conn, err := new(net.Dialer).DialContext(ctx, "unix", path)
	if err != nil {
		return nil, Process{}, err
	}
	var peer *syscall.Ucred // stays nil if it cannot be read
	if raw, err := conn.(*net.UnixConn).SyscallConn(); err == nil {
		raw.Control(func(fd uintptr) {
			peer, _ = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
		})
	}
	if peer == nil || peer.Uid != c.serverUser {
		conn.Close()
		return nil, Process{}, fmt.Errorf("the server on %s is not run by user %d", path, c.serverUser)
	}
	server, _, err := c.inspect(int(peer.Pid)) // read before the request, so a reply shows that it was still this process
	if server == (Process{}) {
		conn.Close()
		return nil, server, fmt.Errorf("the server on %s cannot be identified: %v", path, err)
	}
	if c.only != nil && server != *c.only {
		conn.Close()
		return nil, server, errors.New("another server answers")
	}
	return conn, server, nil
}
