//go:build linux

package launcher

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"time"
)

// Service is the launcher: the only program that reaches the engine. It starts nothing by itself.
type Service struct {
	Engine  *Client
	Permits Permits
	Users
}

const (
	requestLimit = 1 << 20          // bytes
	peerLimit    = 10 * time.Second // to send the request, and to take the reply
)

// Serve answers until the listener fails. Each connection carries one request.
func (s *Service) Serve(listener net.Listener) error {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return err
		}
		go func() {
			defer conn.Close()
			answer := s.answer(conn)
			conn.SetWriteDeadline(time.Now().Add(peerLimit))
			json.NewEncoder(conn).Encode(answer) // without a whole reply, the outcome is unknown to the caller
		}()
	}
}

// refuse is only for before anything is done.
func refuse(format string, a ...any) reply {
	return failure(&Error{Outcome: Refused, Err: fmt.Errorf(format, a...)})
}

func (s *Service) answer(conn net.Conn) reply {
	user, err := PeerUser(conn)
	if err != nil || user != s.Controller && user != s.HerdR {
		return refuse("user %d may ask nothing here", user)
	}
	conn.SetReadDeadline(time.Now().Add(peerLimit))
	var r request
	from := json.NewDecoder(io.LimitReader(conn, requestLimit))
	from.DisallowUnknownFields()
	if err := from.Decode(&r); err != nil {
		return refuse("not a request: %w", err)
	}
	if (r.Do == "attach") != (user == s.HerdR) {
		return refuse("user %d may not ask to %q", user, r.Do)
	}
	done := reply{Done: true}
	switch {
	case r.Do == "create" && r.Spec != nil:
		if err = s.allow(*r.Spec); err == nil {
			var made Container
			made, err = s.Engine.Create(context.Background(), *r.Spec)
			done.Containers = []Container{made}
		}
	case r.Do == "list":
		done.Containers, err = s.Engine.List(context.Background())
	case r.Do == "permit":
		err = s.Permits.Grant(r.Attempt, r.ID)
	default:
		return refuse("there is no request %q", r.Do)
	}
	if err != nil {
		return failure(err)
	}
	return done
}
