//go:build linux

package launcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"time"
)

// Show is the attach mode: it writes what the attempt's terminal shows to out, and sends the attempt nothing. A permit
// lets the launcher start the container. While the launcher is away, Show asks again after each pause. It returns once
// the launcher says that the container ended or is gone (nil), or refuses, or if another user runs the launcher.
func (l Launcher) Show(ctx context.Context, out io.Writer, attempt, id string, pause time.Duration) error {
	for last := ""; ; {
		attached, gap, err := l.show(ctx, out, request{Do: "attach", Attempt: attempt, ID: id})
		if gap == "" {
			return err
		}
		if attached || gap != last {
			out.Write(note(gap + ". Output may be missing from here on"))
		}
		last = gap
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pause):
		}
	}
}

func note(text string) []byte { return fmt.Appendf(nil, "\r\n[prifly: %s]\r\n", text) }

// show is one connection of Show. It says whether that reached the container, and why the pane must ask again, if so.
func (l Launcher) show(ctx context.Context, out io.Writer, r request) (attached bool, gap string, err error) {
	const away = "no connection to the launcher"
	if err := r.valid(); err != nil {
		return false, "", err
	}
	conn, err := Dial(ctx, l.Socket, l.User, r)
	if none := new(net.OpError); errors.As(err, &none) {
		return false, away, nil
	} else if err != nil {
		return false, "", r.failed(Refused, err)
	}
	defer conn.Close()
	for replies := json.NewDecoder(conn); ; attached = true {
		var got reply
		if replies.Decode(&got) != nil {
			return attached, away, nil
		}
		if e := got.failed(r); e != nil && e.Outcome == Unknown {
			return attached, got.Why, nil
		} else if e != nil {
			return attached, "", e
		}
		if _, err := out.Write(got.Output); err != nil {
			return attached, "", err
		}
		if got.Done {
			return attached, "", nil
		}
	}
}

// Typed is what the owner's side of a talk sends: keys, or a new size of their terminal. It sends none before the first
// reply, or it may be lost.
type Typed struct {
	Keys          []byte `json:",omitempty"`
	Rows, Columns uint16 `json:",omitempty"`
}

// Talk connects to Pilot's container for the owner, and starts it if a permit allows that. The connection carries Typed
// one way, and what Shown reads the other. It outlives ctx.
func (l Launcher) Talk(ctx context.Context, attempt, id string) (net.Conn, error) {
	return Dial(context.WithoutCancel(ctx), l.Socket, l.User, request{Do: "talk", Attempt: attempt, ID: id})
}

// Shown writes what comes of a talk to out, until it ends. first is called once the other side can take keys.
func Shown(conn io.Reader, out io.Writer, first func()) error {
	for replies := json.NewDecoder(conn); ; first = func() {} {
		var got reply
		if err := replies.Decode(&got); err != nil {
			return errors.New("the connection to Pilot ended. Pilot may still be there")
		} else if got.Failed != nil {
			return errors.New(got.Why)
		}
		first()
		if _, err := out.Write(got.Output); err != nil || got.Done {
			return err
		}
	}
}

