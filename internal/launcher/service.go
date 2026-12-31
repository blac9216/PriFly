//go:build linux

package launcher

import (
	"context"
	"fmt"
	"net"
	"time"

	"github.com/blac9216/PriFly/internal/buildinfo"
)

// Service is the launcher: the only program that reaches the engine. It starts nothing by itself.
type Service struct {
	Engine  *Client
	Permits Permits
	Users
	Folders Folders
}

// Folders passes PriFly's folders from attempt to attempt.
type Folders interface {
	// For gives an attempt's user its folders, checks each path, and builds the mounts. See Launcher.Create.
	For(item, view, attempt string, user int) ([]Mount, error)
	// Back takes them back. See Launcher.GiveBack.
	Back(item, view, attempt string, user int) error
}

// peerLimit is the time to send the request, and to take a reply: 10 seconds.
func (s *Service) peerLimit() time.Duration { return s.Engine.limit / 3 }

// Serve answers until the listener fails. Each connection carries one request.
func (s *Service) Serve(listener net.Listener) error {
	return Serve(listener, func(conn net.Conn) { s.send(conn, s.answer(conn)) })
}

func (s *Service) send(conn net.Conn, r reply) error { return Send(conn, s.peerLimit(), r) }

// refuse is only for before anything is done.
func refuse(format string, a ...any) reply {
	return failure(&Error{Outcome: Refused, Err: fmt.Errorf(format, a...)})
}

func (s *Service) answer(conn net.Conn) reply {
	var r request
	user, err := Receive(conn, s.peerLimit(), &r, s.Controller, s.HerdR)
	if err != nil {
		return refuse("%w", err)
	}
	if (r.Do == "attach") != (user == s.HerdR) {
		return refuse("user %d may not ask to %q", user, r.Do)
	}
	done := reply{Done: true}
	switch {
	case r.Do == "create" && r.Spec != nil:
		if len(r.Spec.Mounts) > 0 {
			return refuse("a request can't name a path of the host")
		}
		if err := s.allow(*r.Spec); err != nil {
			return failure(err) // before any file changes its owner
		}
		var user int
		fmt.Sscanf(r.Spec.User, "%d:", &user)
		if r.Spec.Mounts, err = s.Folders.For(r.Item, r.View, r.Spec.Labels[AttemptLabel], user); err != nil {
			return refuse("%w", err)
		}
		if err = s.allow(*r.Spec); err == nil {
			var made Container
			made, err = s.Engine.Create(context.Background(), *r.Spec)
			done.Containers = []Container{made}
		}
	case r.Do == "list":
		done.Containers, err = s.Engine.List(context.Background())
	case r.Do == "about":
		done.Build = buildinfo.Current().Exact()
	case r.Do == "permit":
		err = s.Permits.Grant(r.Attempt, r.ID)
	case r.Do == "remove":
		err = s.remove(context.Background(), r.Attempt, r.ID)
	case r.Do == "give back":
		if r.User < s.First || r.User > s.Last {
			return refuse("user %d is not an attempt's", r.User)
		}
		err = s.Folders.Back(r.Item, r.View, r.Attempt, int(r.User))
	case r.Do == "attach":
		return s.attach(conn, r.Attempt, r.ID)
	default:
		return refuse("there is no request %q", r.Do)
	}
	if err != nil {
		return failure(err)
	}
	return done
}
