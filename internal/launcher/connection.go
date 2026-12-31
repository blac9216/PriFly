//go:build linux

package launcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"syscall"
	"time"
)

// The programs of the stack talk over sockets. A connection carries one request, and each side first checks which user
// runs the other one. This file is that much, for every such socket. What may be asked is up to each service.

var errStranger = errors.New("another user has the socket")

// Dial connects, and sends the request if this user runs the other side. After an error, nothing was sent. Once ctx
// ends, nothing waits on the connection any more.
func Dial(ctx context.Context, socket string, user uint32, request any) (net.Conn, error) {
	conn, err := new(net.Dialer).DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, err
	}
	if got, err := peerUser(conn); err != nil || got != user {
		conn.Close()
		return nil, fmt.Errorf("%w: user %d runs %s, not %d (%v)", errStranger, got, socket, user, err)
	}
	context.AfterFunc(ctx, func() { conn.SetDeadline(time.Unix(1, 0)) })
	json.NewEncoder(conn).Encode(request) // if it fails, there may still be a refusal to read
	return conn, nil
}

// Ask does what Dial does, and reads one reply. After an error, sent says whether the request may have arrived.
func Ask(ctx context.Context, limit time.Duration, socket string, user uint32, request, reply any) (sent bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	conn, err := Dial(ctx, socket, user, request)
	if err != nil {
		return false, err
	}
	defer conn.Close()
	if err := json.NewDecoder(conn).Decode(reply); err != nil {
		return true, fmt.Errorf("no whole reply: %w", err)
	}
	return true, nil
}

// Serve gives each connection to answer, until the listener fails.
func Serve(listener net.Listener, answer func(net.Conn)) error {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return err
		}
		go func() {
			defer conn.Close()
			answer(conn)
		}()
	}
}

// Final is a reason to refuse that the same request would meet again. Another error may be one of this moment.
type Final string

func (f Final) Error() string { return string(f) }

const requestLimit = 1 << 20 // bytes

// Receive reads the request, if one of these users runs the other side. An error is a reason to refuse.
func Receive(conn net.Conn, limit time.Duration, request any, users ...uint32) (user uint32, err error) {
	return ReceiveUpTo(requestLimit, conn, limit, request, users...)
}

// ReceiveUpTo is Receive for a request of at most size bytes.
func ReceiveUpTo(size int64, conn net.Conn, limit time.Duration, request any, users ...uint32) (user uint32, err error) {
	if user, err = peerUser(conn); err != nil {
		return user, err
	}
	if !slices.Contains(users, user) {
		return user, Final(fmt.Sprintf("user %d may ask nothing here", user))
	}
	conn.SetReadDeadline(time.Now().Add(limit))
	upTo := &io.LimitedReader{R: conn, N: size}
	from := json.NewDecoder(upTo)
	from.DisallowUnknownFields()
	err = from.Decode(request)
	halted := errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
	switch {
	case err == nil:
		return user, nil
	case halted && upTo.N == 0:
		return user, Final(fmt.Sprintf("not a request: it has more than %d bytes", size))
	case halted || errors.As(err, new(net.Error)): // the rest didn't come
		return user, fmt.Errorf("not a request: %w", err)
	}
	return user, Final("not a request: " + err.Error())
}

// Send sends a reply. If it fails, the other side does not know what was done.
func Send(conn net.Conn, limit time.Duration, reply any) error {
	conn.SetWriteDeadline(time.Now().Add(limit))
	return json.NewEncoder(conn).Encode(reply)
}

// peerUser says which user runs the other side of a connection.
func peerUser(conn net.Conn) (user uint32, err error) {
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