// attach sends what the container's terminal shows from now on. It attaches first, and then starts the container if a
// permit allows it. Its last reply is Done if the container ended or is gone, and Refused if the pane may not see it.
// With talk, that is Pilot's container, and what the other side sends is typed there.
func (s *Service) attach(conn net.Conn, attempt, id string, talk bool) reply {
	whose := "the attempt's container"
	if talk {
		whose = "Pilot"
	}
	missing := func(err error) bool {
		e, ok := err.(*Error)
		return ok && e.Status == http.StatusNotFound
	}
	// lost is for an error that says nothing about the container, unless that is gone.
	lost := func(err error) reply {
		if missing(err) {
			return reply{Done: true, Output: note(whose + " is gone")}
		}
		return failure(fmt.Errorf("the container engine: %w", err))
	}
	ended := reply{Done: true, Output: note(whose + " has ended")}
	if !exactID.MatchString(id) {
		return refuse("%q is not an exact container ID", id)
	}
	open := s.Engine.Attach
	if talk {
		if got, err := s.Engine.Inspect(context.Background(), id); err != nil {
			return lost(err)
		} else if !s.pilots(got) {
			return refuse("only Pilot takes what is typed")
		} else if attempt == "" || got.Label(AttemptLabel) != attempt { // before anything that was sent can reach it
			return refuse("the container is not this attempt's")
		}
		open = s.Engine.Talk
	}
	output, err := open(context.Background(), id)
	if err != nil {
		return lost(err)
	}
	ctx, over := context.WithCancel(context.Background())
	defer func() { over(); output.Close() }() // before the last reply, which a slow pane may hold up as well
	conn.SetReadDeadline(time.Time{})
	go func() { // it returns when the pane goes away. What an attempt's pane may send is dropped
		// Pilot may have stopped reading. Then nothing more is read here, not even that the owner left, so the talk ends.
		if keys, ok := output.(io.Writer); !ok || !errors.Is(s.pass(ctx, conn, keys, id), os.ErrDeadlineExceeded) {
			io.Copy(io.Discard, conn)
		}
		output.Close()
	}()
	got, err := s.Engine.Inspect(ctx, id)
	switch {
	case err != nil:
		return lost(err)
	case attempt == "" || got.Label(AttemptLabel) != attempt:
		return refuse("the container is not this attempt's")
	case got.State == Ended: // then the output would never end
		return ended
	case got.State == NeverStarted:
		known := "the container was started" // not its program: see the package comment
		if err := s.Engine.StartOnce(ctx, s.Permits, attempt, id); missing(err) {
			return lost(err)
		} else if e, ok := err.(*Error); ok && e.Outcome == Unknown {
			known = "it is not known whether the container was started: " + e.Err.Error()
		} else if ok {
			known = "nothing was started now: " + e.Err.Error()
		}
		s.send(conn, reply{Output: note(known)})
		go func() { // the engine does not end the output of a container that is removed before it ever started
			for ; ctx.Err() == nil; time.Sleep(s.Engine.limit / 30) {
				if got, err := s.Engine.Inspect(ctx, id); missing(err) {
					output.Close()
				} else if err != nil || got.State == NeverStarted {
					continue
				}
				return
			}
		}()
	case talk:
		s.send(conn, reply{Output: note("you are back with the Pilot that was there")})
	}
	for buffer := make([]byte, 32<<10); err == nil; {
		var n int
		if n, err = output.Read(buffer); n > 0 && s.send(conn, reply{Output: buffer[:n]}) != nil {
			return reply{} // the pane went away, or took nothing for too long
		}
	}
	if got, err := s.Engine.Inspect(ctx, id); err != nil {
		return lost(err)
	} else if got.State == Ended {
		return ended
	}
	return reply{}
}

// pass gives Pilot what the owner types, until they leave. It is kept nowhere.
func (s *Service) pass(ctx context.Context, conn net.Conn, keys io.Writer, id string) error {
	for from := json.NewDecoder(conn); ; {
		var t Typed
		if err := from.Decode(&t); err != nil {
			return err
		}
		if t.Rows > 0 && t.Columns > 0 {
			s.Engine.Resize(ctx, id, t.Rows, t.Columns) // a terminal of the wrong size still works
		}
		if _, err := keys.Write(t.Keys); err != nil {
			return err
		}
	}
}

// Join carries what each side sends to the other, until one of them ends. Then both are closed.
func Join(a, b net.Conn) {
	done := make(chan struct{}, 2)
	for _, way := range [][2]net.Conn{{a, b}, {b, a}} {
		way[0].SetDeadline(time.Time{})
		go func() { io.Copy(way[0], way[1]); done <- struct{}{} }()
	}
	<-done
	a.Close()
	b.Close()
}
